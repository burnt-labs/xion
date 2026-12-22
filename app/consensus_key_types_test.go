package app

import (
	"testing"

	"github.com/stretchr/testify/require"

	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"

	"github.com/cosmos/cosmos-sdk/crypto/keys/mldsa65"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	consensustypes "github.com/cosmos/cosmos-sdk/x/consensus/types"
	govtypes "github.com/cosmos/cosmos-sdk/x/gov/types"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"
)

const (
	keyTypeEd25519 = "ed25519"
	keyTypeMlDsa65 = "ml_dsa_65"
)

// updateKeyTypes sends a consensus MsgUpdateParams that changes only the
// validator key types, through the app's message router so the wiring is
// covered too.
func updateKeyTypes(t *testing.T, app *WasmApp, ctx sdk.Context, keyTypes []string) error {
	t.Helper()
	cur, err := app.ConsensusParamsKeeper.ParamsStore.Get(ctx)
	require.NoError(t, err)
	msg := &consensustypes.MsgUpdateParams{
		Authority: authtypes.NewModuleAddress(govtypes.ModuleName).String(),
		Block:     cur.Block,
		Evidence:  cur.Evidence,
		Validator: &cmtproto.ValidatorParams{PubKeyTypes: keyTypes},
		Abci:      cur.Abci,
	}
	handler := app.MsgServiceRouter().Handler(msg)
	require.NotNil(t, handler)
	_, err = handler(ctx, msg)
	return err
}

func requireKeyTypes(t *testing.T, app *WasmApp, ctx sdk.Context, want []string) {
	t.Helper()
	got, err := app.ConsensusParamsKeeper.ParamsStore.Get(ctx)
	require.NoError(t, err)
	require.Equal(t, want, got.Validator.PubKeyTypes)
}

// onlyValidator returns the single genesis validator Setup creates.
func onlyValidator(t *testing.T, app *WasmApp, ctx sdk.Context) (stakingtypes.Validator, sdk.ConsAddress) {
	t.Helper()
	vals, err := app.StakingKeeper.GetAllValidators(ctx)
	require.NoError(t, err)
	require.Len(t, vals, 1)
	bz, err := vals[0].GetConsAddr()
	require.NoError(t, err)
	return vals[0], sdk.ConsAddress(bz)
}

func TestConsensusParamsKeepKeyTypesInUse(t *testing.T) {
	app := Setup(t)
	ctx := app.BaseApp.NewContext(false)
	requireKeyTypes(t, app, ctx, []string{keyTypeEd25519})

	// Adding a type is always allowed.
	require.NoError(t, updateKeyTypes(t, app, ctx, []string{keyTypeEd25519, keyTypeMlDsa65}))
	requireKeyTypes(t, app, ctx, []string{keyTypeEd25519, keyTypeMlDsa65})

	// An update that keeps every type passes, whatever the order.
	require.NoError(t, updateKeyTypes(t, app, ctx, []string{keyTypeMlDsa65, keyTypeEd25519}))
	require.NoError(t, updateKeyTypes(t, app, ctx, []string{keyTypeEd25519, keyTypeMlDsa65}))

	// Removing a type nobody holds is allowed, and so is adding it back.
	require.NoError(t, updateKeyTypes(t, app, ctx, []string{keyTypeEd25519}))
	require.NoError(t, updateKeyTypes(t, app, ctx, []string{keyTypeEd25519, keyTypeMlDsa65}))

	// Dropping ed25519 while the genesis validator holds an ed25519 key is
	// refused, and the params stay as they were.
	err := updateKeyTypes(t, app, ctx, []string{keyTypeMlDsa65})
	require.ErrorContains(t, err, "still uses consensus key type ed25519")
	requireKeyTypes(t, app, ctx, []string{keyTypeEd25519, keyTypeMlDsa65})

	// A jailed validator can unjail and emit a power update, so it still counts.
	_, consAddr := onlyValidator(t, app, ctx)
	require.NoError(t, app.StakingKeeper.Jail(ctx, consAddr))
	err = updateKeyTypes(t, app, ctx, []string{keyTypeMlDsa65})
	require.ErrorContains(t, err, "still uses consensus key type ed25519")
	requireKeyTypes(t, app, ctx, []string{keyTypeEd25519, keyTypeMlDsa65})

	// A tombstoned validator can never rejoin the set, so the drop is allowed.
	require.NoError(t, app.SlashingKeeper.Tombstone(ctx, consAddr))
	require.NoError(t, updateKeyTypes(t, app, ctx, []string{keyTypeMlDsa65}))
	requireKeyTypes(t, app, ctx, []string{keyTypeMlDsa65})
}

func TestConsensusParamsKeepKeyTypeOfPendingRotation(t *testing.T) {
	app := Setup(t)
	ctx := app.BaseApp.NewContext(false)

	require.NoError(t, updateKeyTypes(t, app, ctx, []string{keyTypeEd25519, keyTypeMlDsa65}))
	params, err := app.ConsensusParamsKeeper.ParamsStore.Get(ctx)
	require.NoError(t, err)
	// The rotation handler reads the allowed types from the block's params.
	ctx = ctx.WithConsensusParams(params)

	val, _ := onlyValidator(t, app, ctx)
	valAddr, err := sdk.ValAddressFromBech32(val.GetOperator())
	require.NoError(t, err)
	fee, err := app.StakingKeeper.KeyRotationFee(ctx)
	require.NoError(t, err)
	initAccountWithCoins(app, ctx, sdk.AccAddress(valAddr), sdk.NewCoins(fee))

	priv, err := mldsa65.GenPrivKey()
	require.NoError(t, err)
	rotate, err := stakingtypes.NewMsgRotateConsPubKey(val.GetOperator(), priv.PubKey())
	require.NoError(t, err)
	handler := app.MsgServiceRouter().Handler(rotate)
	require.NotNil(t, handler)
	_, err = handler(ctx, rotate)
	require.NoError(t, err)

	// The validator record keeps its ed25519 key until the apply height, but
	// the ML-DSA key is already queued for CometBFT, so neither type can go.
	pending, err := app.StakingKeeper.PendingConsKeyRotations(ctx)
	require.NoError(t, err)
	require.Contains(t, pending, string(valAddr))
	pk, err := val.ConsPubKey()
	require.NoError(t, err)
	require.Equal(t, keyTypeEd25519, pk.Type())

	err = updateKeyTypes(t, app, ctx, []string{keyTypeEd25519})
	require.ErrorContains(t, err, "still uses consensus key type ml_dsa_65")
	err = updateKeyTypes(t, app, ctx, []string{keyTypeMlDsa65})
	require.ErrorContains(t, err, "still uses consensus key type ed25519")
	requireKeyTypes(t, app, ctx, []string{keyTypeEd25519, keyTypeMlDsa65})
}

func TestConsensusParamsUpdateWithoutValidatorParams(t *testing.T) {
	app := Setup(t)
	ctx := app.BaseApp.NewContext(false)

	cur, err := app.ConsensusParamsKeeper.ParamsStore.Get(ctx)
	require.NoError(t, err)
	msg := &consensustypes.MsgUpdateParams{
		Authority: authtypes.NewModuleAddress(govtypes.ModuleName).String(),
		Block:     cur.Block,
		Evidence:  cur.Evidence,
	}
	// The guard leaves a message without validator params to the keeper,
	// which rejects it.
	_, err = app.MsgServiceRouter().Handler(msg)(ctx, msg)
	require.ErrorContains(t, err, "all parameters must be present")
	requireKeyTypes(t, app, ctx, []string{keyTypeEd25519})
}
