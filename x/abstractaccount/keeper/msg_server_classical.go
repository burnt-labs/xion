package keeper

import (
	"context"

	"github.com/cosmos/cosmos-sdk/crypto/keys/mldsa65"
	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"

	"github.com/burnt-labs/xion/x/abstractaccount/types"
)

// --------------------------- SetClassicalPolicy ------------------------------

// SetClassicalPolicy sets the classical policy in either direction. Only the
// governance authority can call it. Pending guardian approvals are cleared.
func (ms msgServer) SetClassicalPolicy(goCtx context.Context, req *types.MsgSetClassicalPolicy) (*types.MsgSetClassicalPolicyResponse, error) {
	ctx := sdk.UnwrapSDKContext(goCtx)

	if req.Authority != ms.k.authority {
		return nil, sdkerrors.ErrUnauthorized.Wrapf("sender is not authority: expect %s, found %s", ms.k.authority, req.Authority)
	}

	if err := ms.k.applyClassicalPolicy(ctx, req.Policy, types.ClassicalPolicySourceGovernance); err != nil {
		return nil, err
	}

	return &types.MsgSetClassicalPolicyResponse{}, nil
}

// --------------------------- UpdateGuardianSet -------------------------------

// UpdateGuardianSet replaces the guardian set. Only the governance authority
// can call it. Pending guardian approvals are cleared.
func (ms msgServer) UpdateGuardianSet(goCtx context.Context, req *types.MsgUpdateGuardianSet) (*types.MsgUpdateGuardianSetResponse, error) {
	ctx := sdk.UnwrapSDKContext(goCtx)

	if req.Authority != ms.k.authority {
		return nil, sdkerrors.ErrUnauthorized.Wrapf("sender is not authority: expect %s, found %s", ms.k.authority, req.Authority)
	}

	if err := ms.k.SetGuardianSet(ctx, req.GuardianSet); err != nil {
		return nil, err
	}
	ms.k.ClearGuardianApprovals(ctx)

	if err := ctx.EventManager().EmitTypedEvent(&types.EventGuardianSetUpdated{
		Guardians: req.GuardianSet.Guardians,
		Threshold: req.GuardianSet.Threshold,
	}); err != nil {
		return nil, err
	}

	return &types.MsgUpdateGuardianSetResponse{}, nil
}

// ----------------------------- GuardianApprove -------------------------------

// GuardianApprove records a guardian's approval of a stricter policy. Once
// threshold guardians of the current set have unexpired approvals of the same
// target, the target is applied and every approval is cleared.
func (ms msgServer) GuardianApprove(goCtx context.Context, req *types.MsgGuardianApprove) (*types.MsgGuardianApproveResponse, error) {
	ctx := sdk.UnwrapSDKContext(goCtx)

	if err := req.Target.Validate(); err != nil {
		return nil, err
	}

	set := ms.k.GetGuardianSet(ctx)
	if !set.Contains(req.Guardian) {
		return nil, types.ErrNotGuardian.Wrap(req.Guardian)
	}

	if err := ms.k.requirePostQuantumGuardian(ctx, req.Guardian); err != nil {
		return nil, err
	}

	// The guardian's ML-DSA-65 key only protects the approval if that key
	// signed this transaction and the approval is one of its messages. When
	// authz, a contract or interchain accounts dispatch the message, it runs as
	// the guardian without the guardian having signed for it, even if the
	// guardian signed the transaction that led to it.
	guardian, err := sdk.AccAddressFromBech32(req.Guardian)
	if err != nil {
		return nil, sdkerrors.ErrInvalidAddress.Wrap(err.Error())
	}
	if !types.IsTxMsg(ctx, req) || !types.IsTxSigner(ctx, guardian) {
		return nil, types.ErrGuardianNotTxSigner.Wrap(req.Guardian)
	}

	if !req.Target.StrictlyTightens(ms.k.GetClassicalPolicy(ctx)) {
		return nil, types.ErrPolicyNotTighter
	}

	now := ctx.BlockTime()
	ms.k.SetGuardianApproval(ctx, types.GuardianApproval{
		Guardian:    req.Guardian,
		Target:      req.Target,
		SubmittedAt: now,
	})

	var matching uint32
	for _, approval := range ms.k.GetGuardianApprovals(ctx) {
		if !set.Contains(approval.Guardian) || approval.Target != req.Target {
			continue
		}
		if !approval.SubmittedAt.Add(set.ApprovalTtl).After(now) {
			continue
		}
		matching++
	}

	if err := ctx.EventManager().EmitTypedEvent(&types.EventGuardianApproval{
		Guardian:          req.Guardian,
		Target:            req.Target,
		MatchingApprovals: matching,
	}); err != nil {
		return nil, err
	}

	if matching < set.Threshold {
		return &types.MsgGuardianApproveResponse{Applied: false, MatchingApprovals: matching}, nil
	}

	if err := ms.k.applyClassicalPolicy(ctx, req.Target, types.ClassicalPolicySourceGuardians); err != nil {
		return nil, err
	}

	return &types.MsgGuardianApproveResponse{Applied: true, MatchingApprovals: matching}, nil
}

// requirePostQuantumGuardian checks that the guardian is a base account whose
// public key is ML-DSA-65.
func (k Keeper) requirePostQuantumGuardian(ctx sdk.Context, guardian string) error {
	addr, err := sdk.AccAddressFromBech32(guardian)
	if err != nil {
		return sdkerrors.ErrInvalidAddress.Wrap(err.Error())
	}
	acc := k.ak.GetAccount(ctx, addr)
	if acc == nil {
		return types.ErrGuardianKeyNotPostQuantum.Wrapf("guardian %s has no account", guardian)
	}
	if _, isSmart := acc.(*types.AbstractAccount); isSmart {
		return types.ErrGuardianKeyNotPostQuantum.Wrapf("guardian %s is a smart account", guardian)
	}
	if _, ok := acc.GetPubKey().(*mldsa65.PubKey); !ok {
		return types.ErrGuardianKeyNotPostQuantum.Wrapf("guardian %s", guardian)
	}
	return nil
}

// applyClassicalPolicy stores policy, clears every pending approval and emits
// EventClassicalPolicyChanged.
func (k Keeper) applyClassicalPolicy(ctx sdk.Context, policy types.ClassicalPolicy, source string) error {
	previous := k.GetClassicalPolicy(ctx)
	if err := k.SetClassicalPolicy(ctx, policy); err != nil {
		return err
	}
	k.ClearGuardianApprovals(ctx)

	k.Logger(ctx).Info(
		"classical signature policy changed",
		"smart_accounts", policy.SmartAccounts.String(),
		"base_accounts", policy.BaseAccounts.String(),
		"source", source,
	)

	return ctx.EventManager().EmitTypedEvent(&types.EventClassicalPolicyChanged{
		Previous: previous,
		Current:  policy,
		Source:   source,
	})
}
