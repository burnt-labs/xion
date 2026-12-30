package keeper

import (
	"context"

	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/cosmos/cosmos-sdk/store/v2/prefix"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/query"

	"github.com/burnt-labs/xion/x/abstractaccount/authenticator"
	"github.com/burnt-labs/xion/x/abstractaccount/types"
)

type queryServer struct {
	k Keeper
}

func (qs queryServer) AccountAddress(goCtx context.Context, req *types.QueryAccountAddressRequest) (*types.QueryAccountAddressResponse, error) {
	ctx := sdk.UnwrapSDKContext(goCtx)

	sender, err := sdk.AccAddressFromBech32(req.Sender)
	if err != nil {
		return nil, err
	}
	if err := wasmtypes.ValidateSalt(req.Salt); err != nil {
		return nil, err
	}

	if address, found := qs.k.GetAccountAddress(ctx, sender, req.Salt); found {
		return &types.QueryAccountAddressResponse{Address: address.String(), Registered: true}, nil
	}

	address, err := qs.k.PredictAccountAddress(ctx, sender, req.Salt)
	if err != nil {
		return nil, err
	}

	return &types.QueryAccountAddressResponse{
		Address:    address.String(),
		Registered: qs.k.IsAbstractAccount(ctx, address),
	}, nil
}

func NewQueryServerImpl(k Keeper) types.QueryServer {
	return &queryServer{k}
}

func (qs queryServer) Params(goCtx context.Context, _ *types.QueryParamsRequest) (*types.QueryParamsResponse, error) {
	ctx := sdk.UnwrapSDKContext(goCtx)

	params, err := qs.k.GetParams(ctx)
	if err != nil {
		return nil, err
	}

	return &types.QueryParamsResponse{Params: params}, nil
}

func (qs queryServer) ClassicalPolicy(goCtx context.Context, _ *types.QueryClassicalPolicyRequest) (*types.QueryClassicalPolicyResponse, error) {
	ctx := sdk.UnwrapSDKContext(goCtx)

	return &types.QueryClassicalPolicyResponse{
		Policy:      qs.k.GetClassicalPolicy(ctx),
		GuardianSet: qs.k.GetGuardianSet(ctx),
		Approvals:   qs.k.GetGuardianApprovals(ctx),
	}, nil
}

// maxAuthenticatorLookupSize bounds the authenticator in a lookup request. The
// largest stored authenticator is a passkey: base64 of a credential of at
// most 64 KiB.
const maxAuthenticatorLookupSize = 128 * 1024

// maxAccountLookupPageSize bounds one page of a lookup. query.Paginate has no
// maximum of its own, and any number of accounts can hold the same
// authenticator.
const maxAccountLookupPageSize = query.DefaultLimit

// accountLookupPage returns the page to read for a lookup. It refuses offsets
// and total counts, because query.Paginate reads every entry they cover. It
// also sets the default limit, because query.Paginate counts all entries when
// the limit is zero.
func accountLookupPage(req *query.PageRequest) (*query.PageRequest, error) {
	if req == nil {
		return &query.PageRequest{Limit: maxAccountLookupPageSize}, nil
	}
	if req.Offset != 0 || req.CountTotal {
		return nil, types.ErrInvalidAuthenticatorLookup.Wrap(
			"offset and count_total are not supported, use next_key to read the next page")
	}
	if req.Limit > maxAccountLookupPageSize {
		return nil, types.ErrInvalidAuthenticatorLookup.Wrapf(
			"page size must be at most %d, got %d", maxAccountLookupPageSize, req.Limit)
	}
	page := *req
	if page.Limit == 0 {
		page.Limit = maxAccountLookupPageSize
	}
	return &page, nil
}

func (qs queryServer) AccountsByAuthenticator(
	goCtx context.Context, req *types.QueryAccountsByAuthenticatorRequest,
) (*types.QueryAccountsByAuthenticatorResponse, error) {
	if req == nil {
		return nil, types.ErrInvalidAuthenticatorLookup.Wrap("empty request")
	}
	if len(req.Authenticator) == 0 || len(req.Authenticator) > maxAuthenticatorLookupSize {
		return nil, types.ErrInvalidAuthenticatorLookup.Wrapf(
			"authenticator must have 1 to %d bytes, got %d", maxAuthenticatorLookupSize, len(req.Authenticator))
	}
	page, err := accountLookupPage(req.Pagination)
	if err != nil {
		return nil, err
	}
	ref, err := authenticator.LookupRefKey(req.Authenticator)
	if err != nil {
		return nil, types.ErrInvalidAuthenticatorLookup.Wrap(err.Error())
	}
	ctx := sdk.UnwrapSDKContext(goCtx)

	var accounts []types.AccountAuthenticatorRef
	store := prefix.NewStore(ctx.KVStore(qs.k.storeKey), authenticatorIndexPrefix(ref))
	pageRes, err := query.Paginate(store, page, func(key, _ []byte) error {
		account, id, err := parseAccountRef(key)
		if err != nil {
			return err
		}
		accounts = append(accounts, types.AccountAuthenticatorRef{Address: account.String(), AuthenticatorId: uint32(id)})
		return nil
	})
	if err != nil {
		return nil, err
	}

	return &types.QueryAccountsByAuthenticatorResponse{
		Accounts:      accounts,
		IndexComplete: qs.k.GetAuthenticatorIndexState(ctx).Status == types.AuthenticatorIndexState_STATUS_COMPLETE,
		Pagination:    pageRes,
	}, nil
}

func (qs queryServer) AuthenticatorIndexStatus(
	goCtx context.Context, _ *types.QueryAuthenticatorIndexStatusRequest,
) (*types.QueryAuthenticatorIndexStatusResponse, error) {
	ctx := sdk.UnwrapSDKContext(goCtx)
	return &types.QueryAuthenticatorIndexStatusResponse{State: qs.k.GetAuthenticatorIndexState(ctx)}, nil
}

// AccountKeys returns the post-quantum keys registered for a regular account.
func (qs queryServer) AccountKeys(goCtx context.Context, req *types.QueryAccountKeysRequest) (*types.QueryAccountKeysResponse, error) {
	addr, err := sdk.AccAddressFromBech32(req.Address)
	if err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "invalid address: %s", err)
	}
	keys, found := qs.k.GetAccountKeys(sdk.UnwrapSDKContext(goCtx), addr)
	if !found {
		return nil, status.Errorf(codes.NotFound, "no keys registered for %s", req.Address)
	}
	return &types.QueryAccountKeysResponse{AccountKeys: keys}, nil
}
