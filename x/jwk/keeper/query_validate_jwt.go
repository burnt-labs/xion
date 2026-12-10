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

// Deprecated: Use DecodeJWT instead, which returns all claims (standard and private).
func (k Keeper) ValidateJWT(goCtx context.Context, req *types.QueryValidateJWTRequest) (*types.QueryValidateJWTResponse, error) {
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "invalid request")
	}

	ctx := sdk.UnwrapSDKContext(goCtx)

	// NOTE: No explicit gas charge here.
	// ValidateJWT is Stargate-whitelisted and called by CosmWasm abstract-account
	// contracts in their sudo handler. Charging 50 k+ gas per call would push
	// those contracts over their existing gas budgets and break them post-upgrade.
	// DoS protection is handled structurally: audience keys are bounded to
	// MaxJWKKeySize bytes at registration time and validated again when loaded,
	// so the cryptographic work per call is already capped.
	token, err := k.ParseAndVerifyJWT(ctx, req.Aud, req.Sub, req.SigBytes)
	if err != nil {
		return nil, err
	}
	// returning maps in protobufs can get hairy, we return a list instead
	privateClaimsMap := token.PrivateClaims()
	privateClaims := make([]*types.PrivateClaim, len(privateClaimsMap))

	i := 0
	for k, v := range privateClaimsMap {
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
				// Fallback to fmt if JSON marshaling fails
				valStr = fmt.Sprintf("%v", v)
			}
		}
		privateClaims[i] = &types.PrivateClaim{
			Key:   k,
			Value: valStr,
		}
		i++
	}
	// even though there should be no duplicates, sort this deterministically
	sort.SliceStable(privateClaims, func(i, j int) bool {
		return privateClaims[i].Key < privateClaims[j].Key
	})

	return &types.QueryValidateJWTResponse{
		PrivateClaims: privateClaims,
	}, nil
}
