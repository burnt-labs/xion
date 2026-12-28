package v4

import (
	"github.com/cosmos/cosmos-sdk/codec"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/burnt-labs/xion/x/abstractaccount/types"
)

// MigrateStore adds the classical signature policy, set to allow classical
// signatures for both account classes, and an empty guardian set. A value
// already in the store is left untouched, so running it twice changes nothing.
func MigrateStore(ctx sdk.Context, key storetypes.StoreKey, cdc codec.BinaryCodec) error {
	store := ctx.KVStore(key)

	if !store.Has(types.KeyClassicalPolicy) {
		policy := types.DefaultClassicalPolicy()
		bz, err := cdc.Marshal(&policy)
		if err != nil {
			return err
		}
		store.Set(types.KeyClassicalPolicy, bz)
	}

	if !store.Has(types.KeyGuardianSet) {
		guardians := types.EmptyGuardianSet()
		bz, err := cdc.Marshal(&guardians)
		if err != nil {
			return err
		}
		store.Set(types.KeyGuardianSet, bz)
	}

	return nil
}
