package types_test

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/grpc-ecosystem/grpc-gateway/runtime"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"

	"github.com/burnt-labs/xion/x/abstractaccount/types"
)

type capturingQueryClient struct {
	request       *types.QueryAccountAddressRequest
	lookupRequest *types.QueryAccountsByAuthenticatorRequest
}

func (c *capturingQueryClient) AccountsByAuthenticator(
	_ context.Context,
	req *types.QueryAccountsByAuthenticatorRequest,
	_ ...grpc.CallOption,
) (*types.QueryAccountsByAuthenticatorResponse, error) {
	c.lookupRequest = req
	return &types.QueryAccountsByAuthenticatorResponse{
		Accounts:      []types.AccountAuthenticatorRef{{Address: "xion1indexed", AuthenticatorId: 2}},
		IndexComplete: true,
	}, nil
}

func (c *capturingQueryClient) AuthenticatorIndexStatus(
	context.Context,
	*types.QueryAuthenticatorIndexStatusRequest,
	...grpc.CallOption,
) (*types.QueryAuthenticatorIndexStatusResponse, error) {
	return &types.QueryAuthenticatorIndexStatusResponse{State: types.AuthenticatorIndexState{
		Status:  types.AuthenticatorIndexState_STATUS_RUNNING,
		Visited: 42,
	}}, nil
}

func (c *capturingQueryClient) AccountKeys(
	_ context.Context,
	req *types.QueryAccountKeysRequest,
	_ ...grpc.CallOption,
) (*types.QueryAccountKeysResponse, error) {
	return &types.QueryAccountKeysResponse{AccountKeys: types.AccountKeys{Address: req.Address, Threshold: 1}}, nil
}

func (c *capturingQueryClient) Params(
	context.Context,
	*types.QueryParamsRequest,
	...grpc.CallOption,
) (*types.QueryParamsResponse, error) {
	return &types.QueryParamsResponse{}, nil
}

func (c *capturingQueryClient) AccountAddress(
	_ context.Context,
	req *types.QueryAccountAddressRequest,
	_ ...grpc.CallOption,
) (*types.QueryAccountAddressResponse, error) {
	c.request = req
	return &types.QueryAccountAddressResponse{}, nil
}

func (c *capturingQueryClient) ClassicalPolicy(
	context.Context,
	*types.QueryClassicalPolicyRequest,
	...grpc.CallOption,
) (*types.QueryClassicalPolicyResponse, error) {
	return &types.QueryClassicalPolicyResponse{Policy: types.DefaultClassicalPolicy()}, nil
}

func TestClassicalPolicyGatewayRoute(t *testing.T) {
	mux := runtime.NewServeMux()
	require.NoError(t, types.RegisterQueryHandlerClient(context.Background(), mux, &capturingQueryClient{}))

	res := httptest.NewRecorder()
	mux.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/abstractaccount/v1/classical_policy", nil))

	require.Equal(t, 200, res.Code, res.Body.String())
	require.Contains(t, res.Body.String(), "CLASSICAL_MODE_ALLOWED")
}

func TestAccountAddressGatewayPopulatesSaltQueryParameter(t *testing.T) {
	mux := runtime.NewServeMux()
	queryClient := &capturingQueryClient{}
	require.NoError(t, types.RegisterQueryHandlerClient(context.Background(), mux, queryClient))

	salt := []byte("account namespace")
	encodedSalt := url.QueryEscape(base64.StdEncoding.EncodeToString(salt))
	req := httptest.NewRequest(
		http.MethodGet,
		"/abstractaccount/v1/account_address/xion1sender?salt="+encodedSalt,
		nil,
	)
	res := httptest.NewRecorder()
	mux.ServeHTTP(res, req)

	require.Equal(t, 200, res.Code, res.Body.String())
	require.NotNil(t, queryClient.request)
	require.Equal(t, "xion1sender", queryClient.request.Sender)
	require.Equal(t, salt, queryClient.request.Salt)
}

func TestAccountsByAuthenticatorGatewayRoute(t *testing.T) {
	mux := runtime.NewServeMux()
	queryClient := &capturingQueryClient{}
	require.NoError(t, types.RegisterQueryHandlerClient(context.Background(), mux, queryClient))

	lookup := []byte(`{"Jwt":{"aud":"a","sub":"s"}}`)
	encoded := url.QueryEscape(base64.StdEncoding.EncodeToString(lookup))
	res := httptest.NewRecorder()
	mux.ServeHTTP(res, httptest.NewRequest(http.MethodGet,
		"/abstractaccount/v1/accounts_by_authenticator?authenticator="+encoded+"&pagination.limit=5", nil))

	require.Equal(t, 200, res.Code, res.Body.String())
	require.NotNil(t, queryClient.lookupRequest)
	require.Equal(t, lookup, queryClient.lookupRequest.Authenticator)
	require.Equal(t, uint64(5), queryClient.lookupRequest.Pagination.Limit)
	require.Contains(t, res.Body.String(), "xion1indexed")
}

func TestAuthenticatorIndexStatusGatewayRoute(t *testing.T) {
	mux := runtime.NewServeMux()
	require.NoError(t, types.RegisterQueryHandlerClient(context.Background(), mux, &capturingQueryClient{}))

	res := httptest.NewRecorder()
	mux.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/abstractaccount/v1/authenticator_index_status", nil))

	require.Equal(t, 200, res.Code, res.Body.String())
	require.Contains(t, res.Body.String(), "STATUS_RUNNING")
}

func TestAccountKeysGatewayRoute(t *testing.T) {
	mux := runtime.NewServeMux()
	require.NoError(t, types.RegisterQueryHandlerClient(context.Background(), mux, &capturingQueryClient{}))

	res := httptest.NewRecorder()
	mux.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/abstractaccount/v1/account_keys/xion1holder", nil))

	require.Equal(t, 200, res.Code, res.Body.String())
	require.Contains(t, res.Body.String(), "xion1holder")
}
