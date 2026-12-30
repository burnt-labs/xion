package keeper_test

import (
	"bytes"
	"fmt"
	"strings"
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

// jwtOfSize is a Jwt authenticator whose stored entry is size bytes long.
func jwtOfSize(sub string, size int) string {
	entry := `{"Jwt":{"aud":"sized","sub":"` + sub + `-%s"}}`
	return fmt.Sprintf(entry, strings.Repeat("x", size-len(entry)+len("%s")))
}

// An account whose entries take more than the sweep reads for one account is
// skipped with nothing written, and the accounts around it are indexed.
func TestBackfillSkipsAnAccountOverTheReadLimit(t *testing.T) {
	app := xionapp.Setup(t)
	ctx := app.NewContext(false)
	k := app.AbstractAccountKeeper

	const entrySize = 128 * 1024
	large := map[uint8]string{}
	for id := range 256 {
		large[uint8(id)] = jwtOfSize(fmt.Sprint(id), entrySize)
	}
	oversized := newUnindexedAbstractAccount(app, ctx, large)
	var others []sdk.AccAddress
	for i := range 20 {
		others = append(others, newUnindexedAbstractAccount(app, ctx, map[uint8]string{0: jwtOfSize(fmt.Sprintf("other-%d", i), 200)}))
	}

	k.StartAuthenticatorIndexBackfill(ctx)
	sweepCtx := ctx.WithGasMeter(storetypes.NewInfiniteGasMeter())
	require.NoError(t, k.RunAuthenticatorIndexBackfill(sweepCtx, types.IndexBackfillVisitsPerBlock))
	state := k.GetAuthenticatorIndexState(ctx)
	require.Equal(t, types.AuthenticatorIndexState_STATUS_COMPLETE, state.Status)
	require.Equal(t, countAccounts(t, app, ctx), state.Visited)
	require.Equal(t, uint64(len(others)), state.IndexedAccounts)
	require.Empty(t, indexEntriesOf(t, app, ctx, oversized))
	for _, account := range others {
		require.Len(t, indexEntriesOf(t, app, ctx, account), 1)
	}

	// The read stops within one entry of the limit. 256 entries of this size
	// would take about 100M gas.
	perByte := storetypes.KVGasConfig().ReadCostPerByte
	require.Less(t, sweepCtx.GasMeter().GasConsumed(), types.IndexBackfillAccountReadGas+entrySize*perByte+1_000_000)
}

// The largest set of ML-DSA-65 authenticators an account can hold fits in the
// sweep's limit for one account.
func TestBackfillReadLimitFitsAFullMapOfMLDSA65(t *testing.T) {
	app := xionapp.Setup(t)
	ctx := app.NewContext(false)
	k := app.AbstractAccountKeeper
	// 1,952 key bytes are 2,604 base64 characters.
	const entrySize = 2_604 + 100
	full := map[uint8]string{}
	for id := range 256 {
		full[uint8(id)] = jwtOfSize(fmt.Sprint(id), entrySize)
	}
	account := newUnindexedAbstractAccount(app, ctx, full)
	require.True(t, k.ReconcileIsolated(ctx, account))
	require.Len(t, indexEntriesOf(t, app, ctx, account), 256)
}

// A batch that has used the block's read gas leaves its other accounts to the
// next block. The sweep still visits every account once and indexes them all.
func TestBackfillStopsAtTheBlockReadLimit(t *testing.T) {
	app := xionapp.Setup(t)
	ctx := app.NewContext(false)
	k := app.AbstractAccountKeeper

	// Each account reads about 3M gas, so a block handles seven of them.
	const accountCount = 20
	var accounts []sdk.AccAddress
	for i := range accountCount {
		entries := map[uint8]string{}
		for id := range 10 {
			entries[uint8(id)] = jwtOfSize(fmt.Sprintf("%d-%d", i, id), 100_000)
		}
		accounts = append(accounts, newUnindexedAbstractAccount(app, ctx, entries))
		app.AccountKeeper.SetAccount(ctx, app.AccountKeeper.NewAccountWithAddress(ctx, xionapp.RandomAccAddress()))
	}

	k.StartAuthenticatorIndexBackfill(ctx)
	batches := 0
	for k.GetAuthenticatorIndexState(ctx).Status == types.AuthenticatorIndexState_STATUS_RUNNING {
		before := k.GetAuthenticatorIndexState(ctx)
		blockCtx := ctx.WithGasMeter(storetypes.NewInfiniteGasMeter())
		require.NoError(t, k.RunAuthenticatorIndexBackfill(blockCtx, types.IndexBackfillVisitsPerBlock))
		after := k.GetAuthenticatorIndexState(ctx)
		require.Greater(t, after.Visited, before.Visited)
		require.LessOrEqual(t, after.IndexedAccounts-before.IndexedAccounts, uint64(7))
		// Everything else a batch does is small next to the reads.
		require.Less(t, blockCtx.GasMeter().GasConsumed(),
			storetypes.Gas(types.IndexBackfillBlockReadGas+types.IndexBackfillAccountReadGas+2_000_000))
		batches++
		require.Less(t, batches, 10)
	}
	require.Equal(t, 3, batches)
	state := k.GetAuthenticatorIndexState(ctx)
	require.Equal(t, countAccounts(t, app, ctx), state.Visited)
	require.Equal(t, uint64(accountCount), state.IndexedAccounts)
	for _, account := range accounts {
		require.Len(t, indexEntriesOf(t, app, ctx, account), 10)
	}
}
