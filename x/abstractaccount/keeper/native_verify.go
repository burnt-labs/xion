package keeper

import (
	"bytes"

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

// ContractAuthenticators reads every entry of the account contract's authenticators map
// (prefix ContractAuthenticatorKey without the id byte) through vk.IterateContractState.
// Gas is charged on ctx's meter.
func (k Keeper) ContractAuthenticators(ctx sdk.Context, account sdk.AccAddress) (map[uint8][]byte, error) {
	prefix := contractAuthenticatorsPrefix()
	entries := map[uint8][]byte{}
	var iterErr error
	k.vk.IterateContractState(ctx, account, func(key, value []byte) bool {
		if !bytes.HasPrefix(key, prefix) {
			// Keys are visited in order, so the map's range is over once a
			// key sorts after the prefix.
			return bytes.Compare(key, prefix) > 0
		}
		if len(key) != len(prefix)+1 {
			iterErr = types.ErrAuthenticatorState.Wrapf("authenticator key %X has %d bytes, expected %d", key, len(key), len(prefix)+1)
			return true
		}
		if len(value) == 0 {
			iterErr = types.ErrAuthenticatorState.Wrapf("authenticator %d has an empty value", key[len(prefix)])
			return true
		}
		entries[key[len(prefix)]] = append([]byte(nil), value...)
		return false
	})
	if iterErr != nil {
		return nil, iterErr
	}
	return entries, nil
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
