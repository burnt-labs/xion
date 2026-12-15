package keeper

import (
	"context"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"

	"cosmossdk.io/collections"
	"cosmossdk.io/errors"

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

// RevokeDkimPubKey implements types.MsgServer.
func (ms msgServer) RevokeDkimPubKey(ctx context.Context, msg *types.MsgRevokeDkimPubKey) (*types.MsgRevokeDkimPubKeyResponse, error) {
	// providing a domain and private key revokes all pubkeys for that domain
	// that match the private key

	params, err := ms.k.GetParams(ctx)
	if err != nil {
		return nil, err
	}

	var privateKey *rsa.PrivateKey
	d, _ := pem.Decode(msg.PrivKey)
	if d == nil {
		return nil, errors.Wrap(types.ErrParsingPrivKey, "failed to decode pem private key")
	}
	if key, err := x509.ParsePKCS1PrivateKey(d.Bytes); err != nil {
		if key, err := x509.ParsePKCS8PrivateKey(d.Bytes); err != nil {
			return nil, errors.Wrap(types.ErrParsingPrivKey, "failed to parse private key")
		} else {
			rsaKey, ok := key.(*rsa.PrivateKey)
			if !ok {
				return nil, errors.Wrap(types.ErrParsingPrivKey, "key is not an RSA private key")
			}
			privateKey = rsaKey
		}
	} else {
		privateKey = key
	}

	publicKey := &privateKey.PublicKey
	canonicalKey, err := types.CanonicalizeRSAPublicKey(publicKey)
	if err != nil {
		return nil, err
	}

	iter, err := ms.k.DkimPubKeys.Iterate(ctx, collections.NewPrefixedPairRange[string, string](msg.Domain))
	if err != nil {
		return nil, err
	}
	defer iter.Close()

	kvs, err := iter.KeyValues()
	if err != nil {
		return nil, err
	}
	revoked := false
	for i := range kvs {
		pubKeyBytes, err := types.DecodePubKeyWithLimit(kvs[i].Value.PubKey, params.MaxPubkeySizeBytes)
		if err != nil {
			return nil, err
		}
		storedKey, err := types.ParseRSAPublicKey(pubKeyBytes)
		if err != nil {
			return nil, err
		}
		if storedKey.E == publicKey.E && storedKey.N.Cmp(publicKey.N) == 0 {
			if err := ms.k.DkimPubKeys.Remove(ctx, kvs[i].Key); err != nil {
				return nil, err
			}
			if !revoked {
				if err := ms.k.RevokedKeys.Set(ctx, canonicalKey, true); err != nil {
					return nil, err
				}
				revoked = true
			}
		}
	}

	return &types.MsgRevokeDkimPubKeyResponse{}, nil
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
