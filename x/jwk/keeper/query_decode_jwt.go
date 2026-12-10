package keeper

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/burnt-labs/xion/x/jwk/types"
)

func (k Keeper) DecodeJWT(goCtx context.Context, req *types.QueryDecodeJWTRequest) (*types.QueryDecodeJWTResponse, error) {
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "invalid request")
	}

	ctx := sdk.UnwrapSDKContext(goCtx)

	token, err := k.ParseAndVerifyJWT(ctx, req.Aud, req.Sub, req.SigBytes)
	if err != nil {
		return nil, err
	}

	// Collect all claims (standard + private) into a flat list
	claims := make([]*types.JWTClaim, 0)

	// Standard claims
	if v := token.Issuer(); v != "" {
		claims = append(claims, &types.JWTClaim{Key: "iss", Value: v})
	}
	if v := token.Subject(); v != "" {
		claims = append(claims, &types.JWTClaim{Key: "sub", Value: v})
	}
	if v := token.Audience(); len(v) > 0 {
		b, _ := json.Marshal(v)
		claims = append(claims, &types.JWTClaim{Key: "aud", Value: string(b)})
	}
	if v := token.Expiration(); !v.IsZero() {
		claims = append(claims, &types.JWTClaim{Key: "exp", Value: fmt.Sprintf("%d", v.Unix())})
	}
	if v := token.NotBefore(); !v.IsZero() {
		claims = append(claims, &types.JWTClaim{Key: "nbf", Value: fmt.Sprintf("%d", v.Unix())})
	}
	if v := token.IssuedAt(); !v.IsZero() {
		claims = append(claims, &types.JWTClaim{Key: "iat", Value: fmt.Sprintf("%d", v.Unix())})
	}
	if v := token.JwtID(); v != "" {
		claims = append(claims, &types.JWTClaim{Key: "jti", Value: v})
	}

	// Private claims
	for claimKey, v := range token.PrivateClaims() {
		var valStr string
		switch c := v.(type) {
		case string:
			valStr = c
		case fmt.Stringer:
			valStr = c.String()
		case []byte:
			valStr = string(c)
		case float64, float32, int, int32, int64, uint, uint32, uint64, bool:
			valStr = fmt.Sprintf("%v", c)
		default:
			if b, mErr := json.Marshal(v); mErr == nil {
				valStr = string(b)
			} else {
				valStr = fmt.Sprintf("%v", v)
			}
		}
		claims = append(claims, &types.JWTClaim{Key: claimKey, Value: valStr})
	}

	// Sort deterministically by key
	sort.SliceStable(claims, func(i, j int) bool {
		return claims[i].Key < claims[j].Key
	})

	return &types.QueryDecodeJWTResponse{
		Claims: claims,
	}, nil
}
