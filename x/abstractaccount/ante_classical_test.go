package abstractaccount_test

import (
	"encoding/base64"
	"testing"
	"time"

	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"
	"github.com/stretchr/testify/require"

	"github.com/cosmos/cosmos-sdk/crypto/keys/mldsa65"
	"github.com/cosmos/cosmos-sdk/crypto/keys/multisig"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	cryptotypes "github.com/cosmos/cosmos-sdk/crypto/types"
	"github.com/cosmos/cosmos-sdk/store/v2/prefix"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/tx/signing"
	authsigning "github.com/cosmos/cosmos-sdk/x/auth/signing"
	"github.com/cosmos/cosmos-sdk/x/authz"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"

	xionapp "github.com/burnt-labs/xion/app"
	"github.com/burnt-labs/xion/x/abstractaccount/keeper"
	"github.com/burnt-labs/xion/x/abstractaccount/types"
	jwktypes "github.com/burnt-labs/xion/x/jwk/types"
)

const (
	modeAllowed = types.CLASSICAL_MODE_ALLOWED
	modeFrozen  = types.CLASSICAL_MODE_FROZEN
)

// classicalSigner is one signer of a test tx: a base account signed with priv,
// or a smart account whose credential is cred.
type classicalSigner struct {
	acc  sdk.AccountI
	priv cryptotypes.PrivKey
	cred []byte
}

// newBaseSigner stores a base account for priv's public key.
func newBaseSigner(t *testing.T, app *xionapp.WasmApp, ctx sdk.Context, priv cryptotypes.PrivKey) classicalSigner {
	t.Helper()
	return newBaseSignerWithPubKey(t, app, ctx, priv.PubKey(), priv)
}

func newBaseSignerWithPubKey(t *testing.T, app *xionapp.WasmApp, ctx sdk.Context, pk cryptotypes.PubKey, priv cryptotypes.PrivKey) classicalSigner {
	t.Helper()
	acc := app.AccountKeeper.NewAccountWithAddress(ctx, sdk.AccAddress(pk.Address()))
	require.NoError(t, acc.SetPubKey(pk))
	app.AccountKeeper.SetAccount(ctx, acc)
	return classicalSigner{acc: acc, priv: priv}
}

func newMLDSASigner(t *testing.T, app *xionapp.WasmApp, ctx sdk.Context) classicalSigner {
	t.Helper()
	sk, err := mldsa65.GenPrivKey()
	require.NoError(t, err)
	return newBaseSigner(t, app, ctx, &sk)
}

func newSecpSigner(t *testing.T, app *xionapp.WasmApp, ctx sdk.Context) classicalSigner {
	t.Helper()
	return newBaseSigner(t, app, ctx, secp256k1.GenPrivKey())
}

// newSmartSigner stores an AbstractAccount with no contract behind it; tests
// write the contract's authenticator state directly with setAuthenticator.
func newSmartSigner(app *xionapp.WasmApp, ctx sdk.Context, cred []byte) classicalSigner {
	base := app.AccountKeeper.NewAccountWithAddress(ctx, xionapp.RandomAccAddress())
	acc := types.NewAbstractAccountFromAccount(base)
	app.AccountKeeper.SetAccount(ctx, acc)
	return classicalSigner{acc: acc, cred: cred}
}

func setAuthenticator(app *xionapp.WasmApp, ctx sdk.Context, account sdk.AccAddress, id uint8, raw string) {
	store := prefix.NewStore(ctx.KVStore(app.GetKey(wasmtypes.StoreKey)), wasmtypes.GetContractStorePrefix(account))
	store.Set(keeper.ContractAuthenticatorKey(id), []byte(raw))
}

// buildClassicalTx builds a SIGN_MODE_DIRECT tx. Base signers with a private
// key sign it when sign is true; smart signers carry their credential.
func buildClassicalTx(t *testing.T, app *xionapp.WasmApp, ctx sdk.Context, msgs []sdk.Msg, signers []classicalSigner, sign bool) authsigning.Tx {
	t.Helper()
	builder := app.TxConfig().NewTxBuilder()
	require.NoError(t, builder.SetMsgs(msgs...))
	builder.SetGasLimit(1_000_000)

	sigs := make([]signing.SignatureV2, len(signers))
	for i, s := range signers {
		sigs[i] = signing.SignatureV2{
			PubKey:   s.acc.GetPubKey(),
			Data:     &signing.SingleSignatureData{SignMode: signMode, Signature: s.cred},
			Sequence: s.acc.GetSequence(),
		}
	}
	require.NoError(t, builder.SetSignatures(sigs...))
	if !sign {
		return builder.GetTx()
	}

	for i, s := range signers {
		if s.priv == nil {
			continue
		}
		signerData := authsigning.SignerData{
			Address:       s.acc.GetAddress().String(),
			ChainID:       ctx.ChainID(),
			AccountNumber: s.acc.GetAccountNumber(),
			Sequence:      s.acc.GetSequence(),
			PubKey:        s.acc.GetPubKey(),
		}
		signBytes, err := authsigning.GetSignBytesAdapter(ctx, app.TxConfig().SignModeHandler(), signMode, signerData, builder.GetTx())
		require.NoError(t, err)
		sigBytes, err := s.priv.Sign(signBytes)
		require.NoError(t, err)
		sigs[i].Data = &signing.SingleSignatureData{SignMode: signMode, Signature: sigBytes}
	}
	require.NoError(t, builder.SetSignatures(sigs...))
	return builder.GetTx()
}

func send(from, to sdk.AccAddress) sdk.Msg {
	return banktypes.NewMsgSend(from, to, sdk.NewCoins())
}

func classicalCtx(t *testing.T) (*xionapp.WasmApp, sdk.Context) {
	t.Helper()
	app := xionapp.Setup(t)
	// Past genesis, so the default verification signs over the account number.
	ctx := app.NewContext(false).WithBlockHeight(1).WithBlockTime(time.Now()).WithChainID(mockChainID)
	return app, ctx
}

func setPolicy(t *testing.T, app *xionapp.WasmApp, ctx sdk.Context, smart, base types.ClassicalMode) {
	t.Helper()
	require.NoError(t, app.AbstractAccountKeeper.SetClassicalPolicy(ctx, types.ClassicalPolicy{SmartAccounts: smart, BaseAccounts: base}))
}

// runBeforeTx runs the BeforeTxDecorator and reports whether next was called.
func runBeforeTx(app *xionapp.WasmApp, ctx sdk.Context, tx sdk.Tx, simulate bool) (bool, error) {
	called := false
	next := func(ctx sdk.Context, _ sdk.Tx, _ bool) (sdk.Context, error) {
		called = true
		return ctx, nil
	}
	_, err := makeBeforeTxDecorator(app).AnteHandle(ctx, tx, simulate, next)
	return called, err
}

func TestClassicalPolicyAllowedIsGasFreeAndChangesNothing(t *testing.T) {
	app, ctx := classicalCtx(t)
	user := newSecpSigner(t, app, ctx)
	tx := buildClassicalTx(t, app, ctx, []sdk.Msg{send(user.acc.GetAddress(), user.acc.GetAddress())}, []classicalSigner{user}, true)

	ctx = ctx.WithGasMeter(storetypes.NewGasMeter(1_000_000))
	before := ctx.GasMeter().GasConsumed()
	require.NoError(t, makeBeforeTxDecorator(app).CheckClassicalPolicy(ctx, tx, false))
	require.Equal(t, before, ctx.GasMeter().GasConsumed(), "the ALLOWED check must not charge the tx")

	called, err := runBeforeTx(app, ctx, tx, false)
	require.NoError(t, err)
	require.True(t, called)
}

func TestClassicalPolicyBaseFrozen(t *testing.T) {
	app, ctx := classicalCtx(t)
	setPolicy(t, app, ctx, modeAllowed, modeFrozen)

	secp := newSecpSigner(t, app, ctx)
	pq := newMLDSASigner(t, app, ctx)
	recipient := xionapp.RandomAccAddress()

	t.Run("secp256k1 signer is rejected", func(t *testing.T) {
		tx := buildClassicalTx(t, app, ctx, []sdk.Msg{send(secp.acc.GetAddress(), recipient)}, []classicalSigner{secp}, true)
		called, err := runBeforeTx(app, ctx, tx, false)
		require.ErrorIs(t, err, types.ErrClassicalSignatureRejected)
		require.False(t, called)
	})

	t.Run("secp256k1 multisig signer is rejected", func(t *testing.T) {
		ms := multisig.NewLegacyAminoPubKey(2, []cryptotypes.PubKey{secp256k1.GenPrivKey().PubKey(), secp256k1.GenPrivKey().PubKey()})
		signer := newBaseSignerWithPubKey(t, app, ctx, ms, nil)
		tx := buildClassicalTx(t, app, ctx, []sdk.Msg{send(signer.acc.GetAddress(), recipient)}, []classicalSigner{signer}, false)
		require.ErrorIs(t, makeBeforeTxDecorator(app).CheckClassicalPolicy(ctx, tx, false), types.ErrClassicalSignatureRejected)
	})

	t.Run("ML-DSA-65 multisig signer passes the gate", func(t *testing.T) {
		a, err := mldsa65.GenPrivKey()
		require.NoError(t, err)
		b, err := mldsa65.GenPrivKey()
		require.NoError(t, err)
		ms := multisig.NewLegacyAminoPubKey(2, []cryptotypes.PubKey{a.PubKey(), b.PubKey()})
		signer := newBaseSignerWithPubKey(t, app, ctx, ms, nil)
		tx := buildClassicalTx(t, app, ctx, []sdk.Msg{send(signer.acc.GetAddress(), recipient)}, []classicalSigner{signer}, false)
		require.NoError(t, makeBeforeTxDecorator(app).CheckClassicalPolicy(ctx, tx, false))
	})

	t.Run("ML-DSA-65 signer passes the gate and signature verification", func(t *testing.T) {
		tx := buildClassicalTx(t, app, ctx, []sdk.Msg{send(pq.acc.GetAddress(), recipient)}, []classicalSigner{pq}, true)
		called, err := runBeforeTx(app, ctx, tx, false)
		require.NoError(t, err)
		require.True(t, called)
	})

	t.Run("ML-DSA-65 fee payer with a secp256k1 co-signer is rejected", func(t *testing.T) {
		msgs := []sdk.Msg{send(pq.acc.GetAddress(), recipient), send(secp.acc.GetAddress(), recipient)}
		tx := buildClassicalTx(t, app, ctx, msgs, []classicalSigner{pq, secp}, true)
		_, err := runBeforeTx(app, ctx, tx, false)
		require.ErrorIs(t, err, types.ErrClassicalSignatureRejected)
		require.Contains(t, err.Error(), secp.acc.GetAddress().String())
	})

	t.Run("account without a public key", func(t *testing.T) {
		fresh := app.AccountKeeper.NewAccountWithAddress(ctx, xionapp.RandomAccAddress())
		app.AccountKeeper.SetAccount(ctx, fresh)
		signer := classicalSigner{acc: fresh}
		tx := buildClassicalTx(t, app, ctx, []sdk.Msg{send(fresh.GetAddress(), recipient)}, []classicalSigner{signer}, false)
		require.ErrorIs(t, makeBeforeTxDecorator(app).CheckClassicalPolicy(ctx, tx, false), types.ErrClassicalSignatureRejected)
		require.NoError(t, makeBeforeTxDecorator(app).CheckClassicalPolicy(ctx, tx, true), "simulation is not classified")
	})
}

// TestBeforeTxRecordsTxSigners checks that the decorator hands the tx's own
// signers to the rest of the chain, under the default ALLOWED policy too, and
// that an authz granter is not among them.
func TestBeforeTxRecordsTxSigners(t *testing.T) {
	app, ctx := classicalCtx(t)
	require.True(t, app.AbstractAccountKeeper.GetClassicalPolicy(ctx).AllAllowed())

	guardian := newMLDSASigner(t, app, ctx)
	grantee := newSecpSigner(t, app, ctx)
	approve := &types.MsgGuardianApprove{
		Guardian: guardian.acc.GetAddress().String(),
		Target:   types.ClassicalPolicy{SmartAccounts: modeFrozen, BaseAccounts: modeFrozen},
	}

	signersSeenByNext := func(tx sdk.Tx) sdk.Context {
		t.Helper()
		var seen sdk.Context
		next := func(ctx sdk.Context, _ sdk.Tx, _ bool) (sdk.Context, error) {
			seen = ctx
			return ctx, nil
		}
		_, err := makeBeforeTxDecorator(app).AnteHandle(ctx, tx, false, next)
		require.NoError(t, err)
		return seen
	}

	direct := signersSeenByNext(buildClassicalTx(t, app, ctx, []sdk.Msg{approve}, []classicalSigner{guardian}, true))
	require.True(t, types.IsTxSigner(direct, guardian.acc.GetAddress()))

	exec := authz.NewMsgExec(grantee.acc.GetAddress(), []sdk.Msg{approve})
	viaAuthz := signersSeenByNext(buildClassicalTx(t, app, ctx, []sdk.Msg{&exec}, []classicalSigner{grantee}, true))
	require.True(t, types.IsTxSigner(viaAuthz, grantee.acc.GetAddress()))
	require.False(t, types.IsTxSigner(viaAuthz, guardian.acc.GetAddress()))
}

func TestClassicalPolicyAuthzGrantee(t *testing.T) {
	app, ctx := classicalCtx(t)
	setPolicy(t, app, ctx, modeAllowed, modeFrozen)

	granter := newMLDSASigner(t, app, ctx)
	recipient := xionapp.RandomAccAddress()
	inner := []sdk.Msg{send(granter.acc.GetAddress(), recipient)}

	t.Run("secp256k1 grantee is rejected even for a post-quantum granter", func(t *testing.T) {
		grantee := newSecpSigner(t, app, ctx)
		exec := authz.NewMsgExec(grantee.acc.GetAddress(), inner)
		tx := buildClassicalTx(t, app, ctx, []sdk.Msg{&exec}, []classicalSigner{grantee}, true)
		_, err := runBeforeTx(app, ctx, tx, false)
		require.ErrorIs(t, err, types.ErrClassicalSignatureRejected)
	})

	t.Run("ML-DSA-65 grantee passes", func(t *testing.T) {
		grantee := newMLDSASigner(t, app, ctx)
		exec := authz.NewMsgExec(grantee.acc.GetAddress(), inner)
		tx := buildClassicalTx(t, app, ctx, []sdk.Msg{&exec}, []classicalSigner{grantee}, true)
		called, err := runBeforeTx(app, ctx, tx, false)
		require.NoError(t, err)
		require.True(t, called)
	})
}

func TestClassicalPolicySmartFrozen(t *testing.T) {
	app, ctx := classicalCtx(t)
	setPolicy(t, app, ctx, modeFrozen, modeAllowed)
	recipient := xionapp.RandomAccAddress()
	cred := func(id byte) []byte {
		c := make([]byte, 65)
		c[0] = id
		return c
	}
	smartTx := func(s classicalSigner) sdk.Tx {
		return buildClassicalTx(t, app, ctx, []sdk.Msg{send(s.acc.GetAddress(), recipient)}, []classicalSigner{s}, false)
	}

	t.Run("no contract state fails closed", func(t *testing.T) {
		s := newSmartSigner(app, ctx, cred(0))
		_, err := runBeforeTx(app, ctx, smartTx(s), false)
		require.ErrorIs(t, err, types.ErrClassicalSignatureRejected)
	})

	t.Run("empty credential in simulation is not classified", func(t *testing.T) {
		s := newSmartSigner(app, ctx, nil)
		require.NoError(t, makeBeforeTxDecorator(app).CheckClassicalPolicy(ctx, smartTx(s), true))
		require.ErrorIs(t, makeBeforeTxDecorator(app).CheckClassicalPolicy(ctx, smartTx(s), false), types.ErrClassicalSignatureRejected)
	})

	t.Run("each classical authenticator kind is rejected", func(t *testing.T) {
		for _, raw := range []string{
			`{"Secp256K1":{"pubkey":"AA=="}}`,
			`{"Ed25519":{"pubkey":"AA=="}}`,
			`{"EthWallet":{"address":"0x00"}}`,
			`{"Secp256R1":{"pubkey":"AA=="}}`,
			`{"Passkey":{"url":"https://x","passkey":"AA=="}}`,
			`{"ZKEmail":{"email_salt":"1"}}`,
			`{"Jwt":{"aud":"unknown-aud","sub":"u"}}`,
			`{"SomethingNew":{}}`,
		} {
			s := newSmartSigner(app, ctx, cred(3))
			setAuthenticator(app, ctx, s.acc.GetAddress(), 3, raw)
			require.ErrorIs(t, makeBeforeTxDecorator(app).CheckClassicalPolicy(ctx, smartTx(s), false), types.ErrClassicalSignatureRejected, raw)
		}
	})

	t.Run("the credential's first byte selects the authenticator", func(t *testing.T) {
		s := newSmartSigner(app, ctx, cred(1))
		setAuthenticator(app, ctx, s.acc.GetAddress(), 0, `{"Secp256K1":{"pubkey":"AA=="}}`)
		setAuthenticator(app, ctx, s.acc.GetAddress(), 1, `{"MlDsa65":{"pubkey":"AA=="}}`)
		require.NoError(t, makeBeforeTxDecorator(app).CheckClassicalPolicy(ctx, smartTx(s), false))

		s.cred = cred(0)
		require.ErrorIs(t, makeBeforeTxDecorator(app).CheckClassicalPolicy(ctx, smartTx(s), false), types.ErrClassicalSignatureRejected)
	})

	t.Run("JWT passes only with an ML-DSA-65 audience", func(t *testing.T) {
		admin := xionapp.RandomAccAddress().String()
		akp := akpAudienceKeyJSON(t)
		require.NoError(t, jwktypes.ValidateAudienceKey(akp))
		app.JwkKeeper.SetAudience(ctx, jwktypes.Audience{Aud: "pq-aud", Key: akp, Admin: admin})

		s := newSmartSigner(app, ctx, cred(0))
		setAuthenticator(app, ctx, s.acc.GetAddress(), 0, `{"Jwt":{"aud":"pq-aud","sub":"u"}}`)
		require.NoError(t, makeBeforeTxDecorator(app).CheckClassicalPolicy(ctx, smartTx(s), false))
	})

	t.Run("secp256k1 base signer passes while base accounts are allowed", func(t *testing.T) {
		secp := newSecpSigner(t, app, ctx)
		tx := buildClassicalTx(t, app, ctx, []sdk.Msg{send(secp.acc.GetAddress(), recipient)}, []classicalSigner{secp}, true)
		called, err := runBeforeTx(app, ctx, tx, false)
		require.NoError(t, err)
		require.True(t, called)
	})
}

func TestClassicalPolicySmartAllowedBaseFrozen(t *testing.T) {
	app, ctx := classicalCtx(t)
	setPolicy(t, app, ctx, modeAllowed, modeFrozen)

	cred := make([]byte, 65)
	s := newSmartSigner(app, ctx, cred)
	tx := buildClassicalTx(t, app, ctx, []sdk.Msg{send(s.acc.GetAddress(), xionapp.RandomAccAddress())}, []classicalSigner{s}, false)

	require.NoError(t, makeBeforeTxDecorator(app).CheckClassicalPolicy(ctx, tx, false))
	// The tx still fails later (there is no contract to call), but not here.
	_, err := runBeforeTx(app, ctx, tx, false)
	require.Error(t, err)
	require.NotErrorIs(t, err, types.ErrClassicalSignatureRejected)
}

func TestClassicalPolicyRejectsMismatchedSignatureCount(t *testing.T) {
	app, ctx := classicalCtx(t)
	setPolicy(t, app, ctx, modeFrozen, modeFrozen)

	a := newMLDSASigner(t, app, ctx)
	b := newMLDSASigner(t, app, ctx)
	recipient := xionapp.RandomAccAddress()
	tx := buildClassicalTx(t, app, ctx, []sdk.Msg{send(a.acc.GetAddress(), recipient), send(b.acc.GetAddress(), recipient)}, []classicalSigner{a}, false)
	require.Error(t, makeBeforeTxDecorator(app).CheckClassicalPolicy(ctx, tx, false))
}

func akpAudienceKeyJSON(t *testing.T) string {
	t.Helper()
	sk, err := mldsa65.GenPrivKey()
	require.NoError(t, err)
	return `{"kty":"AKP","alg":"ML-DSA-65","pub":"` + base64.RawURLEncoding.EncodeToString(sk.PubKey().Bytes()) + `"}`
}
