package keeper

import sdk "github.com/cosmos/cosmos-sdk/types"

// ChecksumAccountSalt exposes checksumAccountSalt to the keeper_test package.
var ChecksumAccountSalt = checksumAccountSalt

// ParseAccountAddressKey exposes parseAccountAddressKey to the keeper_test package.
var ParseAccountAddressKey = parseAccountAddressKey

// ReconcileIsolated exposes reconcileIsolated to the keeper_test package, for
// an account with no index entries.
func (k Keeper) ReconcileIsolated(ctx sdk.Context, account sdk.AccAddress) bool {
	ok, _ := k.reconcileIsolated(ctx, account, &forwardEntries{refs: map[uint8]RefKey{}})
	return ok
}
