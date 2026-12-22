package keeper

import (
	"context"
	"fmt"

	errorsmod "cosmossdk.io/errors"

	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/burnt-labs/xion/internal/gaspanic"
	"github.com/burnt-labs/xion/internal/pqverify"
	"github.com/burnt-labs/xion/x/xion/types"
)

// VerifyPQSignature verifies a pure-mode ML-DSA-65, SLH-DSA-SHA2-128s or
// SLH-DSA-SHAKE-128s signature. It does NOT grant any permission or access;
// callers decide what a valid signature authorizes.
//
// Malformed requests (no request, unknown algorithm) and oversized inputs are
// errors and charge no gas. Otherwise the query charges pqverify.Gas before
// verifying, whatever the outcome, and every cryptographic failure (tampered
// message or signature, wrong-length key or signature, context mismatch)
// returns verified=false.
func (k Keeper) VerifyPQSignature(ctx context.Context, req *types.QueryVerifyPQSignatureRequest) (resp *types.QueryVerifyPQSignatureResponse, err error) {
	if req == nil {
		return nil, errorsmod.Wrap(types.ErrInvalidPQVerifyRequest, "empty request")
	}
	alg, ok := req.Algorithm.ToPQVerify()
	if !ok {
		return nil, errorsmod.Wrapf(types.ErrInvalidPQVerifyRequest, "unsupported algorithm %s", req.Algorithm)
	}
	// pqverify.Gas only returns ErrUnsupportedAlgorithm for algorithms
	// ToPQVerify already rejected, so an error here is a size error.
	gas, err := pqverify.Gas(alg, len(req.PublicKey), len(req.Signature), len(req.Message), len(req.Context))
	if err != nil {
		return nil, errorsmod.Wrap(types.ErrPQVerifyInputTooLarge, err.Error())
	}
	sdk.UnwrapSDKContext(ctx).GasMeter().ConsumeGas(gas, "xion/VerifyPQSignature")

	// Recover from panics in the verifier; out-of-gas panics propagate.
	defer func() {
		if r := recover(); r != nil {
			gaspanic.Rethrow(r)
			resp = nil
			err = errorsmod.Wrap(types.ErrInvalidPQVerifyRequest, fmt.Sprintf("panic during verification: %v", r))
		}
	}()
	verified, err := pqverify.Verify(alg, req.PublicKey, req.Message, req.Signature, req.Context)
	if err != nil {
		return nil, errorsmod.Wrap(types.ErrInvalidPQVerifyRequest, err.Error())
	}
	return &types.QueryVerifyPQSignatureResponse{Verified: verified}, nil
}
