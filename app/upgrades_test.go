package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"
	"github.com/stretchr/testify/require"

	dbm "github.com/cosmos/cosmos-db"

	"cosmossdk.io/log/v2"
	upgradetypes "github.com/cosmos/cosmos-sdk/x/upgrade/types"

	"github.com/cosmos/cosmos-sdk/client/flags"
	"github.com/cosmos/cosmos-sdk/server"
	"github.com/cosmos/cosmos-sdk/store/v2/prefix"
	simtestutil "github.com/cosmos/cosmos-sdk/testutil/sims"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"

	"github.com/burnt-labs/xion/x/abstractaccount/authenticator"
	aakeeper "github.com/burnt-labs/xion/x/abstractaccount/keeper"
	aatypes "github.com/burnt-labs/xion/x/abstractaccount/types"
)

// panicMessage runs fn and returns the message of the panic it raised, failing
// the test when fn returns normally.
func panicMessage(t *testing.T, fn func()) string {
	t.Helper()
	var message string
	func() {
		defer func() {
			recovered := recover()
			require.NotNil(t, recovered, "expected a panic")
			message = fmt.Sprint(recovered)
		}()
		fn()
	}()
	return message
}

func writeUpgradeInfo(t *testing.T, home, contents string) {
	t.Helper()
	dataDir := filepath.Join(home, "data")
	require.NoError(t, os.MkdirAll(dataDir, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(dataDir, upgradetypes.UpgradeInfoFilename), []byte(contents), 0o600))
}

// The upgrade info file is read while the app is being built, which is the
// only time a store loader can still be installed.
func TestRegisterUpgradeHandlersUpgradeInfoOnDisk(t *testing.T) {
	pendingUpgrade := fmt.Sprintf(`{"name":%q,"height":100}`, UpgradeName)

	t.Run("unreadable upgrade info aborts startup", func(t *testing.T) {
		home := t.TempDir()
		writeUpgradeInfo(t, home, "{not json")

		message := panicMessage(t, func() {
			NewWasmApp(log.NewNopLogger(), dbm.NewMemDB(), true, simtestutil.AppOptionsMap{flags.FlagHome: home}, nil)
		})
		require.Contains(t, message, "failed to read upgrade info from disk")
	})

	t.Run("pending upgrade installs the store loader", func(t *testing.T) {
		home := t.TempDir()
		writeUpgradeInfo(t, home, pendingUpgrade)

		gapp := NewWasmApp(log.NewNopLogger(), dbm.NewMemDB(), true, simtestutil.AppOptionsMap{flags.FlagHome: home}, nil)
		require.True(t, gapp.UpgradeKeeper.HasHandler(UpgradeName))
		require.False(t, gapp.UpgradeKeeper.IsSkipHeight(100))
	})

	t.Run("skipped height leaves the default store loader", func(t *testing.T) {
		home := t.TempDir()
		writeUpgradeInfo(t, home, pendingUpgrade)
		opts := simtestutil.AppOptionsMap{
			flags.FlagHome:                home,
			server.FlagUnsafeSkipUpgrades: []int{100},
		}

		gapp := NewWasmApp(log.NewNopLogger(), dbm.NewMemDB(), true, opts, nil)
		require.True(t, gapp.UpgradeKeeper.HasHandler(UpgradeName))
		require.True(t, gapp.UpgradeKeeper.IsSkipHeight(100))
	})
}

func TestNextUpgradeHandlerMigrationFailure(t *testing.T) {
	gapp := Setup(t)
	ctx := gapp.NewContext(false)

	// Module versions start at 1; a zero version has no migration to run and
	// the handler must not pretend the upgrade succeeded.
	fromVM := gapp.ModuleManager.GetVersionMap()
	fromVM[banktypes.ModuleName] = 0

	message := panicMessage(t, func() {
		_, _ = gapp.NextUpgradeHandler(ctx, upgradetypes.Plan{Name: UpgradeName, Height: 100}, fromVM)
	})
	require.Contains(t, message, "failed to run migrations")
}

type unavailableParams struct{}

func (unavailableParams) Has(context.Context) (bool, error) {
	return true, errors.New("params store unavailable")
}

func TestIsModuleInitializedTreatsLookupFailureAsUninitialized(t *testing.T) {
	require.False(t, new(WasmApp).isModuleInitialized(context.Background(), unavailableParams{}))
}

// TestNextUpgradeHandlerStartsTheAuthenticatorIndexSweep runs the upgrade on
// a chain whose abstract accounts predate the authenticator index: the
// handler starts the sweep at the upgrade height, and the module's end
// blocks then index every existing account.
func TestNextUpgradeHandlerStartsTheAuthenticatorIndexSweep(t *testing.T) {
	gapp := Setup(t)
	const upgradeHeight = 100
	ctx := gapp.NewContext(false).WithBlockHeight(upgradeHeight)

	raw := `{"Jwt":{"aud":"upgrade","sub":"existing"}}`
	account := RandomAccAddress()
	base := gapp.AccountKeeper.NewAccount(ctx, authtypes.NewBaseAccountWithAddress(account))
	gapp.AccountKeeper.SetAccount(ctx, aatypes.NewAbstractAccountFromAccount(base))
	prefix.NewStore(ctx.KVStore(gapp.GetKey(wasmtypes.StoreKey)), wasmtypes.GetContractStorePrefix(account)).
		Set(aakeeper.ContractAuthenticatorKey(2), []byte(raw))
	// A chain before this release has no index state.
	ctx.KVStore(gapp.GetKey(aatypes.StoreKey)).Delete(aatypes.KeyAuthenticatorIndexState)

	_, err := gapp.NextUpgradeHandler(ctx, upgradetypes.Plan{Name: UpgradeName, Height: upgradeHeight}, gapp.ModuleManager.GetVersionMap())
	require.NoError(t, err)

	k := gapp.AbstractAccountKeeper
	state := k.GetAuthenticatorIndexState(ctx)
	require.Equal(t, aatypes.AuthenticatorIndexState_STATUS_RUNNING, state.Status)
	require.Empty(t, state.Cursor)
	require.Zero(t, state.Visited)
	require.Equal(t, int64(upgradeHeight), state.StartedHeight)

	ref, err := authenticator.LookupRefKey([]byte(raw))
	require.NoError(t, err)
	require.False(t, k.HasAuthenticatorIndexEntry(ctx, ref, account, 2))

	_, err = gapp.ModuleManager.EndBlock(ctx)
	require.NoError(t, err)
	require.Equal(t, aatypes.AuthenticatorIndexState_STATUS_COMPLETE, k.GetAuthenticatorIndexState(ctx).Status)
	require.True(t, k.HasAuthenticatorIndexEntry(ctx, ref, account, 2))
}
