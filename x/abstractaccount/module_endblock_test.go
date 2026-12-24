package abstractaccount_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	authkeeper "github.com/cosmos/cosmos-sdk/x/auth/keeper"

	xionapp "github.com/burnt-labs/xion/app"
	"github.com/burnt-labs/xion/x/abstractaccount"
	"github.com/burnt-labs/xion/x/abstractaccount/keeper"
	"github.com/burnt-labs/xion/x/abstractaccount/types"
)

func TestEndBlockAdvancesTheIndexSweep(t *testing.T) {
	app := xionapp.Setup(t)
	ctx := app.NewContext(false)
	k := app.AbstractAccountKeeper
	module := abstractaccount.NewAppModule(k)
	account := contractWithAuthenticator(app, ctx, postIndexJwt, true)

	require.NoError(t, module.EndBlock(ctx), "a completed sweep is a no-op")
	require.False(t, indexed(t, app, ctx, account))

	k.StartAuthenticatorIndexBackfill(ctx)
	require.NoError(t, module.EndBlock(ctx))
	require.Equal(t, types.AuthenticatorIndexState_STATUS_COMPLETE, k.GetAuthenticatorIndexState(ctx).Status)
	require.True(t, indexed(t, app, ctx, account))
}

func TestEndBlockDiscardsAFailedBatch(t *testing.T) {
	app := xionapp.Setup(t)
	ctx := app.NewContext(false)
	k := app.AbstractAccountKeeper
	module := abstractaccount.NewAppModule(k)
	account := contractWithAuthenticator(app, ctx, postIndexJwt, true)
	k.StartAuthenticatorIndexBackfill(ctx)
	before := k.GetAuthenticatorIndexState(ctx)

	// Running out of gas panics, before the batch (limit 1) or inside it;
	// either way the chain goes on and nothing of the batch is kept.
	for _, limit := range []storetypes.Gas{1, 5_000} {
		limited := ctx.WithGasMeter(storetypes.NewGasMeter(limit))
		require.NoError(t, module.EndBlock(limited))
		if limit > 1 {
			require.Greater(t, limited.GasMeter().GasConsumed(), uint64(2_000), "the batch started")
		}
	}
	require.Equal(t, before, k.GetAuthenticatorIndexState(ctx))
	require.False(t, indexed(t, app, ctx, account))
}

// wrappedAccountKeeper is an account keeper that is not the SDK's concrete type.
type wrappedAccountKeeper struct {
	authkeeper.AccountKeeperI
}

func TestEndBlockLogsASweepError(t *testing.T) {
	app := xionapp.Setup(t)
	ctx := app.NewContext(false)
	k := keeper.NewKeeper(app.AppCodec(), app.GetKey(types.StoreKey), app.GetTKey(types.TransientStoreKey),
		wrappedAccountKeeper{app.AccountKeeper}, app.AbstractAccountKeeper.ContractKeeper(), &app.WasmKeeper, "authority", app.JwkKeeper)
	k.StartAuthenticatorIndexBackfill(ctx)
	before := k.GetAuthenticatorIndexState(ctx)

	require.NoError(t, abstractaccount.NewAppModule(k).EndBlock(ctx))
	require.Equal(t, before, k.GetAuthenticatorIndexState(ctx))
}
