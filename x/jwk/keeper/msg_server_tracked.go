package keeper

import (
	"context"
	"strconv"
	"strings"
	"time"

	errorsmod "cosmossdk.io/errors"

	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"

	"github.com/burnt-labs/xion/x/jwk/types"
)

func (k msgServer) checkAuthority(authority string) error {
	if authority != k.GetAuthority() {
		return errorsmod.Wrapf(types.ErrInvalidAuthority, "expected %s, got %s", k.GetAuthority(), authority)
	}
	return nil
}

// SetTrustedIssuer adds a trusted issuer or updates an existing one's
// jwks_uri and iss, keeping its pin and its tracked key set.
func (k msgServer) SetTrustedIssuer(goCtx context.Context, msg *types.MsgSetTrustedIssuer) (*types.MsgSetTrustedIssuerResponse, error) {
	ctx := sdk.UnwrapSDKContext(goCtx)
	if err := k.checkAuthority(msg.Authority); err != nil {
		return nil, err
	}

	ti := types.TrustedIssuer{Id: msg.Id, JwksUri: msg.JwksUri, Iss: msg.Iss}
	if err := types.ValidateTrustedIssuer(ti); err != nil {
		return nil, err
	}

	existing, found := k.GetTrustedIssuer(ctx, msg.Id)
	if found {
		ti.Pinned = existing.Pinned
	} else if k.countTrustedIssuers(ctx) >= types.MaxTrustedIssuers {
		return nil, errorsmod.Wrapf(sdkerrors.ErrInvalidRequest, "at most %d trusted issuers", types.MaxTrustedIssuers)
	}

	k.Keeper.SetTrustedIssuer(ctx, ti)
	return &types.MsgSetTrustedIssuerResponse{}, nil
}

// RemoveTrustedIssuer deletes a trusted issuer with its tracked key set and
// observations. Audiences bound to it then fail verification.
func (k msgServer) RemoveTrustedIssuer(goCtx context.Context, msg *types.MsgRemoveTrustedIssuer) (*types.MsgRemoveTrustedIssuerResponse, error) {
	ctx := sdk.UnwrapSDKContext(goCtx)
	if err := k.checkAuthority(msg.Authority); err != nil {
		return nil, err
	}
	if _, found := k.GetTrustedIssuer(ctx, msg.Id); !found {
		return nil, errorsmod.Wrapf(sdkerrors.ErrNotFound, "trusted issuer %s not found", msg.Id)
	}

	k.Keeper.RemoveTrustedIssuer(ctx, msg.Id)
	return &types.MsgRemoveTrustedIssuerResponse{}, nil
}

// SetIssuerPinned freezes or unfreezes a trusted issuer's committed key set.
func (k msgServer) SetIssuerPinned(goCtx context.Context, msg *types.MsgSetIssuerPinned) (*types.MsgSetIssuerPinnedResponse, error) {
	ctx := sdk.UnwrapSDKContext(goCtx)
	if err := k.checkAuthority(msg.Authority); err != nil {
		return nil, err
	}
	ti, found := k.GetTrustedIssuer(ctx, msg.Id)
	if !found {
		return nil, errorsmod.Wrapf(sdkerrors.ErrNotFound, "trusted issuer %s not found", msg.Id)
	}

	ti.Pinned = msg.Pinned
	k.Keeper.SetTrustedIssuer(ctx, ti)
	return &types.MsgSetIssuerPinnedResponse{}, nil
}

// SetAudienceIssuer binds an audience to a trusted issuer or unbinds it.
//
// Binding (issuer_id set) needs an empty key, an issuer with a committed key
// set and, when the audience's stored key parses, at least one stored key
// whose RFC 7638 thumbprint is in the issuer's active set. Every stored key
// that is in the set must also stay selectable for the tokens it verifies
// today (checkBindingCompatible), so binding cannot cut off tokens signed
// under a key the issuer still publishes. The stored key is kept for a later
// unbind.
//
// Unbinding (issuer_id empty) needs a valid key, which becomes the audience's
// key again.
func (k msgServer) SetAudienceIssuer(goCtx context.Context, msg *types.MsgSetAudienceIssuer) (*types.MsgSetAudienceIssuerResponse, error) {
	ctx := sdk.UnwrapSDKContext(goCtx)
	if err := k.checkAuthority(msg.Authority); err != nil {
		return nil, err
	}
	audience, found := k.GetAudience(ctx, msg.Aud)
	if !found {
		return nil, errorsmod.Wrapf(sdkerrors.ErrNotFound, "audience %s not found", msg.Aud)
	}

	if msg.IssuerId == "" {
		if audience.IssuerId == "" {
			return nil, errorsmod.Wrapf(sdkerrors.ErrInvalidRequest, "audience %s is not bound to an issuer", msg.Aud)
		}
		if msg.Key == "" {
			return nil, errorsmod.Wrap(sdkerrors.ErrInvalidRequest, "a key is required when unbinding an audience")
		}
		if err := types.ValidateAudienceKey(msg.Key); err != nil {
			return nil, err
		}
		audience.IssuerId = ""
		audience.Key = msg.Key
		k.SetAudience(ctx, audience)
		return &types.MsgSetAudienceIssuerResponse{}, nil
	}

	if msg.Key != "" {
		return nil, errorsmod.Wrap(sdkerrors.ErrInvalidRequest, "key must be empty when binding an audience to an issuer")
	}
	if _, found := k.GetTrustedIssuer(ctx, msg.IssuerId); !found {
		return nil, errorsmod.Wrapf(sdkerrors.ErrNotFound, "trusted issuer %s not found", msg.IssuerId)
	}
	tracked, found := k.GetTrackedJWKS(ctx, msg.IssuerId)
	if !found || len(tracked.Keys) == 0 {
		return nil, errorsmod.Wrapf(sdkerrors.ErrInvalidRequest, "trusted issuer %s has no committed keys", msg.IssuerId)
	}
	if stored, err := types.ParseAudienceKeys(audience.Key); err == nil {
		if err := checkBindingCompatible(stored, tracked, ctx.BlockTime()); err != nil {
			return nil, err
		}
	}

	audience.IssuerId = msg.IssuerId
	k.SetAudience(ctx, audience)
	return &types.MsgSetAudienceIssuerResponse{}, nil
}

// checkBindingCompatible checks that binding an audience to an issuer's
// committed set keeps verifying the tokens its stored keys verify today.
//
// A stored key and a tracked key are the same key when their RFC 7638
// thumbprints match; kids are not compared for that, because the issuer may
// publish its own kid for the key, and may publish one key under several
// kids or algorithms. At least one stored key must be in the active set. A
// bound audience then selects its key by header alg and kid (see
// audienceVerifier.selectKey), so each stored key that is in the set must
// also be selected for the tokens it verifies today:
//   - the issuer must publish the key with the stored key's algorithm;
//   - a stored key with a kid verifies tokens carrying that kid, so the
//     issuer must publish the key with that algorithm under the same kid;
//   - a stored key that verifies tokens without a kid must be the only bound
//     candidate (active, or retiring within its grace period at now) with its
//     algorithm. Such a key is a legacy single JWK, which verifies every token
//     whatever its kid, or the only stored key with its algorithm.
//
// Stored keys that are not in the active set are not checked: their tokens
// stop verifying at binding, as they would once the issuer dropped the key.
func checkBindingCompatible(stored *types.AudienceKeys, tracked types.TrackedJWKS, now time.Time) error {
	active := make(map[string][]types.AudienceVerifyKey, len(tracked.Keys))
	algCount := make(map[string]int, len(tracked.Keys)+len(tracked.Retiring))
	for _, tk := range tracked.Keys {
		key, err := types.ParseTrackedKey(tk)
		if err != nil {
			continue
		}
		algCount[key.Alg.String()]++
		if tp, err := types.KeyThumbprint(key); err == nil {
			active[tp] = append(active[tp], key)
		}
	}
	for _, r := range tracked.Retiring {
		if !r.Until.After(now) {
			continue
		}
		if key, err := types.ParseTrackedKey(types.TrackedKey{Kid: r.Kid, Jwk: r.Jwk}); err == nil {
			algCount[key.Alg.String()]++
		}
	}
	storedAlgCount := make(map[string]int, len(stored.Keys))
	for _, key := range stored.Keys {
		storedAlgCount[key.Alg.String()]++
	}

	matched := 0
	for _, key := range stored.Keys {
		tp, err := types.KeyThumbprint(key)
		if err != nil {
			continue
		}
		aliases, ok := active[tp]
		if !ok {
			continue
		}
		matched++
		if err := checkStoredKeySelected(key, aliases); err != nil {
			return err
		}
		alg := key.Alg.String()
		if (stored.Legacy || storedAlgCount[alg] == 1) && algCount[alg] > 1 {
			return errorsmod.Wrapf(sdkerrors.ErrInvalidRequest,
				"current audience key accepts tokens without a kid and the issuer has %d %s keys; tokens without a kid would be ambiguous", algCount[alg], key.Alg)
		}
	}
	if matched == 0 {
		return errorsmod.Wrap(sdkerrors.ErrInvalidRequest, "current audience key is not in the issuer's tracked set")
	}
	return nil
}

// checkStoredKeySelected checks that the issuer publishes stored key key,
// found in its active set as aliases (one entry per kid it is published
// under), with the key's algorithm and, when the key has a kid, under that
// kid.
func checkStoredKeySelected(key types.AudienceVerifyKey, aliases []types.AudienceVerifyKey) error {
	sameAlg := false
	for _, alias := range aliases {
		if alias.Alg != key.Alg {
			continue
		}
		if key.Kid == "" || alias.Kid == key.Kid {
			return nil
		}
		sameAlg = true
	}
	if !sameAlg {
		return errorsmod.Wrapf(sdkerrors.ErrInvalidRequest,
			"current audience key has algorithm %s but the issuer publishes it as %s", key.Alg, publishedAs(aliases, func(k types.AudienceVerifyKey) string { return k.Alg.String() }))
	}
	return errorsmod.Wrapf(sdkerrors.ErrInvalidRequest,
		"current audience key has kid %q but the issuer publishes it as %s; tokens carrying %q would stop verifying",
		key.Kid, publishedAs(aliases, func(k types.AudienceVerifyKey) string {
			if k.Alg != key.Alg {
				return ""
			}
			return strconv.Quote(k.Kid)
		}), key.Kid)
}

// publishedAs joins the non-empty values of field over aliases.
func publishedAs(aliases []types.AudienceVerifyKey, field func(types.AudienceVerifyKey) string) string {
	out := make([]string, 0, len(aliases))
	for _, alias := range aliases {
		if v := field(alias); v != "" {
			out = append(out, v)
		}
	}
	return strings.Join(out, ", ")
}
