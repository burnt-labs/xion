package indexer

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	abci "github.com/cometbft/cometbft/abci/types"

	db "github.com/cosmos/cosmos-db"

	"cosmossdk.io/log/v2"

	indexerauthz "github.com/burnt-labs/xion/indexer/authz"
	indexerfeegrant "github.com/burnt-labs/xion/indexer/feegrant"
)

func TestNewForNode_Enabled(t *testing.T) {
	_, cdc, addrCodec := setupTest(t)
	home := t.TempDir()
	ss := NewForNode(true, home, 0, cdc, addrCodec, log.NewNopLogger())
	require.True(t, ss.Available())
	require.NotNil(t, ss.AuthzHandler())
	require.NotNil(t, ss.FeeGrantHandler())
	require.DirExists(t, filepath.Join(home, "data", "xion_indexer.db"))

	// SDK v0.55 server shutdown calls app.Close() from two cleanup paths.
	require.NoError(t, ss.Close())
	require.NotPanics(t, func() { require.NoError(t, ss.Close()) })
}

func TestNewForNode_WithoutADatabase(t *testing.T) {
	_, cdc, addrCodec := setupTest(t)
	unusable := filepath.Join(t.TempDir(), "home")
	require.NoError(t, os.WriteFile(unusable, []byte("not a directory"), 0o600))
	locked := t.TempDir()
	holder := New(locked, cdc, addrCodec, log.NewNopLogger())
	t.Cleanup(func() { require.NoError(t, holder.Close()) })
	clean := t.TempDir()
	damaged := t.TempDir() // Pebble panics on this one
	require.NoError(t, New(damaged, cdc, addrCodec, log.NewNopLogger()).Close())
	require.NoError(t, os.Remove(filepath.Join(damaged, "data", "xion_indexer.db", "CURRENT")))

	for name, tc := range map[string]struct {
		enabled bool
		home    string
		reason  string
	}{
		"disabled":                          {false, clean, "disabled"},
		"disabled with an unusable home":    {false, unusable, "disabled"},
		"the home directory is a file":      {true, unusable, "did not open or is incomplete"},
		"a file of the database is missing": {true, damaged, "did not open or is incomplete"},
		"another process has the database":  {true, locked, "did not open or is incomplete"},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			ss := NewForNode(tc.enabled, tc.home, 0, cdc, addrCodec, log.NewNopLogger())
			require.False(t, ss.Available())
			require.Nil(t, ss.AuthzHandler())
			require.Nil(t, ss.FeeGrantHandler())
			require.NoError(t, ss.ListenFinalizeBlock(ctx, abci.RequestFinalizeBlock{}, abci.ResponseFinalizeBlock{}))
			require.NoError(t, ss.ListenCommit(ctx, abci.ResponseCommit{}, nil))

			authz, feegrant := ss.AuthzQuerier(), ss.FeeGrantQuerier()
			for method, call := range map[string]func() (any, error){
				"Grants":        func() (any, error) { return authz.Grants(ctx, &indexerauthz.QueryGrantsRequest{}) },
				"GranterGrants": func() (any, error) { return authz.GranterGrants(ctx, &indexerauthz.QueryGranterGrantsRequest{}) },
				"GranteeGrants": func() (any, error) { return authz.GranteeGrants(ctx, &indexerauthz.QueryGranteeGrantsRequest{}) },
				"Allowance":     func() (any, error) { return feegrant.Allowance(ctx, &indexerfeegrant.QueryAllowanceRequest{}) },
				"Allowances":    func() (any, error) { return feegrant.Allowances(ctx, &indexerfeegrant.QueryAllowancesRequest{}) },
				"AllowancesByGranter": func() (any, error) {
					return feegrant.AllowancesByGranter(ctx, &indexerfeegrant.QueryAllowancesByGranterRequest{})
				},
			} {
				res, err := call()
				require.Nil(t, res, method)
				require.Equal(t, codes.Unavailable, status.Code(err), method)
				require.ErrorContains(t, err, tc.reason, method)
			}

			require.NoError(t, ss.Close())
			require.NoError(t, ss.Close())
		})
	}
	require.NoDirExists(t, filepath.Join(clean, "data"), "a disabled indexer creates nothing")
}

func TestNewForNode_ReopensAfterClose(t *testing.T) {
	_, cdc, addrCodec := setupTest(t)
	home := t.TempDir()
	first := New(home, cdc, addrCodec, log.NewNopLogger())
	require.NoError(t, first.Close())
	second := NewForNode(true, home, 0, cdc, addrCodec, log.NewNopLogger())
	require.True(t, second.Available(), "a closed database opens again")
	require.NoError(t, second.Close())
}

// TestIncompleteIndexIsNotServed covers an index that missed blocks. After the
// run in which it did not open, Pebble would open what is left of it.
func TestIncompleteIndexIsNotServed(t *testing.T) {
	_, cdc, addrCodec := setupTest(t)
	home := t.TempDir()
	available := func() bool {
		ss := NewForNode(true, home, 2, cdc, addrCodec, log.NewNopLogger())
		defer func() { require.NoError(t, ss.Close()) }()
		return ss.Available()
	}
	rebuild := func(err error) error {
		return Rebuild(home, 2, cdc, addrCodec, log.NewNopLogger(), func(*StreamService) error { return err })
	}
	require.NoError(t, os.Mkdir(filepath.Join(home, "data"), 0o700))
	require.NoError(t, rebuild(nil))
	require.True(t, available())

	require.NoError(t, os.Remove(filepath.Join(home, "data", "xion_indexer.db", "CURRENT")))
	require.False(t, available())
	require.False(t, available(), "a restart does not make the index whole")

	failure := errors.New("failure")
	require.ErrorIs(t, rebuild(failure), failure)
	require.False(t, available(), "a rebuild that failed halfway is not served")

	require.NoError(t, rebuild(nil))
	require.True(t, available())
}

// TestIndexThatCouldNotBeOpenedOnce checks that a passing failure costs a
// rebuild only when the node missed blocks in that run.
func TestIndexThatCouldNotBeOpenedOnce(t *testing.T) {
	_, cdc, addrCodec := setupTest(t)
	for name, tc := range map[string]struct {
		next  int64
		whole bool
	}{"no block missed": {1, true}, "a block missed": {2, false}} {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			holder := NewForNode(true, home, 0, cdc, addrCodec, log.NewNopLogger())
			commitBlock(t, holder, 1)
			require.False(t, NewForNode(true, home, 1, cdc, addrCodec, log.NewNopLogger()).Available(), "the holder has the lock")
			require.NoError(t, holder.Close())

			ss := NewForNode(true, home, tc.next, cdc, addrCodec, log.NewNopLogger())
			require.Equal(t, tc.whole, ss.Available())
			require.NoError(t, ss.Close())
		})
	}
}

func commitBlock(t *testing.T, ss *StreamService, height int64) {
	t.Helper()
	require.NoError(t, ss.ListenFinalizeBlock(context.Background(), abci.RequestFinalizeBlock{Height: height}, abci.ResponseFinalizeBlock{}))
	require.NoError(t, ss.ListenCommit(context.Background(), abci.ResponseCommit{}, nil))
}

// TestIndexHeight covers the runs after which the index does not match the
// chain, although its database opens.
func TestIndexHeight(t *testing.T) {
	_, cdc, addrCodec := setupTest(t)
	at := func(home string, height int64) *StreamService {
		ss := NewForNode(true, home, height, cdc, addrCodec, log.NewNopLogger())
		t.Cleanup(func() { require.NoError(t, ss.Close()) })
		return ss
	}
	indexedTo2 := func(t *testing.T) string {
		home := t.TempDir()
		ss := at(home, 0)
		commitBlock(t, ss, 1)
		commitBlock(t, ss, 2)
		require.True(t, ss.Available())
		require.NoError(t, ss.refusal())
		require.NoError(t, ss.Close())
		return home
	}

	t.Run("same height", func(t *testing.T) {
		require.True(t, at(indexedTo2(t), 2).Available())
	})
	for name, height := range map[string]int64{"blocks without the indexer": 5, "rolled back": 1} {
		t.Run(name, func(t *testing.T) {
			home := indexedTo2(t)
			require.False(t, at(home, height).Available())
			require.False(t, at(home, 2).Available(), "until it is rebuilt")
			require.NoError(t, Rebuild(home, height, cdc, addrCodec, log.NewNopLogger(), func(*StreamService) error { return nil }))
			ss := at(home, height)
			require.True(t, ss.Available())
			commitBlock(t, ss, height+1)
			require.NoError(t, ss.refusal())
		})
	}
	t.Run("enabled on an existing chain", func(t *testing.T) {
		require.False(t, at(t.TempDir(), 5).Available())
	})
	t.Run("index from before heights were recorded", func(t *testing.T) {
		home := t.TempDir()
		require.NoError(t, New(home, cdc, addrCodec, log.NewNopLogger()).Close())
		require.False(t, at(home, 5).Available(), "it may miss the blocks before a kill")
	})
	t.Run("restored from state sync", func(t *testing.T) {
		home := t.TempDir()
		ss := at(home, 0)
		commitBlock(t, ss, 101)
		_, err := ss.AuthzQuerier().Grants(context.Background(), &indexerauthz.QueryGrantsRequest{})
		require.Equal(t, codes.Unavailable, status.Code(err))
		require.NoError(t, ss.Close())
		require.False(t, at(home, 101).Available())
	})
	t.Run("genesis above height 1", func(t *testing.T) {
		ss := at(t.TempDir(), 0)
		ss.StartAt(101)
		commitBlock(t, ss, 101)
		require.NoError(t, ss.refusal())
	})
}

// syncRecorder counts the writes that are flushed to disk.
type syncRecorder struct {
	db.DB
	synced int
}

func (r *syncRecorder) SetSync(key, value []byte) error {
	r.synced++
	return r.DB.SetSync(key, value)
}

// TestCommitIsDurable checks that a block is on disk before the next one, so
// that a killed node does not lose it.
func TestCommitIsDurable(t *testing.T) {
	memDB, cdc, addrCodec := setupTest(t)
	store := &syncRecorder{DB: memDB}
	ss := NewWithDB(store, cdc, addrCodec, log.NewNopLogger())
	commitBlock(t, ss, 1)
	commitBlock(t, ss, 2)
	require.Equal(t, 2, store.synced)
}
