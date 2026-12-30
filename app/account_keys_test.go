package app

import (
	"encoding/json"
	"testing"
	"time"

	wasmtestdata "github.com/CosmWasm/wasmd/x/wasm/keeper/testdata"
	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"
	"github.com/cloudflare/circl/sign/mldsa/mldsa87"
	"github.com/stretchr/testify/require"

	abci "github.com/cometbft/cometbft/abci/types"
	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"
	cmttypes "github.com/cometbft/cometbft/types"

	dbm "github.com/cosmos/cosmos-db"

	"cosmossdk.io/log/v2"
	"cosmossdk.io/math"

	"github.com/cosmos/cosmos-sdk/client/flags"
	"github.com/cosmos/cosmos-sdk/codec/legacy"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	"github.com/cosmos/cosmos-sdk/crypto/keys/mldsa65"
	"github.com/cosmos/cosmos-sdk/crypto/keys/multisig"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	cryptotypes "github.com/cosmos/cosmos-sdk/crypto/types"
	multisigtypes "github.com/cosmos/cosmos-sdk/crypto/types/multisig"
	"github.com/cosmos/cosmos-sdk/testutil/mock"
	simtestutil "github.com/cosmos/cosmos-sdk/testutil/sims"
	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"
	txtypes "github.com/cosmos/cosmos-sdk/types/tx"
	"github.com/cosmos/cosmos-sdk/types/tx/signing"
	authsigning "github.com/cosmos/cosmos-sdk/x/auth/signing"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	vestingtypes "github.com/cosmos/cosmos-sdk/x/auth/vesting/types"
	"github.com/cosmos/cosmos-sdk/x/authz"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"

	aatypes "github.com/burnt-labs/xion/x/abstractaccount/types"
	globalfeetypes "github.com/burnt-labs/xion/x/globalfee/types"
)

// These tests run registered account keys through FinalizeBlock, so the whole
// ante handler, the message server and commits behave as on a live chain.

const accountKeysChainID = "testing"

// signFn signs a transaction's sign bytes.
type signFn func([]byte) []byte

func signWith(t *testing.T, priv cryptotypes.PrivKey) signFn {
	return func(msg []byte) []byte {
		sig, err := priv.Sign(msg)
		require.NoError(t, err)
		return sig
	}
}

type pqKey struct {
	key  aatypes.AccountKey
	sign signFn
}

func newKey65(t *testing.T) pqKey {
	t.Helper()
	priv, err := mldsa65.GenPrivKey()
	require.NoError(t, err)
	return pqKey{aatypes.AccountKey{Scheme: aatypes.KEY_SCHEME_ML_DSA_65, Key: priv.PubKey().Bytes()}, signWith(t, &priv)}
}

// newKey87 signs with circl directly, as an outside signer would.
func newKey87(t *testing.T) pqKey {
	t.Helper()
	pub, priv, err := mldsa87.GenerateKey(nil)
	require.NoError(t, err)
	return pqKey{aatypes.AccountKey{Scheme: aatypes.KEY_SCHEME_ML_DSA_87, Key: pub.Bytes()}, func(msg []byte) []byte {
		sig := make([]byte, mldsa87.SignatureSize)
		require.NoError(t, mldsa87.SignTo(priv, msg, nil, false, sig))
		return sig
	}}
}

// txSigner says how one signer signs. pub is the public key attached to the
// transaction. members with a nil entry do not sign; a single member means a
// plain signature. uncounted adds a signature that no bit stands for.
type txSigner struct {
	addr    sdk.AccAddress
	pub     cryptotypes.PubKey
	members []signFn
	multi   bool
	mode    signing.SignMode

	uncounted signFn
}

func one(addr sdk.AccAddress, pub cryptotypes.PubKey, sign signFn) txSigner {
	return txSigner{addr: addr, pub: pub, members: []signFn{sign}, mode: signing.SignMode_SIGN_MODE_DIRECT}
}

func many(addr sdk.AccAddress, pub cryptotypes.PubKey, members ...signFn) txSigner {
	return txSigner{addr: addr, pub: pub, members: members, multi: true, mode: signing.SignMode_SIGN_MODE_LEGACY_AMINO_JSON}
}

type accountKeysChain struct {
	t       *testing.T
	app     *WasmApp
	genTime time.Time
	height  int64
	vals    *cmttypes.ValidatorSet

	alice, grantee, vesting, multisig sdk.AccAddress
	alicePriv, granteePriv, vestPriv  *secp256k1.PrivKey
	msigPrivs                         []*secp256k1.PrivKey
	msigPub                           cryptotypes.PubKey
}

func newAccountKeysChain(t *testing.T) *accountKeysChain {
	t.Helper()
	c := &accountKeysChain{t: t, genTime: time.Unix(1_800_000_000, 0).UTC()}
	gapp := NewWasmApp(log.NewNopLogger(), dbm.NewMemDB(), true,
		simtestutil.AppOptionsMap{flags.FlagHome: t.TempDir()}, nil, blockGasMeterTestOptions(t)...)
	t.Cleanup(func() { require.NoError(t, gapp.Close()) })
	c.app = gapp

	c.alicePriv, c.granteePriv, c.vestPriv = secp256k1.GenPrivKey(), secp256k1.GenPrivKey(), secp256k1.GenPrivKey()
	c.alice = sdk.AccAddress(c.alicePriv.PubKey().Address())
	c.grantee = sdk.AccAddress(c.granteePriv.PubKey().Address())
	c.vesting = sdk.AccAddress(c.vestPriv.PubKey().Address())
	var pubs []cryptotypes.PubKey
	for range 3 {
		priv := secp256k1.GenPrivKey()
		c.msigPrivs = append(c.msigPrivs, priv)
		pubs = append(pubs, priv.PubKey())
	}
	c.msigPub = multisig.NewLegacyAminoPubKey(2, pubs)
	c.multisig = sdk.AccAddress(c.msigPub.Address())

	coins := sdk.NewCoins(sdk.NewInt64Coin("stake", 1_000_000_000_000))
	vestingAcc, err := vestingtypes.NewContinuousVestingAccount(
		authtypes.NewBaseAccount(c.vesting, c.vestPriv.PubKey(), 2, 0),
		sdk.NewCoins(sdk.NewInt64Coin("stake", 900_000_000_000)),
		c.genTime.Unix(), c.genTime.Add(1000*time.Hour).Unix())
	require.NoError(t, err)

	pub, err := mock.NewPV().GetPubKey()
	require.NoError(t, err)
	c.vals = cmttypes.NewValidatorSet([]*cmttypes.Validator{cmttypes.NewValidator(pub, 1)})
	genesis, err := GenesisStateWithValSet(c.app.AppCodec(), c.app.DefaultGenesis(), c.vals,
		[]authtypes.GenesisAccount{
			authtypes.NewBaseAccount(c.alice, c.alicePriv.PubKey(), 0, 0),
			authtypes.NewBaseAccount(c.grantee, c.granteePriv.PubKey(), 1, 0),
			vestingAcc,
			authtypes.NewBaseAccount(c.multisig, c.msigPub, 3, 0),
		},
		banktypes.Balance{Address: c.alice.String(), Coins: coins},
		banktypes.Balance{Address: c.grantee.String(), Coins: coins},
		banktypes.Balance{Address: c.vesting.String(), Coins: coins},
		banktypes.Balance{Address: c.multisig.String(), Coins: coins})
	require.NoError(t, err)

	feeGenesis := globalfeetypes.DefaultGenesisState()
	feeGenesis.Params.MinimumGasPrices = sdk.NewDecCoins(sdk.NewDecCoinFromDec("stake", math.LegacyMustNewDecFromStr("0.025")))
	genesis[globalfeetypes.ModuleName] = c.app.AppCodec().MustMarshalJSON(feeGenesis)

	// alice has granted grantee everything about MsgSetAccountKeys.
	authorization, err := codectypes.NewAnyWithValue(authz.NewGenericAuthorization(sdk.MsgTypeURL(&aatypes.MsgSetAccountKeys{})))
	require.NoError(t, err)
	expiry := c.genTime.Add(24 * time.Hour)
	grant := authz.GrantAuthorization{Granter: c.alice.String(), Grantee: c.grantee.String(), Expiration: &expiry}
	grant.Authorization = authorization
	genesis[authz.ModuleName] = c.app.AppCodec().MustMarshalJSON(&authz.GenesisState{Authorization: []authz.GrantAuthorization{grant}})

	state, err := json.Marshal(genesis)
	require.NoError(t, err)
	_, err = c.app.InitChain(&abci.RequestInitChain{
		ChainId: accountKeysChainID, Time: c.genTime, InitialHeight: 1,
		ConsensusParams: simtestutil.DefaultConsensusParams, AppStateBytes: state,
	})
	require.NoError(t, err)
	c.block()
	return c
}

func (c *accountKeysChain) block(txs ...[]byte) []*abci.ExecTxResult {
	c.t.Helper()
	c.height++
	res, err := c.app.FinalizeBlock(&abci.RequestFinalizeBlock{
		Height: c.height, Time: c.now(), Txs: txs,
		NextValidatorsHash: c.vals.Hash(), ProposerAddress: c.vals.Validators[0].Address,
	})
	require.NoError(c.t, err)
	require.Len(c.t, res.TxResults, len(txs))
	_, err = c.app.Commit()
	require.NoError(c.t, err)
	return res.TxResults
}

func (c *accountKeysChain) now() time.Time {
	return c.genTime.Add(time.Duration(c.height) * time.Second)
}

func (c *accountKeysChain) ctx() sdk.Context { return c.app.NewContext(true) }

func (c *accountKeysChain) balance(addr sdk.AccAddress) int64 {
	return c.app.BankKeeper.GetBalance(c.ctx(), addr, "stake").Amount.Int64()
}

// build builds and signs a transaction. The first signer pays the fee.
func (c *accountKeysChain) build(msgs []sdk.Msg, unordered bool, signers ...txSigner) []byte {
	c.t.Helper()
	builder := c.app.TxConfig().NewTxBuilder()
	require.NoError(c.t, builder.SetMsgs(msgs...))
	builder.SetGasLimit(3_000_000)
	builder.SetFeeAmount(sdk.NewCoins(sdk.NewInt64Coin("stake", 75_000)))
	if unordered {
		builder.SetUnordered(true)
		builder.SetTimeoutTimestamp(c.now().Add(5 * time.Minute))
	}

	sigs := make([]signing.SignatureV2, len(signers))
	fill := func(final bool) {
		for i, s := range signers {
			acc := c.app.AccountKeeper.GetAccount(c.ctx(), s.addr)
			require.NotNil(c.t, acc)
			seq := acc.GetSequence()
			if unordered {
				seq = 0
			}
			single := func(sign signFn) *signing.SingleSignatureData {
				if !final {
					return &signing.SingleSignatureData{SignMode: s.mode}
				}
				bz, err := authsigning.GetSignBytesAdapter(c.ctx(), c.app.TxConfig().SignModeHandler(), s.mode, authsigning.SignerData{
					Address: s.addr.String(), ChainID: accountKeysChainID,
					AccountNumber: acc.GetAccountNumber(), Sequence: seq, PubKey: acc.GetPubKey(),
				}, builder.GetTx())
				require.NoError(c.t, err)
				return &signing.SingleSignatureData{SignMode: s.mode, Signature: sign(bz)}
			}
			var data signing.SignatureData
			if s.multi {
				md := multisigtypes.NewMultisig(len(s.members))
				for j, sign := range s.members {
					if sign != nil {
						md.BitArray.SetIndex(j, true)
						md.Signatures = append(md.Signatures, single(sign))
					}
				}
				if s.uncounted != nil {
					md.Signatures = append(md.Signatures, single(s.uncounted))
				}
				data = md
			} else {
				data = single(s.members[0])
			}
			sigs[i] = signing.SignatureV2{PubKey: s.pub, Data: data, Sequence: seq}
		}
	}
	fill(false)
	require.NoError(c.t, builder.SetSignatures(sigs...))
	fill(true)
	require.NoError(c.t, builder.SetSignatures(sigs...))
	bz, err := c.app.TxConfig().TxEncoder()(builder.GetTx())
	require.NoError(c.t, err)
	return bz
}

func (c *accountKeysChain) run(msg sdk.Msg, signers ...txSigner) *abci.ExecTxResult {
	c.t.Helper()
	return c.block(c.build([]sdk.Msg{msg}, false, signers...))[0]
}

func (c *accountKeysChain) ok(msg sdk.Msg, signers ...txSigner) *abci.ExecTxResult {
	c.t.Helper()
	res := c.run(msg, signers...)
	require.Zero(c.t, res.Code, res.Log)
	return res
}

type abciError interface {
	ABCICode() uint32
	Codespace() string
}

func (c *accountKeysChain) fails(want abciError, msg sdk.Msg, signers ...txSigner) {
	c.t.Helper()
	res := c.run(msg, signers...)
	require.Equal(c.t, want.Codespace(), res.Codespace, res.Log)
	require.Equal(c.t, want.ABCICode(), res.Code, res.Log)
}

func setKeys(addr sdk.AccAddress, threshold uint32, keys ...pqKey) *aatypes.MsgSetAccountKeys {
	msg := &aatypes.MsgSetAccountKeys{Address: addr.String(), Threshold: threshold}
	for _, k := range keys {
		msg.Keys = append(msg.Keys, k.key)
	}
	proofBytes := aatypes.AccountKeysProofBytes(accountKeysChainID, msg.AccountKeys())
	for _, k := range keys {
		msg.Proofs = append(msg.Proofs, k.sign(proofBytes))
	}
	return msg
}

func sendStake(from, to sdk.AccAddress, amount int64) sdk.Msg {
	return banktypes.NewMsgSend(from, to, sdk.NewCoins(sdk.NewInt64Coin("stake", amount)))
}

// accountJSON is the account as x/auth's query returns it.
func (c *accountKeysChain) accountJSON(addr sdk.AccAddress) map[string]any {
	c.t.Helper()
	bz, err := c.app.AppCodec().MarshalInterfaceJSON(c.app.AccountKeeper.GetAccount(c.ctx(), addr))
	require.NoError(c.t, err)
	var out map[string]any
	require.NoError(c.t, json.Unmarshal(bz, &out))
	dropSequence(out)
	return out
}

func dropSequence(m map[string]any) {
	delete(m, "sequence")
	for _, v := range m {
		if nested, ok := v.(map[string]any); ok {
			dropSequence(nested)
		}
	}
}

func TestAccountKeysSignAtTheSameAddress(t *testing.T) {
	for _, tc := range []struct {
		name          string
		newKey, other func(*testing.T) pqKey
	}{
		{"ML-DSA-65", newKey65, newKey87},
		{"ML-DSA-87", newKey87, newKey65},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newAccountKeysChain(t)
			classicalSig := one(c.alice, c.alicePriv.PubKey(), signWith(t, c.alicePriv))
			key := tc.newKey(t)
			to := RandomAccAddress()
			before := c.accountJSON(c.alice)

			// Before registration the key signs for nothing.
			c.fails(sdkerrors.ErrUnauthorized, sendStake(c.alice, to, 1), one(c.alice, c.alicePriv.PubKey(), key.sign))

			c.ok(setKeys(c.alice, 1, key), classicalSig)
			require.Equal(t, before, c.accountJSON(c.alice), "only the sequence may change on the account")

			// The public key may be attached or left out.
			c.ok(sendStake(c.alice, to, 10), one(c.alice, c.alicePriv.PubKey(), key.sign))
			c.ok(sendStake(c.alice, to, 10), one(c.alice, nil, key.sign))
			require.Equal(t, int64(20), c.balance(to))

			// The account's own key keeps working.
			c.ok(sendStake(c.alice, to, 10), classicalSig)
			require.Equal(t, int64(30), c.balance(to))
			require.Equal(t, before, c.accountJSON(c.alice))

			// Another key of the same scheme, a key of the other scheme, and
			// altered signatures are all rejected.
			c.fails(sdkerrors.ErrUnauthorized, sendStake(c.alice, to, 1), one(c.alice, nil, tc.newKey(t).sign))
			c.fails(sdkerrors.ErrUnauthorized, sendStake(c.alice, to, 1), one(c.alice, nil, tc.other(t).sign))
			for _, at := range []int{0, 100, -1} {
				c.fails(sdkerrors.ErrUnauthorized, sendStake(c.alice, to, 1), one(c.alice, nil, func(msg []byte) []byte {
					sig := key.sign(msg)
					sig[(at+len(sig))%len(sig)] ^= 1
					return sig
				}))
			}
			c.fails(sdkerrors.ErrUnauthorized, sendStake(c.alice, to, 1), one(c.alice, nil, func(msg []byte) []byte {
				return key.sign(append([]byte("x"), msg...))
			}))

			// A key registered for alice does not sign for anyone else.
			c.fails(sdkerrors.ErrUnauthorized, sendStake(c.grantee, to, 1), one(c.grantee, c.granteePriv.PubKey(), key.sign))
			require.Equal(t, int64(30), c.balance(to))
		})
	}
}

func TestAccountKeysTransactionsCannotReplay(t *testing.T) {
	c := newAccountKeysChain(t)
	key := newKey87(t)
	c.ok(setKeys(c.alice, 1, key), one(c.alice, c.alicePriv.PubKey(), signWith(t, c.alicePriv)))
	to := RandomAccAddress()

	ordered := c.build([]sdk.Msg{sendStake(c.alice, to, 10)}, false, one(c.alice, nil, key.sign))
	res := c.block(ordered, ordered)
	require.Zero(t, res[0].Code, res[0].Log)
	require.Equal(t, sdkerrors.ErrWrongSequence.ABCICode(), res[1].Code, res[1].Log)

	unordered := c.build([]sdk.Msg{sendStake(c.alice, to, 10)}, true, one(c.alice, nil, key.sign))
	res = c.block(unordered, unordered)
	require.Zero(t, res[0].Code, res[0].Log)
	require.Equal(t, sdkerrors.ErrInvalidRequest.ABCICode(), res[1].Code, res[1].Log)
	require.NotZero(t, c.block(unordered)[0].Code)
	require.Equal(t, int64(20), c.balance(to))
}

func TestAccountKeysReplacementNeedsTheRegisteredKeys(t *testing.T) {
	c := newAccountKeysChain(t)
	classicalSig := one(c.alice, c.alicePriv.PubKey(), signWith(t, c.alicePriv))
	first, second := newKey65(t), newKey87(t)
	c.ok(setKeys(c.alice, 1, first), classicalSig)

	c.fails(aatypes.ErrAccountKeysNotSignedWith, setKeys(c.alice, 1, second), classicalSig)
	c.ok(sendStake(c.alice, c.grantee, 1), one(c.alice, nil, first.sign))

	// Another signer's registered keys do not count for alice.
	granteeKey := newKey65(t)
	c.ok(setKeys(c.grantee, 1, granteeKey), one(c.grantee, c.granteePriv.PubKey(), signWith(t, c.granteePriv)))
	res := c.block(c.build([]sdk.Msg{setKeys(c.alice, 1, second), sendStake(c.grantee, c.alice, 1)}, false,
		classicalSig, one(c.grantee, nil, granteeKey.sign)))[0]
	require.Equal(t, aatypes.ErrAccountKeysNotSignedWith.ABCICode(), res.Code, res.Log)

	// Two registrations in one classically signed transaction fail together.
	vestSig := one(c.vesting, c.vestPriv.PubKey(), signWith(t, c.vestPriv))
	res = c.block(c.build([]sdk.Msg{setKeys(c.vesting, 1, first), setKeys(c.vesting, 1, second)}, false, vestSig))[0]
	require.Equal(t, aatypes.ErrAccountKeysNotSignedWith.ABCICode(), res.Code, res.Log)
	_, found := c.app.AbstractAccountKeeper.GetAccountKeys(c.ctx(), c.vesting)
	require.False(t, found)

	c.ok(setKeys(c.alice, 1, second), one(c.alice, nil, first.sign))
	c.fails(sdkerrors.ErrUnauthorized, sendStake(c.alice, c.grantee, 1), one(c.alice, nil, first.sign))
	c.ok(sendStake(c.alice, c.grantee, 1), one(c.alice, nil, second.sign))
}

func TestAccountKeysCannotBeSetThroughAuthz(t *testing.T) {
	c := newAccountKeysChain(t)
	exec := authz.NewMsgExec(c.grantee, []sdk.Msg{setKeys(c.alice, 1, newKey65(t))})
	c.fails(aatypes.ErrAccountKeysNotTxSigner, &exec, one(c.grantee, c.granteePriv.PubKey(), signWith(t, c.granteePriv)))
	_, found := c.app.AbstractAccountKeeper.GetAccountKeys(c.ctx(), c.alice)
	require.False(t, found)
}

// TestAccountKeysCannotBeSetByAContract covers an account that signs the
// transaction itself, but not the registration. A contract it calls holds an
// authz grant for MsgSetAccountKeys, which whoever broke the account's own key
// can give out, and dispatches a registration of the attacker's key.
func TestAccountKeysCannotBeSetByAContract(t *testing.T) {
	c := newAccountKeysChain(t)
	classicalSig := one(c.alice, c.alicePriv.PubKey(), signWith(t, c.alicePriv))

	ctx := sdk.NewContext(c.app.CommitMultiStore(), cmtproto.Header{Height: c.height, Time: c.now()}, false, log.NewNopLogger())
	codeID, _, err := c.app.ContractKeeper.Create(ctx, c.alice, wasmtestdata.ReflectContractWasm(), nil)
	require.NoError(t, err)
	contract, _, err := c.app.ContractKeeper.Instantiate(ctx, codeID, c.alice, nil, []byte(`{}`), "reflect", nil)
	require.NoError(t, err)
	expiry := c.genTime.Add(24 * time.Hour)
	grant, err := authz.NewMsgGrant(c.alice, contract, authz.NewGenericAuthorization(sdk.MsgTypeURL(&aatypes.MsgSetAccountKeys{})), &expiry)
	require.NoError(t, err)
	c.ok(grant, classicalSig)

	callContract := func(key pqKey) sdk.Msg {
		exec := authz.NewMsgExec(contract, []sdk.Msg{setKeys(c.alice, 1, key)})
		value, err := exec.Marshal()
		require.NoError(t, err)
		msg, err := json.Marshal(map[string]any{"reflect_msg": map[string]any{"msgs": []any{
			map[string]any{"any": map[string]any{"type_url": sdk.MsgTypeURL(&exec), "value": value}},
		}}})
		require.NoError(t, err)
		return &wasmtypes.MsgExecuteContract{Sender: c.alice.String(), Contract: contract.String(), Msg: msg}
	}

	mine, attacker := newKey87(t), newKey65(t)
	c.fails(aatypes.ErrAccountKeysNotTxSigner, callContract(attacker), classicalSig)
	c.ok(setKeys(c.alice, 1, mine), classicalSig)
	c.fails(aatypes.ErrAccountKeysNotTxSigner, callContract(attacker), one(c.alice, nil, mine.sign))

	// The same registration nested in the account's own MsgExec is refused too.
	exec := authz.NewMsgExec(c.alice, []sdk.Msg{setKeys(c.alice, 1, attacker)})
	c.fails(aatypes.ErrAccountKeysNotTxSigner, &exec, one(c.alice, nil, mine.sign))
	c.ok(sendStake(c.alice, c.grantee, 1), one(c.alice, nil, mine.sign))
}

func TestAccountKeysNeedAProofFromEachKey(t *testing.T) {
	c := newAccountKeysChain(t)
	classicalSig := one(c.alice, c.alicePriv.PubKey(), signWith(t, c.alicePriv))
	key, other := newKey87(t), newKey87(t)

	proofFor := func(chainID string, keys aatypes.AccountKeys, by pqKey) [][]byte {
		return [][]byte{by.sign(aatypes.AccountKeysProofBytes(chainID, keys))}
	}
	msg := func(proofs func(aatypes.AccountKeys) [][]byte) *aatypes.MsgSetAccountKeys {
		m := setKeys(c.alice, 1, key)
		m.Proofs = proofs(m.AccountKeys())
		return m
	}
	for name, proofs := range map[string]func(aatypes.AccountKeys) [][]byte{
		"no proof":          func(aatypes.AccountKeys) [][]byte { return nil },
		"empty proof":       func(aatypes.AccountKeys) [][]byte { return [][]byte{nil} },
		"zeros":             func(aatypes.AccountKeys) [][]byte { return [][]byte{make([]byte, mldsa87.SignatureSize)} },
		"by another key":    func(k aatypes.AccountKeys) [][]byte { return proofFor(accountKeysChainID, k, other) },
		"for another chain": func(k aatypes.AccountKeys) [][]byte { return proofFor("other", k, key) },
		"for another account": func(k aatypes.AccountKeys) [][]byte {
			k.Address = c.grantee.String()
			return proofFor(accountKeysChainID, k, key)
		},
		"one too many": func(k aatypes.AccountKeys) [][]byte {
			return append(proofFor(accountKeysChainID, k, key), proofFor(accountKeysChainID, k, key)...)
		},
	} {
		t.Run(name, func(t *testing.T) {
			c.fails(aatypes.ErrAccountKeyProof, msg(proofs), classicalSig)
		})
	}

	// In a set, every key must prove itself, in order and for the threshold.
	multisigSig := many(c.multisig, c.msigPub, signWith(t, c.msigPrivs[0]), signWith(t, c.msigPrivs[1]), nil)
	a, b, d := newKey65(t), newKey65(t), newKey65(t)
	set := setKeys(c.multisig, 2, a, b, d)
	set.Proofs[1], set.Proofs[2] = set.Proofs[2], set.Proofs[1]
	c.fails(aatypes.ErrAccountKeyProof, set, multisigSig)
	set = setKeys(c.multisig, 2, a, b, d)
	set.Threshold = 3
	c.fails(aatypes.ErrAccountKeyProof, set, multisigSig)
}

// TestAccountKeysReplacementEvictsOldTransactions checks that transactions
// signed with replaced keys leave the mempool. They would fail in a block
// without paying a fee.
func TestAccountKeysReplacementEvictsOldTransactions(t *testing.T) {
	for _, sameScheme := range []bool{true, false} {
		c := newAccountKeysChain(t)
		first, second := newKey87(t), newKey65(t)
		if sameScheme {
			second = newKey87(t)
		}
		classicalSig := one(c.alice, c.alicePriv.PubKey(), signWith(t, c.alicePriv))
		c.ok(setKeys(c.alice, 1, first), classicalSig)

		check := func(tx []byte, kind abci.CheckTxType) uint32 {
			res, err := c.app.CheckTx(&abci.RequestCheckTx{Tx: tx, Type: kind})
			require.NoError(t, err)
			return res.Code
		}
		// Unordered transactions do not depend on the account's sequence.
		msgs := []sdk.Msg{sendStake(c.alice, c.grantee, 1)}
		pending := c.build(msgs, true, one(c.alice, nil, first.sign))
		require.Zero(t, check(pending, abci.CheckTxType_New))
		c.block()
		require.Zero(t, check(pending, abci.CheckTxType_Recheck), "a transaction with current keys stays")

		c.ok(setKeys(c.alice, 1, second), one(c.alice, nil, first.sign))
		require.Equal(t, sdkerrors.ErrUnauthorized.ABCICode(), check(pending, abci.CheckTxType_Recheck))
		current := c.build(msgs, true, one(c.alice, nil, second.sign))
		require.Zero(t, check(current, abci.CheckTxType_Recheck))
	}
}

// TestAccountKeysAminoSignBytes checks that a client that encodes the message
// with the registered amino codec signs what the chain verifies.
func TestAccountKeysAminoSignBytes(t *testing.T) {
	c := newAccountKeysChain(t)
	msg := setKeys(c.multisig, 2, newKey65(t), newKey87(t), newKey65(t))
	builder := c.app.TxConfig().NewTxBuilder()
	require.NoError(t, builder.SetMsgs(msg))
	signBytes, err := authsigning.GetSignBytesAdapter(c.ctx(), c.app.TxConfig().SignModeHandler(), signing.SignMode_SIGN_MODE_LEGACY_AMINO_JSON,
		authsigning.SignerData{Address: c.multisig.String(), ChainID: accountKeysChainID, PubKey: c.msigPub}, builder.GetTx())
	require.NoError(t, err)
	var doc struct {
		Msgs []json.RawMessage `json:"msgs"`
	}
	require.NoError(t, json.Unmarshal(signBytes, &doc))
	require.Len(t, doc.Msgs, 1)
	want, err := legacy.Cdc.MarshalJSON(msg)
	require.NoError(t, err)
	require.JSONEq(t, string(want), string(doc.Msgs[0]))
	require.Contains(t, string(doc.Msgs[0]), `"type":"abstract-account/MsgSetAccountKeys"`)
}

func TestAccountKeysVestingAccountKeepsItsSchedule(t *testing.T) {
	c := newAccountKeysChain(t)
	key := newKey87(t)
	before := c.accountJSON(c.vesting)
	c.ok(setKeys(c.vesting, 1, key), one(c.vesting, c.vestPriv.PubKey(), signWith(t, c.vestPriv)))
	require.Equal(t, before, c.accountJSON(c.vesting))

	sig := one(c.vesting, nil, key.sign)
	c.ok(sendStake(c.vesting, c.grantee, 1000), sig)
	require.Equal(t, before, c.accountJSON(c.vesting))
	c.fails(sdkerrors.ErrInsufficientFunds, sendStake(c.vesting, c.grantee, 500_000_000_000), sig)
}

func TestAccountKeysMultisig(t *testing.T) {
	for _, mixed := range []bool{false, true} {
		c := newAccountKeysChain(t)
		a, b, d := newKey65(t), newKey65(t), newKey65(t)
		if mixed {
			b = newKey87(t)
		}
		classicalSig := many(c.multisig, c.msigPub, signWith(t, c.msigPrivs[0]), nil, signWith(t, c.msigPrivs[2]))
		before := c.accountJSON(c.multisig)

		c.fails(aatypes.ErrInvalidAccountKeys, setKeys(c.multisig, 1, a), classicalSig)
		c.fails(aatypes.ErrInvalidAccountKeys, setKeys(c.multisig, 1, a, b, d), classicalSig)
		c.ok(setKeys(c.multisig, 2, a, b, d), classicalSig)
		require.Equal(t, before, c.accountJSON(c.multisig))

		send := sendStake(c.multisig, c.alice, 5)
		c.ok(send, many(c.multisig, c.msigPub, a.sign, b.sign, nil))
		c.ok(send, many(c.multisig, nil, nil, b.sign, d.sign))
		c.ok(send, many(c.multisig, nil, a.sign, b.sign, d.sign))
		c.ok(send, classicalSig)

		direct := many(c.multisig, c.msigPub, a.sign, nil, d.sign)
		direct.mode = signing.SignMode_SIGN_MODE_DIRECT
		c.ok(send, direct)

		c.fails(sdkerrors.ErrUnauthorized, send, many(c.multisig, c.msigPub, a.sign, nil, nil))
		c.fails(sdkerrors.ErrUnauthorized, send, many(c.multisig, c.msigPub, a.sign, nil, a.sign))
		require.NotZero(t, c.run(send, one(c.multisig, c.msigPub, a.sign)).Code, "one plain signature must not pass")
		require.NotZero(t, c.run(send, many(c.multisig, c.msigPub, a.sign, signWith(t, c.msigPrivs[1]), nil)).Code,
			"registered and classical members must not combine")
	}
}

func TestAccountKeysWithOtherSigners(t *testing.T) {
	c := newAccountKeysChain(t)
	key := newKey87(t)
	c.ok(setKeys(c.alice, 1, key), one(c.alice, c.alicePriv.PubKey(), signWith(t, c.alicePriv)))
	msgs := []sdk.Msg{sendStake(c.alice, c.vesting, 5), sendStake(c.grantee, c.vesting, 5)}
	granteeSig := one(c.grantee, c.granteePriv.PubKey(), signWith(t, c.granteePriv))

	res := c.block(c.build(msgs, false, one(c.alice, nil, key.sign), granteeSig))[0]
	require.Zero(t, res.Code, res.Log)
	// SIGN_MODE_DIRECT_AUX is not a mode for registered keys. A classical key
	// can use it here, so the signature itself is well formed.
	reversed := []sdk.Msg{msgs[1], msgs[0]}
	aux := one(c.alice, c.alicePriv.PubKey(), signWith(t, c.alicePriv))
	aux.mode = signing.SignMode_SIGN_MODE_DIRECT_AUX
	res = c.block(c.build(reversed, false, granteeSig, aux))[0]
	require.Zero(t, res.Code, res.Log)
	aux.members = []signFn{key.sign}
	res = c.block(c.build(reversed, false, granteeSig, aux))[0]
	require.Equal(t, sdkerrors.ErrUnauthorized.ABCICode(), res.Code, res.Log)

	res = c.block(c.build(msgs, false, one(c.alice, nil, key.sign), one(c.grantee, c.granteePriv.PubKey(), key.sign)))[0]
	require.Equal(t, sdkerrors.ErrUnauthorized.ABCICode(), res.Code, res.Log)
}

func TestAccountKeysPassTheClassicalFreeze(t *testing.T) {
	c := newAccountKeysChain(t)
	key := newKey87(t)
	classicalSig := one(c.alice, c.alicePriv.PubKey(), signWith(t, c.alicePriv))
	c.ok(setKeys(c.alice, 1, key), classicalSig)

	frozen := aatypes.ClassicalPolicy{SmartAccounts: aatypes.CLASSICAL_MODE_FROZEN, BaseAccounts: aatypes.CLASSICAL_MODE_FROZEN}
	ctx := sdk.NewContext(c.app.CommitMultiStore(), cmtproto.Header{}, false, log.NewNopLogger())
	require.NoError(t, c.app.AbstractAccountKeeper.SetClassicalPolicy(ctx, frozen))

	c.fails(aatypes.ErrClassicalSignatureRejected, sendStake(c.alice, c.grantee, 1), classicalSig)
	c.ok(sendStake(c.alice, c.grantee, 1), one(c.alice, nil, key.sign))
	// The right size is not enough.
	c.fails(sdkerrors.ErrUnauthorized, sendStake(c.alice, c.grantee, 1), one(c.alice, nil, newKey87(t).sign))
	c.fails(aatypes.ErrClassicalSignatureRejected, sendStake(c.grantee, c.alice, 1), one(c.grantee, c.granteePriv.PubKey(), key.sign))
}

func TestAccountKeysSurviveExportAndImport(t *testing.T) {
	c := newAccountKeysChain(t)
	key := newKey87(t)
	c.ok(setKeys(c.alice, 1, key), one(c.alice, c.alicePriv.PubKey(), signWith(t, c.alicePriv)))
	a, b, d := newKey65(t), newKey87(t), newKey65(t)
	c.ok(setKeys(c.multisig, 2, a, b, d), many(c.multisig, c.msigPub, signWith(t, c.msigPrivs[0]), signWith(t, c.msigPrivs[1]), nil))
	aliceKeys, _ := c.app.AbstractAccountKeeper.GetAccountKeys(c.ctx(), c.alice)
	multisigKeys, _ := c.app.AbstractAccountKeeper.GetAccountKeys(c.ctx(), c.multisig)

	exported, err := c.app.ExportAppStateAndValidators(false, nil, nil)
	require.NoError(t, err)
	fresh := NewWasmApp(log.NewNopLogger(), dbm.NewMemDB(), true,
		simtestutil.AppOptionsMap{flags.FlagHome: t.TempDir()}, nil, blockGasMeterTestOptions(t)...)
	t.Cleanup(func() { require.NoError(t, fresh.Close()) })
	_, err = fresh.InitChain(&abci.RequestInitChain{
		ChainId: accountKeysChainID, Time: c.now(), InitialHeight: exported.Height,
		ConsensusParams: simtestutil.DefaultConsensusParams, AppStateBytes: exported.AppState,
	})
	require.NoError(t, err)

	c.app, c.height = fresh, exported.Height-1
	c.block()
	got, found := fresh.AbstractAccountKeeper.GetAccountKeys(c.ctx(), c.alice)
	require.True(t, found)
	require.Equal(t, aliceKeys, got)
	got, found = fresh.AbstractAccountKeeper.GetAccountKeys(c.ctx(), c.multisig)
	require.True(t, found)
	require.Equal(t, multisigKeys, got)
	c.ok(sendStake(c.alice, c.grantee, 1), one(c.alice, nil, key.sign))
	c.ok(sendStake(c.multisig, c.grantee, 1), many(c.multisig, nil, a.sign, b.sign, nil))
}

func TestAccountKeysSimulatedGas(t *testing.T) {
	c := newAccountKeysChain(t)
	key := newKey87(t)
	classicalSig := one(c.alice, c.alicePriv.PubKey(), signWith(t, c.alicePriv))
	c.ok(setKeys(c.alice, 1, key), classicalSig)

	// Simulation is off by a fixed amount for every transaction. With a
	// placeholder of the real signature size, registered keys add nothing to it.
	gap := func(simulated, delivered txSigner) int64 {
		msgs := []sdk.Msg{sendStake(c.alice, c.grantee, 1)}
		gas, _, err := c.app.Simulate(c.build(msgs, false, simulated))
		require.NoError(t, err)
		return c.ok(msgs[0], delivered).GasUsed - int64(gas.GasUsed)
	}
	placeholder := one(c.alice, c.alicePriv.PubKey(), func([]byte) []byte { return make([]byte, mldsa87.SignatureSize) })
	want := gap(classicalSig, classicalSig)

	// Delivery costs the extra transaction bytes and the ML-DSA-87 price
	// instead of the secp256k1 price.
	msgs := []sdk.Msg{sendStake(c.alice, c.grantee, 1)}
	classicalTx := c.build(msgs, false, classicalSig)
	classicalGas := c.block(classicalTx)[0].GasUsed
	pqTx := c.build(msgs, false, one(c.alice, c.alicePriv.PubKey(), key.sign))
	pqGas := c.block(pqTx)[0].GasUsed
	require.Equal(t, int64(10*(len(pqTx)-len(classicalTx))+1200-1000), pqGas-classicalGas)
	require.Equal(t, want, gap(placeholder, one(c.alice, c.alicePriv.PubKey(), key.sign)))
}

// TestMlDsa87CannotBeAnAccountsOwnKey checks that a transaction cannot attach
// an ML-DSA-87 public key, so no account can take one as its own.
func TestMlDsa87CannotBeAnAccountsOwnKey(t *testing.T) {
	c := newAccountKeysChain(t)
	key := newKey87(t)
	pub := &aatypes.MlDsa87PubKey{Key: key.key.Key}
	addr := sdk.AccAddress(pub.Address())
	c.ok(sendStake(c.alice, addr, 10_000_000), one(c.alice, c.alicePriv.PubKey(), signWith(t, c.alicePriv)))

	res := c.run(sendStake(addr, c.alice, 1), one(addr, pub, key.sign))
	require.Equal(t, sdkerrors.ErrTxDecode.ABCICode(), res.Code, res.Log)
	nested := multisig.NewLegacyAminoPubKey(1, []cryptotypes.PubKey{pub})
	res = c.run(sendStake(c.alice, addr, 1), many(c.alice, nested, key.sign))
	require.Equal(t, sdkerrors.ErrTxDecode.ABCICode(), res.Code, res.Log)
}

// Under a freeze every signer must be post-quantum. One signer's registered
// key must not let another signer's classical signature through.
func TestAccountKeysFreezeChecksEverySigner(t *testing.T) {
	c := newAccountKeysChain(t)
	key := newKey87(t)
	c.ok(setKeys(c.alice, 1, key), one(c.alice, c.alicePriv.PubKey(), signWith(t, c.alicePriv)))
	ctx := sdk.NewContext(c.app.CommitMultiStore(), cmtproto.Header{}, false, log.NewNopLogger())
	require.NoError(t, c.app.AbstractAccountKeeper.SetClassicalPolicy(ctx, aatypes.ClassicalPolicy{
		SmartAccounts: aatypes.CLASSICAL_MODE_FROZEN, BaseAccounts: aatypes.CLASSICAL_MODE_FROZEN,
	}))
	pq := one(c.alice, nil, key.sign)
	classical := one(c.grantee, c.granteePriv.PubKey(), signWith(t, c.granteePriv))
	a, g := sendStake(c.alice, c.vesting, 1), sendStake(c.grantee, c.vesting, 1)
	for _, tx := range [][]byte{
		c.build([]sdk.Msg{a, g}, false, pq, classical),
		c.build([]sdk.Msg{g, a}, false, classical, pq),
	} {
		res := c.block(tx)[0]
		require.Equal(t, aatypes.ErrClassicalSignatureRejected.ABCICode(), res.Code, res.Log)
		require.Equal(t, aatypes.ModuleName, res.Codespace)
	}
}

// SIGN_MODE_DIRECT_AUX puts the signer's public key in the signed document.
// TestAccountKeysWithOtherSigners signs a document with the account's own key,
// which would not verify against a registered key even if the mode were accepted.
func TestAccountKeysRefuseDirectAux(t *testing.T) {
	c := newAccountKeysChain(t)
	key := newKey87(t)
	c.ok(setKeys(c.alice, 1, key), one(c.alice, c.alicePriv.PubKey(), signWith(t, c.alicePriv)))
	pub, err := codectypes.NewAnyWithValue(&aatypes.MlDsa87PubKey{Key: key.key.Key})
	require.NoError(t, err)
	aux := one(c.alice, c.alicePriv.PubKey(), func(bz []byte) []byte {
		var doc txtypes.SignDocDirectAux
		require.NoError(t, doc.Unmarshal(bz))
		doc.PublicKey = pub
		bz, err := doc.Marshal()
		require.NoError(t, err)
		return key.sign(bz)
	})
	aux.mode = signing.SignMode_SIGN_MODE_DIRECT_AUX
	res := c.block(c.build([]sdk.Msg{sendStake(c.grantee, c.vesting, 1), sendStake(c.alice, c.vesting, 1)}, false,
		one(c.grantee, c.granteePriv.PubKey(), signWith(t, c.granteePriv)), aux))[0]
	require.Equal(t, sdkerrors.ErrUnauthorized.ABCICode(), res.Code, res.Log)
}

func TestAccountKeysEvent(t *testing.T) {
	c := newAccountKeysChain(t)
	a, b, d := newKey65(t), newKey87(t), newKey65(t)
	event := func(signers txSigner, th uint32, keys ...pqKey) *aatypes.EventAccountKeysSet {
		res := c.ok(setKeys(c.multisig, th, keys...), signers)
		var found *aatypes.EventAccountKeysSet
		for _, e := range res.Events {
			if e.Type != "abstractaccount.v1.EventAccountKeysSet" {
				continue
			}
			require.Nil(t, found, "one event")
			e.Attributes = e.Attributes[:len(e.Attributes)-1] // msg_index
			msg, err := sdk.ParseTypedEvent(e)
			require.NoError(t, err)
			found = msg.(*aatypes.EventAccountKeysSet)
		}
		return found
	}
	const k65, k87 = aatypes.KEY_SCHEME_ML_DSA_65, aatypes.KEY_SCHEME_ML_DSA_87
	require.Equal(t, &aatypes.EventAccountKeysSet{Address: c.multisig.String(), Threshold: 2, Schemes: []aatypes.KeyScheme{k65, k87, k65}},
		event(many(c.multisig, c.msigPub, signWith(t, c.msigPrivs[0]), signWith(t, c.msigPrivs[1]), nil), 2, a, b, d))
	require.Equal(t, &aatypes.EventAccountKeysSet{Address: c.multisig.String(), Threshold: 2, Schemes: []aatypes.KeyScheme{k87, k65}, Replaced: true},
		event(many(c.multisig, nil, a.sign, b.sign, nil), 2, b, d))
}

// A signer that is not the first one can have replaced its keys too.
func TestAccountKeysRecheckChecksEverySigner(t *testing.T) {
	c := newAccountKeysChain(t)
	first, second := newKey87(t), newKey87(t)
	c.ok(setKeys(c.alice, 1, first), one(c.alice, c.alicePriv.PubKey(), signWith(t, c.alicePriv)))
	pending := c.build([]sdk.Msg{sendStake(c.grantee, c.vesting, 1), sendStake(c.alice, c.vesting, 1)}, true,
		one(c.grantee, c.granteePriv.PubKey(), signWith(t, c.granteePriv)), one(c.alice, nil, first.sign))
	check := func(kind abci.CheckTxType) uint32 {
		res, err := c.app.CheckTx(&abci.RequestCheckTx{Tx: pending, Type: kind})
		require.NoError(t, err)
		return res.Code
	}
	require.Zero(t, check(abci.CheckTxType_New))
	c.ok(setKeys(c.alice, 1, second), one(c.alice, nil, first.sign))
	require.Equal(t, sdkerrors.ErrUnauthorized.ABCICode(), check(abci.CheckTxType_Recheck))
}

// A signature that no bit of the bit array counts makes the whole signature
// invalid; the SDK alone would ignore it.
func TestAccountKeysRefuseAnUncountedSignature(t *testing.T) {
	c := newAccountKeysChain(t)
	a, b, d := newKey65(t), newKey87(t), newKey65(t)
	c.ok(setKeys(c.multisig, 2, a, b, d), many(c.multisig, c.msigPub, signWith(t, c.msigPrivs[0]), signWith(t, c.msigPrivs[1]), nil))
	send := sendStake(c.multisig, c.alice, 5)
	signers := many(c.multisig, c.msigPub, a.sign, b.sign, nil)
	c.ok(send, signers)
	signers.uncounted = d.sign
	c.fails(sdkerrors.ErrUnauthorized, send, signers)
}

// A 1 of 1 multisig that holds a 2 of 2 needs two signatures, so it cannot
// register a set that one key satisfies.
func TestAccountKeysNestedMultisig(t *testing.T) {
	c := newAccountKeysChain(t)
	a, b := secp256k1.GenPrivKey(), secp256k1.GenPrivKey()
	pub := multisig.NewLegacyAminoPubKey(1, []cryptotypes.PubKey{
		multisig.NewLegacyAminoPubKey(2, []cryptotypes.PubKey{a.PubKey(), b.PubKey()}),
	})
	addr := sdk.AccAddress(pub.Address())
	c.ok(sendStake(c.alice, addr, 10_000_000), one(c.alice, c.alicePriv.PubKey(), signWith(t, c.alicePriv)))

	const mode = signing.SignMode_SIGN_MODE_LEGACY_AMINO_JSON
	run := func(msg sdk.Msg, privs ...*secp256k1.PrivKey) *abci.ExecTxResult {
		t.Helper()
		builder := c.app.TxConfig().NewTxBuilder()
		require.NoError(t, builder.SetMsgs(msg))
		builder.SetGasLimit(3_000_000)
		builder.SetFeeAmount(sdk.NewCoins(sdk.NewInt64Coin("stake", 75_000)))
		acc := c.app.AccountKeeper.GetAccount(c.ctx(), addr)
		bz, err := authsigning.GetSignBytesAdapter(c.ctx(), c.app.TxConfig().SignModeHandler(), mode, authsigning.SignerData{
			Address: addr.String(), ChainID: accountKeysChainID, AccountNumber: acc.GetAccountNumber(), Sequence: acc.GetSequence(), PubKey: pub,
		}, builder.GetTx())
		require.NoError(t, err)
		inner, outer := multisigtypes.NewMultisig(2), multisigtypes.NewMultisig(1)
		for i, priv := range privs {
			inner.BitArray.SetIndex(i, true)
			inner.Signatures = append(inner.Signatures, &signing.SingleSignatureData{SignMode: mode, Signature: signWith(t, priv)(bz)})
		}
		outer.BitArray.SetIndex(0, true)
		outer.Signatures = []signing.SignatureData{inner}
		require.NoError(t, builder.SetSignatures(signing.SignatureV2{PubKey: pub, Data: outer, Sequence: acc.GetSequence()}))
		tx, err := c.app.TxConfig().TxEncoder()(builder.GetTx())
		require.NoError(t, err)
		return c.block(tx)[0]
	}
	require.Equal(t, sdkerrors.ErrUnauthorized.ABCICode(), run(sendStake(addr, c.alice, 1), a).Code, "one signature is not enough")
	require.Zero(t, run(sendStake(addr, c.alice, 1), a, b).Code)

	x, y := newKey65(t), newKey87(t)
	for _, msg := range []sdk.Msg{setKeys(addr, 1, x), setKeys(addr, 1, x, y)} {
		res := run(msg, a, b)
		require.Equal(t, aatypes.ErrInvalidAccountKeys.ABCICode(), res.Code, res.Log)
		require.Contains(t, res.Log, "below the 2 signatures")
	}
	res := run(setKeys(addr, 2, x, y), a, b)
	require.Zero(t, res.Code, res.Log)
	c.ok(sendStake(addr, c.alice, 1), many(addr, pub, x.sign, y.sign))
	c.fails(sdkerrors.ErrUnauthorized, sendStake(addr, c.alice, 1), many(addr, pub, x.sign, nil))
}

// A wallet built for the SDK's account rekeying (ADR-034) attaches the key it
// signs with.
func TestAccountKeysCanAttachTheRegisteredKey(t *testing.T) {
	c := newAccountKeysChain(t)
	key, other, to := newKey65(t), newKey65(t), RandomAccAddress()
	pub := func(k pqKey) cryptotypes.PubKey { return &mldsa65.PubKey{Key: k.key.Key} }
	alicePub, aliceSign := c.alicePriv.PubKey(), signWith(t, c.alicePriv)

	c.fails(sdkerrors.ErrInvalidPubKey, sendStake(c.alice, to, 1), one(c.alice, pub(key), key.sign))
	c.ok(setKeys(c.alice, 1, key), one(c.alice, alicePub, aliceSign))
	before := c.accountJSON(c.alice)

	c.ok(sendStake(c.alice, to, 10), one(c.alice, pub(key), key.sign))
	amino := one(c.alice, pub(key), key.sign)
	amino.mode = signing.SignMode_SIGN_MODE_LEGACY_AMINO_JSON
	c.ok(sendStake(c.alice, to, 10), amino)
	res := c.block(c.build([]sdk.Msg{sendStake(c.alice, to, 10)}, true, one(c.alice, pub(key), key.sign)))[0]
	require.Zero(t, res.Code, res.Log)
	for _, e := range res.Events {
		for _, a := range e.Attributes {
			require.NotEqual(t, sdk.AttributeKeyAccountSequence, a.Key, "an unordered transaction has no sequence")
		}
	}
	require.Equal(t, int64(30), c.balance(to))
	require.Equal(t, before, c.accountJSON(c.alice), "the attached key is not stored on the account")

	// The attached key must be the signer's own or registered key, and must
	// be the one that signed.
	c.fails(sdkerrors.ErrInvalidPubKey, sendStake(c.alice, to, 1), one(c.alice, pub(other), other.sign))
	c.fails(sdkerrors.ErrInvalidPubKey, sendStake(c.alice, to, 1), one(c.alice, pub(other), key.sign))
	c.fails(sdkerrors.ErrUnauthorized, sendStake(c.alice, to, 1), one(c.alice, pub(key), other.sign))
	c.fails(sdkerrors.ErrInvalidPubKey, sendStake(c.alice, to, 1), one(c.alice, pub(key), aliceSign))
	c.fails(sdkerrors.ErrInvalidPubKey, sendStake(c.grantee, to, 1), one(c.grantee, pub(key), key.sign))

	// With another signer in the transaction, and for replacing the keys.
	res = c.block(c.build([]sdk.Msg{sendStake(c.alice, to, 5), sendStake(c.grantee, to, 5)}, false,
		one(c.alice, pub(key), key.sign), one(c.grantee, c.granteePriv.PubKey(), signWith(t, c.granteePriv))))[0]
	require.Zero(t, res.Code, res.Log)
	c.ok(setKeys(c.alice, 1, other), one(c.alice, pub(key), key.sign))
	c.fails(sdkerrors.ErrInvalidPubKey, sendStake(c.alice, to, 1), one(c.alice, pub(key), key.sign))
	c.ok(sendStake(c.alice, to, 10), one(c.alice, pub(other), other.sign))
	require.Equal(t, int64(50), c.balance(to))
}

func TestAccountKeysCanAttachTheRegisteredMultisigKey(t *testing.T) {
	c := newAccountKeysChain(t)
	a, b, d := newKey65(t), newKey65(t), newKey65(t)
	c.ok(setKeys(c.multisig, 2, a, b, d), many(c.multisig, c.msigPub, signWith(t, c.msigPrivs[0]), signWith(t, c.msigPrivs[1]), nil))
	members := []cryptotypes.PubKey{&mldsa65.PubKey{Key: a.key.Key}, &mldsa65.PubKey{Key: b.key.Key}, &mldsa65.PubKey{Key: d.key.Key}}

	c.ok(sendStake(c.multisig, c.alice, 1), many(c.multisig, multisig.NewLegacyAminoPubKey(2, members), a.sign, nil, d.sign))
	c.fails(sdkerrors.ErrInvalidPubKey, sendStake(c.multisig, c.alice, 1),
		many(c.multisig, multisig.NewLegacyAminoPubKey(1, members), a.sign, nil, d.sign))
	c.fails(sdkerrors.ErrUnauthorized, sendStake(c.multisig, c.alice, 1),
		many(c.multisig, multisig.NewLegacyAminoPubKey(2, members), a.sign, nil, nil))
}
