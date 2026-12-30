package keeper

import (
	"context"
	"crypto/rsa"
	"strconv"

	"cosmossdk.io/collections"
	"cosmossdk.io/errors"

	sdk "github.com/cosmos/cosmos-sdk/types"
	govtypes "github.com/cosmos/cosmos-sdk/x/gov/types"

	"github.com/burnt-labs/xion/x/dkim/types"
)

type msgServer struct {
	k Keeper
}

var _ types.MsgServer = msgServer{}

// NewMsgServerImpl returns an implementation of the module MsgServer interface.
func NewMsgServerImpl(keeper Keeper) types.MsgServer {
	return &msgServer{k: keeper}
}

func SaveDkimPubKey(ctx context.Context, dkimKey types.DkimPubKey, k *Keeper) (bool, error) {
	key := collections.Join(dkimKey.Domain, dkimKey.Selector)
	//nolint:govet // copylocks: unavoidable when storing protobuf messages in collections.Map
	if err := k.DkimPubKeys.Set(ctx, key, dkimKey); err != nil {
		return false, err
	}
	return true, nil
}

func SaveDkimPubKeys(ctx context.Context, dkimKeys []types.DkimPubKey, k *Keeper) (bool, error) {
	for _, dkimKey := range dkimKeys {
		if isSaved, err := SaveDkimPubKey(ctx, dkimKey, k); !isSaved {
			return false, err
		}
	}
	return true, nil
}

// AddDkimPubKey implements types.MsgServer.
func (ms msgServer) AddDkimPubKeys(ctx context.Context, msg *types.MsgAddDkimPubKeys) (*types.MsgAddDkimPubKeysResponse, error) {
	if ms.k.authority != msg.Authority {
		return nil, errors.Wrapf(govtypes.ErrInvalidSigner, "invalid authority; expected %s, got %s", ms.k.authority, msg.Authority)
	}

	params, err := ms.k.GetParams(ctx)
	if err != nil {
		return nil, err
	}

	// Validate all DKIM public keys before saving
	if err := types.ValidateDkimPubKeysWithRevocation(ctx, msg.DkimPubkeys, params, func(c context.Context, pubKey string) (bool, error) {
		return ms.k.RevokedKeys.Has(c, pubKey)
	}, true); err != nil {
		return nil, err
	}

	// Compute PoseidonHash for each record before saving
	for i := range msg.DkimPubkeys {
		hash, err := types.ComputePoseidonHash(msg.DkimPubkeys[i].PubKey)
		if err != nil {
			return nil, errors.Wrapf(types.ErrInvalidPubKey, "failed to compute poseidon hash for key %s/%s: %s",
				msg.DkimPubkeys[i].Domain, msg.DkimPubkeys[i].Selector, err.Error())
		}
		msg.DkimPubkeys[i].PoseidonHash = hash.Bytes()
	}

	_, err = SaveDkimPubKeys(ctx, msg.DkimPubkeys, &ms.k)
	if err != nil {
		return nil, err
	}
	return &types.MsgAddDkimPubKeysResponse{}, nil
}

// RemoveDkimPubKey implements types.MsgServer.
func (ms msgServer) RemoveDkimPubKey(ctx context.Context, msg *types.MsgRemoveDkimPubKey) (*types.MsgRemoveDkimPubKeyResponse, error) {
	if ms.k.authority != msg.Authority {
		return nil, errors.Wrapf(govtypes.ErrInvalidSigner, "invalid authority; expected %s, got %s", ms.k.authority, msg.Authority)
	}
	key := collections.Join(msg.Domain, msg.Selector)
	if err := ms.k.DkimPubKeys.Remove(ctx, key); err != nil {
		return nil, err
	}
	return &types.MsgRemoveDkimPubKeyResponse{}, nil
}

// RevokeDkimPubKey implements types.MsgServer. Only the module authority may
// revoke. Every record for msg.Domain whose key matches the submitted private
// key is removed, and the key is recorded in RevokedKeys even when no record
// matches, so it cannot be registered later.
func (ms msgServer) RevokeDkimPubKey(ctx context.Context, msg *types.MsgRevokeDkimPubKey) (*types.MsgRevokeDkimPubKeyResponse, error) {
	if ms.k.authority != msg.Signer {
		return nil, errors.Wrapf(govtypes.ErrInvalidSigner, "invalid authority; expected %s, got %s", ms.k.authority, msg.Signer)
	}

	privateKey, err := types.ParseRevocationPrivateKey(msg.PrivKey)
	if err != nil {
		return nil, err
	}
	publicKey := &privateKey.PublicKey
	canonicalKey, err := types.CanonicalizeRSAPublicKey(publicKey)
	if err != nil {
		return nil, err
	}

	matches, err := ms.matchingRecords(ctx, msg.Domain, publicKey)
	if err != nil {
		return nil, err
	}

	attrs := []sdk.Attribute{
		sdk.NewAttribute(types.AttributeKeyDomain, msg.Domain),
		sdk.NewAttribute(types.AttributeKeyKeyHash, canonicalKey),
	}
	for _, key := range matches {
		if err := ms.k.DkimPubKeys.Remove(ctx, key); err != nil {
			return nil, err
		}
		attrs = append(attrs, sdk.NewAttribute(types.AttributeKeySelector, key.K2()))
	}

	if err := ms.k.RevokedKeys.Set(ctx, canonicalKey, true); err != nil {
		return nil, err
	}

	attrs = append(attrs, sdk.NewAttribute(types.AttributeKeyRemovedCount, strconv.Itoa(len(matches))))
	sdk.UnwrapSDKContext(ctx).EventManager().EmitEvent(sdk.NewEvent(types.EventTypeRevokeDkimPubKey, attrs...))

	return &types.MsgRevokeDkimPubKeyResponse{}, nil
}

// matchingRecords returns the keys of the records for domain whose public key
// equals publicKey. A record that cannot be decoded, or whose key cannot be
// read as RSA, cannot match: it is logged and skipped so it does not block
// revoking the others. Keys are collected before any record is removed, so the
// store does not change while it is iterated.
func (ms msgServer) matchingRecords(ctx context.Context, domain string, publicKey *rsa.PublicKey) ([]collections.Pair[string, string], error) {
	iter, err := ms.k.DkimPubKeys.Iterate(ctx, collections.NewPrefixedPairRange[string, string](domain))
	if err != nil {
		return nil, err
	}
	defer iter.Close()

	var matches []collections.Pair[string, string]
	for ; iter.Valid(); iter.Next() {
		key, err := iter.Key()
		if err != nil {
			ms.k.Logger().Warn("skipping DKIM record with an undecodable key during revocation",
				"domain", domain, "error", err.Error())
			continue
		}
		record, err := iter.Value()
		if err != nil {
			ms.k.Logger().Warn("skipping undecodable DKIM record during revocation",
				"domain", key.K1(), "selector", key.K2(), "error", err.Error())
			continue
		}
		storedKey, err := storedRSAPublicKey(record)
		if err != nil {
			ms.k.Logger().Warn("skipping DKIM record whose key cannot be read during revocation",
				"domain", key.K1(), "selector", key.K2(), "error", err.Error())
			continue
		}
		if storedKey.E == publicKey.E && storedKey.N.Cmp(publicKey.N) == 0 {
			matches = append(matches, key)
		}
	}
	return matches, nil
}

// storedRSAPublicKey reads the RSA public key of a stored record. Stored
// records were size-checked when they were registered, so no limit applies.
func storedRSAPublicKey(record types.DkimPubKey) (*rsa.PublicKey, error) {
	pubKeyBytes, err := types.DecodePubKey(record.PubKey)
	if err != nil {
		return nil, err
	}
	return types.ParseRSAPublicKey(pubKeyBytes)
}

// UnrevokeDkimPubKey implements types.MsgServer. Only the module authority may
// unrevoke. It removes the key from RevokedKeys and does not restore any
// record: a proposal that restores a key also carries MsgAddDkimPubKeys.
func (ms msgServer) UnrevokeDkimPubKey(ctx context.Context, msg *types.MsgUnrevokeDkimPubKey) (*types.MsgUnrevokeDkimPubKeyResponse, error) {
	if ms.k.authority != msg.Authority {
		return nil, errors.Wrapf(govtypes.ErrInvalidSigner, "invalid authority; expected %s, got %s", ms.k.authority, msg.Authority)
	}

	canonicalKey, err := types.ParseUnrevokePubKey(msg.PubKey)
	if err != nil {
		return nil, err
	}

	revoked, err := ms.k.RevokedKeys.Has(ctx, canonicalKey)
	if err != nil {
		return nil, err
	}
	if !revoked {
		return nil, errors.Wrap(types.ErrKeyNotRevoked, canonicalKey)
	}
	if err := ms.k.RevokedKeys.Remove(ctx, canonicalKey); err != nil {
		return nil, err
	}

	sdk.UnwrapSDKContext(ctx).EventManager().EmitEvent(sdk.NewEvent(
		types.EventTypeUnrevokeDkimPubKey,
		sdk.NewAttribute(types.AttributeKeyKeyHash, canonicalKey),
	))

	return &types.MsgUnrevokeDkimPubKeyResponse{}, nil
}

func (ms msgServer) UpdateParams(ctx context.Context, msg *types.MsgUpdateParams) (*types.MsgUpdateParamsResponse, error) {
	if ms.k.authority != msg.Authority {
		return nil, errors.Wrapf(govtypes.ErrInvalidSigner, "invalid authority; expected %s, got %s", ms.k.authority, msg.Authority)
	}

	if msg.Params.MaxPubkeySizeBytes == 0 {
		msg.Params.MaxPubkeySizeBytes = types.DefaultMaxPubKeySizeBytes
	}

	if err := msg.Params.Validate(); err != nil {
		return nil, errors.Wrap(types.ErrInvalidParams, err.Error())
	}

	if err := ms.k.ValidateVKeyAuthority(ctx, msg.Params.VkeyIdentifier); err != nil {
		return nil, errors.Wrap(err, "invalid vkey_identifier")
	}

	if err := ms.k.SetParams(ctx, msg.Params); err != nil {
		return nil, err
	}

	return &types.MsgUpdateParamsResponse{}, nil
}
