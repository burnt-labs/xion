package keeper

import (
	"context"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/query"

	"github.com/burnt-labs/xion/x/jwk/types"
)

// TrustedIssuers lists the trusted issuers in store key order.
func (k Keeper) TrustedIssuers(goCtx context.Context, req *types.QueryTrustedIssuersRequest) (*types.QueryTrustedIssuersResponse, error) {
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "invalid request")
	}
	if req.Pagination != nil && req.Pagination.Limit > 100 {
		return nil, status.Error(codes.ResourceExhausted, "requests trusted issuer page size >100, too large")
	}

	ctx := sdk.UnwrapSDKContext(goCtx)
	var issuers []types.TrustedIssuer
	pageRes, err := query.Paginate(k.trustedIssuerStore(ctx), req.Pagination, func(_ []byte, value []byte) error {
		var ti types.TrustedIssuer
		if err := k.cdc.Unmarshal(value, &ti); err != nil {
			return err
		}
		issuers = append(issuers, ti)
		return nil
	})
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	return &types.QueryTrustedIssuersResponse{Issuers: issuers, Pagination: pageRes}, nil
}

// TrackedJWKS returns a trusted issuer and its committed key set.
func (k Keeper) TrackedJWKS(goCtx context.Context, req *types.QueryTrackedJWKSRequest) (*types.QueryTrackedJWKSResponse, error) {
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "invalid request")
	}
	if err := types.ValidateIssuerID(req.IssuerId); err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}

	ctx := sdk.UnwrapSDKContext(goCtx)
	ti, found := k.GetTrustedIssuer(ctx, req.IssuerId)
	if !found {
		return nil, status.Error(codes.NotFound, "trusted issuer not found")
	}
	tracked, _ := k.GetTrackedJWKS(ctx, req.IssuerId)
	return &types.QueryTrackedJWKSResponse{Issuer: ti, Tracked: tracked}, nil
}

// ValidatorObservations returns an issuer's latest recorded observation
// snapshot.
func (k Keeper) ValidatorObservations(goCtx context.Context, req *types.QueryValidatorObservationsRequest) (*types.QueryValidatorObservationsResponse, error) {
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "invalid request")
	}
	if err := types.ValidateIssuerID(req.IssuerId); err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}

	ctx := sdk.UnwrapSDKContext(goCtx)
	if _, found := k.GetTrustedIssuer(ctx, req.IssuerId); !found {
		return nil, status.Error(codes.NotFound, "trusted issuer not found")
	}
	obs := k.GetValidatorObservations(ctx, req.IssuerId)
	res := &types.QueryValidatorObservationsResponse{Observations: obs}
	if len(obs) > 0 {
		res.RecordedHeight = obs[0].RecordedHeight
	}
	return res, nil
}
