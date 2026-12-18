package keeper_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/cosmos/cosmos-sdk/types/query"

	"github.com/burnt-labs/xion/x/jwk/types"
)

func TestQueryTrustedIssuers(t *testing.T) {
	k, ctx := setupKeeper(t)
	for _, id := range []string{"c", "a", "b"} {
		k.SetTrustedIssuer(ctx, types.TrustedIssuer{Id: id, JwksUri: "https://h.example/" + id})
	}

	_, err := k.TrustedIssuers(ctx, nil)
	require.Equal(t, codes.InvalidArgument, status.Code(err))
	_, err = k.TrustedIssuers(ctx, &types.QueryTrustedIssuersRequest{Pagination: &query.PageRequest{Limit: 101}})
	require.Equal(t, codes.ResourceExhausted, status.Code(err))

	res, err := k.TrustedIssuers(ctx, &types.QueryTrustedIssuersRequest{})
	require.NoError(t, err)
	require.Len(t, res.Issuers, 3)

	page, err := k.TrustedIssuers(ctx, &types.QueryTrustedIssuersRequest{Pagination: &query.PageRequest{Limit: 2, CountTotal: true}})
	require.NoError(t, err)
	require.Len(t, page.Issuers, 2)
	require.Equal(t, uint64(3), page.Pagination.Total)
	rest, err := k.TrustedIssuers(ctx, &types.QueryTrustedIssuersRequest{Pagination: &query.PageRequest{Key: page.Pagination.NextKey}})
	require.NoError(t, err)
	require.Len(t, rest.Issuers, 1)
}

func TestQueryTrackedJWKS(t *testing.T) {
	k, ctx := setupKeeper(t)

	_, err := k.TrackedJWKS(ctx, nil)
	require.Equal(t, codes.InvalidArgument, status.Code(err))
	_, err = k.TrackedJWKS(ctx, &types.QueryTrackedJWKSRequest{IssuerId: "Bad"})
	require.Equal(t, codes.InvalidArgument, status.Code(err))
	_, err = k.TrackedJWKS(ctx, &types.QueryTrackedJWKSRequest{IssuerId: "burnt"})
	require.Equal(t, codes.NotFound, status.Code(err))

	ti := types.TrustedIssuer{Id: "burnt", JwksUri: "https://h.example/jwks"}
	k.SetTrustedIssuer(ctx, ti)
	res, err := k.TrackedJWKS(ctx, &types.QueryTrackedJWKSRequest{IssuerId: "burnt"})
	require.NoError(t, err)
	require.Equal(t, ti, res.Issuer)
	require.Empty(t, res.Tracked.Keys)

	tracked := trackedFixture("burnt")
	k.SetTrackedJWKS(ctx, tracked)
	res, err = k.TrackedJWKS(ctx, &types.QueryTrackedJWKSRequest{IssuerId: "burnt"})
	require.NoError(t, err)
	require.Equal(t, tracked, res.Tracked)
}

func TestQueryValidatorObservations(t *testing.T) {
	k, ctx := setupKeeper(t)

	_, err := k.ValidatorObservations(ctx, nil)
	require.Equal(t, codes.InvalidArgument, status.Code(err))
	_, err = k.ValidatorObservations(ctx, &types.QueryValidatorObservationsRequest{IssuerId: "a/b"})
	require.Equal(t, codes.InvalidArgument, status.Code(err))
	_, err = k.ValidatorObservations(ctx, &types.QueryValidatorObservationsRequest{IssuerId: "burnt"})
	require.Equal(t, codes.NotFound, status.Code(err))

	k.SetTrustedIssuer(ctx, types.TrustedIssuer{Id: "burnt", JwksUri: "https://h.example/jwks"})
	res, err := k.ValidatorObservations(ctx, &types.QueryValidatorObservationsRequest{IssuerId: "burnt"})
	require.NoError(t, err)
	require.Empty(t, res.Observations)
	require.Zero(t, res.RecordedHeight)

	obs := []types.ValidatorObservation{
		{ValidatorConsAddress: []byte{1}, IssuerId: "burnt", SetHash: []byte{9}, Power: 10, RecordedHeight: 200},
		{ValidatorConsAddress: []byte{2}, IssuerId: "burnt", Power: 5, RecordedHeight: 200},
	}
	k.SetValidatorObservations(ctx, "burnt", obs)
	res, err = k.ValidatorObservations(ctx, &types.QueryValidatorObservationsRequest{IssuerId: "burnt"})
	require.NoError(t, err)
	require.Equal(t, obs, res.Observations)
	require.Equal(t, int64(200), res.RecordedHeight)
}
