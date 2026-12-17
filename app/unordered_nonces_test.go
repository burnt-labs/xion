package app

import (
	"encoding/binary"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"cosmossdk.io/collections"

	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
)

// nonceSender returns a distinct 20-byte sender for index i.
func nonceSender(i int) []byte {
	sender := make([]byte, 20)
	binary.BigEndian.PutUint64(sender[12:], uint64(i))
	return sender
}

// setUnorderedNonces stores count nonces whose timeouts are spread backwards
// (expired) or forwards (future) from blockTime.
func setUnorderedNonces(t testing.TB, app *WasmApp, ctx sdk.Context, blockTime time.Time, count int, expired bool) {
	t.Helper()
	for i := 0; i < count; i++ {
		offset := time.Duration(i+1) * time.Millisecond
		timeout := blockTime.Add(offset)
		sender := nonceSender(i)
		if expired {
			timeout = blockTime.Add(-offset)
		} else {
			// keep future senders distinct from expired ones
			sender = nonceSender(1_000_000 + i)
		}
		require.NoError(t, app.AccountKeeper.UnorderedNonces.Set(ctx, collections.Join(timeout.UnixNano(), sender)))
	}
}

// countUnorderedNonces returns how many stored nonces have a timeout at or
// before blockTime (expired) and how many have one after it.
func countUnorderedNonces(t testing.TB, app *WasmApp, ctx sdk.Context, blockTime time.Time) (expired, future int) {
	t.Helper()
	it, err := app.AccountKeeper.UnorderedNonces.Iterate(ctx, nil)
	require.NoError(t, err)
	defer it.Close()
	keys, err := it.Keys()
	require.NoError(t, err)
	for _, key := range keys {
		if key.K1() <= blockTime.UnixNano() {
			expired++
		} else {
			future++
		}
	}
	return expired, future
}

func TestPreBlockRemovesBoundedExpiredNonces(t *testing.T) {
	app := Setup(t)
	require.IsType(t, authModule{}, app.ModuleManager.Modules[authtypes.ModuleName])
	require.Equal(t, 5000, MaxExpiredUnorderedNoncesPerBlock)

	blockTime := time.Unix(1_800_000_000, 0).UTC()
	ctx := app.NewContext(false).WithBlockTime(blockTime)

	setUnorderedNonces(t, app, ctx, blockTime, 12_000, true)
	setUnorderedNonces(t, app, ctx, blockTime, 10, false)

	expired, future := countUnorderedNonces(t, app, ctx, blockTime)
	require.Equal(t, 12_000, expired)
	require.Equal(t, 10, future)

	for _, wantExpired := range []int{7_000, 2_000, 0} {
		_, err := app.ModuleManager.PreBlock(ctx)
		require.NoError(t, err)

		expired, future = countUnorderedNonces(t, app, ctx, blockTime)
		require.Equal(t, wantExpired, expired)
		require.Equal(t, 10, future)
	}

	// Once the backlog is gone, another block removes nothing.
	_, err := app.ModuleManager.PreBlock(ctx)
	require.NoError(t, err)
	expired, future = countUnorderedNonces(t, app, ctx, blockTime)
	require.Zero(t, expired)
	require.Equal(t, 10, future)
}

func TestRemoveExpiredUnorderedNoncesRemovesOldestFirst(t *testing.T) {
	app := Setup(t)
	blockTime := time.Unix(1_800_000_000, 0).UTC()
	ctx := app.NewContext(false).WithBlockTime(blockTime)

	setUnorderedNonces(t, app, ctx, blockTime, 10, true)

	removed, err := removeExpiredUnorderedNonces(ctx, app.AccountKeeper, 4)
	require.NoError(t, err)
	require.Equal(t, 4, removed)

	// The four oldest timeouts (blockTime-10ms .. blockTime-7ms) are gone.
	for i := 0; i < 10; i++ {
		timeout := blockTime.Add(-time.Duration(i+1) * time.Millisecond)
		has, err := app.AccountKeeper.UnorderedNonces.Has(ctx, collections.Join(timeout.UnixNano(), nonceSender(i)))
		require.NoError(t, err)
		require.Equal(t, i < 6, has, "nonce %d", i)
	}

	// The range matches the SDK's RemoveExpiredUnorderedNonces: a timeout equal
	// to the block time is removed, one nanosecond later is kept.
	atBlockTime := collections.Join(blockTime.UnixNano(), nonceSender(99))
	afterBlockTime := collections.Join(blockTime.UnixNano()+1, nonceSender(99))
	require.NoError(t, app.AccountKeeper.UnorderedNonces.Set(ctx, atBlockTime))
	require.NoError(t, app.AccountKeeper.UnorderedNonces.Set(ctx, afterBlockTime))
	removed, err = removeExpiredUnorderedNonces(ctx, app.AccountKeeper, 100)
	require.NoError(t, err)
	require.Equal(t, 7, removed)
	has, err := app.AccountKeeper.UnorderedNonces.Has(ctx, atBlockTime)
	require.NoError(t, err)
	require.False(t, has)
	has, err = app.AccountKeeper.UnorderedNonces.Has(ctx, afterBlockTime)
	require.NoError(t, err)
	require.True(t, has)
}

func BenchmarkRemoveExpiredUnorderedNonces(b *testing.B) {
	app := Setup(b)
	blockTime := time.Unix(1_800_000_000, 0).UTC()
	baseCtx := app.NewContext(false).WithBlockTime(blockTime)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		ctx, _ := baseCtx.CacheContext()
		setUnorderedNonces(b, app, ctx, blockTime, MaxExpiredUnorderedNoncesPerBlock, true)
		b.StartTimer()

		removed, err := removeExpiredUnorderedNonces(ctx, app.AccountKeeper, MaxExpiredUnorderedNoncesPerBlock)
		if err != nil {
			b.Fatal(err)
		}
		if removed != MaxExpiredUnorderedNoncesPerBlock {
			b.Fatalf("removed %d nonces, want %d", removed, MaxExpiredUnorderedNoncesPerBlock)
		}
	}
}
