package keeper

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"

	corestore "cosmossdk.io/core/store"

	"github.com/cosmos/cosmos-sdk/codec"
	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/burnt-labs/xion/x/jwk/types"
)

type Migrator struct {
	k            Keeper
	legacyParams corestore.KVStoreService
	amino        *codec.LegacyAmino
}

func NewMigrator(k Keeper, legacyParams corestore.KVStoreService, amino *codec.LegacyAmino) Migrator {
	return Migrator{k: k, legacyParams: legacyParams, amino: amino}
}

func (m Migrator) Migrate3To4(ctx sdk.Context) error {
	params := types.DefaultParams()
	store := m.legacyParams.OpenKVStore(ctx)
	for _, field := range []struct {
		key   string
		value *uint64
	}{
		{"jwk/TimeOffset", &params.TimeOffset},
		{"jwk/DeploymentGas", &params.DeploymentGas},
	} {
		bz, err := store.Get([]byte(field.key))
		if err != nil {
			return fmt.Errorf("read %s: %w", field.key, err)
		}
		if bz != nil {
			if err := m.amino.UnmarshalJSON(bz, field.value); err != nil {
				return fmt.Errorf("decode %s: %w", field.key, err)
			}
		}
	}
	return m.k.SetParams(ctx, params)
}

const (
	// EventTypeUnbackedClaimRemoved is emitted once for every audience claim
	// Migrate4To5 removes.
	EventTypeUnbackedClaimRemoved = "jwk_unbacked_audience_claim_removed"

	AttributeKeyAudHash = "aud_hash"
	AttributeKeySigner  = "signer"
)

// Migrate4To5 removes every audience claim that has no audience and is not
// held by the module authority.
//
// Before v35 any account could claim an audience name, and CreateAudience
// accepts any claim held by its sender. A claim taken then and never used
// would still let its holder create that audience once claims are issued by
// the module authority only. A claim with an audience is kept: it moves with
// the audience (UpdateAudience) and is removed with it (DeleteAudience).
//
// Nothing is removed while AllowPublicClaims is on, since any account may then
// claim a free name anyway.
func (m Migrator) Migrate4To5(ctx sdk.Context) error {
	if m.k.GetParams(ctx).AllowPublicClaims {
		ctx.Logger().Info("x/jwk v4 -> v5: public audience claims are allowed, keeping every claim")
		return nil
	}

	audiences := map[[sha256.Size]byte]bool{}
	for _, audience := range m.k.GetAllAudience(ctx) {
		audiences[sha256.Sum256([]byte(audience.Aud))] = true
	}

	authority := m.k.GetAuthority()
	removed := 0
	// GetAllAudienceClaims reads the whole list before anything is removed.
	for _, claim := range m.k.GetAllAudienceClaims(ctx) {
		if claim.Signer == authority {
			continue
		}
		if len(claim.AudHash) == sha256.Size && audiences[[sha256.Size]byte(claim.AudHash)] {
			continue
		}
		m.k.RemoveAudienceClaim(ctx, claim.AudHash)
		ctx.EventManager().EmitEvent(sdk.NewEvent(
			EventTypeUnbackedClaimRemoved,
			sdk.NewAttribute(AttributeKeyAudHash, hex.EncodeToString(claim.AudHash)),
			sdk.NewAttribute(AttributeKeySigner, claim.Signer),
		))
		removed++
	}

	ctx.Logger().Info("x/jwk v4 -> v5: removed audience claims with no audience", "removed", removed)
	return nil
}

// Migrate5To6 sets the trusted-issuer tracking parameters to their defaults.
// Every other parameter and every audience and claim record is left as is.
func (m Migrator) Migrate5To6(ctx sdk.Context) error {
	return m.k.SetParams(ctx, m.k.GetParams(ctx).WithTrackingDefaults())
}
