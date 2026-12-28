package abstractaccount_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math/rand"
	"path/filepath"
	"strings"
	"testing"
	"time"

	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"
	"github.com/hashicorp/go-metrics"
	"github.com/stretchr/testify/require"

	abci "github.com/cometbft/cometbft/abci/types"
	cmttypes "github.com/cometbft/cometbft/types"

	dbm "github.com/cosmos/cosmos-db"

	"cosmossdk.io/log/v2"
	"cosmossdk.io/math"

	"github.com/cosmos/cosmos-sdk/client/flags"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	"github.com/cosmos/cosmos-sdk/server"
	"github.com/cosmos/cosmos-sdk/testutil/mock"
	simtestutil "github.com/cosmos/cosmos-sdk/testutil/sims"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/tx/signing"
	authsigning "github.com/cosmos/cosmos-sdk/x/auth/signing"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"

	xionapp "github.com/burnt-labs/xion/app"
	"github.com/burnt-labs/xion/x/abstractaccount"
	"github.com/burnt-labs/xion/x/abstractaccount/authenticator"
	"github.com/burnt-labs/xion/x/abstractaccount/types"
	globalfeetypes "github.com/burnt-labs/xion/x/globalfee/types"
)

const isolationChainID = "testing"

// isolationScript is a chain history replayed identically on every app: the
// genesis, the blocks before the abstract-account block, the CheckTx calls
// made before that block, and the block itself.
type isolationScript struct {
	genesis   []byte
	genTime   time.Time
	vals      *cmttypes.ValidatorSet
	proposer  []byte
	setup     [][][]byte
	checks    [][]byte
	block     [][]byte
	checkWant []bool // per check: the contract accepts
	blockWant []bool // per block tx: the contract accepts
}

// isolationRun is everything consensus-visible one app produced.
type isolationRun struct {
	app       *xionapp.WasmApp
	home      string
	setup     []*abci.ResponseFinalizeBlock
	checks    []*abci.ResponseCheckTx
	block     *abci.ResponseFinalizeBlock
	commitIDs [][]byte
}

func isolationAppOptions(home string, mode abstractaccount.ShadowMode) simtestutil.AppOptionsMap {
	return simtestutil.AppOptionsMap{
		flags.FlagHome:                                  home,
		flags.FlagChainID:                               isolationChainID,
		server.FlagPruning:                              "default",
		server.FlagMempoolMaxTxs:                        -1,
		server.FlagMinGasPrices:                         "0.025stake",
		xionapp.FlagAbstractAccountShadowVerify:         string(mode),
		xionapp.FlagAbstractAccountShadowRecordMaxBytes: int64(1 << 20),
	}
}

func newIsolationApp(t *testing.T, mode abstractaccount.ShadowMode) (*xionapp.WasmApp, string) {
	t.Helper()
	home := t.TempDir()
	opts := isolationAppOptions(home, mode)
	app := xionapp.NewWasmApp(log.NewNopLogger(), dbm.NewMemDB(), true, opts, nil, server.DefaultBaseappOptions(opts)...)
	t.Cleanup(func() { require.NoError(t, app.Close()) })
	return app, home
}

// buildIsolationScript plays the setup blocks on a scratch app to learn the
// account's address and number, then signs the abstract-account txs: three
// signed by the account's key and two by another key, with the sequences the
// chain expects.
func buildIsolationScript(t *testing.T) isolationScript {
	t.Helper()
	builder, _ := newIsolationApp(t, abstractaccount.ShadowOff)
	cdc := builder.AppCodec()

	userKey := secp256k1.GenPrivKeyFromSecret([]byte("isolation user"))
	user := sdk.AccAddress(userKey.PubKey().Address())
	accountKey := secp256k1.GenPrivKeyFromSecret([]byte("isolation account"))
	otherKey := secp256k1.GenPrivKeyFromSecret([]byte("isolation other"))

	pv := mock.NewPV()
	pub, err := pv.GetPubKey()
	require.NoError(t, err)
	validator := cmttypes.NewValidator(pub, 1)
	vals := cmttypes.NewValidatorSet([]*cmttypes.Validator{validator})

	funds := sdk.NewCoins(sdk.NewInt64Coin("stake", 1_000_000_000_000))
	genesis, err := xionapp.GenesisStateWithValSet(cdc, builder.DefaultGenesis(), vals,
		[]authtypes.GenesisAccount{authtypes.NewBaseAccount(user, userKey.PubKey(), 0, 0)},
		banktypes.Balance{Address: user.String(), Coins: funds})
	require.NoError(t, err)
	feeGenesis := globalfeetypes.DefaultGenesisState()
	feeGenesis.Params.MinimumGasPrices = sdk.NewDecCoins(sdk.NewDecCoinFromDec("stake", math.LegacyMustNewDecFromStr("0.025")))
	genesis[globalfeetypes.ModuleName] = cdc.MustMarshalJSON(feeGenesis)
	var aaGenesis types.GenesisState
	cdc.MustUnmarshalJSON(genesis[types.ModuleName], &aaGenesis)
	aaGenesis.Params, err = types.NewParamsWithAddressDerivationHash(true, nil, types.DefaultMaxGas, types.DefaultMaxGas, bytes.Repeat([]byte{0xA5}, sha256.Size))
	require.NoError(t, err)
	genesis[types.ModuleName] = cdc.MustMarshalJSON(&aaGenesis)
	state, err := json.Marshal(genesis)
	require.NoError(t, err)

	sc := isolationScript{
		genesis:  state,
		genTime:  time.Unix(1_800_000_000, 0).UTC(),
		vals:     vals,
		proposer: validator.Address,
	}
	run := isolationRun{app: builder}
	initIsolationChain(t, &run, sc)

	baseTx := func(seq uint64, gas uint64, msgs ...sdk.Msg) []byte {
		t.Helper()
		fee := sdk.NewCoins(sdk.NewInt64Coin("stake", int64(gas/40+1)))                                                  //nolint:gosec // test gas limits are small
		tx, err := simtestutil.GenSignedMockTx(rand.New(rand.NewSource(int64(seq))), builder.TxConfig(), msgs, fee, gas, //nolint:gosec // deterministic memo for the script
			isolationChainID, []uint64{0}, []uint64{seq}, userKey)
		require.NoError(t, err)
		bz, err := builder.TxConfig().TxEncoder()(tx)
		require.NoError(t, err)
		return bz
	}

	// Block 2: store the code 55 account contract.
	sc.setup = append(sc.setup, [][]byte{baseTx(0, 40_000_000, &wasmtypes.MsgStoreCode{Sender: user.String(), WASMByteCode: code55Wasm(t)})})
	playIsolationBlock(t, &run, sc, sc.setup[0])

	// Block 3: register the account and fund it.
	salt := []byte("isolation")
	account, err := builder.AbstractAccountKeeper.PredictAccountAddress(builder.NewContext(true), user, salt)
	require.NoError(t, err)
	sc.setup = append(sc.setup, [][]byte{
		baseTx(1, 2_000_000, &types.MsgRegisterAccount{Sender: user.String(), CodeID: 1, Msg: code55InitMsg(t, accountKey, account), Salt: salt}),
		baseTx(2, 200_000, banktypes.NewMsgSend(user, account, sdk.NewCoins(sdk.NewInt64Coin("stake", 1_000_000_000)))),
	})
	playIsolationBlock(t, &run, sc, sc.setup[1])
	acc, ok := builder.AccountKeeper.GetAccount(builder.NewContext(true), account).(*types.AbstractAccount)
	require.True(t, ok, "the account is registered")

	aaTx := func(key *secp256k1.PrivKey, seq uint64) []byte {
		t.Helper()
		builderTx := builder.TxConfig().NewTxBuilder()
		require.NoError(t, builderTx.SetMsgs(banktypes.NewMsgSend(account, user, sdk.NewCoins(sdk.NewInt64Coin("stake", 1)))))
		builderTx.SetGasLimit(2_000_000)
		builderTx.SetFeeAmount(sdk.NewCoins(sdk.NewInt64Coin("stake", 50_000)))
		sig := signing.SignatureV2{PubKey: acc.GetPubKey(), Data: &signing.SingleSignatureData{SignMode: signing.SignMode_SIGN_MODE_DIRECT}, Sequence: seq}
		require.NoError(t, builderTx.SetSignatures(sig))
		signBytes, err := authsigning.GetSignBytesAdapter(context.Background(), builder.TxConfig().SignModeHandler(), signing.SignMode_SIGN_MODE_DIRECT,
			authsigning.SignerData{Address: account.String(), ChainID: isolationChainID, AccountNumber: acc.GetAccountNumber(), Sequence: seq, PubKey: acc.GetPubKey()},
			builderTx.GetTx())
		require.NoError(t, err)
		raw, err := key.Sign(signBytes)
		require.NoError(t, err)
		sig.Data = &signing.SingleSignatureData{SignMode: signing.SignMode_SIGN_MODE_DIRECT, Signature: append([]byte{0}, raw...)}
		require.NoError(t, builderTx.SetSignatures(sig))
		bz, err := builder.TxConfig().TxEncoder()(builderTx.GetTx())
		require.NoError(t, err)
		return bz
	}

	// Mempool checks, then the block. A rejected tx leaves the sequence where
	// it was, so the next tx reuses it.
	sc.checks = [][]byte{aaTx(otherKey, 0), aaTx(accountKey, 0)}
	sc.checkWant = []bool{false, true}
	sc.block = [][]byte{aaTx(accountKey, 0), aaTx(otherKey, 1), aaTx(accountKey, 1), aaTx(otherKey, 2), aaTx(accountKey, 2)}
	sc.blockWant = []bool{true, false, true, false, true}
	return sc
}

func initIsolationChain(t *testing.T, run *isolationRun, sc isolationScript) {
	t.Helper()
	_, err := run.app.InitChain(&abci.RequestInitChain{
		ChainId:         isolationChainID,
		Time:            sc.genTime,
		InitialHeight:   1,
		ConsensusParams: simtestutil.DefaultConsensusParams,
		AppStateBytes:   sc.genesis,
		Validators:      []abci.ValidatorUpdate{},
	})
	require.NoError(t, err)
	playIsolationBlock(t, run, sc, nil)
}

func playIsolationBlock(t *testing.T, run *isolationRun, sc isolationScript, txs [][]byte) *abci.ResponseFinalizeBlock {
	t.Helper()
	height := run.app.LastBlockHeight() + 1
	res, err := run.app.FinalizeBlock(&abci.RequestFinalizeBlock{
		Height:             height,
		Time:               sc.genTime.Add(time.Duration(height) * time.Second),
		Txs:                txs,
		NextValidatorsHash: sc.vals.Hash(),
		ProposerAddress:    sc.proposer,
	})
	require.NoError(t, err)
	require.Len(t, res.TxResults, len(txs))
	_, err = run.app.Commit()
	require.NoError(t, err)
	run.commitIDs = append(run.commitIDs, run.app.LastCommitID().Hash)
	return res
}

// playIsolationScript replays sc on a fresh app in the given shadow mode;
// prepare runs before the first block.
func playIsolationScript(t *testing.T, sc isolationScript, mode abstractaccount.ShadowMode, prepare func(*xionapp.WasmApp)) isolationRun {
	t.Helper()
	app, home := newIsolationApp(t, mode)
	run := isolationRun{app: app, home: home}
	if prepare != nil {
		prepare(app)
	}
	initIsolationChain(t, &run, sc)
	for _, txs := range sc.setup {
		res := playIsolationBlock(t, &run, sc, txs)
		for _, r := range res.TxResults {
			require.Zero(t, r.Code, r.Log)
		}
		run.setup = append(run.setup, res)
	}
	for _, tx := range sc.checks {
		res, err := app.CheckTx(&abci.RequestCheckTx{Tx: tx, Type: abci.CheckTxType_New})
		require.NoError(t, err)
		run.checks = append(run.checks, res)
	}
	run.block = playIsolationBlock(t, &run, sc, sc.block)
	return run
}

// requireSameChain asserts that two runs produced the same CheckTx
// responses, the same FinalizeBlock responses (tx results with code, log,
// gas and events, block events and app hash) and the same committed state.
func requireSameChain(t *testing.T, want, got isolationRun) {
	t.Helper()
	require.Equal(t, want.setup, got.setup)
	require.Len(t, got.checks, len(want.checks))
	for i := range want.checks {
		require.Equal(t, want.checks[i], got.checks[i], "CheckTx %d", i)
	}
	require.Len(t, got.block.TxResults, len(want.block.TxResults))
	for i := range want.block.TxResults {
		require.Equal(t, want.block.TxResults[i], got.block.TxResults[i], "tx %d", i)
	}
	require.Equal(t, want.block, got.block)
	require.Equal(t, want.block.AppHash, got.block.AppHash)
	require.Equal(t, want.commitIDs, got.commitIDs)
}

func invertVerdict(v authenticator.Verdict) authenticator.Verdict {
	switch v.Outcome {
	case authenticator.OutcomeAccept:
		v.Outcome, v.Reason = authenticator.OutcomeReject, authenticator.ReasonBadSignature
	case authenticator.OutcomeReject:
		v.Outcome, v.Reason = authenticator.OutcomeAccept, authenticator.ReasonOK
	}
	return v
}

// TestShadowIsolation is the acceptance check for shadow verification: a
// node whose native verifier disagrees with the contract on every tx, or
// panics on every tx, produces exactly the CheckTx results, block results and
// app hash of a node with shadow verification off.
func TestShadowIsolation(t *testing.T) {
	sc := buildIsolationScript(t)

	off := playIsolationScript(t, sc, abstractaccount.ShadowOff, nil)
	require.Nil(t, off.app.AbstractAccountShadow(), "mode off installs no observer")
	for i, accepted := range sc.checkWant {
		require.Equal(t, accepted, off.checks[i].Code == 0, "CheckTx %d: %s", i, off.checks[i].Log)
	}
	for i, accepted := range sc.blockWant {
		require.Equal(t, accepted, off.block.TxResults[i].Code == 0, "tx %d: %s", i, off.block.TxResults[i].Log)
	}

	// Every native verdict inverted: each of the 7 contract calls (2 mempool
	// checks, 5 txs in the block) is a disagreement.
	var invertedSink *metrics.InmemSink
	inverted := playIsolationScript(t, sc, abstractaccount.ShadowCheckFinalize, func(app *xionapp.WasmApp) {
		s := app.AbstractAccountShadow()
		require.NotNil(t, s)
		require.Equal(t, abstractaccount.ShadowCheckFinalize, s.Mode())
		invertedSink = metrics.NewInmemSink(time.Hour, time.Hour)
		s.SetMetricSink(invertedSink)
		s.WrapVerdict(invertVerdict)
	})
	requireSameChain(t, off, inverted)

	recordPath := filepath.Join(inverted.home, "data", "abstractaccount-shadow", abstractaccount.ShadowRecordFile)
	require.Equal(t, recordPath, inverted.app.AbstractAccountShadow().RecordPath())
	require.Equal(t, float64(7), verifyCount(invertedSink, nil))
	require.Equal(t, float64(4), verifyCount(invertedSink, map[string]string{
		"kind": "Secp256K1", "code": "mainnet-55", "class": abstractaccount.ClassDisagreeNativeRejects,
	}), "the 4 txs the contract accepted")
	require.Equal(t, float64(3), verifyCount(invertedSink, map[string]string{
		"kind": "Secp256K1", "code": "mainnet-55", "class": abstractaccount.ClassDisagreeNativeAccepts,
	}), "the 3 txs the contract rejected")
	lines := readRecord(t, recordPath)
	require.Len(t, lines, 7)
	checked := append(append([][]byte{}, sc.checks...), sc.block...)
	for i, line := range lines {
		hash := sha256.Sum256(checked[i])
		require.Equal(t, strings.ToUpper(hex.EncodeToString(hash[:])), line["tx_hash"], "record line %d", i)
	}
	require.Zero(t, counter(invertedSink, abstractaccount.MetricShadowObserverError, nil))

	// The native verifier panics on every tx.
	var panickingSink *metrics.InmemSink
	panicking := playIsolationScript(t, sc, abstractaccount.ShadowCheckFinalize, func(app *xionapp.WasmApp) {
		s := app.AbstractAccountShadow()
		require.NotNil(t, s)
		panickingSink = metrics.NewInmemSink(time.Hour, time.Hour)
		s.SetMetricSink(panickingSink)
		s.WrapVerdict(func(authenticator.Verdict) authenticator.Verdict { panic("native verifier failure") })
	})
	requireSameChain(t, off, panicking)
	require.Equal(t, float64(7), counter(panickingSink, abstractaccount.MetricShadowObserverError, nil))
	require.Equal(t, float64(7), verifyCount(panickingSink, map[string]string{"class": "skipped", "reason": "observer_error"}))
	require.Empty(t, readRecord(t, panicking.app.AbstractAccountShadow().RecordPath()))

	// The default mode compares in CheckTx only and agrees with the contract.
	var defaultSink *metrics.InmemSink
	byDefault := playIsolationScript(t, sc, abstractaccount.ShadowCheck, func(app *xionapp.WasmApp) {
		defaultSink = metrics.NewInmemSink(time.Hour, time.Hour)
		app.AbstractAccountShadow().SetMetricSink(defaultSink)
	})
	requireSameChain(t, off, byDefault)
	require.Equal(t, float64(2), verifyCount(defaultSink, nil))
	require.Equal(t, float64(1), verifyCount(defaultSink, map[string]string{"class": abstractaccount.ClassAgreeAccept, "reason": "ok"}))
	require.Equal(t, float64(1), verifyCount(defaultSink, map[string]string{"class": abstractaccount.ClassAgreeReject, "reason": "bad_signature"}))
	require.Empty(t, readRecord(t, byDefault.app.AbstractAccountShadow().RecordPath()))
}
