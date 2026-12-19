package keeper

import (
	"sort"
	"time"

	errorsmod "cosmossdk.io/errors"

	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"

	"github.com/burnt-labs/xion/x/jwk/types"
)

// ApplyTrackedSetUpdate commits set as the issuer's active key set at the
// current block. Each key that leaves the active set keeps verifying until
// block time plus the grace period; a key that is back in the set leaves the
// retiring list. Keys are compared by kid and canonical JWK, so a key whose
// material the issuer replaced under the same kid retires too. The retiring
// list holds at most 2 × max_keys_per_issuer keys, dropping the earliest
// expiry first.
func (k Keeper) ApplyTrackedSetUpdate(ctx sdk.Context, issuerID string, set *types.CanonicalJWKS) error {
	if set == nil || len(set.Keys) == 0 {
		return errorsmod.Wrap(types.ErrEmptyJWKS, "refusing to commit an empty key set")
	}
	if _, found := k.GetTrustedIssuer(ctx, issuerID); !found {
		return errorsmod.Wrapf(sdkerrors.ErrNotFound, "trusted issuer %s not found", issuerID)
	}

	params := k.GetParams(ctx)
	now := ctx.BlockTime()
	until := now.Add(time.Duration(params.JwksKeyGracePeriodSeconds) * time.Second)

	// active maps each kid of the new set to its canonical JWK.
	active := make(map[string]string, len(set.Keys))
	for _, key := range set.Keys {
		active[key.Kid] = key.Jwk
	}
	isActive := func(kid, jwk string) bool {
		a, ok := active[kid]
		return ok && a == jwk
	}

	old, _ := k.GetTrackedJWKS(ctx, issuerID)
	retiring := make([]types.RetiringKey, 0, len(old.Retiring)+len(old.Keys))
	for _, r := range old.Retiring {
		if isActive(r.Kid, r.Jwk) || !r.Until.After(now) {
			continue
		}
		retiring = append(retiring, r)
	}
	for _, key := range old.Keys {
		if isActive(key.Kid, key.Jwk) {
			continue
		}
		retiring = append(retiring, types.RetiringKey{Kid: key.Kid, Jwk: key.Jwk, Until: until})
	}
	sortRetiring(retiring)
	if limit := 2 * int(params.MaxKeysPerIssuer); len(retiring) > limit {
		retiring = retiring[len(retiring)-limit:]
	}

	keys := make([]types.TrackedKey, len(set.Keys))
	copy(keys, set.Keys)
	k.SetTrackedJWKS(ctx, types.TrackedJWKS{
		IssuerId:      issuerID,
		Keys:          keys,
		SetHash:       append([]byte(nil), set.Hash[:]...),
		UpdatedHeight: ctx.BlockHeight(),
		UpdatedTime:   now,
		Retiring:      retiring,
	})
	return nil
}

// PruneRetiring drops every retiring key whose grace period has ended at the
// current block time.
func (k Keeper) PruneRetiring(ctx sdk.Context) {
	now := ctx.BlockTime()
	for _, tracked := range k.GetAllTrackedJWKS(ctx) {
		kept := tracked.Retiring[:0]
		for _, r := range tracked.Retiring {
			if r.Until.After(now) {
				kept = append(kept, r)
			}
		}
		if len(kept) == len(tracked.Retiring) {
			continue
		}
		tracked.Retiring = kept
		k.SetTrackedJWKS(ctx, tracked)
	}
}

// sortRetiring orders retiring keys by expiry, then kid.
func sortRetiring(r []types.RetiringKey) {
	sort.SliceStable(r, func(i, j int) bool {
		if !r[i].Until.Equal(r[j].Until) {
			return r[i].Until.Before(r[j].Until)
		}
		return r[i].Kid < r[j].Kid
	})
}
