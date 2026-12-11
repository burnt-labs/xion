package keeper

import (
	"context"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/burnt-labs/xion/x/jwk/types"
)

func (k Keeper) VerifyJWS(goCtx context.Context, req *types.QueryVerifyJWSRequest) (*types.QueryVerifyJWSResponse, error) {
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "invalid request")
	}

	ctx := sdk.UnwrapSDKContext(goCtx)

	payload, err := k.VerifyJWSPayload(ctx, req.Aud, req.SigBytes)
	if err != nil {
		return nil, err
	}

	return &types.QueryVerifyJWSResponse{
		Payload: payload,
	}, nil
}
