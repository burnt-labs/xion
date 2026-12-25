package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	abci "github.com/cometbft/cometbft/abci/types"

	dbm "github.com/cosmos/cosmos-db"

	"cosmossdk.io/log/v2"

	bam "github.com/cosmos/cosmos-sdk/baseapp"
	"github.com/cosmos/cosmos-sdk/client/flags"
	"github.com/cosmos/cosmos-sdk/store/v2/snapshots"
	snapshottypes "github.com/cosmos/cosmos-sdk/store/v2/snapshots/types"
	simtestutil "github.com/cosmos/cosmos-sdk/testutil/sims"

	aa "github.com/burnt-labs/xion/x/abstractaccount"
)

func TestNewWasmAppRejectsInvalidWasmConfig(t *testing.T) {
	opts := simtestutil.AppOptionsMap{
		flags.FlagHome:           t.TempDir(),
		"wasm.memory_cache_size": "plenty",
	}

	message := panicMessage(t, func() {
		NewWasmApp(log.NewNopLogger(), dbm.NewMemDB(), true, opts, nil)
	})
	require.Contains(t, message, "error while reading wasm config")
}

func TestNewWasmAppRejectsUnusableHome(t *testing.T) {
	// A regular file where the home directory should be: the wasm cache
	// cannot be created underneath it.
	home := filepath.Join(t.TempDir(), "home")
	require.NoError(t, os.WriteFile(home, []byte("not a directory"), 0o600))
	opts := simtestutil.AppOptionsMap{flags.FlagHome: home}

	require.Panics(t, func() {
		NewWasmApp(log.NewNopLogger(), dbm.NewMemDB(), true, opts, nil)
	})
}

func TestNewWasmAppWithIndexerEnabled(t *testing.T) {
	gapp := NewWasmAppWithCustomOptions(t, false, SetupOptions{
		Logger: log.NewNopLogger(),
		DB:     dbm.NewMemDB(),
		AppOpts: simtestutil.AppOptionsMap{
			flags.FlagHome:    t.TempDir(),
			"indexer.enabled": true,
		},
	})
	t.Cleanup(func() { require.NoError(t, gapp.Close()) })

	manager := gapp.StreamingManager()
	require.Len(t, manager.ABCIListeners, 1)
	require.Same(t, gapp.IndexerService(), manager.ABCIListeners[0])
	require.False(t, manager.StopNodeOnErr)

	// The listener receives the first block's change set without disturbing it.
	_, err := gapp.FinalizeBlock(&abci.RequestFinalizeBlock{Height: 1})
	require.NoError(t, err)
	_, err = gapp.Commit()
	require.NoError(t, err)
}

func TestInitChainerRejectsMalformedGenesis(t *testing.T) {
	gapp := Setup(t)
	ctx := gapp.NewContext(false)

	require.Panics(t, func() {
		_, _ = gapp.InitChainer(ctx, &abci.RequestInitChain{AppStateBytes: []byte("{")})
	})
}

func TestCloseReportsSnapshotStoreFailure(t *testing.T) {
	snapshotDir := filepath.Join(t.TempDir(), "snapshots")
	snapshotDB, err := dbm.NewDB("metadata", dbm.GoLevelDBBackend, snapshotDir)
	require.NoError(t, err)
	snapshotStore, err := snapshots.NewStore(snapshotDB, snapshotDir)
	require.NoError(t, err)

	gapp := NewWasmApp(
		log.NewNopLogger(),
		dbm.NewMemDB(),
		true,
		simtestutil.AppOptionsMap{flags.FlagHome: t.TempDir()},
		nil,
		bam.SetSnapshot(snapshotStore, snapshottypes.SnapshotOptions{KeepRecent: 2}),
	)

	// Closing the snapshot store out from under the app makes its own close
	// fail, and that failure must surface instead of being swallowed.
	require.NoError(t, snapshotDB.Close())
	require.Error(t, gapp.Close())
}

func TestNewWasmAppRejectsUnknownShadowMode(t *testing.T) {
	opts := simtestutil.AppOptionsMap{
		flags.FlagHome:                  t.TempDir(),
		FlagAbstractAccountShadowVerify: "always",
	}

	message := panicMessage(t, func() {
		NewWasmApp(log.NewNopLogger(), dbm.NewMemDB(), true, opts, nil)
	})
	require.Contains(t, message, "error while reading abstractaccount config")
	require.Contains(t, message, "invalid native verifier configuration")
}

func TestNewWasmAppShadowVerifier(t *testing.T) {
	for mode, want := range map[string]aa.ShadowMode{
		"":               aa.ShadowCheck, // absent: the default
		"check":          aa.ShadowCheck,
		"check+finalize": aa.ShadowCheckFinalize,
	} {
		opts := simtestutil.AppOptionsMap{flags.FlagHome: t.TempDir()}
		if mode != "" {
			opts[FlagAbstractAccountShadowVerify] = mode
		}
		gapp := NewWasmApp(log.NewNopLogger(), dbm.NewMemDB(), true, opts, nil)
		require.NotNil(t, gapp.AbstractAccountShadow(), "mode %q", mode)
		require.Equal(t, want, gapp.AbstractAccountShadow().Mode())
		require.NoError(t, gapp.Close())
	}

	gapp := NewWasmApp(log.NewNopLogger(), dbm.NewMemDB(), true,
		simtestutil.AppOptionsMap{flags.FlagHome: t.TempDir(), FlagAbstractAccountShadowVerify: "off"}, nil)
	require.Nil(t, gapp.AbstractAccountShadow(), "off installs no observer")
	require.NoError(t, gapp.Close())
}

// TestNewWasmAppWithoutAnIndexerDatabase checks that the indexer cannot keep a
// node from starting: neither when it is disabled nor when its database does
// not open. The app executes blocks in both cases.
func TestNewWasmAppWithoutAnIndexerDatabase(t *testing.T) {
	for name, enabled := range map[string]bool{"disabled": false, "the database does not open": true} {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			path := filepath.Join(home, "data", "xion_indexer.db")
			if enabled {
				require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
				require.NoError(t, os.WriteFile(path, []byte("not a database"), 0o600))
			}
			gapp := NewWasmAppWithCustomOptions(t, false, SetupOptions{
				Logger:  log.NewNopLogger(),
				DB:      dbm.NewMemDB(),
				AppOpts: simtestutil.AppOptionsMap{flags.FlagHome: home, "indexer.enabled": enabled},
			})
			t.Cleanup(func() { require.NoError(t, gapp.Close()) })

			require.False(t, gapp.IndexerService().Available())
			require.Empty(t, gapp.StreamingManager().ABCIListeners)
			_, err := gapp.FinalizeBlock(&abci.RequestFinalizeBlock{Height: gapp.LastBlockHeight() + 1})
			require.NoError(t, err)
			_, err = gapp.Commit()
			require.NoError(t, err)
			if !enabled {
				require.NoFileExists(t, path)
				require.NoDirExists(t, path)
			}
		})
	}
}

// TestCloseTwiceWithPebbleDB covers the SDK's server shutdown, which closes the
// app twice. Pebble panics when it is closed again.
func TestCloseTwiceWithPebbleDB(t *testing.T) {
	db, err := dbm.NewPebbleDB("application", t.TempDir(), nil)
	require.NoError(t, err)
	gapp := NewWasmApp(log.NewNopLogger(), db, true, simtestutil.AppOptionsMap{flags.FlagHome: t.TempDir()}, nil)
	require.NoError(t, gapp.Close())
	require.NotPanics(t, func() { require.NoError(t, gapp.Close()) })
}
