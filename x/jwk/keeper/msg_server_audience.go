package keeper

import (
	"context"
	"crypto/sha256"
	"fmt"

	errorsmod "cosmossdk.io/errors"

	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"

	"github.com/burnt-labs/xion/x/jwk/types"
)

func (k msgServer) CreateAudienceClaim(goCtx context.Context, msg *types.MsgCreateAudienceClaim) (*types.MsgCreateAudienceClaimResponse, error) {
	ctx := sdk.UnwrapSDKContext(goCtx)

	isAuthority := msg.Admin == k.GetAuthority()
	if !isAuthority && !k.GetParams(ctx).AllowPublicClaims {
		return nil, errorsmod.Wrap(sdkerrors.ErrUnauthorized, "audience claims are created by the module authority")
	}

	// A deleted or renamed audience name can only be claimed again by the
	// module authority, whatever AllowPublicClaims says.
	if !isAuthority && k.IsRetiredAudience(ctx, msg.AudHash) {
		return nil, errorsmod.Wrap(sdkerrors.ErrUnauthorized, "audience name is retired")
	}

	// check if the audience is already claimed
	_, isFound := k.GetAudienceClaim(
		ctx,
		msg.AudHash,
	)
	if isFound {
		return nil, errorsmod.Wrap(sdkerrors.ErrInvalidRequest, "audience already claimed")
	}

	// extra gas consumed to dis-incentivize spamming
	ctx.GasMeter().ConsumeGas(k.GetDeploymentGas(ctx), fmt.Sprintf("gas for audience in jwt verifier %b", msg.AudHash))

	addr, err := sdk.AccAddressFromBech32(msg.Admin)
	if err != nil {
		return nil, err
	}
	k.SetAudienceClaim(ctx, msg.AudHash, addr)

	return &types.MsgCreateAudienceClaimResponse{}, nil
}

func (k msgServer) DeleteAudienceClaim(goCtx context.Context, msg *types.MsgDeleteAudienceClaim) (*types.MsgDeleteAudienceClaimResponse, error) {
	ctx := sdk.UnwrapSDKContext(goCtx)

	// Check if the value exists
	valFound, isFound := k.GetAudienceClaim(
		ctx,
		msg.AudHash,
	)
	if !isFound {
		return nil, errorsmod.Wrap(sdkerrors.ErrKeyNotFound, "index not set")
	}

	// Checks if the msg admin is the same as the current owner
	if msg.Admin != valFound.Signer {
		return nil, errorsmod.Wrap(sdkerrors.ErrUnauthorized, "incorrect owner")
	}

	k.RemoveAudienceClaim(
		ctx,
		msg.AudHash,
	)

	return &types.MsgDeleteAudienceClaimResponse{}, nil
}

func (k msgServer) CreateAudience(goCtx context.Context, msg *types.MsgCreateAudience) (*types.MsgCreateAudienceResponse, error) {
	ctx := sdk.UnwrapSDKContext(goCtx)

	// Check if the value already exists
	_, isFound := k.GetAudience(
		ctx,
		msg.Aud,
	)
	if isFound {
		return nil, errorsmod.Wrap(sdkerrors.ErrInvalidRequest, "audience already created")
	}

	audHash := sha256.Sum256([]byte(msg.Aud))

	claim, isFound := k.GetAudienceClaim(ctx, audHash[:])
	if !isFound {
		return nil, errorsmod.Wrapf(sdkerrors.ErrNotFound, "claim not found for aud %s", msg.Aud)
	}

	if claim.Signer != msg.Admin {
		return nil, errorsmod.Wrapf(sdkerrors.ErrorInvalidSigner, "expected %s, got %s", claim.Signer, msg.Admin)
	}

	audience := types.Audience{
		Admin: msg.Admin,
		Aud:   msg.Aud,
		Key:   msg.Key,
	}

	// Same charge as CreateAudienceClaim, to price audience creation.
	ctx.GasMeter().ConsumeGas(k.GetDeploymentGas(ctx), "jwk/CreateAudience")

	k.SetAudience(
		ctx,
		audience,
	)
	return &types.MsgCreateAudienceResponse{Audience: &audience}, nil
}

func (k msgServer) UpdateAudience(goCtx context.Context, msg *types.MsgUpdateAudience) (*types.MsgUpdateAudienceResponse, error) {
	ctx := sdk.UnwrapSDKContext(goCtx)

	// Check if the value exists
	valFound, isFound := k.GetAudience(
		ctx,
		msg.Aud,
	)
	if !isFound {
		return nil, errorsmod.Wrap(sdkerrors.ErrKeyNotFound, "index not set")
	}

	// Checks if the msg signer is the same as the current owner
	if msg.Admin != valFound.Admin {
		return nil, errorsmod.Wrap(sdkerrors.ErrUnauthorized, "incorrect owner")
	}

	if valFound.IssuerId != "" && msg.Key != valFound.Key {
		return nil, errorsmod.Wrap(sdkerrors.ErrUnauthorized, "the key of an issuer-bound audience comes from its tracked key set")
	}

	// updates based on new values provided, potentially admin, aud and key
	audience := types.Audience{
		Admin:    msg.NewAdmin,
		Aud:      msg.Aud,
		Key:      msg.Key,
		IssuerId: valFound.IssuerId,
	}

	// if changing the aud, make sure a claim exists under this admin, and that it won't override
	if msg.NewAud != "" {
		// Check if the value already exists
		_, isFound := k.GetAudience(
			ctx,
			msg.NewAud,
		)
		if isFound {
			return nil, errorsmod.Wrap(sdkerrors.ErrInvalidRequest, "audience already created")
		}

		audHash := sha256.Sum256([]byte(msg.NewAud))

		claim, isFound := k.GetAudienceClaim(ctx, audHash[:])
		if !isFound {
			return nil, errorsmod.Wrapf(sdkerrors.ErrNotFound, "claim not found for aud %s", msg.Aud)
		}

		if claim.Signer != msg.Admin {
			return nil, errorsmod.Wrapf(sdkerrors.ErrorInvalidSigner, "expected %s, got %s", claim.Signer, msg.Admin)
		}

		formerAdmin, err := sdk.AccAddressFromBech32(valFound.Admin)
		if err != nil {
			return nil, errorsmod.Wrapf(sdkerrors.ErrInvalidAddress, "invalid audience admin address (%s)", err)
		}

		k.RemoveAudience(ctx, valFound.Aud)
		// Remove the old audience's claim so it does not become an orphan.
		oldAudHash := sha256.Sum256([]byte(valFound.Aud))
		k.RemoveAudienceClaim(ctx, oldAudHash[:])
		// Retire the old name: only the module authority can claim it again.
		k.SetRetiredAudience(ctx, oldAudHash[:], formerAdmin)
		audience.Aud = msg.NewAud
	}

	// If the admin is changing, transfer the audience claim to the new admin.
	// Without this, the old admin retains the claim and could re-create the
	// audience, while the new admin cannot manage the audience claim.
	if msg.NewAdmin != msg.Admin {
		newAdminAddr, err := sdk.AccAddressFromBech32(msg.NewAdmin)
		if err != nil {
			return nil, errorsmod.Wrapf(sdkerrors.ErrInvalidAddress, "invalid new admin address (%s)", err)
		}
		// Compute the hash for the audience that is being transferred.
		effectiveAud := audience.Aud
		audHash := sha256.Sum256([]byte(effectiveAud))
		// Remove old admin's claim and install the new admin's claim.
		k.RemoveAudienceClaim(ctx, audHash[:])
		k.SetAudienceClaim(ctx, audHash[:], newAdminAddr)
	}

	k.SetAudience(ctx, audience)

	return &types.MsgUpdateAudienceResponse{Audience: &audience}, nil
}

func (k msgServer) DeleteAudience(goCtx context.Context, msg *types.MsgDeleteAudience) (*types.MsgDeleteAudienceResponse, error) {
	ctx := sdk.UnwrapSDKContext(goCtx)

	// Check if the value exists
	valFound, isFound := k.GetAudience(
		ctx,
		msg.Aud,
	)
	if !isFound {
		return nil, errorsmod.Wrap(sdkerrors.ErrKeyNotFound, "index not set")
	}

	// Checks if the msg admin is the same as the current owner
	if msg.Admin != valFound.Admin {
		return nil, errorsmod.Wrap(sdkerrors.ErrUnauthorized, "incorrect owner")
	}

	formerAdmin, err := sdk.AccAddressFromBech32(valFound.Admin)
	if err != nil {
		return nil, errorsmod.Wrapf(sdkerrors.ErrInvalidAddress, "invalid audience admin address (%s)", err)
	}

	k.RemoveAudience(
		ctx,
		msg.Aud,
	)

	// Also remove the audience claim and retire the name: only the module
	// authority can claim it again.
	audHash := sha256.Sum256([]byte(msg.Aud))
	k.RemoveAudienceClaim(ctx, audHash[:])
	k.SetRetiredAudience(ctx, audHash[:], formerAdmin)

	return &types.MsgDeleteAudienceResponse{}, nil
}
