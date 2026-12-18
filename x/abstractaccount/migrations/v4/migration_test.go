package v4_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	xionapp "github.com/burnt-labs/xion/app"
	v4 "github.com/burnt-labs/xion/x/abstractaccount/migrations/v4"
	"github.com/burnt-labs/xion/x/abstractaccount/types"
)

func TestMigrateStoreWritesAllowedPolicyAndEmptyGuardianSet(t *testing.T) {
	app := xionapp.Setup(t)
	ctx := app.NewContext(false)
	key := app.GetKey(types.StoreKey)
	store := ctx.KVStore(key)

	// A pre-v4 store has neither key.
	store.Delete(types.KeyClassicalPolicy)
	store.Delete(types.KeyGuardianSet)
	require.False(t, store.Has(types.KeyClassicalPolicy))

	require.NoError(t, v4.MigrateStore(ctx, key, app.AppCodec()))

	require.True(t, store.Has(types.KeyClassicalPolicy))
	require.True(t, store.Has(types.KeyGuardianSet))
	require.Equal(t, types.ClassicalPolicy{
		SmartAccounts: types.CLASSICAL_MODE_ALLOWED,
		BaseAccounts:  types.CLASSICAL_MODE_ALLOWED,
	}, app.AbstractAccountKeeper.GetClassicalPolicy(ctx))
	require.Equal(t, types.EmptyGuardianSet(), app.AbstractAccountKeeper.GetGuardianSet(ctx))

	// Running it again changes nothing.
	require.NoError(t, app.AbstractAccountKeeper.Migrator().Migrate3to4(ctx))
	require.Equal(t, types.DefaultClassicalPolicy(), app.AbstractAccountKeeper.GetClassicalPolicy(ctx))
}

func TestMigrateStoreKeepsExistingState(t *testing.T) {
	app := xionapp.Setup(t)
	ctx := app.NewContext(false)
	k := app.AbstractAccountKeeper

	frozen := types.ClassicalPolicy{SmartAccounts: types.CLASSICAL_MODE_FROZEN, BaseAccounts: types.CLASSICAL_MODE_FROZEN}
	require.NoError(t, k.SetClassicalPolicy(ctx, frozen))
	set := types.GuardianSet{Guardians: []string{xionapp.RandomAccAddress().String()}, Threshold: 1, ApprovalTtl: 3600_000_000_000}
	require.NoError(t, k.SetGuardianSet(ctx, set))

	require.NoError(t, k.Migrator().Migrate3to4(ctx))
	require.NoError(t, k.Migrator().Migrate3to4(ctx))

	require.Equal(t, frozen, k.GetClassicalPolicy(ctx))
	require.Equal(t, set, k.GetGuardianSet(ctx))
}
