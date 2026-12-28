package keeper

import (
	"bytes"

	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/burnt-labs/xion/x/abstractaccount/types"
)

// --------------------------- Classical policy --------------------------------

// GetClassicalPolicy returns the stored classical policy, or
// DefaultClassicalPolicy() when nothing is stored.
func (k Keeper) GetClassicalPolicy(ctx sdk.Context) types.ClassicalPolicy {
	bz := ctx.KVStore(k.storeKey).Get(types.KeyClassicalPolicy)
	if bz == nil {
		return types.DefaultClassicalPolicy()
	}
	var policy types.ClassicalPolicy
	k.cdc.MustUnmarshal(bz, &policy)
	return policy
}

// ClassicalPolicyForAnte reads the classical policy with an infinite gas
// meter, so the read adds no gas to any transaction.
func (k Keeper) ClassicalPolicyForAnte(ctx sdk.Context) types.ClassicalPolicy {
	return k.GetClassicalPolicy(ctx.WithGasMeter(storetypes.NewInfiniteGasMeter()))
}

// SetClassicalPolicy validates and stores the classical policy.
func (k Keeper) SetClassicalPolicy(ctx sdk.Context, policy types.ClassicalPolicy) error {
	if err := policy.Validate(); err != nil {
		return err
	}
	ctx.KVStore(k.storeKey).Set(types.KeyClassicalPolicy, k.cdc.MustMarshal(&policy))
	return nil
}

// ------------------------------ Guardian set ---------------------------------

// GetGuardianSet returns the stored guardian set, or EmptyGuardianSet() when
// nothing is stored.
func (k Keeper) GetGuardianSet(ctx sdk.Context) types.GuardianSet {
	bz := ctx.KVStore(k.storeKey).Get(types.KeyGuardianSet)
	if bz == nil {
		return types.EmptyGuardianSet()
	}
	var set types.GuardianSet
	k.cdc.MustUnmarshal(bz, &set)
	return set
}

// SetGuardianSet validates and stores the guardian set.
func (k Keeper) SetGuardianSet(ctx sdk.Context, set types.GuardianSet) error {
	if err := set.Validate(); err != nil {
		return err
	}
	ctx.KVStore(k.storeKey).Set(types.KeyGuardianSet, k.cdc.MustMarshal(&set))
	return nil
}

// --------------------------- Guardian approvals ------------------------------

// SetGuardianApproval stores a guardian's approval, replacing any earlier one
// from the same guardian. The guardian address must be valid.
func (k Keeper) SetGuardianApproval(ctx sdk.Context, approval types.GuardianApproval) {
	guardian := sdk.MustAccAddressFromBech32(approval.Guardian)
	ctx.KVStore(k.storeKey).Set(types.GuardianApprovalKey(guardian), k.cdc.MustMarshal(&approval))
}

// GetGuardianApprovals returns every stored approval, ordered by guardian
// address bytes.
func (k Keeper) GetGuardianApprovals(ctx sdk.Context) []types.GuardianApproval {
	store := ctx.KVStore(k.storeKey)
	iterator := storetypes.KVStorePrefixIterator(store, types.KeyGuardianApprovalPrefix)
	defer iterator.Close()

	var approvals []types.GuardianApproval
	for ; iterator.Valid(); iterator.Next() {
		var approval types.GuardianApproval
		k.cdc.MustUnmarshal(iterator.Value(), &approval)
		approvals = append(approvals, approval)
	}
	return approvals
}

// ClearGuardianApprovals deletes every stored approval.
func (k Keeper) ClearGuardianApprovals(ctx sdk.Context) {
	store := ctx.KVStore(k.storeKey)
	iterator := storetypes.KVStorePrefixIterator(store, types.KeyGuardianApprovalPrefix)
	var keys [][]byte
	for ; iterator.Valid(); iterator.Next() {
		keys = append(keys, bytes.Clone(iterator.Key()))
	}
	iterator.Close()
	for _, key := range keys {
		store.Delete(key)
	}
}
