package abstractaccount_test

import (
	"math"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/cosmos/cosmos-sdk/crypto/keys/mldsa65"
	"github.com/cosmos/cosmos-sdk/crypto/keys/multisig"
	cryptotypes "github.com/cosmos/cosmos-sdk/crypto/types"
	multisigtypes "github.com/cosmos/cosmos-sdk/crypto/types/multisig"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/tx/signing"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"

	"github.com/burnt-labs/xion/x/abstractaccount"
	"github.com/burnt-labs/xion/x/abstractaccount/types"
)

func TestSigGasForRegisteredKeys(t *testing.T) {
	params := authtypes.DefaultParams()
	require.Equal(t, uint64(750), params.SigVerifyCostMlDsa65)
	priv, err := mldsa65.GenPrivKey()
	require.NoError(t, err)
	key65 := types.AccountKey{Scheme: types.KEY_SCHEME_ML_DSA_65, Key: priv.PubKey().Bytes()}
	key87 := types.AccountKey{Scheme: types.KEY_SCHEME_ML_DSA_87, Key: make([]byte, 2592)}

	gas := func(data signing.SignatureData, threshold uint32, keys ...types.AccountKey) uint64 {
		meter := storetypes.NewInfiniteGasMeter()
		pk := types.AccountKeys{Threshold: threshold, Keys: keys}.PubKey()
		require.NoError(t, abstractaccount.SigVerificationGasConsumer(meter, signing.SignatureV2{PubKey: pk, Data: data}, params))
		return meter.GasConsumed()
	}
	multi := func(set ...int) *signing.MultiSignatureData {
		data := multisigtypes.NewMultisig(3)
		for _, i := range set {
			data.BitArray.SetIndex(i, true)
			data.Signatures = append(data.Signatures, &signing.SingleSignatureData{})
		}
		return data
	}

	require.Equal(t, uint64(750), gas(nil, 1, key65))
	require.Equal(t, uint64(1200), gas(nil, 1, key87))
	require.Equal(t, uint64(1500), gas(multi(0, 2), 2, key65, key65, key65))
	require.Equal(t, uint64(1950), gas(multi(0, 1), 2, key65, key87, key65), "each signer pays for its own scheme")
	require.Equal(t, uint64(1500), gas(multi(0, 2), 2, key65, key87, key65))
	require.Equal(t, uint64(2700), gas(multi(0, 1, 2), 2, key65, key87, key65))

	require.Error(t, abstractaccount.SigVerificationGasConsumer(storetypes.NewInfiniteGasMeter(), signing.SignatureV2{
		PubKey: types.AccountKeys{Threshold: 1, Keys: []types.AccountKey{key65, key87}}.PubKey(),
		Data:   &signing.SingleSignatureData{},
	}, params))
}

// TestRecheckFlagSurvivesVerification checks that verifying registered keys on
// recheck does not hide the recheck from the decorators that follow.
func TestRecheckFlagSurvivesVerification(t *testing.T) {
	app, ctx := classicalCtx(t)
	user := newSecpSigner(t, app, ctx)
	priv, err := mldsa65.GenPrivKey()
	require.NoError(t, err)
	require.NoError(t, app.AbstractAccountKeeper.SetAccountKeys(ctx, types.AccountKeys{
		Address: user.acc.GetAddress().String(), Threshold: 1,
		Keys: []types.AccountKey{{Scheme: types.KEY_SCHEME_ML_DSA_65, Key: priv.PubKey().Bytes()}},
	}))
	user.priv = &priv
	tx := buildClassicalTx(t, app, ctx, []sdk.Msg{send(user.acc.GetAddress(), user.acc.GetAddress())}, []classicalSigner{user}, true)

	for _, recheck := range []bool{true, false} {
		called := false
		out, err := makeBeforeTxDecorator(app).AnteHandle(ctx.WithIsCheckTx(true).WithIsReCheckTx(recheck), tx, false,
			func(ctx sdk.Context, _ sdk.Tx, _ bool) (sdk.Context, error) {
				called = true
				require.Equal(t, recheck, ctx.IsReCheckTx())
				require.True(t, ctx.IsCheckTx())
				return ctx, nil
			})
		require.NoError(t, err)
		require.True(t, called)
		require.Equal(t, recheck, out.IsReCheckTx())
	}
}

// TestAccountKeysView checks that the view swaps the public key only for the
// signers that use registered keys, and never lets the swapped account be
// stored.
func TestAccountKeysView(t *testing.T) {
	app, ctx := classicalCtx(t)
	user, other := newSecpSigner(t, app, ctx).acc, newSecpSigner(t, app, ctx).acc
	registered := types.AccountKeys{Threshold: 1, Keys: []types.AccountKey{{Scheme: types.KEY_SCHEME_ML_DSA_87, Key: make([]byte, 2592)}}}.PubKey()
	view := abstractaccount.WithAccountKeys(app.AccountKeeper, map[string]cryptotypes.PubKey{string(user.GetAddress()): registered})

	seen := view.GetAccount(ctx, user.GetAddress())
	require.Equal(t, registered, seen.GetPubKey())
	require.Equal(t, user.GetAccountNumber(), seen.GetAccountNumber())
	require.Equal(t, other.GetPubKey(), view.GetAccount(ctx, other.GetAddress()).GetPubKey())
	require.Nil(t, view.GetAccount(ctx, sdk.AccAddress("no_such_account_____")))

	require.Panics(t, func() { view.SetAccount(ctx, seen) })
	require.Equal(t, user.GetPubKey(), app.AccountKeeper.GetAccount(ctx, user.GetAddress()).GetPubKey())
}

// Only accounts with registered keys are verified again on recheck. A bad
// signature shows whether it was: the SDK does not look at it on recheck.
func TestRecheckLeavesOtherAccountsToTheSDK(t *testing.T) {
	app, ctx := classicalCtx(t)
	wrong, err := mldsa65.GenPrivKey()
	require.NoError(t, err)
	for name, user := range map[string]classicalSigner{"secp256k1": newSecpSigner(t, app, ctx), "own ML-DSA-65 key": newMLDSASigner(t, app, ctx)} {
		t.Run(name, func(t *testing.T) {
			user.priv = &wrong
			tx := buildClassicalTx(t, app, ctx, []sdk.Msg{send(user.acc.GetAddress(), user.acc.GetAddress())}, []classicalSigner{user}, true)
			next := func(ctx sdk.Context, _ sdk.Tx, _ bool) (sdk.Context, error) { return ctx, nil }
			_, err := makeBeforeTxDecorator(app).AnteHandle(ctx.WithIsCheckTx(true), tx, false, next)
			require.Error(t, err, "the signature is bad")
			_, err = makeBeforeTxDecorator(app).AnteHandle(ctx.WithIsCheckTx(true).WithIsReCheckTx(true), tx, false, next)
			require.NoError(t, err)
		})
	}
}

func TestSigGasCorners(t *testing.T) {
	// A price that five does not divide.
	params := authtypes.DefaultParams()
	params.SigVerifyCostMlDsa65 = 752
	key87 := types.AccountKeys{Threshold: 1, Keys: []types.AccountKey{{Scheme: types.KEY_SCHEME_ML_DSA_87, Key: make([]byte, 2592)}}}.PubKey()
	meter := storetypes.NewInfiniteGasMeter()
	require.NoError(t, abstractaccount.SigVerificationGasConsumer(meter, signing.SignatureV2{PubKey: key87}, params))
	require.Equal(t, uint64(752+150*3), meter.GasConsumed())

	// An account's own nested multisig keeps the SDK's pricing.
	app, ctx := classicalCtx(t)
	inner := multisig.NewLegacyAminoPubKey(1, []cryptotypes.PubKey{newSecpSigner(t, app, ctx).acc.GetPubKey()})
	outer := multisig.NewLegacyAminoPubKey(1, []cryptotypes.PubKey{inner})
	wrap := func(d signing.SignatureData) *signing.MultiSignatureData {
		m := multisigtypes.NewMultisig(1)
		m.BitArray.SetIndex(0, true)
		m.Signatures = []signing.SignatureData{d}
		return m
	}
	meter = storetypes.NewInfiniteGasMeter()
	require.NoError(t, abstractaccount.SigVerificationGasConsumer(meter, signing.SignatureV2{PubKey: outer, Data: wrap(wrap(&signing.SingleSignatureData{}))}, params))
	require.Equal(t, params.SigVerifyCostSecp256k1, meter.GasConsumed())

	// A nil consumer means the module's own, which knows ML-DSA-87.
	user := newSecpSigner(t, app, ctx)
	tx := buildClassicalTx(t, app, ctx, []sdk.Msg{send(user.acc.GetAddress(), user.acc.GetAddress())}, []classicalSigner{user}, false)
	require.NoError(t, user.acc.SetPubKey(&types.NilPubKey{}))
	app.AccountKeeper.SetAccount(ctx, user.acc)
	_, err := abstractaccount.NewSigGasConsumeDecorator(app.AbstractAccountKeeper, app.AccountKeeper, nil).AnteHandle(ctx, tx, false,
		func(ctx sdk.Context, _ sdk.Tx, _ bool) (sdk.Context, error) { return ctx, nil })
	require.NoError(t, err)
}

// TestMlDsa87GasNeverBelowMlDsa65 covers every sig_verify_cost_mldsa65 that
// x/auth accepts: the ML-DSA-87 price must not wrap around.
func TestMlDsa87GasNeverBelowMlDsa65(t *testing.T) {
	priv, err := mldsa65.GenPrivKey()
	require.NoError(t, err)
	for _, price := range []uint64{1, 750, 11529215046068469759, 11529215046068469760, math.MaxUint64} {
		params := authtypes.DefaultParams()
		params.SigVerifyCostMlDsa65 = price
		require.NoError(t, params.Validate())
		gas := func(sig signing.SignatureV2) uint64 {
			meter := storetypes.NewInfiniteGasMeter()
			require.NoError(t, abstractaccount.SigVerificationGasConsumer(meter, sig, params))
			return meter.GasConsumed()
		}
		require.GreaterOrEqual(t,
			gas(signing.SignatureV2{PubKey: &types.MlDsa87PubKey{Key: make([]byte, 2592)}}),
			gas(signing.SignatureV2{PubKey: priv.PubKey()}), "price %d", price)
	}
}
