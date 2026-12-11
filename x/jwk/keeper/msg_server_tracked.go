package keeper

import (
	"context"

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
// Binding needs verification against tracked keys, which is not built yet,
// so the authority's request is refused for now.
func (k msgServer) SetAudienceIssuer(_ context.Context, msg *types.MsgSetAudienceIssuer) (*types.MsgSetAudienceIssuerResponse, error) {
	if err := k.checkAuthority(msg.Authority); err != nil {
		return nil, err
	}
	return nil, errorsmod.Wrap(sdkerrors.ErrInvalidRequest, "audience binding is not enabled yet")
}
