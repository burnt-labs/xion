package v3

import (
	"fmt"
	"strconv"

	"cosmossdk.io/collections"
	errorsmod "cosmossdk.io/errors"

	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/burnt-labs/xion/x/dkim/types"
)

const (
	// YahooDomain and YahooS2048Selector name the DKIM record this migration adds.
	YahooDomain        = "yahoo.com"
	YahooS2048Selector = "s2048"

	// EventTypeWeakKeyRemoved is emitted once for every DKIM record the
	// migration removes because its RSA key is below the minimum size.
	EventTypeWeakKeyRemoved = "dkim_weak_key_removed"

	AttributeKeyDomain   = "domain"
	AttributeKeySelector = "selector"
	AttributeKeyKeyBits  = "key_bits"
	AttributeKeyMinBits  = "min_bits"
)

// MigrateStore performs in-place migrations for the DKIM module from v2 to v3.
//
// It first registers Yahoo's 2048-bit s2048 key, then removes every stored
// record whose RSA key is below types.DefaultMinRSAKeyBits. The order matters:
// on networks that hold only Yahoo's 1024-bit s1024 selector, s2048 is in place
// before s1024 is removed.
func MigrateStore(
	ctx sdk.Context,
	paramsCollection collections.Item[types.Params],
	dkimPubKeys collections.Map[collections.Pair[string, string], types.DkimPubKey],
	revokedKeys collections.Map[string, bool],
) error {
	ctx.Logger().Info("Running DKIM module migration from v2 to v3")

	if err := addYahooS2048(ctx, paramsCollection, dkimPubKeys, revokedKeys); err != nil {
		return err
	}

	removed, err := removeWeakKeys(ctx, dkimPubKeys)
	if err != nil {
		return err
	}

	ctx.Logger().Info("DKIM module migration from v2 to v3 completed successfully", "weak_keys_removed", removed)
	return nil
}

// addYahooS2048 registers Yahoo's s2048 key, taken from the default genesis
// records. The record goes through the same validation as MsgAddDkimPubKeys
// (including the minimum RSA key size). It is left alone when the selector is
// already registered, and skipped when governance has revoked the key.
func addYahooS2048(
	ctx sdk.Context,
	paramsCollection collections.Item[types.Params],
	dkimPubKeys collections.Map[collections.Pair[string, string], types.DkimPubKey],
	revokedKeys collections.Map[string, bool],
) error {
	key := collections.Join(YahooDomain, YahooS2048Selector)
	has, err := dkimPubKeys.Has(ctx, key)
	if err != nil {
		return err
	}
	if has {
		ctx.Logger().Info("DKIM record already registered, nothing to add", "domain", YahooDomain, "selector", YahooS2048Selector)
		return nil
	}

	record, err := defaultRecord(YahooDomain, YahooS2048Selector)
	if err != nil {
		return err
	}

	params, err := paramsCollection.Get(ctx)
	if err != nil {
		return err
	}

	err = types.ValidateDkimPubKeysWithRevocation(ctx, []types.DkimPubKey{record}, params, revokedKeys.Has, true)
	if errorsmod.IsOf(err, types.ErrInvalidatedKey) {
		ctx.Logger().Info("DKIM key has been revoked, not adding it", "domain", YahooDomain, "selector", YahooS2048Selector)
		return nil
	}
	if err != nil {
		return err
	}

	//nolint:govet // copylocks: unavoidable when storing protobuf messages in collections.Map
	if err := dkimPubKeys.Set(ctx, key, record); err != nil {
		return err
	}

	ctx.Logger().Info("Registered DKIM record", "domain", YahooDomain, "selector", YahooS2048Selector)
	return nil
}

// removeWeakKeys deletes every stored record whose RSA key is shorter than
// types.DefaultMinRSAKeyBits, emitting an EventTypeWeakKeyRemoved event for
// each. A record whose key cannot be decoded or is not an RSA key is left in
// place and logged: this migration only removes keys it can prove are short.
// It returns the number of records removed.
func removeWeakKeys(
	ctx sdk.Context,
	dkimPubKeys collections.Map[collections.Pair[string, string], types.DkimPubKey],
) (int, error) {
	type weakKey struct {
		key  collections.Pair[string, string]
		bits int
	}

	// Collect first, delete after: the store must not change while iterating.
	var weak []weakKey
	err := dkimPubKeys.Walk(ctx, nil, func(key collections.Pair[string, string], record types.DkimPubKey) (bool, error) {
		bits, err := rsaKeyBits(record)
		if err != nil {
			ctx.Logger().Warn("Leaving DKIM record whose key cannot be read as RSA",
				"domain", key.K1(), "selector", key.K2(), "error", err.Error())
			return false, nil
		}
		if bits < types.DefaultMinRSAKeyBits {
			weak = append(weak, weakKey{key: key, bits: bits})
		}
		return false, nil
	})
	if err != nil {
		return 0, err
	}

	for _, w := range weak {
		if err := dkimPubKeys.Remove(ctx, w.key); err != nil {
			return 0, err
		}
		ctx.EventManager().EmitEvent(sdk.NewEvent(
			EventTypeWeakKeyRemoved,
			sdk.NewAttribute(AttributeKeyDomain, w.key.K1()),
			sdk.NewAttribute(AttributeKeySelector, w.key.K2()),
			sdk.NewAttribute(AttributeKeyKeyBits, strconv.Itoa(w.bits)),
			sdk.NewAttribute(AttributeKeyMinBits, strconv.Itoa(types.DefaultMinRSAKeyBits)),
		))
		ctx.Logger().Info("Removed DKIM record with an RSA key below the minimum size",
			"domain", w.key.K1(), "selector", w.key.K2(), "key_bits", w.bits, "min_bits", types.DefaultMinRSAKeyBits)
	}

	return len(weak), nil
}

// rsaKeyBits returns the modulus size of the record's RSA key. It does not
// apply the params' size limit: an oversized key is not a short one.
func rsaKeyBits(record types.DkimPubKey) (int, error) {
	if record.KeyType != types.KeyType_KEY_TYPE_RSA_UNSPECIFIED {
		return 0, types.ErrInvalidKeyType
	}
	pubKeyBytes, err := types.DecodePubKey(record.PubKey)
	if err != nil {
		return 0, err
	}
	rsaKey, err := types.ParseRSAPublicKey(pubKeyBytes)
	if err != nil {
		return 0, err
	}
	return rsaKey.N.BitLen(), nil
}

// defaultRecord returns the default genesis record for domain and selector,
// with its Poseidon hash already computed.
func defaultRecord(domain, selector string) (types.DkimPubKey, error) {
	for _, record := range types.DefaultDkimPubKeys() {
		if record.Domain == domain && record.Selector == selector {
			return record, nil
		}
	}
	return types.DkimPubKey{}, fmt.Errorf("no default DKIM record for %s/%s", domain, selector)
}
