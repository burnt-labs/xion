package keeper

import (
	"slices"

	"github.com/cosmos/cosmos-sdk/crypto/keys/ed25519"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	cryptotypes "github.com/cosmos/cosmos-sdk/crypto/types"
	multisigtypes "github.com/cosmos/cosmos-sdk/crypto/types/multisig"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/burnt-labs/xion/x/abstractaccount/types"
)

// GetAccountKeys returns the keys registered for a regular account.
func (k Keeper) GetAccountKeys(ctx sdk.Context, addr sdk.AccAddress) (types.AccountKeys, bool) {
	bz := ctx.KVStore(k.storeKey).Get(types.AccountKeysKey(addr))
	if bz == nil {
		return types.AccountKeys{}, false
	}
	var keys types.AccountKeys
	k.cdc.MustUnmarshal(bz, &keys)
	return keys, true
}

// AccountKeysForAnte reads an account's registered keys with an infinite gas
// meter. The transaction already paid per byte for the ML-DSA signature that
// made the ante handler look.
func (k Keeper) AccountKeysForAnte(ctx sdk.Context, addr sdk.AccAddress) (types.AccountKeys, bool) {
	return k.GetAccountKeys(ctx.WithGasMeter(storetypes.NewInfiniteGasMeter()), addr)
}

// SetAccountKeys checks that the account can hold the keys and stores them. It
// does not check who asks: MsgSetAccountKeys does.
func (k Keeper) SetAccountKeys(ctx sdk.Context, keys types.AccountKeys) error {
	if err := keys.Validate(); err != nil {
		return err
	}
	addr, err := sdk.AccAddressFromBech32(keys.Address)
	if err != nil {
		return types.ErrInvalidAccountKeys.Wrap(err.Error())
	}
	if err := k.checkAccountCanHoldKeys(ctx, addr, keys); err != nil {
		return err
	}
	ctx.KVStore(k.storeKey).Set(types.AccountKeysKey(addr), k.cdc.MustMarshal(&keys))
	return nil
}

// checkAccountCanHoldKeys accepts an account that signs with its own classical
// key or multisig, vesting accounts included. The registered threshold must
// not be below the number of signatures the account's own key needs:
//
//   - Smart accounts authenticate through their contract.
//   - Module, contract and interchain accounts have no public key. A key
//     registered for one would sign for an account that no key controls.
//   - An account that holds ML-DSA-65 keys already signs with them. Its own
//     signatures could not be told apart from those of registered keys.
func (k Keeper) checkAccountCanHoldKeys(ctx sdk.Context, addr sdk.AccAddress, keys types.AccountKeys) error {
	acc := k.ak.GetAccount(ctx, addr)
	if acc == nil {
		return types.ErrAccountKeysNotAllowed.Wrapf("account %s does not exist", addr)
	}
	switch acc.(type) {
	case *types.AbstractAccount:
		return types.ErrAccountKeysNotAllowed.Wrapf("%s is a smart account", addr)
	case sdk.ModuleAccountI:
		return types.ErrAccountKeysNotAllowed.Wrapf("%s is a module account", addr)
	}
	pk := acc.GetPubKey()
	if pk == nil {
		return types.ErrAccountKeysNotAllowed.Wrapf("%s has no public key", addr)
	}
	if types.HoldsMLDSAKey(pk) {
		return types.ErrAccountKeysNotAllowed.Wrapf("%s already holds an ML-DSA key", addr)
	}

	multi, isMultisig := pk.(multisigtypes.PubKey)
	if !isMultisig {
		if len(keys.Keys) != 1 {
			return types.ErrInvalidAccountKeys.Wrapf("an account with a single key registers one key, got %d", len(keys.Keys))
		}
		return nil
	}
	needed, ok := fewestSignatures(multi)
	if !ok {
		return types.ErrInvalidAccountKeys.Wrap("no signatures satisfy the account's own key")
	}
	if needed > types.MaxAccountKeys {
		return types.ErrInvalidAccountKeys.Wrapf("the account's own key needs %d signatures, more than the %d keys an account can register", needed, types.MaxAccountKeys)
	}
	if uint(keys.Threshold) < needed {
		return types.ErrInvalidAccountKeys.Wrapf("threshold %d is below the %d signatures the account's own key needs", keys.Threshold, needed)
	}
	return nil
}

// fewestSignatures returns the smallest number of signatures that satisfies
// pk: 1 for a single key, and for a multisig the sum over its cheapest members,
// as many as its threshold. It returns false if no signatures satisfy pk, and
// such a member does not count: a multisig can decode with a threshold above
// its number of members. HoldsMLDSAKey has already refused a multisig that is
// nested too deep.
func fewestSignatures(pk cryptotypes.PubKey) (uint, bool) {
	multi, ok := pk.(multisigtypes.PubKey)
	if !ok {
		return 1, canSign(pk)
	}
	var counts []uint
	for _, member := range multi.GetPubKeys() {
		if n, ok := fewestSignatures(member); ok {
			counts = append(counts, n)
		}
	}
	threshold := multi.GetThreshold()
	if threshold > uint(len(counts)) {
		return 0, false
	}
	slices.Sort(counts)
	total := uint(0)
	for _, n := range counts[:threshold] {
		total += n
	}
	return total, true
}

// canSign reports whether x/auth accepts signatures by a multisig member of
// this type and size. HoldsMLDSAKey has already refused ML-DSA-65 members, and
// a multisig with a secp256r1 member has no address.
func canSign(pk cryptotypes.PubKey) bool {
	switch pk.(type) {
	case *secp256k1.PubKey:
		return len(pk.Bytes()) == secp256k1.PubKeySize
	case *ed25519.PubKey:
		return len(pk.Bytes()) == ed25519.PubKeySize
	}
	return false
}

// IterateAccountKeys calls cb for every account with registered keys, in
// address order, until cb returns true.
func (k Keeper) IterateAccountKeys(ctx sdk.Context, cb func(types.AccountKeys) bool) {
	iterator := storetypes.KVStorePrefixIterator(ctx.KVStore(k.storeKey), types.KeyAccountKeysPrefix)
	defer iterator.Close()
	for ; iterator.Valid(); iterator.Next() {
		var keys types.AccountKeys
		k.cdc.MustUnmarshal(iterator.Value(), &keys)
		if cb(keys) {
			return
		}
	}
}
