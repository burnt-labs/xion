package keeper

import (
	"context"

	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"

	"github.com/burnt-labs/xion/x/abstractaccount/types"
)

// SetAccountKeys registers or replaces a regular account's post-quantum keys.
//
// The message must be in a transaction the account itself signs. A message that
// authz, a contract, interchain accounts or governance dispatches runs as the
// account without its consent, and would let a grantee take the account over.
// That holds even when the account signs the transaction that leads to it.
//
// Once keys are registered, replacing them needs a transaction signed with
// them. Otherwise whoever broke the account's classical key could swap in
// their own, and still hold the account after classical signatures are frozen.
func (ms msgServer) SetAccountKeys(goCtx context.Context, req *types.MsgSetAccountKeys) (*types.MsgSetAccountKeysResponse, error) {
	ctx := sdk.UnwrapSDKContext(goCtx)

	addr, err := sdk.AccAddressFromBech32(req.Address)
	if err != nil {
		return nil, sdkerrors.ErrInvalidAddress.Wrap(err.Error())
	}
	if !types.IsTxMsg(ctx, req) || !types.IsTxSigner(ctx, addr) {
		return nil, types.ErrAccountKeysNotTxSigner.Wrap(req.Address)
	}
	_, replaced := ms.k.GetAccountKeys(ctx, addr)
	if replaced && !types.SignedWithAccountKeys(ctx, addr) {
		return nil, types.ErrAccountKeysNotSignedWith.Wrap(req.Address)
	}
	if err := req.VerifyProofs(ctx.ChainID(), func(cost uint64) {
		ctx.GasMeter().ConsumeGas(cost, "account key proof")
	}); err != nil {
		return nil, err
	}
	if err := ms.k.SetAccountKeys(ctx, req.AccountKeys()); err != nil {
		return nil, err
	}

	schemes := make([]types.KeyScheme, len(req.Keys))
	for i, key := range req.Keys {
		schemes[i] = key.Scheme
	}
	if err := ctx.EventManager().EmitTypedEvent(&types.EventAccountKeysSet{
		Address:   req.Address,
		Threshold: req.Threshold,
		Schemes:   schemes,
		Replaced:  replaced,
	}); err != nil {
		return nil, err
	}
	return &types.MsgSetAccountKeysResponse{}, nil
}
