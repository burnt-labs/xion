package keeper

import (
	"bytes"
	"sort"

	"github.com/cosmos/cosmos-sdk/store/v2/prefix"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/burnt-labs/xion/x/jwk/types"
)

func (k Keeper) trustedIssuerStore(ctx sdk.Context) prefix.Store {
	return prefix.NewStore(ctx.KVStore(k.storeKey), types.KeyPrefix(types.TrustedIssuerKeyPrefix))
}

func (k Keeper) trackedJWKSStore(ctx sdk.Context) prefix.Store {
	return prefix.NewStore(ctx.KVStore(k.storeKey), types.KeyPrefix(types.TrackedJWKSKeyPrefix))
}

func (k Keeper) validatorObservationStore(ctx sdk.Context) prefix.Store {
	return prefix.NewStore(ctx.KVStore(k.storeKey), types.KeyPrefix(types.ValidatorObservationKeyPrefix))
}

// SetTrustedIssuer stores a trusted issuer, replacing any record with its id.
func (k Keeper) SetTrustedIssuer(ctx sdk.Context, ti types.TrustedIssuer) {
	k.trustedIssuerStore(ctx).Set(types.TrustedIssuerKey(ti.Id), k.cdc.MustMarshal(&ti))
}

// GetTrustedIssuer returns the trusted issuer with the given id.
func (k Keeper) GetTrustedIssuer(ctx sdk.Context, id string) (types.TrustedIssuer, bool) {
	var ti types.TrustedIssuer
	bz := k.trustedIssuerStore(ctx).Get(types.TrustedIssuerKey(id))
	if bz == nil {
		return ti, false
	}
	k.cdc.MustUnmarshal(bz, &ti)
	return ti, true
}

// GetAllTrustedIssuers returns every trusted issuer in ascending id order.
func (k Keeper) GetAllTrustedIssuers(ctx sdk.Context) []types.TrustedIssuer {
	it := storetypes.KVStorePrefixIterator(k.trustedIssuerStore(ctx), nil)
	defer it.Close()

	var list []types.TrustedIssuer
	for ; it.Valid(); it.Next() {
		var ti types.TrustedIssuer
		k.cdc.MustUnmarshal(it.Value(), &ti)
		list = append(list, ti)
	}
	// Store keys are id + "/", whose order differs from id order when one id
	// extends another with a character below "/" (for example "a" and "a-b").
	sort.Slice(list, func(i, j int) bool { return list[i].Id < list[j].Id })
	return list
}

// countTrustedIssuers returns the number of trusted issuers.
func (k Keeper) countTrustedIssuers(ctx sdk.Context) int {
	it := storetypes.KVStorePrefixIterator(k.trustedIssuerStore(ctx), nil)
	defer it.Close()

	n := 0
	for ; it.Valid(); it.Next() {
		n++
	}
	return n
}

// RemoveTrustedIssuer deletes a trusted issuer, its tracked key set and its
// validator observations.
func (k Keeper) RemoveTrustedIssuer(ctx sdk.Context, id string) {
	k.trustedIssuerStore(ctx).Delete(types.TrustedIssuerKey(id))
	k.trackedJWKSStore(ctx).Delete(types.TrackedJWKSKey(id))
	k.deleteValidatorObservations(ctx, id)
}

// GetTrackedJWKS returns an issuer's committed key set.
func (k Keeper) GetTrackedJWKS(ctx sdk.Context, id string) (types.TrackedJWKS, bool) {
	var t types.TrackedJWKS
	bz := k.trackedJWKSStore(ctx).Get(types.TrackedJWKSKey(id))
	if bz == nil {
		return t, false
	}
	k.cdc.MustUnmarshal(bz, &t)
	return t, true
}

// SetTrackedJWKS stores an issuer's committed key set.
func (k Keeper) SetTrackedJWKS(ctx sdk.Context, t types.TrackedJWKS) {
	k.trackedJWKSStore(ctx).Set(types.TrackedJWKSKey(t.IssuerId), k.cdc.MustMarshal(&t))
}

// GetAllTrackedJWKS returns every committed key set in ascending issuer id
// order.
func (k Keeper) GetAllTrackedJWKS(ctx sdk.Context) []types.TrackedJWKS {
	it := storetypes.KVStorePrefixIterator(k.trackedJWKSStore(ctx), nil)
	defer it.Close()

	var list []types.TrackedJWKS
	for ; it.Valid(); it.Next() {
		var t types.TrackedJWKS
		k.cdc.MustUnmarshal(it.Value(), &t)
		list = append(list, t)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].IssuerId < list[j].IssuerId })
	return list
}

// SetValidatorObservations replaces an issuer's recorded observation snapshot.
func (k Keeper) SetValidatorObservations(ctx sdk.Context, issuerID string, obs []types.ValidatorObservation) {
	k.deleteValidatorObservations(ctx, issuerID)
	store := k.validatorObservationStore(ctx)
	for i := range obs {
		store.Set(types.ValidatorObservationKey(issuerID, obs[i].ValidatorConsAddress), k.cdc.MustMarshal(&obs[i]))
	}
}

// GetValidatorObservations returns an issuer's recorded observation snapshot,
// ordered by validator consensus address.
func (k Keeper) GetValidatorObservations(ctx sdk.Context, issuerID string) []types.ValidatorObservation {
	it := storetypes.KVStorePrefixIterator(k.validatorObservationStore(ctx), types.ValidatorObservationIssuerPrefix(issuerID))
	defer it.Close()

	var list []types.ValidatorObservation
	for ; it.Valid(); it.Next() {
		var o types.ValidatorObservation
		k.cdc.MustUnmarshal(it.Value(), &o)
		list = append(list, o)
	}
	return list
}

func (k Keeper) deleteValidatorObservations(ctx sdk.Context, issuerID string) {
	store := k.validatorObservationStore(ctx)
	it := storetypes.KVStorePrefixIterator(store, types.ValidatorObservationIssuerPrefix(issuerID))
	var keys [][]byte
	for ; it.Valid(); it.Next() {
		keys = append(keys, bytes.Clone(it.Key()))
	}
	it.Close()
	for _, key := range keys {
		store.Delete(key)
	}
}
