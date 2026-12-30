package indexer

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"

	"github.com/grpc-ecosystem/grpc-gateway/runtime"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	abci "github.com/cometbft/cometbft/abci/types"

	db "github.com/cosmos/cosmos-db"

	"cosmossdk.io/collections/corecompat"
	"cosmossdk.io/core/address"
	"cosmossdk.io/log/v2"

	"github.com/cosmos/cosmos-sdk/client"
	"github.com/cosmos/cosmos-sdk/codec"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	"github.com/cosmos/cosmos-sdk/types/module"
	"github.com/cosmos/cosmos-sdk/x/authz"
	authzkeeper "github.com/cosmos/cosmos-sdk/x/authz/keeper"
	"github.com/cosmos/cosmos-sdk/x/feegrant"

	indexerauthz "github.com/burnt-labs/xion/indexer/authz"
	indexerfeegrant "github.com/burnt-labs/xion/indexer/feegrant"
)

var (
	AuthzStorePrefix    = []byte("authz")
	FeeGrantStorePrefix = []byte("feegrant")
)

type StreamService struct {
	db              db.DB
	log             log.Logger
	authzHandler    *AuthzHandler
	feeGrantHandler *FeeGrantHandler
	authzQuerier    indexerauthz.QueryServer
	feegrantQuerier indexerfeegrant.QueryServer
	addrCodec       address.Codec
	cdc             codec.Codec
	homeDir         string
	closeOnce       sync.Once
	closeErr        error

	// height is the last block in the index. The block after it is the only
	// one that may be added.
	height int64
	// unavailable is why queries are refused, nil while they are served.
	unavailable atomic.Pointer[error]
}

type kvAccessor struct {
	db db.DB
}

func (k *kvAccessor) OpenKVStore(ctx context.Context) corecompat.KVStore {
	return k.db
}

// NewForNode returns the indexer service of a running node whose application
// state is at height. It never fails, because the indexer is not part of
// consensus and must not keep a node from starting:
//
//   - disabled: no database is opened or created;
//   - enabled, but the database does not open or misses entries (see
//     checkComplete): this is logged.
//
// In both cases the service indexes nothing and its queries answer with an
// Unavailable error that says why, not with an empty or partial result. Rebuild
// makes the index whole again.
//
// Pebble ends the process when it cannot write to its log. The index is then
// behind the application, and the next start runs without it.
func NewForNode(enabled bool, homeDir string, height int64, cdc codec.Codec, addrCodec address.Codec, log log.Logger) *StreamService {
	if !enabled {
		return newUnavailable("the indexer is disabled on this node (indexer.enabled in app.toml)", log)
	}
	ss, err := openComplete(homeDir, height, cdc, addrCodec, log)
	if err != nil {
		log.Error("the node runs without the indexer. "+rebuildHint, "error", err)
		return newUnavailable(incompleteReason, log)
	}
	return ss
}

const (
	rebuildHint      = "Stop it and run `xiond indexer re-index`, with the node's own app-db-backend, to rebuild the index"
	incompleteReason = "the index of this node did not open or is incomplete; see the node's log"
)

func openComplete(homeDir string, height int64, cdc codec.Codec, addrCodec address.Codec, log log.Logger) (*StreamService, error) {
	if _, err := os.Stat(incompletePath(homeDir)); err == nil {
		return nil, errors.New("an earlier run left the index incomplete")
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	ss, err := open(homeDir, cdc, addrCodec, log)
	if err != nil {
		// No marker: checkComplete finds the blocks missed until it opens again.
		return nil, err
	}
	ss.homeDir = homeDir
	if err := ss.checkComplete(height); err != nil {
		return nil, errors.Join(err, markIncomplete(homeDir), ss.Close())
	}
	return ss, nil
}

// heightKey holds the last indexed block, as a big-endian uint64. It is outside
// the prefixes of the two indexes.
var heightKey = []byte("height")

// checkComplete compares the last indexed block with the application's. They
// differ when the node ran without the indexer, was restored from a snapshot or
// was rolled back: the index then misses changes, or has some that were undone.
// An index without a height is new, or was written before heights were recorded.
// Those releases could lose the last blocks when they were killed, so such an
// index is good only for a chain that has no block yet.
func (ss *StreamService) checkComplete(height int64) error {
	bz, err := ss.db.Get(heightKey)
	if err != nil {
		return err
	}
	if len(bz) == 8 {
		ss.height = int64(binary.BigEndian.Uint64(bz))
	} else if height > 0 {
		return fmt.Errorf("the index records no height and the application is at %d", height)
	}
	if ss.height != height {
		return fmt.Errorf("the index is at height %d and the application at %d", ss.height, height)
	}
	return nil
}

func (ss *StreamService) setHeight(height int64) error {
	// The sync also makes every earlier write durable.
	if err := ss.db.SetSync(heightKey, binary.BigEndian.AppendUint64(nil, uint64(height))); err != nil {
		return err
	}
	ss.height = height
	return nil
}

// StartAt tells the service that the chain starts from genesis at height, which
// is above 1 for a chain that continues an exported one.
func (ss *StreamService) StartAt(height int64) {
	if height > 1 {
		ss.height = height - 1
	}
}

// stop makes the service refuse queries for the rest of the run and marks the
// index as incomplete.
func (ss *StreamService) stop(cause error) {
	if ss.homeDir != "" {
		cause = errors.Join(cause, markIncomplete(ss.homeDir))
	}
	ss.log.Error("the indexer stopped. "+rebuildHint, "error", cause)
	ss.refuse(incompleteReason)
}

func (ss *StreamService) refuse(reason string) {
	err := status.Error(codes.Unavailable, reason)
	ss.unavailable.Store(&err)
}

func (ss *StreamService) refusal() error {
	if err := ss.unavailable.Load(); err != nil {
		return *err
	}
	return nil
}

// Rebuild replaces the node's index with what fill writes to an empty one, so
// that no entry survives that is no longer in chain state. height is the height
// of that state. Until fill succeeds the index counts as incomplete, and
// NewForNode does not serve it. No process may be using the index.
func Rebuild(homeDir string, height int64, cdc codec.Codec, addrCodec address.Codec, log log.Logger, fill func(*StreamService) error) error {
	if err := markIncomplete(homeDir); err != nil {
		return err
	}
	if err := os.RemoveAll(filepath.Join(homeDir, "data", databaseName+".db")); err != nil {
		return err
	}
	ss, err := open(homeDir, cdc, addrCodec, log)
	if err != nil {
		return err
	}
	err = fill(ss)
	if err == nil {
		err = ss.setHeight(height)
	}
	if err := errors.Join(err, ss.Close()); err != nil {
		return err
	}
	return os.Remove(incompletePath(homeDir))
}

const databaseName = "xion_indexer"

// incompletePath is a file whose presence means that the index misses entries.
func incompletePath(homeDir string) string {
	return filepath.Join(homeDir, "data", databaseName+".incomplete")
}

func markIncomplete(homeDir string) error {
	return os.WriteFile(incompletePath(homeDir), []byte("run `xiond indexer re-index`\n"), 0o600)
}

// New creates a new StreamService with a new PebbleDB instance
func New(homeDir string, cdc codec.Codec, addrCodec address.Codec, log log.Logger) *StreamService {
	ss, err := open(homeDir, cdc, addrCodec, log)
	if err != nil {
		panic(err)
	}
	return ss
}

func open(homeDir string, cdc codec.Codec, addrCodec address.Codec, log log.Logger) (ss *StreamService, err error) {
	// Pebble panics on some damaged databases (a missing CURRENT file).
	defer func() {
		if r := recover(); r != nil {
			ss, err = nil, fmt.Errorf("panic while opening the database: %v", r)
		}
	}()

	storeDB, err := db.NewPebbleDB(databaseName, filepath.Join(homeDir, "data"), nil)
	if err != nil {
		return nil, err
	}
	ss, err = newWithDB(storeDB, cdc, addrCodec, log)
	if err != nil {
		return nil, errors.Join(err, storeDB.Close())
	}
	return ss, nil
}

// NewWithDB creates a new StreamService with an existing db instance
func NewWithDB(store db.DB, cdc codec.Codec, addrCodec address.Codec, log log.Logger) *StreamService {
	ss, err := newWithDB(store, cdc, addrCodec, log)
	if err != nil {
		panic(err)
	}
	return ss
}

func newWithDB(store db.DB, cdc codec.Codec, addrCodec address.Codec, log log.Logger) (*StreamService, error) {
	authzHandler, err := NewAuthzHandler(&kvAccessor{db: db.NewPrefixDB(store, AuthzStorePrefix)}, cdc)
	if err != nil {
		return nil, err
	}
	feeGrantHandler, err := NewFeeGrantHandler(&kvAccessor{db: db.NewPrefixDB(store, FeeGrantStorePrefix)}, cdc)
	if err != nil {
		return nil, err
	}
	return &StreamService{
		db:              store,
		log:             log,
		authzHandler:    authzHandler,
		feeGrantHandler: feeGrantHandler,
		authzQuerier:    NewAuthzQuerier(authzHandler, cdc, addrCodec),
		feegrantQuerier: NewFeegrantQuerier(feeGrantHandler, cdc, addrCodec),
		addrCodec:       addrCodec,
		cdc:             cdc,
	}, nil
}

// Available reports whether the service has a database. Without one, its
// handlers are nil and its queries return an error.
func (ss *StreamService) Available() bool {
	return ss.db != nil
}

func (ss *StreamService) AuthzHandler() *AuthzHandler {
	return ss.authzHandler
}

func (ss *StreamService) FeeGrantHandler() *FeeGrantHandler {
	return ss.feeGrantHandler
}

func (ss *StreamService) AuthzQuerier() indexerauthz.QueryServer {
	return gatedAuthz{ss}
}

func (ss *StreamService) FeeGrantQuerier() indexerfeegrant.QueryServer {
	return gatedFeegrant{ss}
}

func (ss *StreamService) RegisterGRPCGatewayRoutes(clientCtx client.Context, mux *runtime.ServeMux) {
	ss.log.Info("registering authz querier grpc gateway routes")
	_ = indexerauthz.RegisterQueryHandlerClient(context.Background(), mux, indexerauthz.NewQueryClient(clientCtx))
	ss.log.Info("registering feegrant querier grpc gateway routes")
	_ = indexerfeegrant.RegisterQueryHandlerClient(context.Background(), mux, indexerfeegrant.NewQueryClient(clientCtx))
}

func (ss *StreamService) RegisterServices(cfg module.Configurator) error {
	ss.log.Info("registering authz querier services")
	indexerauthz.RegisterQueryServer(cfg.QueryServer(), ss.AuthzQuerier())
	ss.log.Info("registering feegrant querier services")
	indexerfeegrant.RegisterQueryServer(cfg.QueryServer(), ss.FeeGrantQuerier())
	return nil
}

// Close is idempotent: SDK v0.55 server shutdown calls app.Close() twice and pebble panics on a second close.
func (ss *StreamService) Close() error {
	ss.closeOnce.Do(func() {
		if ss.db == nil {
			return
		}
		ss.log.Info("closing xion_indexer.db")
		ss.closeErr = ss.db.Close()
	})
	return ss.closeErr
}

// ListenFinalizeBlock receives the request and response of a block. Only its
// height is used: the change set arrives with ListenCommit, which has none. A
// block that does not follow the last one means that the node was restored from
// a state-sync snapshot, whose content never reaches the indexer.
func (ss *StreamService) ListenFinalizeBlock(ctx context.Context, req abci.RequestFinalizeBlock, res abci.ResponseFinalizeBlock) error {
	if ss.refusal() == nil && req.Height != ss.height+1 {
		ss.stop(fmt.Errorf("block %d follows block %d in the index", req.Height, ss.height))
	}
	return nil
}

// ListenCommit will receive the request and response of a block
// and the change set of the block
// NOTE: in order to receive change sets, the app must be configured with StoreListeners.
func (ss *StreamService) ListenCommit(ctx context.Context, res abci.ResponseCommit, changeSet []*storetypes.StoreKVPair) error {
	if ss.refusal() != nil {
		return nil
	}
	for _, pair := range changeSet {
		if err := ss.index(ctx, pair); err != nil {
			ss.stop(fmt.Errorf("block %d, key %X of %s: %w", ss.height+1, pair.Key, pair.StoreKey, err))
			return nil
		}
	}
	if err := ss.setHeight(ss.height + 1); err != nil {
		ss.stop(err)
	}
	return nil
}

// index applies one change. A change that cannot be applied leaves the index
// incomplete.
func (ss *StreamService) index(ctx context.Context, pair *storetypes.StoreKVPair) error {
	switch {
	case pair.StoreKey == authz.ModuleName && bytes.HasPrefix(pair.Key, authzkeeper.GrantKey):
		return ss.authzHandler.HandleUpdate(ctx, pair)
	case pair.StoreKey == feegrant.ModuleName && bytes.HasPrefix(pair.Key, feegrant.FeeAllowanceKeyPrefix):
		return ss.feeGrantHandler.HandleUpdate(ctx, pair)
	}
	return nil
}
