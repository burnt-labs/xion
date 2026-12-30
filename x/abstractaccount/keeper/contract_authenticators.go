package keeper

import (
	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/burnt-labs/xion/x/abstractaccount/types"
)

// authenticatorsNamespace is the cw-storage-plus namespace of the xion account
// contract's authenticator map: Map<u8, Authenticator> = Map::new("authenticators").
const authenticatorsNamespace = "authenticators"

// ContractAuthenticatorKey is the raw contract-store key of authenticator id:
// the namespace length as two big-endian bytes, the namespace, then the u8 id.
func ContractAuthenticatorKey(id uint8) []byte {
	key := make([]byte, 0, 2+len(authenticatorsNamespace)+1)
	key = append(key, byte(len(authenticatorsNamespace)>>8), byte(len(authenticatorsNamespace)))
	key = append(key, authenticatorsNamespace...)
	return append(key, id)
}

// ContractAuthenticator reads authenticator id from the account contract's
// raw state. It returns the kind, the stored JSON value, and whether an entry
// exists. A contract with another storage layout has no entry.
func (k Keeper) ContractAuthenticator(ctx sdk.Context, account sdk.AccAddress, id uint8) (types.AuthenticatorKind, []byte, bool) {
	raw := k.vk.QueryRaw(ctx, account, ContractAuthenticatorKey(id))
	if len(raw) == 0 {
		return types.AuthenticatorUnknown, nil, false
	}
	return types.ParseAuthenticatorKind(raw), raw, true
}

// ClassifyAuthenticator classifies the authenticator a smart account's
// credential selects. A missing entry is classical.
func (k Keeper) ClassifyAuthenticator(ctx sdk.Context, account sdk.AccAddress, id uint8) types.SignatureClass {
	_, raw, found := k.ContractAuthenticator(ctx, account, id)
	if !found {
		return types.SignatureClassical
	}
	return k.ClassifyAuthenticatorValue(ctx, raw)
}

// ClassifyAuthenticatorValue classifies one stored authenticator value (the
// contract's raw JSON). MlDsa65 is post-quantum. Jwt is post-quantum only when
// its x/jwk audience exists and every key that verifies its tokens is
// ML-DSA-65. Every other kind, including an unknown one, is classical.
func (k Keeper) ClassifyAuthenticatorValue(ctx sdk.Context, raw []byte) types.SignatureClass {
	switch types.ParseAuthenticatorKind(raw) {
	case types.AuthenticatorMlDsa65:
		return types.SignaturePostQuantum
	case types.AuthenticatorJwt:
		aud, ok := types.JwtAudience(raw)
		if !ok {
			return types.SignatureClassical
		}
		audience, found := k.jwk.GetAudience(ctx, aud)
		if !found {
			return types.SignatureClassical
		}
		// A bound audience verifies with its issuer's tracked keys, not with
		// the key stored on it.
		postQuantum := types.AudienceKeyIsPostQuantum(audience.Key)
		if audience.IssuerId != "" {
			postQuantum = k.jwk.IssuerKeysArePostQuantum(ctx, audience.IssuerId)
		}
		if !postQuantum {
			return types.SignatureClassical
		}
		return types.SignaturePostQuantum
	default:
		return types.SignatureClassical
	}
}
