package abstractaccount_test

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"
	wasmvmtypes "github.com/CosmWasm/wasmvm/v3/types"
	"github.com/hashicorp/go-metrics"
	"github.com/stretchr/testify/require"

	"cosmossdk.io/log/v2"

	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	"github.com/cosmos/cosmos-sdk/store/v2/prefix"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	"github.com/cosmos/cosmos-sdk/telemetry"
	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"
	"github.com/cosmos/cosmos-sdk/types/tx/signing"
	authsigning "github.com/cosmos/cosmos-sdk/x/auth/signing"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"

	xionapp "github.com/burnt-labs/xion/app"
	"github.com/burnt-labs/xion/x/abstractaccount"
	"github.com/burnt-labs/xion/x/abstractaccount/authenticator"
	"github.com/burnt-labs/xion/x/abstractaccount/keeper"
	"github.com/burnt-labs/xion/x/abstractaccount/types"
)

// code55Checksum is the checksum of the account code deployed as mainnet code
// 55, whose bytes are in keeper/testdata/account_code55.wasm.
const code55Checksum = "6fd7aa76aa9ed8e6f55d16093ee64611ccfb9743ac5a07b71ad4acb342af0ebf"

const shadowChainID = "shadow-test"

var errContractRejected = errors.New("contract rejected the credential")

func code55Wasm(t *testing.T) []byte {
	t.Helper()
	wasm, err := os.ReadFile(filepath.Join("keeper", "testdata", "account_code55.wasm"))
	require.NoError(t, err)
	sum := sha256.Sum256(wasm)
	require.Equal(t, code55Checksum, hex.EncodeToString(sum[:]))
	return wasm
}

// code55InitMsg is the instantiate message that makes priv's key the
// account's Secp256K1 authenticator 0. The contract checks that the key
// signed the account's address.
func code55InitMsg(t *testing.T, priv *secp256k1.PrivKey, account sdk.AccAddress) []byte {
	t.Helper()
	sig, err := priv.Sign([]byte(account.String()))
	require.NoError(t, err)
	msg, err := json.Marshal(map[string]any{
		"authenticator": map[string]any{
			"Secp256K1": map[string]any{"id": 0, "pubkey": priv.PubKey().Bytes(), "signature": sig},
		},
	})
	require.NoError(t, err)
	return msg
}

func secp256k1Authenticator(priv *secp256k1.PrivKey) string {
	return fmt.Sprintf(`{"Secp256K1":{"pubkey":%q}}`, base64.StdEncoding.EncodeToString(priv.PubKey().Bytes()))
}

// shadowFixture is an account on the deployed code 55 contract whose
// authenticator 0 is key.
type shadowFixture struct {
	app       *xionapp.WasmApp
	ctx       sdk.Context
	acc       *types.AbstractAccount
	key       *secp256k1.PrivKey
	otherKey  *secp256k1.PrivKey
	recipient sdk.AccAddress
}

func newShadowFixture(t *testing.T) shadowFixture {
	t.Helper()
	app := xionapp.Setup(t)
	ctx := app.NewContext(false).
		WithBlockTime(time.Unix(1_700_000_000, 0)).
		WithBlockHeight(7).
		WithChainID(shadowChainID)
	k := app.AbstractAccountKeeper

	sender := sdk.AccAddress(bytes.Repeat([]byte{0x5e}, 20))
	codeID, _, err := k.ContractKeeper().Create(ctx, sender, code55Wasm(t), nil)
	require.NoError(t, err)
	params, err := types.NewParamsWithAddressDerivationHash(true, nil, types.DefaultMaxGas, types.DefaultMaxGas, bytes.Repeat([]byte{0xA5}, sha256.Size))
	require.NoError(t, err)
	require.NoError(t, k.SetParams(ctx, params))

	salt := []byte("shadow")
	address, err := k.PredictAccountAddress(ctx, sender, salt)
	require.NoError(t, err)
	key := secp256k1.GenPrivKeyFromSecret([]byte("shadow key"))
	_, err = keeper.NewMsgServerImpl(k).RegisterAccount(ctx, &types.MsgRegisterAccount{
		Sender: sender.String(),
		CodeID: codeID,
		Msg:    code55InitMsg(t, key, address),
		Salt:   salt,
	})
	require.NoError(t, err)
	acc, ok := app.AccountKeeper.GetAccount(ctx, address).(*types.AbstractAccount)
	require.True(t, ok)

	return shadowFixture{
		app:       app,
		ctx:       ctx,
		acc:       acc,
		key:       key,
		otherKey:  secp256k1.GenPrivKeyFromSecret([]byte("another key")),
		recipient: xionapp.RandomAccAddress(),
	}
}

// signedTx is a bank send from the fixture's account whose credential is
// id followed by key's signature over the sign bytes of mode.
func (f shadowFixture) signedTx(t *testing.T, key *secp256k1.PrivKey, id byte, mode signing.SignMode) (sdk.Tx, *signing.SignatureV2, []byte) {
	t.Helper()
	builder := f.app.TxConfig().NewTxBuilder()
	require.NoError(t, builder.SetMsgs(banktypes.NewMsgSend(f.acc.GetAddress(), f.recipient, sdk.NewCoins(sdk.NewInt64Coin("stake", 1)))))
	builder.SetGasLimit(1_000_000)
	pub := f.acc.GetPubKey()
	sig := signing.SignatureV2{PubKey: pub, Data: &signing.SingleSignatureData{SignMode: mode}, Sequence: f.acc.GetSequence()}
	require.NoError(t, builder.SetSignatures(sig))

	signBytes, err := authsigning.GetSignBytesAdapter(f.ctx, f.app.TxConfig().SignModeHandler(), mode, authsigning.SignerData{
		Address:       f.acc.GetAddress().String(),
		ChainID:       shadowChainID,
		AccountNumber: f.acc.GetAccountNumber(),
		Sequence:      f.acc.GetSequence(),
		PubKey:        pub,
	}, builder.GetTx())
	require.NoError(t, err)
	raw, err := key.Sign(signBytes)
	require.NoError(t, err)
	sig.Data = &signing.SingleSignatureData{SignMode: mode, Signature: append([]byte{id}, raw...)}
	require.NoError(t, builder.SetSignatures(sig))

	tx := builder.GetTx()
	txBytes, err := f.app.TxConfig().TxEncoder()(tx)
	require.NoError(t, err)
	sigs, err := tx.GetSignaturesV2()
	require.NoError(t, err)
	return tx, &sigs[0], txBytes
}

func (f shadowFixture) setAuthenticator(id uint8, raw string) {
	store := prefix.NewStore(f.ctx.KVStore(f.app.GetKey(wasmtypes.StoreKey)), wasmtypes.GetContractStorePrefix(f.acc.GetAddress()))
	store.Set(keeper.ContractAuthenticatorKey(id), []byte(raw))
}

type shadowOptions struct {
	mode      abstractaccount.ShadowMode
	recordDir string
	maxBytes  int64
	registry  *authenticator.Registry
}

// shadow builds a verifier for the fixture's app that reports into an
// in-memory metrics sink. Unset options take the defaults.
func (f shadowFixture) shadow(t *testing.T, opts shadowOptions) (*abstractaccount.ShadowVerifier, *metrics.InmemSink, string) {
	t.Helper()
	cfg := abstractaccount.DefaultShadowConfig()
	if opts.mode != "" {
		cfg.Mode = opts.mode
	}
	cfg.RecordDir = opts.recordDir
	if opts.maxBytes != 0 {
		cfg.RecordMaxBytes = opts.maxBytes
	}
	require.NoError(t, cfg.Validate())
	reg := opts.registry
	if reg == nil {
		reg = authenticator.NewRegistry(authenticator.Deps{})
	}
	home := t.TempDir()
	s := abstractaccount.NewShadowVerifier(f.app.AbstractAccountKeeper, reg, f.app.TxConfig().SignModeHandler(), cfg, home, log.NewNopLogger())
	sink := metrics.NewInmemSink(time.Hour, time.Hour)
	s.SetMetricSink(sink)
	return s, sink, home
}

// observe hands one tx to s as the ante handler would after the contract
// call, in exec mode m.
func (f shadowFixture) observe(s *abstractaccount.ShadowVerifier, m sdk.ExecMode, tx sdk.Tx, sig *signing.SignatureV2, txBytes []byte, simulate bool, contractErr error) {
	s.ObserveBeforeTx(f.ctx.WithExecMode(m).WithTxBytes(txBytes), tx, f.acc, sig, simulate, contractErr, 123_456)
}

// counter sums the counter key over every series whose labels include want.
func counter(sink *metrics.InmemSink, key []string, want map[string]string) float64 {
	name := strings.Join(key, ".")
	var total float64
	for _, interval := range sink.Data() {
		interval.RLock()
		for _, value := range interval.Counters {
			if value.Name != name || !hasLabels(value.Labels, want) {
				continue
			}
			total += value.Sum
		}
		interval.RUnlock()
	}
	return total
}

func samples(sink *metrics.InmemSink, key []string, want map[string]string) int {
	name := strings.Join(key, ".")
	n := 0
	for _, interval := range sink.Data() {
		interval.RLock()
		for _, value := range interval.Samples {
			if value.Name == name && hasLabels(value.Labels, want) {
				n += value.Count
			}
		}
		interval.RUnlock()
	}
	return n
}

func hasLabels(labels []metrics.Label, want map[string]string) bool {
	matched := 0
	for _, l := range labels {
		if v, ok := want[l.Name]; ok {
			if v != l.Value {
				return false
			}
			matched++
		}
	}
	return matched == len(want)
}

func verifyCount(sink *metrics.InmemSink, labels map[string]string) float64 {
	return counter(sink, abstractaccount.MetricShadowVerify, labels)
}

func readRecord(t *testing.T, path string) []map[string]any {
	t.Helper()
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	require.NoError(t, err)
	defer f.Close()
	var lines []map[string]any
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 1<<20), 1<<20)
	for scanner.Scan() {
		var line map[string]any
		require.NoError(t, json.Unmarshal(scanner.Bytes(), &line))
		lines = append(lines, line)
	}
	require.NoError(t, scanner.Err())
	return lines
}

func TestShadowConfig(t *testing.T) {
	def := abstractaccount.DefaultShadowConfig()
	require.Equal(t, abstractaccount.ShadowConfig{
		Mode:           abstractaccount.ShadowCheck,
		RecordDir:      "data/abstractaccount-shadow",
		RecordMaxBytes: 64 << 20,
	}, def)
	require.NoError(t, def.Validate())

	for _, mode := range []abstractaccount.ShadowMode{abstractaccount.ShadowOff, abstractaccount.ShadowCheck, abstractaccount.ShadowCheckFinalize} {
		require.NoError(t, abstractaccount.ShadowConfig{Mode: mode}.Validate())
	}
	for _, bad := range []abstractaccount.ShadowConfig{
		{Mode: "finalize"},
		{Mode: ""},
		{Mode: abstractaccount.ShadowCheck, RecordMaxBytes: -1},
	} {
		require.ErrorIs(t, bad.Validate(), types.ErrNativeVerifierConfig, "%+v", bad)
	}
}

// TestShadowCacheContextIsolation pins the SDK behaviour the shadow path relies
// on: a cache context gets a fresh event manager and its own store cache,
// while it keeps the parent's gas meter, which the shadow path replaces.
func TestShadowCacheContextIsolation(t *testing.T) {
	f := newShadowFixture(t)
	ctx := f.ctx.WithGasMeter(storetypes.NewGasMeter(1_000_000)).WithEventManager(sdk.NewEventManager())
	storeKey := f.app.GetKey(types.StoreKey)

	sctx, _ := ctx.CacheContext()
	require.True(t, sctx.GasMeter() == ctx.GasMeter(), "a cache context shares the parent's gas meter")
	require.False(t, sctx.EventManager() == ctx.EventManager(), "a cache context has its own event manager")

	sctx = sctx.WithGasMeter(storetypes.NewInfiniteGasMeter())
	sctx.GasMeter().ConsumeGas(5_000, "shadow")
	sctx.EventManager().EmitEvent(sdk.NewEvent("shadow"))
	sctx.KVStore(storeKey).Set([]byte("shadow-key"), []byte("value"))

	require.Zero(t, ctx.GasMeter().GasConsumed())
	require.Empty(t, ctx.EventManager().Events())
	require.Nil(t, ctx.KVStore(storeKey).Get([]byte("shadow-key")))
}

func TestShadowClasses(t *testing.T) {
	f := newShadowFixture(t)
	for name, tc := range map[string]struct {
		key         *secp256k1.PrivKey
		mode        signing.SignMode
		contractErr error
		class       string
		reason      string
	}{
		"both accept":           {f.key, signing.SignMode_SIGN_MODE_DIRECT, nil, abstractaccount.ClassAgreeAccept, "ok"},
		"both reject":           {f.otherKey, signing.SignMode_SIGN_MODE_DIRECT, errContractRejected, abstractaccount.ClassAgreeReject, "bad_signature"},
		"only native accepts":   {f.key, signing.SignMode_SIGN_MODE_DIRECT, errContractRejected, abstractaccount.ClassDisagreeNativeAccepts, "ok"},
		"only contract accepts": {f.otherKey, signing.SignMode_SIGN_MODE_DIRECT, nil, abstractaccount.ClassDisagreeNativeRejects, "bad_signature"},
		"native-only rule":      {f.key, signing.SignMode_SIGN_MODE_LEGACY_AMINO_JSON, nil, abstractaccount.ClassDisagreeHardening, "hardening_sign_mode"},
	} {
		t.Run(name, func(t *testing.T) {
			s, sink, _ := f.shadow(t, shadowOptions{})
			tx, sig, txBytes := f.signedTx(t, tc.key, 0, tc.mode)
			f.observe(s, sdk.ExecModeCheck, tx, sig, txBytes, false, tc.contractErr)

			require.Equal(t, float64(1), verifyCount(sink, nil), "one comparison per tx")
			require.Equal(t, float64(1), verifyCount(sink, map[string]string{
				"kind": "Secp256K1", "code": "mainnet-55", "class": tc.class, "reason": tc.reason,
			}))
			require.Equal(t, 1, samples(sink, abstractaccount.MetricShadowNativeGas, map[string]string{"kind": "Secp256K1"}))
			require.Equal(t, 1, samples(sink, abstractaccount.MetricShadowContractGas, map[string]string{"kind": "Secp256K1"}))
			require.Equal(t, 1, samples(sink, abstractaccount.MetricShadowVerifySeconds, map[string]string{"kind": "Secp256K1"}))
		})
	}
}

func TestShadowNativeGasIncludesTheSchedule(t *testing.T) {
	f := newShadowFixture(t)
	s, sink, _ := f.shadow(t, shadowOptions{})
	tx, sig, txBytes := f.signedTx(t, f.key, 0, signing.SignMode_SIGN_MODE_DIRECT)
	f.observe(s, sdk.ExecModeCheck, tx, sig, txBytes, false, nil)

	var native, contract float64
	for _, interval := range sink.Data() {
		for _, v := range interval.Samples {
			switch v.Name {
			case strings.Join(abstractaccount.MetricShadowNativeGas, "."):
				native = v.Sum
			case strings.Join(abstractaccount.MetricShadowContractGas, "."):
				contract = v.Sum
			}
		}
	}
	require.Greater(t, native, float64(authenticator.GasSecp256K1), "native gas is the reads plus the kind's schedule")
	require.Equal(t, float64(123_456), contract)
}

func TestShadowExecModes(t *testing.T) {
	f := newShadowFixture(t)
	tx, sig, txBytes := f.signedTx(t, f.key, 0, signing.SignMode_SIGN_MODE_DIRECT)

	for name, tc := range map[string]struct {
		mode     abstractaccount.ShadowMode
		exec     sdk.ExecMode
		simulate bool
		want     map[string]string // nil: nothing is counted
	}{
		"check":                    {abstractaccount.ShadowCheck, sdk.ExecModeCheck, false, map[string]string{"class": "agree_accept"}},
		"simulate":                 {abstractaccount.ShadowCheck, sdk.ExecModeSimulate, true, map[string]string{"class": "skipped", "reason": "simulate"}},
		"recheck":                  {abstractaccount.ShadowCheck, sdk.ExecModeReCheck, false, map[string]string{"class": "skipped", "reason": "recheck"}},
		"finalize in check mode":   {abstractaccount.ShadowCheck, sdk.ExecModeFinalize, false, nil},
		"finalize when enabled":    {abstractaccount.ShadowCheckFinalize, sdk.ExecModeFinalize, false, map[string]string{"class": "agree_accept"}},
		"check when also finalize": {abstractaccount.ShadowCheckFinalize, sdk.ExecModeCheck, false, map[string]string{"class": "agree_accept"}},
		"prepare proposal":         {abstractaccount.ShadowCheckFinalize, sdk.ExecModePrepareProposal, false, nil},
		"process proposal":         {abstractaccount.ShadowCheckFinalize, sdk.ExecModeProcessProposal, false, nil},
		"simulate mode unflagged":  {abstractaccount.ShadowCheckFinalize, sdk.ExecModeSimulate, false, nil},
		"off":                      {abstractaccount.ShadowOff, sdk.ExecModeCheck, false, nil},
	} {
		t.Run(name, func(t *testing.T) {
			s, sink, _ := f.shadow(t, shadowOptions{mode: tc.mode})
			f.observe(s, tc.exec, tx, sig, txBytes, tc.simulate, nil)
			if tc.want == nil {
				require.Zero(t, verifyCount(sink, nil))
				return
			}
			require.Equal(t, float64(1), verifyCount(sink, nil))
			require.Equal(t, float64(1), verifyCount(sink, tc.want))
		})
	}
}

func TestShadowSkipsUnknownCode(t *testing.T) {
	f := newShadowFixture(t)
	s, sink, _ := f.shadow(t, shadowOptions{})
	tx, sig, txBytes := f.signedTx(t, f.key, 0, signing.SignMode_SIGN_MODE_DIRECT)

	// An abstract account with no contract behind it has no known code.
	orphan := contractWithAuthenticator(f.app, f.ctx, secp256k1Authenticator(f.key), true)
	acc, ok := f.app.AccountKeeper.GetAccount(f.ctx, orphan).(*types.AbstractAccount)
	require.True(t, ok)
	s.ObserveBeforeTx(f.ctx.WithExecMode(sdk.ExecModeCheck).WithTxBytes(txBytes), tx, acc, sig, false, nil, 0)

	require.Equal(t, float64(1), verifyCount(sink, map[string]string{
		"kind": "unknown", "code": "unknown", "class": "skipped", "reason": "unknown_code",
	}))
}

func TestShadowSkipsUnsupportedKinds(t *testing.T) {
	f := newShadowFixture(t)
	// A registry built without chain services has no JWT verifier.
	s, sink, _ := f.shadow(t, shadowOptions{})
	f.setAuthenticator(1, `{"Jwt":{"aud":"aud","sub":"sub"}}`)
	tx, sig, txBytes := f.signedTx(t, f.key, 1, signing.SignMode_SIGN_MODE_DIRECT)
	f.observe(s, sdk.ExecModeCheck, tx, sig, txBytes, false, errContractRejected)

	require.Equal(t, float64(1), verifyCount(sink, nil))
	require.Equal(t, float64(1), verifyCount(sink, map[string]string{
		"kind": "Jwt", "code": "mainnet-55", "class": "skipped", "reason": "unsupported_kind",
	}))
}

func TestShadowContractOutOfGas(t *testing.T) {
	f := newShadowFixture(t)
	tx, sig, txBytes := f.signedTx(t, f.key, 0, signing.SignMode_SIGN_MODE_DIRECT)

	for name, contractErr := range map[string]error{
		"sdk out of gas": sdkerrors.ErrOutOfGas.Wrap("sudo"),
		// A query inside the contract that runs out of its budget comes
		// back as a contract error carrying the querier's text.
		"query out of gas in the contract": wasmtypes.ErrExecuteFailed.Wrap(
			"Generic error: Querier system error: out of gas in location: wasm query; gasWanted: 10, gasUsed: 11"),
		"vm out of gas": fmt.Errorf("sudo: %w", wasmvmtypes.OutOfGasError{}),
	} {
		t.Run(name, func(t *testing.T) {
			require.True(t, abstractaccount.IsContractOutOfGas(contractErr))
			s, sink, _ := f.shadow(t, shadowOptions{})
			f.observe(s, sdk.ExecModeCheck, tx, sig, txBytes, false, contractErr)
			require.Equal(t, float64(1), verifyCount(sink, nil))
			require.Equal(t, float64(1), verifyCount(sink, map[string]string{"class": "skipped", "reason": "contract_out_of_gas"}))
		})
	}

	require.False(t, abstractaccount.IsContractOutOfGas(nil))
	require.False(t, abstractaccount.IsContractOutOfGas(errContractRejected))
	require.False(t, abstractaccount.IsContractOutOfGas(wasmtypes.ErrExecuteFailed.Wrap("Invalid signature")))
}

// TestShadowNeverSeesSudoOutOfGas runs the real decorator with a before_tx
// budget the contract cannot finish in: the sudo call panics with an
// out-of-gas error that unwinds the ante handler, so the observer is never
// called and nothing is counted.
func TestShadowNeverSeesSudoOutOfGas(t *testing.T) {
	f := newShadowFixture(t)
	s, sink, _ := f.shadow(t, shadowOptions{})
	tx, _, txBytes := f.signedTx(t, f.key, 0, signing.SignMode_SIGN_MODE_DIRECT)

	ctx, _ := f.ctx.CacheContext()
	ctx = ctx.WithExecMode(sdk.ExecModeCheck).WithTxBytes(txBytes).WithGasMeter(storetypes.NewGasMeter(10_000_000))
	params, err := f.app.AbstractAccountKeeper.GetParams(ctx)
	require.NoError(t, err)
	params.MaxGasBefore = 1_000
	require.NoError(t, f.app.AbstractAccountKeeper.SetParams(ctx, params))

	decorator := abstractaccount.NewBeforeTxDecorator(f.app.AbstractAccountKeeper, f.app.AccountKeeper, f.app.TxConfig().SignModeHandler(), abstractaccount.WithTxObserver(s))
	var recovered any
	func() {
		defer func() { recovered = recover() }()
		_, _ = decorator.AnteHandle(ctx, tx, false, anteTerminator)
	}()
	require.IsType(t, storetypes.ErrorOutOfGas{}, recovered, "the sudo call's budget runs out as a panic, not an error")
	require.Zero(t, verifyCount(sink, nil))
}

// TestShadowThroughTheDecorator runs the real contract and the shadow verifier
// together through the ante decorator.
func TestShadowThroughTheDecorator(t *testing.T) {
	f := newShadowFixture(t)
	for name, tc := range map[string]struct {
		key     *secp256k1.PrivKey
		wantErr bool
		class   string
	}{
		"correct key": {f.key, false, abstractaccount.ClassAgreeAccept},
		"wrong key":   {f.otherKey, true, abstractaccount.ClassAgreeReject},
	} {
		t.Run(name, func(t *testing.T) {
			s, sink, _ := f.shadow(t, shadowOptions{recordDir: "record"})
			tx, _, txBytes := f.signedTx(t, tc.key, 0, signing.SignMode_SIGN_MODE_DIRECT)
			run := func(opts ...abstractaccount.BeforeTxOption) (storetypes.Gas, sdk.Events, error) {
				ctx, _ := f.ctx.CacheContext()
				ctx = ctx.WithExecMode(sdk.ExecModeCheck).WithTxBytes(txBytes).
					WithGasMeter(storetypes.NewGasMeter(10_000_000)).WithEventManager(sdk.NewEventManager())
				decorator := abstractaccount.NewBeforeTxDecorator(f.app.AbstractAccountKeeper, f.app.AccountKeeper, f.app.TxConfig().SignModeHandler(), opts...)
				_, err := decorator.AnteHandle(ctx, tx, false, anteTerminator)
				return ctx.GasMeter().GasConsumed(), ctx.EventManager().Events(), err
			}

			wantGas, wantEvents, wantErr := run()
			gas, events, err := run(abstractaccount.WithTxObserver(s))
			require.Equal(t, tc.wantErr, err != nil, "%v", err)
			requireSameError(t, wantErr, err)
			require.Equal(t, wantGas, gas)
			require.Equal(t, wantEvents, events)

			require.Equal(t, float64(1), verifyCount(sink, nil))
			require.Equal(t, float64(1), verifyCount(sink, map[string]string{"kind": "Secp256K1", "code": "mainnet-55", "class": tc.class}))
			require.Empty(t, readRecord(t, s.RecordPath()), "agreement writes no record")
		})
	}
}

func TestShadowLeavesTheContextUntouched(t *testing.T) {
	f := newShadowFixture(t)
	s, sink, _ := f.shadow(t, shadowOptions{recordDir: "record"})
	tx, sig, txBytes := f.signedTx(t, f.otherKey, 0, signing.SignMode_SIGN_MODE_DIRECT)

	meter := storetypes.NewGasMeter(10_000_000)
	meter.ConsumeGas(777, "before")
	events := sdk.NewEventManager()
	events.EmitEvent(sdk.NewEvent("before"))
	ctx := f.ctx.WithExecMode(sdk.ExecModeCheck).WithTxBytes(txBytes).WithGasMeter(meter).WithEventManager(events)
	ms := ctx.MultiStore().CacheMultiStore()
	ctx = ctx.WithMultiStore(ms)

	// A disagreement takes every path: verification, index check, log, record.
	s.ObserveBeforeTx(ctx, tx, f.acc, sig, false, nil, 0)
	require.Equal(t, float64(1), verifyCount(sink, map[string]string{"class": abstractaccount.ClassDisagreeNativeRejects}))

	require.Equal(t, storetypes.Gas(777), ctx.GasMeter().GasConsumed())
	require.Len(t, ctx.EventManager().Events(), 1)
	for _, key := range []string{types.StoreKey, wasmtypes.StoreKey} {
		iter := ms.GetKVStore(f.app.GetKey(key)).Iterator(nil, nil)
		before := f.ctx.KVStore(f.app.GetKey(key)).Iterator(nil, nil)
		for ; iter.Valid() && before.Valid(); iter.Next() {
			require.Equal(t, before.Key(), iter.Key())
			require.Equal(t, before.Value(), iter.Value())
			before.Next()
		}
		require.Equal(t, before.Valid(), iter.Valid(), "the shadow path writes nothing to %s", key)
		require.NoError(t, iter.Close())
		require.NoError(t, before.Close())
	}
}

func TestShadowRecordsDisagreements(t *testing.T) {
	f := newShadowFixture(t)
	s, sink, home := f.shadow(t, shadowOptions{recordDir: "data/shadow"})
	require.Equal(t, filepath.Join(home, "data", "shadow", abstractaccount.ShadowRecordFile), s.RecordPath())

	good, goodSig, goodBytes := f.signedTx(t, f.key, 0, signing.SignMode_SIGN_MODE_DIRECT)
	f.observe(s, sdk.ExecModeCheck, good, goodSig, goodBytes, false, nil)
	require.Empty(t, readRecord(t, s.RecordPath()), "an agreement writes nothing")

	f.observe(s, sdk.ExecModeCheck, good, goodSig, goodBytes, false, errContractRejected)
	lines := readRecord(t, s.RecordPath())
	require.Len(t, lines, 1)
	hash := sha256.Sum256(goodBytes)
	var stored map[string]any
	require.NoError(t, json.Unmarshal([]byte(secp256k1Authenticator(f.key)), &stored))
	require.Equal(t, map[string]any{
		"height":           float64(7),
		"tx_hash":          strings.ToUpper(hex.EncodeToString(hash[:])),
		"tx_bytes":         base64.StdEncoding.EncodeToString(goodBytes),
		"account":          f.acc.GetAddress().String(),
		"code":             "mainnet-55",
		"checksum":         code55Checksum,
		"authenticator":    stored,
		"authenticator_id": float64(0),
		"sign_mode":        "SIGN_MODE_DIRECT",
		"class":            abstractaccount.ClassDisagreeNativeAccepts,
		"reason":           "ok",
		"contract_error":   errContractRejected.Error(),
	}, lines[0])

	bad, badSig, badBytes := f.signedTx(t, f.otherKey, 0, signing.SignMode_SIGN_MODE_DIRECT)
	f.observe(s, sdk.ExecModeCheck, bad, badSig, badBytes, false, nil)
	lines = readRecord(t, s.RecordPath())
	require.Len(t, lines, 2)
	require.Equal(t, abstractaccount.ClassDisagreeNativeRejects, lines[1]["class"])
	require.Equal(t, "bad_signature", lines[1]["reason"])
	require.Equal(t, "", lines[1]["contract_error"])
	require.Zero(t, counter(sink, abstractaccount.MetricShadowRecordDropped, nil))
}

func TestShadowRecordDisabled(t *testing.T) {
	f := newShadowFixture(t)
	s, sink, home := f.shadow(t, shadowOptions{recordDir: ""})
	require.Empty(t, s.RecordPath())
	tx, sig, txBytes := f.signedTx(t, f.key, 0, signing.SignMode_SIGN_MODE_DIRECT)
	f.observe(s, sdk.ExecModeCheck, tx, sig, txBytes, false, errContractRejected)

	require.Equal(t, float64(1), verifyCount(sink, map[string]string{"class": abstractaccount.ClassDisagreeNativeAccepts}))
	entries, err := os.ReadDir(home)
	require.NoError(t, err)
	require.Empty(t, entries, "no record directory is created")
}

func TestShadowRecordStopsAtItsLimit(t *testing.T) {
	f := newShadowFixture(t)
	s, sink, _ := f.shadow(t, shadowOptions{recordDir: "record", maxBytes: 64})
	tx, sig, txBytes := f.signedTx(t, f.key, 0, signing.SignMode_SIGN_MODE_DIRECT)
	f.observe(s, sdk.ExecModeCheck, tx, sig, txBytes, false, errContractRejected)
	f.observe(s, sdk.ExecModeCheck, tx, sig, txBytes, false, errContractRejected)

	require.Empty(t, readRecord(t, s.RecordPath()))
	require.Equal(t, float64(2), counter(sink, abstractaccount.MetricShadowRecordDropped, nil))
	require.Equal(t, float64(2), verifyCount(sink, map[string]string{"class": abstractaccount.ClassDisagreeNativeAccepts}))
}

func TestShadowRecordFailuresDoNotSurface(t *testing.T) {
	f := newShadowFixture(t)
	s, sink, home := f.shadow(t, shadowOptions{recordDir: "blocked/record"})
	// A file where the record directory should go: it cannot be created.
	require.NoError(t, os.WriteFile(filepath.Join(home, "blocked"), []byte("file"), 0o600))
	tx, sig, txBytes := f.signedTx(t, f.key, 0, signing.SignMode_SIGN_MODE_DIRECT)

	require.NotPanics(t, func() {
		f.observe(s, sdk.ExecModeCheck, tx, sig, txBytes, false, errContractRejected)
		f.observe(s, sdk.ExecModeCheck, tx, sig, txBytes, false, errContractRejected)
	})
	require.Equal(t, float64(2), verifyCount(sink, map[string]string{"class": abstractaccount.ClassDisagreeNativeAccepts}))
	require.Zero(t, counter(sink, abstractaccount.MetricShadowObserverError, nil))
}

func TestShadowRecoversFromPanics(t *testing.T) {
	f := newShadowFixture(t)
	s, sink, _ := f.shadow(t, shadowOptions{recordDir: "record"})
	s.WrapVerdict(func(authenticator.Verdict) authenticator.Verdict { panic("verifier failure") })
	tx, sig, txBytes := f.signedTx(t, f.key, 0, signing.SignMode_SIGN_MODE_DIRECT)

	ctx := f.ctx.WithExecMode(sdk.ExecModeCheck).WithTxBytes(txBytes).
		WithGasMeter(storetypes.NewGasMeter(1_000_000)).WithEventManager(sdk.NewEventManager())
	require.NotPanics(t, func() {
		s.ObserveBeforeTx(ctx, tx, f.acc, sig, false, nil, 0)
	})
	require.Equal(t, float64(1), counter(sink, abstractaccount.MetricShadowObserverError, nil))
	require.Equal(t, float64(1), verifyCount(sink, nil))
	require.Equal(t, float64(1), verifyCount(sink, map[string]string{"class": "skipped", "reason": "observer_error"}))
	require.Zero(t, ctx.GasMeter().GasConsumed())
	require.Empty(t, ctx.EventManager().Events())
	require.Empty(t, readRecord(t, s.RecordPath()))
}

func TestShadowCountsIndexDrift(t *testing.T) {
	f := newShadowFixture(t)
	k := f.app.AbstractAccountKeeper
	account := f.acc.GetAddress()
	missingRef := authenticator.RefKey(mustParse(t, secp256k1Authenticator(f.otherKey)))
	// Authenticator 1 is written straight into the contract, so the index
	// never hears of it; authenticator 0 was indexed at registration.
	f.setAuthenticator(1, secp256k1Authenticator(f.otherKey))
	require.False(t, k.HasAuthenticatorIndexEntry(f.ctx, missingRef, account, 1))
	viaIndexed, indexedSig, indexedBytes := f.signedTx(t, f.key, 0, signing.SignMode_SIGN_MODE_DIRECT)
	viaMissing, missingSig, missingBytes := f.signedTx(t, f.otherKey, 1, signing.SignMode_SIGN_MODE_DIRECT)
	drift := func(t *testing.T) float64 {
		t.Helper()
		s, sink, _ := f.shadow(t, shadowOptions{})
		f.observe(s, sdk.ExecModeCheck, viaIndexed, indexedSig, indexedBytes, false, nil)
		f.observe(s, sdk.ExecModeCheck, viaMissing, missingSig, missingBytes, false, nil)
		require.Equal(t, float64(2), verifyCount(sink, map[string]string{"class": abstractaccount.ClassAgreeAccept}), "drift does not change the comparison")
		return counter(sink, abstractaccount.MetricIndexDrift, map[string]string{"kind": "Secp256K1"})
	}

	// A sweep that has not reached the account yet expects nothing of it.
	k.StartAuthenticatorIndexBackfill(f.ctx)
	require.Zero(t, drift(t))

	// Once the sweep passes the account, a missing entry is drift. The sweep
	// indexes authenticator 1 on its way, so it is removed again each time.
	for {
		require.NoError(t, k.RunAuthenticatorIndexBackfill(f.ctx, 1))
		state := k.GetAuthenticatorIndexState(f.ctx)
		if state.Status == types.AuthenticatorIndexState_STATUS_COMPLETE || bytes.Compare(account, state.Cursor) <= 0 {
			break
		}
	}
	if k.GetAuthenticatorIndexState(f.ctx).Status == types.AuthenticatorIndexState_STATUS_RUNNING {
		require.True(t, k.HasAuthenticatorIndexEntry(f.ctx, missingRef, account, 1))
		deleteIndexEntries(t, f.ctx.KVStore(f.app.GetKey(types.StoreKey)), account, 1)
		require.Equal(t, float64(1), drift(t), "the sweep's cursor has passed the account")
	}

	for k.GetAuthenticatorIndexState(f.ctx).Status != types.AuthenticatorIndexState_STATUS_COMPLETE {
		require.NoError(t, k.RunAuthenticatorIndexBackfill(f.ctx, 1_000))
	}
	if k.HasAuthenticatorIndexEntry(f.ctx, missingRef, account, 1) {
		deleteIndexEntries(t, f.ctx.KVStore(f.app.GetKey(types.StoreKey)), account, 1)
	}
	require.Equal(t, float64(1), drift(t), "a complete index is missing the entry; the indexed authenticator is no drift")
}

func mustParse(t *testing.T, raw string) authenticator.Authenticator {
	t.Helper()
	a, err := authenticator.Parse([]byte(raw))
	require.NoError(t, err)
	return a
}

// deleteIndexEntries removes the forward and reverse index entries of
// (account, id) from the module store.
func deleteIndexEntries(t *testing.T, store storetypes.KVStore, account sdk.AccAddress, id uint8) {
	t.Helper()
	forward := append(append(append(bytes.Clone(types.KeyAccountAuthenticatorPrefix), byte(len(account))), account...), id)
	ref := store.Get(forward)
	require.Len(t, ref, 32)
	store.Delete(forward)
	reverse := append(append(append(append(bytes.Clone(types.KeyAuthenticatorIndexPrefix), ref...), byte(len(account))), account...), id)
	require.True(t, store.Has(reverse))
	store.Delete(reverse)
}

func TestClassify(t *testing.T) {
	accept := authenticator.Verdict{Outcome: authenticator.OutcomeAccept, Reason: authenticator.ReasonOK}
	reject := authenticator.Verdict{Outcome: authenticator.OutcomeReject, Reason: authenticator.ReasonBadSignature}
	hardening := authenticator.Verdict{Outcome: authenticator.OutcomeReject, Reason: authenticator.ReasonHardeningSignMode}
	unsupported := authenticator.Verdict{Outcome: authenticator.OutcomeUnsupported, Reason: authenticator.ReasonUnsupportedKind}

	require.Equal(t, abstractaccount.ClassAgreeAccept, abstractaccount.Classify(accept, true))
	require.Equal(t, abstractaccount.ClassDisagreeNativeAccepts, abstractaccount.Classify(accept, false))
	require.Equal(t, abstractaccount.ClassAgreeReject, abstractaccount.Classify(reject, false))
	require.Equal(t, abstractaccount.ClassDisagreeNativeRejects, abstractaccount.Classify(reject, true))
	require.Equal(t, abstractaccount.ClassAgreeReject, abstractaccount.Classify(hardening, false))
	require.Equal(t, abstractaccount.ClassDisagreeHardening, abstractaccount.Classify(hardening, true))
	require.Equal(t, abstractaccount.ClassSkipped, abstractaccount.Classify(unsupported, true))
	require.Equal(t, abstractaccount.ClassSkipped, abstractaccount.Classify(authenticator.Verdict{}, false))
}

func TestShadowRecordsUnresolvedAuthenticators(t *testing.T) {
	f := newShadowFixture(t)
	s, sink, _ := f.shadow(t, shadowOptions{recordDir: "record"})
	tx, sig, txBytes := f.signedTx(t, f.key, 0, signing.SignMode_SIGN_MODE_DIRECT)

	// A credential that is too short never reaches an authenticator.
	short := &signing.SignatureV2{PubKey: sig.PubKey, Sequence: sig.Sequence,
		Data: &signing.SingleSignatureData{SignMode: signing.SignMode_SIGN_MODE_DIRECT, Signature: []byte{0, 1, 2}}}
	long := errors.New(strings.Repeat("x", 300))
	f.observe(s, sdk.ExecModeCheck, tx, short, txBytes, false, nil)
	f.observe(s, sdk.ExecModeCheck, tx, short, txBytes, false, long)

	require.Equal(t, float64(1), verifyCount(sink, map[string]string{
		"kind": "unknown", "class": abstractaccount.ClassDisagreeNativeRejects, "reason": "short_credential",
	}))
	require.Equal(t, float64(1), verifyCount(sink, map[string]string{
		"kind": "unknown", "class": abstractaccount.ClassAgreeReject, "reason": "short_credential",
	}))
	// The log keeps the first 200 characters of the contract's error; the
	// record keeps all of it.
	f.observe(s, sdk.ExecModeCheck, tx, sig, txBytes, false, long)
	lines := readRecord(t, s.RecordPath())
	require.Len(t, lines, 2)
	require.Nil(t, lines[0]["authenticator"])
	require.Equal(t, "mainnet-55", lines[0]["code"])
	require.Equal(t, "short_credential", lines[0]["reason"])
	require.Equal(t, long.Error(), lines[1]["contract_error"])
}

func TestShadowWithoutSignBytes(t *testing.T) {
	f := newShadowFixture(t)
	tx, sig, txBytes := f.signedTx(t, f.key, 0, signing.SignMode_SIGN_MODE_DIRECT)
	multi := &signing.SignatureV2{PubKey: sig.PubKey, Sequence: sig.Sequence, Data: &signing.MultiSignatureData{}}

	for name, sig := range map[string]*signing.SignatureV2{"no signature": nil, "multi-signature data": multi} {
		t.Run(name, func(t *testing.T) {
			s, sink, _ := f.shadow(t, shadowOptions{})
			f.observe(s, sdk.ExecModeCheck, tx, sig, txBytes, false, errContractRejected)
			f.observe(s, sdk.ExecModeCheck, tx, sig, txBytes, false, nil)
			require.Equal(t, float64(1), verifyCount(sink, map[string]string{"class": abstractaccount.ClassAgreeReject, "reason": "sign_bytes"}))
			require.Equal(t, float64(1), verifyCount(sink, map[string]string{"class": abstractaccount.ClassDisagreeNativeRejects, "reason": "sign_bytes"}))
		})
	}
}

func TestShadowRecordJSON(t *testing.T) {
	require.JSONEq(t, `null`, string(abstractaccount.RecordJSON(nil)))
	require.JSONEq(t, `{"Jwt":{"aud":"a","sub":"s"}}`, string(abstractaccount.RecordJSON([]byte(`{"Jwt":{"aud":"a","sub":"s"}}`))))
	require.JSONEq(t, `"{not json"`, string(abstractaccount.RecordJSON([]byte(`{not json`))))
}

// TestShadowEmitsThroughTelemetry runs the verifier on the node's own
// telemetry, the way app.go builds it, and reads the counter back from the
// Prometheus exposition the API server's /metrics endpoint serves.
func TestShadowEmitsThroughTelemetry(t *testing.T) {
	f := newShadowFixture(t)
	tx, sig, txBytes := f.signedTx(t, f.key, 0, signing.SignMode_SIGN_MODE_DIRECT)
	newVerifier := func() *abstractaccount.ShadowVerifier {
		return abstractaccount.NewShadowVerifier(f.app.AbstractAccountKeeper, authenticator.NewRegistry(authenticator.Deps{}),
			f.app.TxConfig().SignModeHandler(), abstractaccount.DefaultShadowConfig(), t.TempDir(), nil)
	}

	// Telemetry off: nothing is emitted and nothing fails.
	_, err := telemetry.New(telemetry.Config{Enabled: false})
	require.NoError(t, err)
	require.NotPanics(t, func() { f.observe(newVerifier(), sdk.ExecModeCheck, tx, sig, txBytes, false, nil) })

	m, err := telemetry.New(telemetry.Config{Enabled: true, MetricsSink: telemetry.MetricSinkInMem, PrometheusRetentionTime: 600})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = telemetry.New(telemetry.Config{Enabled: false}) })
	f.observe(newVerifier(), sdk.ExecModeCheck, tx, sig, txBytes, false, nil)

	res, err := m.Gather(telemetry.FormatPrometheus)
	require.NoError(t, err)
	body := string(res.Metrics)
	require.Contains(t, body, `abstractaccount_shadow_verify_total{class="agree_accept",code="mainnet-55",kind="Secp256K1",reason="ok"} 1`)
	require.Contains(t, body, `abstractaccount_shadow_native_gas{kind="Secp256K1",quantile="0.5"}`)
	require.Contains(t, body, `abstractaccount_shadow_contract_gas{kind="Secp256K1",quantile="0.5"} 123456`)
	require.Contains(t, body, `abstractaccount_shadow_verify_seconds{kind="Secp256K1",quantile="0.5"}`)
}
