package keeper_test

import (
	"bytes"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authkeeper "github.com/cosmos/cosmos-sdk/x/auth/keeper"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"

	xionapp "github.com/burnt-labs/xion/app"
	"github.com/burnt-labs/xion/x/abstractaccount/keeper"
	"github.com/burnt-labs/xion/x/abstractaccount/types"
)

// runBackfillToCompletion runs the sweep in batches of maxVisits until it
// completes, checking each batch's progress, and returns the batch count.
func runBackfillToCompletion(t *testing.T, k keeper.Keeper, ctx sdk.Context, maxVisits int) int {
	t.Helper()
	batches := 0
	for k.GetAuthenticatorIndexState(ctx).Status == types.AuthenticatorIndexState_STATUS_RUNNING {
		before := k.GetAuthenticatorIndexState(ctx)
		require.NoError(t, k.RunAuthenticatorIndexBackfill(ctx, maxVisits))
		after := k.GetAuthenticatorIndexState(ctx)
		require.LessOrEqual(t, after.Visited-before.Visited, uint64(maxVisits))
		batches++
		require.Less(t, batches, 10_000, "the sweep does not end")
	}
	return batches
}

// countAccounts counts the x/auth accounts, decodable or not.
func countAccounts(t *testing.T, app *xionapp.WasmApp, ctx sdk.Context) uint64 {
	t.Helper()
	iter, err := app.AccountKeeper.Accounts.Iterate(ctx, nil)
	require.NoError(t, err)
	defer iter.Close()
	var n uint64
	for ; iter.Valid(); iter.Next() {
		n++
	}
	return n
}

// newUnindexedAbstractAccount stores an AbstractAccount whose contract holds
// the given authenticators, without writing any index entry.
func newUnindexedAbstractAccount(app *xionapp.WasmApp, ctx sdk.Context, authenticators map[uint8]string) sdk.AccAddress {
	address := xionapp.RandomAccAddress()
	base := app.AccountKeeper.NewAccount(ctx, authtypes.NewBaseAccountWithAddress(address))
	app.AccountKeeper.SetAccount(ctx, types.NewAbstractAccountFromAccount(base))
	for id, raw := range authenticators {
		setContractAuthenticator(app, ctx, address, id, raw)
	}
	return address
}

func TestBackfillIndexesExistingAccounts(t *testing.T) {
	app := xionapp.Setup(t)
	ctx := app.NewContext(false)
	k := app.AbstractAccountKeeper
	require.Equal(t, types.AuthenticatorIndexState_STATUS_COMPLETE, k.GetAuthenticatorIndexState(ctx).Status,
		"the genesis sweep completes in the first block")

	type account struct {
		address        sdk.AccAddress
		authenticators map[uint8]string
	}
	var accounts []account
	for i := range 25 {
		authenticators := map[uint8]string{
			0: fmt.Sprintf(`{"Jwt":{"aud":"backfill","sub":"user-%d"}}`, i),
			3: fmt.Sprintf(`{"EthWallet":{"address":"0x%040x"}}`, i+1),
		}
		accounts = append(accounts, account{newUnindexedAbstractAccount(app, ctx, authenticators), authenticators})
		// Plain accounts in between are visited and skipped.
		app.AccountKeeper.SetAccount(ctx, app.AccountKeeper.NewAccountWithAddress(ctx, xionapp.RandomAccAddress()))
	}
	// An unparseable entry does not stop the sweep, and the account's other
	// authenticator is still indexed.
	partial := newUnindexedAbstractAccount(app, ctx, map[uint8]string{
		0: `{"Secp256K1":{"pubkey":"AQI"}}`,
		1: `{"Jwt":{"aud":"backfill","sub":"partial"}}`,
	})
	// Contract state the reader refuses skips the account.
	unreadable := newUnindexedAbstractAccount(app, ctx, map[uint8]string{0: ""})
	// An account indexed before the sweep whose contract changed since: the
	// sweep replaces its stale entry and drops a malformed one.
	before := `{"Jwt":{"aud":"backfill","sub":"before"}}`
	after := `{"Jwt":{"aud":"backfill","sub":"after"}}`
	changed := newUnindexedAbstractAccount(app, ctx, map[uint8]string{7: before})
	require.NoError(t, k.ReconcileAccountIndex(ctx, changed))
	setContractAuthenticator(app, ctx, changed, 7, after)
	moduleStore := ctx.KVStore(app.GetKey(types.StoreKey))
	moduleStore.Set(forwardKey(changed, 8), []byte("short"))
	// An account whose stored value does not decode is visited and skipped.
	undecodable := xionapp.RandomAccAddress()
	ctx.KVStore(app.GetKey(authtypes.StoreKey)).Set(append(bytes.Clone(authtypes.AddressStoreKeyPrefix), undecodable...), []byte{0xff, 0x01})
	for _, a := range accounts {
		for _, raw := range a.authenticators {
			require.Empty(t, accountsByAuthenticator(t, k, ctx, raw))
		}
	}

	k.StartAuthenticatorIndexBackfill(ctx)
	state := k.GetAuthenticatorIndexState(ctx)
	require.Equal(t, types.AuthenticatorIndexState_STATUS_RUNNING, state.Status)
	require.Empty(t, state.Cursor)
	require.Zero(t, state.Visited)

	total := countAccounts(t, app, ctx)
	batches := runBackfillToCompletion(t, k, ctx, 10)
	require.Equal(t, int((total+9)/10), batches)

	state = k.GetAuthenticatorIndexState(ctx)
	require.Equal(t, types.AuthenticatorIndexState_STATUS_COMPLETE, state.Status)
	require.Equal(t, total, state.Visited)
	require.Equal(t, uint64(len(accounts)+2), state.IndexedAccounts, "every abstract account but the unreadable one")
	require.Equal(t, ctx.BlockHeight(), state.CompletedHeight)

	for _, a := range accounts {
		for id, raw := range a.authenticators {
			require.Equal(t, []types.AccountAuthenticatorRef{ref(a.address, uint32(id))}, accountsByAuthenticator(t, k, ctx, raw))
		}
	}
	require.Equal(t, []types.AccountAuthenticatorRef{ref(partial, 1)}, accountsByAuthenticator(t, k, ctx, `{"Jwt":{"aud":"backfill","sub":"partial"}}`))
	require.Empty(t, indexEntriesOf(t, app, ctx, unreadable))
	require.Empty(t, accountsByAuthenticator(t, k, ctx, before))
	require.Equal(t, []types.AccountAuthenticatorRef{ref(changed, 7)}, accountsByAuthenticator(t, k, ctx, after))
	require.False(t, moduleStore.Has(forwardKey(changed, 8)))

	// A completed sweep does nothing more.
	require.NoError(t, k.RunAuthenticatorIndexBackfill(ctx, 10))
	require.Equal(t, state, k.GetAuthenticatorIndexState(ctx))
}

// A sweep reads the same amount whatever other state the contracts hold. The
// gas meter charges every key read.
func TestBackfillReadsDoNotGrowWithOtherContractState(t *testing.T) {
	app := xionapp.Setup(t)
	ctx := app.NewContext(false)
	k := app.AbstractAccountKeeper
	raw := `{"Jwt":{"aud":"backfill","sub":"bounded"}}`
	account := newUnindexedAbstractAccount(app, ctx, map[uint8]string{0: raw})

	sweep := func() storetypes.Gas {
		// Each sweep runs on its own branch, so both do the same writes.
		ctx, _ := ctx.CacheContext()
		ctx = ctx.WithGasMeter(storetypes.NewInfiniteGasMeter())
		k.StartAuthenticatorIndexBackfill(ctx)
		require.NoError(t, k.RunAuthenticatorIndexBackfill(ctx, types.IndexBackfillVisitsPerBlock))
		gas := ctx.GasMeter().GasConsumed()
		require.Equal(t, types.AuthenticatorIndexState_STATUS_COMPLETE, k.GetAuthenticatorIndexState(ctx).Status)
		require.Equal(t, []types.AccountAuthenticatorRef{ref(account, 0)}, accountsByAuthenticator(t, k, ctx, raw))
		return gas
	}
	before := sweep()
	setOtherContractState(app, ctx, account, 20_000)
	require.Equal(t, before, sweep())
}

// indexEntriesOf returns the forward entries of one account.
func indexEntriesOf(t *testing.T, app *xionapp.WasmApp, ctx sdk.Context, account sdk.AccAddress) [][]byte {
	t.Helper()
	var keys [][]byte
	prefix := forwardKey(account, 0)
	iter := storetypes.KVStorePrefixIterator(ctx.KVStore(app.GetKey(types.StoreKey)), prefix[:len(prefix)-1])
	defer iter.Close()
	for ; iter.Valid(); iter.Next() {
		keys = append(keys, iter.Key())
	}
	return keys
}

func TestBackfillDoesNothingUnlessRunning(t *testing.T) {
	app := xionapp.Setup(t)
	ctx := app.NewContext(false)
	k := app.AbstractAccountKeeper
	store := ctx.KVStore(app.GetKey(types.StoreKey))

	store.Delete(types.KeyAuthenticatorIndexState)
	require.Equal(t, types.AuthenticatorIndexState{}, k.GetAuthenticatorIndexState(ctx))
	require.NoError(t, k.RunAuthenticatorIndexBackfill(ctx, 10))
	require.False(t, store.Has(types.KeyAuthenticatorIndexState), "an unstarted sweep stays unstarted")

	k.StartAuthenticatorIndexBackfill(ctx)
	require.NoError(t, k.RunAuthenticatorIndexBackfill(ctx, 0))
	require.Zero(t, k.GetAuthenticatorIndexState(ctx).Visited)
}

func TestBackfillReportsAnUnreadableState(t *testing.T) {
	app := xionapp.Setup(t)
	ctx := app.NewContext(false)
	k := app.AbstractAccountKeeper
	ctx.KVStore(app.GetKey(types.StoreKey)).Set(types.KeyAuthenticatorIndexState, []byte{0xff, 0xff})

	require.ErrorIs(t, k.RunAuthenticatorIndexBackfill(ctx, 10), types.ErrAuthenticatorState)
	require.Equal(t, types.AuthenticatorIndexState{}, k.GetAuthenticatorIndexState(ctx))
}

// wrappedAccountKeeper is an account keeper that is not the SDK's concrete type.
type wrappedAccountKeeper struct {
	authkeeper.AccountKeeperI
}

func TestBackfillNeedsTheAccountCollection(t *testing.T) {
	app := xionapp.Setup(t)
	ctx := app.NewContext(false)
	k := keeper.NewKeeper(app.AppCodec(), app.GetKey(types.StoreKey), app.GetTKey(types.TransientStoreKey),
		wrappedAccountKeeper{app.AccountKeeper}, app.AbstractAccountKeeper.ContractKeeper(), &app.WasmKeeper, "authority", app.JwkKeeper)

	k.StartAuthenticatorIndexBackfill(ctx)
	require.ErrorIs(t, k.RunAuthenticatorIndexBackfill(ctx, 10), types.ErrIndexUnavailable)

	// So does a pointer to the SDK's keeper.
	ptr := app.AccountKeeper
	k = keeper.NewKeeper(app.AppCodec(), app.GetKey(types.StoreKey), app.GetTKey(types.TransientStoreKey),
		&ptr, app.AbstractAccountKeeper.ContractKeeper(), &app.WasmKeeper, "authority", app.JwkKeeper)
	require.NoError(t, k.RunAuthenticatorIndexBackfill(ctx, 1000))
	require.Equal(t, types.AuthenticatorIndexState_STATUS_COMPLETE, k.GetAuthenticatorIndexState(ctx).Status)
}

func TestReconcileIsolatedSkipsAnAccountThatPanics(t *testing.T) {
	app := xionapp.Setup(t)
	ctx := app.NewContext(false)
	k := app.AbstractAccountKeeper
	address := newUnindexedAbstractAccount(app, ctx, map[uint8]string{0: `{"Jwt":{"aud":"isolated","sub":"x"}}`})

	require.False(t, k.ReconcileIsolated(ctx.WithGasMeter(storetypes.NewGasMeter(1)), address))
	require.Empty(t, indexEntriesOf(t, app, ctx, address))

	require.True(t, k.ReconcileIsolated(ctx, address))
	require.Len(t, indexEntriesOf(t, app, ctx, address), 1)
}
