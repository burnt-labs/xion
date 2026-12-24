package keeper

import (
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/burnt-labs/xion/x/abstractaccount/authenticator"
	"github.com/burnt-labs/xion/x/abstractaccount/types"
)

// contractAuthenticatorsPrefix is the raw contract-store prefix of the account
// contract's authenticator map: ContractAuthenticatorKey without the id byte.
func contractAuthenticatorsPrefix() []byte {
	key := ContractAuthenticatorKey(0)
	return key[:len(key)-1]
}

// maxContractAuthenticators is the number of entries the authenticators map can
// hold: one per value of its one-byte id.
const maxContractAuthenticators = 256

// ContractAuthenticators reads every entry of the account contract's authenticators map
// (prefix ContractAuthenticatorKey without the id byte). It reads only that key range, and at
// most one key past maxContractAuthenticators, however much other state the contract holds.
// Gas is charged on ctx's meter.
func (k Keeper) ContractAuthenticators(ctx sdk.Context, account sdk.AccAddress) (map[uint8][]byte, error) {
	prefix := contractAuthenticatorsPrefix()
	stored, nextKey := k.vk.QueryRawRange(ctx, account, prefix, storetypes.PrefixEndBytes(prefix), maxContractAuthenticators, false)
	entries := make(map[uint8][]byte, len(stored))
	for _, entry := range stored {
		if len(entry.Key) != len(prefix)+1 {
			return nil, malformedAuthenticatorKey(entry.Key, len(prefix)+1)
		}
		id := entry.Key[len(prefix)]
		if len(entry.Value) == 0 {
			return nil, types.ErrAuthenticatorState.Wrapf("authenticator %d has an empty value", id)
		}
		entries[id] = append([]byte(nil), entry.Value...)
	}
	if nextKey != nil {
		// Every id is taken, so a further key in the range is not an entry's.
		return nil, malformedAuthenticatorKey(nextKey, len(prefix)+1)
	}
	return entries, nil
}

func malformedAuthenticatorKey(key []byte, want int) error {
	return types.ErrAuthenticatorState.Wrapf("authenticator key %X has %d bytes, expected %d", key, len(key), want)
}

// AccountCodeChecksum returns the current code id and checksum of the account's contract.
func (k Keeper) AccountCodeChecksum(ctx sdk.Context, account sdk.AccAddress) (codeID uint64, checksum []byte, ok bool) {
	contractInfo := k.vk.GetContractInfo(ctx, account)
	if contractInfo == nil {
		return 0, nil, false
	}
	codeInfo := k.vk.GetCodeInfo(ctx, contractInfo.CodeID)
	if codeInfo == nil {
		return 0, nil, false
	}
	return contractInfo.CodeID, append([]byte(nil), codeInfo.CodeHash...), true
}

// NativeLookup adapts ContractAuthenticator + authenticator.Parse into an authenticator.Lookup.
func (k Keeper) NativeLookup(ctx sdk.Context, account sdk.AccAddress) authenticator.Lookup {
	return func(id uint8) (authenticator.Authenticator, bool, error) {
		_, raw, found := k.ContractAuthenticator(ctx, account, id)
		if !found {
			return authenticator.Authenticator{}, false, nil
		}
		a, err := authenticator.Parse(raw)
		if err != nil {
			return authenticator.Authenticator{}, true, types.ErrAuthenticatorState.Wrapf("authenticator %d: %s", id, err)
		}
		return a, true, nil
	}
}
