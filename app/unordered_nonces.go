package app

import (
	"context"

	"cosmossdk.io/collections"
	"cosmossdk.io/core/appmodule"

	"github.com/cosmos/cosmos-sdk/telemetry"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/x/auth"
	authkeeper "github.com/cosmos/cosmos-sdk/x/auth/keeper"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
)

// MaxExpiredUnorderedNoncesPerBlock caps how many expired unordered-tx nonces
// one block removes; the rest are removed in later blocks, oldest first.
//
// Leaving an expired nonce in the store for a few more blocks is harmless. A
// stored nonce can only cause a tx that repeats it to be rejected, never let a
// tx through, and the ante handler already rejects any unordered tx whose
// timeout is before the block time. The cost of the backlog is storage.
const MaxExpiredUnorderedNoncesPerBlock = 5000

// authModule is x/auth's AppModule with a PreBlock that removes at most
// MaxExpiredUnorderedNoncesPerBlock expired nonces per block, instead of every
// expired nonce at once.
type authModule struct {
	auth.AppModule
	ak authkeeper.AccountKeeper
}

var _ appmodule.HasPreBlocker = authModule{}

// PreBlock removes up to MaxExpiredUnorderedNoncesPerBlock expired unordered
// nonces. It replaces auth.AppModule.PreBlock, which removes all of them.
func (am authModule) PreBlock(ctx context.Context) (appmodule.ResponsePreBlock, error) {
	start := telemetry.Now()
	defer telemetry.ModuleMeasureSince(authtypes.ModuleName, start, telemetry.MetricKeyPreBlocker)

	if _, err := removeExpiredUnorderedNonces(sdk.UnwrapSDKContext(ctx), am.ak, MaxExpiredUnorderedNoncesPerBlock); err != nil {
		return nil, err
	}
	return &sdk.ResponsePreBlock{ConsensusParamsChanged: false}, nil
}

// removeExpiredUnorderedNonces removes at most limit unordered nonces whose
// timeout is at or before the block time, oldest timeout first, and returns how
// many it removed. The range is the one the SDK's RemoveExpiredUnorderedNonces
// uses. It does nothing when unordered transactions are disabled.
func removeExpiredUnorderedNonces(ctx sdk.Context, ak authkeeper.AccountKeeper, limit int) (int, error) {
	if !ak.UnorderedTransactionsEnabled() || limit <= 0 {
		return 0, nil
	}

	keys, err := expiredUnorderedNonces(ctx, ak, limit)
	if err != nil {
		return 0, err
	}

	for _, key := range keys {
		if err := ak.UnorderedNonces.Remove(ctx, key); err != nil {
			return 0, err
		}
	}
	return len(keys), nil
}

// expiredUnorderedNonces returns up to limit keys whose timeout is at or before
// the block time. The iterator is closed before the caller writes to the store.
func expiredUnorderedNonces(ctx sdk.Context, ak authkeeper.AccountKeeper, limit int) ([]collections.Pair[int64, []byte], error) {
	rng := collections.NewPrefixUntilPairRange[int64, []byte](ctx.BlockTime().UnixNano())
	it, err := ak.UnorderedNonces.Iterate(ctx, rng)
	if err != nil {
		return nil, err
	}
	defer it.Close()

	keys := make([]collections.Pair[int64, []byte], 0, min(limit, 64))
	for ; it.Valid() && len(keys) < limit; it.Next() {
		key, err := it.Key()
		if err != nil {
			return nil, err
		}
		keys = append(keys, key)
	}
	return keys, nil
}
