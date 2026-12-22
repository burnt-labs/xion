package keeper

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/protocol/webauthncbor"

	errorsmod "cosmossdk.io/errors"

	sdktypes "github.com/cosmos/cosmos-sdk/types"

	"github.com/burnt-labs/xion/internal/gaspanic"
	"github.com/burnt-labs/xion/x/xion/types"
)

var _ types.QueryServer = Keeper{}

// WebAuthNVerifyRegister does NOT grant any permissions or access to accounts.
// It only validates that WebAuthn registration data is cryptographically valid.
// Authorization happens at the Abstract Account contract level
func (k Keeper) WebAuthNVerifyRegister(ctx context.Context, request *types.QueryWebAuthNVerifyRegisterRequest) (response *types.QueryWebAuthNVerifyRegisterResponse, err error) {
	// Recover from panics to prevent DoS attacks with malformed WebAuthn data
	defer func() {
		if r := recover(); r != nil {
			gaspanic.Rethrow(r)
			response = nil
			err = errorsmod.Wrap(types.ErrNoValidWebAuth, fmt.Sprintf("panic during WebAuthn verification: %v", r))
		}
	}()

	sdkCtx := sdktypes.UnwrapSDKContext(ctx) // NOTE: verify this is the same for X nodes
	sdkCtx.GasMeter().ConsumeGas(types.WebAuthnVerifyGas(len(request.Data), 0), "webauthn verify register")

	// Bound the work: reject oversized payloads before parsing them
	if len(request.Data) > types.MaxWebAuthDataSize {
		return nil, errorsmod.Wrapf(types.ErrWebAuthDataTooLarge,
			"data size %d exceeds maximum %d bytes", len(request.Data), types.MaxWebAuthDataSize)
	}

	rp, err := url.Parse(request.Rp)
	if err != nil {
		return nil, err
	}

	if err := validateCredentialCreation(bytes.NewReader(request.Data)); err != nil {
		return nil, errorsmod.Wrap(types.ErrNoValidWebAuth, err.Error())
	}

	data, err := protocol.ParseCredentialCreationResponseBody(bytes.NewReader(request.Data))
	if err != nil {
		return nil, errorsmod.Wrap(types.ErrNoValidWebAuth, err.Error())
	}

	credential, err := types.VerifyRegistration(sdkCtx, rp, request.Addr, request.Challenge, data)
	if err != nil {
		return nil, errorsmod.Wrap(types.ErrNoValidWebAuth, err.Error())
	}

	credentialBz, err := json.Marshal(&credential)
	if err != nil {
		return nil, err
	}

	return &types.QueryWebAuthNVerifyRegisterResponse{Credential: credentialBz}, nil
}

// WebAuthNVerifyAuthenticate does NOT provide authentication or authorization!
// It only validates that a WebAuthn assertion is cryptographically valid for the given credential.
func (k Keeper) WebAuthNVerifyAuthenticate(ctx context.Context, request *types.QueryWebAuthNVerifyAuthenticateRequest) (*types.QueryWebAuthNVerifyAuthenticateResponse, error) {
	sdkCtx := sdktypes.UnwrapSDKContext(ctx)
	sdkCtx.GasMeter().ConsumeGas(types.WebAuthnVerifyGas(len(request.Data), len(request.Credential)), "webauthn verify authenticate")

	if err := types.VerifyWebAuthnAssertion(sdkCtx, request.Rp, request.Addr, request.Challenge, request.Credential, request.Data); err != nil {
		return nil, err
	}
	return &types.QueryWebAuthNVerifyAuthenticateResponse{}, nil
}

// PlatformPercentage implements types.QueryServer.
func (k Keeper) PlatformPercentage(ctx context.Context, _ *types.QueryPlatformPercentageRequest) (*types.QueryPlatformPercentageResponse, error) {
	sdkCtx := sdktypes.UnwrapSDKContext(ctx)
	percentage := k.GetPlatformPercentage(sdkCtx).Uint64()
	return &types.QueryPlatformPercentageResponse{PlatformPercentage: percentage}, nil
}

// PlatformMinimum implements types.QueryServer.
func (k Keeper) PlatformMinimum(ctx context.Context, _ *types.QueryPlatformMinimumRequest) (*types.QueryPlatformMinimumResponse, error) {
	sdkCtx := sdktypes.UnwrapSDKContext(ctx)
	coins, err := k.GetPlatformMinimums(sdkCtx)
	if err != nil {
		return nil, err
	}

	return &types.QueryPlatformMinimumResponse{Minimums: coins}, nil
}

func validateCredentialCreation(body io.Reader) error {
	var ccr protocol.CredentialCreationResponse

	if err := json.NewDecoder(body).Decode(&ccr); err != nil {
		return err
	}

	p := &protocol.ParsedAttestationResponse{}

	if err := json.Unmarshal(ccr.AttestationResponse.ClientDataJSON, &p.CollectedClientData); err != nil {
		return err
	}

	if err := webauthncbor.Unmarshal(ccr.AttestationResponse.AttestationObject, &p.AttestationObject); err != nil {
		return err
	}
	return types.ValidateAuthenticatorData(p.AttestationObject.RawAuthData)
}
