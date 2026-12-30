package cli_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net"
	"strings"
	"testing"

	"github.com/cloudflare/circl/sign/mldsa/mldsa87"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"

	"github.com/cosmos/cosmos-sdk/client"
	"github.com/cosmos/cosmos-sdk/client/flags"
	"github.com/cosmos/cosmos-sdk/codec"
	"github.com/cosmos/cosmos-sdk/crypto/keys/mldsa65"
	sdk "github.com/cosmos/cosmos-sdk/types"

	xionapp "github.com/burnt-labs/xion/app"
	"github.com/burnt-labs/xion/x/abstractaccount/client/cli"
	"github.com/burnt-labs/xion/x/abstractaccount/types"
)

const (
	flagSalt  = "salt"
	flagFunds = "funds"
)

// subcommand returns the named subcommand of root.
func subcommand(t *testing.T, root *cobra.Command, name string) *cobra.Command {
	t.Helper()
	cmd, _, err := root.Find([]string{name})
	require.NoError(t, err)
	require.Equal(t, name, cmd.Name())
	return cmd
}

// The tests in this file run the query and tx commands end to end: queries
// against an in-process gRPC server, transactions in generate-only mode.

// stubQueryServer answers the module queries with canned responses and
// records what it was asked.
type stubQueryServer struct {
	params  *types.Params
	address *types.QueryAccountAddressResponse

	accountAddressReq *types.QueryAccountAddressRequest
	classical         *types.QueryClassicalPolicyResponse

	byAuthenticator    *types.QueryAccountsByAuthenticatorResponse
	byAuthenticatorReq *types.QueryAccountsByAuthenticatorRequest
	indexStatus        *types.QueryAuthenticatorIndexStatusResponse

	accountKeys    *types.QueryAccountKeysResponse
	accountKeysReq *types.QueryAccountKeysRequest
}

func (s *stubQueryServer) AccountKeys(_ context.Context, req *types.QueryAccountKeysRequest) (*types.QueryAccountKeysResponse, error) {
	s.accountKeysReq = req
	return s.accountKeys, nil
}

func (s *stubQueryServer) AccountsByAuthenticator(_ context.Context, req *types.QueryAccountsByAuthenticatorRequest) (*types.QueryAccountsByAuthenticatorResponse, error) {
	s.byAuthenticatorReq = req
	return s.byAuthenticator, nil
}

func (s *stubQueryServer) AuthenticatorIndexStatus(context.Context, *types.QueryAuthenticatorIndexStatusRequest) (*types.QueryAuthenticatorIndexStatusResponse, error) {
	return s.indexStatus, nil
}

func (s *stubQueryServer) ClassicalPolicy(context.Context, *types.QueryClassicalPolicyRequest) (*types.QueryClassicalPolicyResponse, error) {
	return s.classical, nil
}

func (s *stubQueryServer) Params(context.Context, *types.QueryParamsRequest) (*types.QueryParamsResponse, error) {
	return &types.QueryParamsResponse{Params: s.params}, nil
}

func (s *stubQueryServer) AccountAddress(_ context.Context, req *types.QueryAccountAddressRequest) (*types.QueryAccountAddressResponse, error) {
	s.accountAddressReq = req
	return s.address, nil
}

// newQueryClientContext serves srv over an in-memory connection and returns
// a client context that queries it, printing JSON into the returned buffer.
func newQueryClientContext(t *testing.T, srv types.QueryServer) (client.Context, *bytes.Buffer) {
	t.Helper()
	encCfg := xionapp.MakeEncodingConfig(t)
	grpcCodec := codec.NewProtoCodec(encCfg.InterfaceRegistry).GRPCCodec()

	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer(grpc.ForceServerCodec(grpcCodec))
	types.RegisterQueryServer(server, srv)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)

	conn, err := grpc.NewClient("passthrough:///bufconn",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return listener.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDefaultCallOptions(grpc.ForceCodec(grpcCodec)),
	)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	out := &bytes.Buffer{}
	clientCtx := client.Context{}.
		WithCodec(encCfg.Codec).
		WithInterfaceRegistry(encCfg.InterfaceRegistry).
		WithTxConfig(encCfg.TxConfig).
		WithLegacyAmino(encCfg.Amino).
		WithGRPCClient(conn).
		WithOutput(out).
		WithOutputFormat(flags.OutputFormatJSON)

	return clientCtx, out
}

func withClientContext(cmd *cobra.Command, clientCtx client.Context) {
	cmd.SetContext(context.WithValue(context.Background(), client.ClientContextKey, &clientCtx))
}

func TestQueryParamsPrintsResponse(t *testing.T) {
	params, err := types.NewParams(false, []uint64{4, 9}, 1234, 5678)
	require.NoError(t, err)
	clientCtx, out := newQueryClientContext(t, &stubQueryServer{params: params})

	cmd := subcommand(t, cli.GetQueryCmd(), "params")
	withClientContext(cmd, clientCtx)

	require.NoError(t, cmd.RunE(cmd, nil))

	var printed types.Params
	require.NoError(t, clientCtx.Codec.UnmarshalJSON(out.Bytes(), &printed))
	require.Equal(t, *params, printed)
}

func TestQueryAccountAddressPrintsResponse(t *testing.T) {
	sender := sdk.AccAddress("account-address-sender")
	address := sdk.AccAddress("predicted-account-addr")
	srv := &stubQueryServer{address: &types.QueryAccountAddressResponse{Address: address.String(), Registered: true}}
	clientCtx, out := newQueryClientContext(t, srv)

	cmd := subcommand(t, cli.GetQueryCmd(), "account-address")
	withClientContext(cmd, clientCtx)
	require.NoError(t, cmd.Flags().Set(flagSalt, "hello"))

	require.NoError(t, cmd.RunE(cmd, []string{sender.String()}))

	require.Equal(t, &types.QueryAccountAddressRequest{Sender: sender.String(), Salt: []byte("hello")}, srv.accountAddressReq)
	var printed types.QueryAccountAddressResponse
	require.NoError(t, clientCtx.Codec.UnmarshalJSON(out.Bytes(), &printed))
	require.Equal(t, address.String(), printed.Address)
	require.True(t, printed.Registered)
}

func TestQueryCommandsRejectMalformedNode(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
	}{
		{name: "params"},
		{name: "account-address", args: []string{"sender"}},
		{name: "accounts-by-authenticator", args: []string{`{"Jwt":{"aud":"a","sub":"s"}}`}},
		{name: "authenticator-index-status"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := subcommand(t, cli.GetQueryCmd(), tc.name)
			withClientContext(cmd, client.Context{})
			require.NoError(t, cmd.Flags().Set(flags.FlagNode, "://bad"))

			err := cmd.RunE(cmd, tc.args)
			require.ErrorContains(t, err, "missing protocol scheme")
		})
	}
}

// newGenerateOnlyClientContext returns a client context that prints unsigned
// transactions instead of broadcasting them.
func newGenerateOnlyClientContext(t *testing.T) (client.Context, *bytes.Buffer) {
	t.Helper()
	encCfg := xionapp.MakeEncodingConfig(t)
	out := &bytes.Buffer{}

	clientCtx := client.Context{}.
		WithCodec(encCfg.Codec).
		WithInterfaceRegistry(encCfg.InterfaceRegistry).
		WithTxConfig(encCfg.TxConfig).
		WithLegacyAmino(encCfg.Amino).
		WithFromAddress(sdk.AccAddress("generate-only-sender")).
		WithChainID("test-chain").
		WithGenerateOnly(true).
		WithOutput(out)

	return clientCtx, out
}

// decodeGeneratedTx decodes the single message of the unsigned transaction
// printed by a generate-only run.
func decodeGeneratedTx(t *testing.T, clientCtx client.Context, printed []byte) sdk.Msg {
	t.Helper()
	tx, err := clientCtx.TxConfig.TxJSONDecoder()(bytes.TrimSpace(printed))
	require.NoError(t, err)
	msgs := tx.GetMsgs()
	require.Len(t, msgs, 1)
	return msgs[0]
}

func TestRegisterAccountGeneratesTx(t *testing.T) {
	clientCtx, out := newGenerateOnlyClientContext(t)
	cmd := subcommand(t, cli.GetTxCmd(), "register")
	require.NoError(t, cmd.Flags().Set(flagSalt, "hello"))
	require.NoError(t, cmd.Flags().Set(flagFunds, "25uxion"))

	require.NoError(t, cli.RegisterAccount(clientCtx, cmd.Flags(), []string{"7", `{"pubkey":"AQID"}`}))

	msg, ok := decodeGeneratedTx(t, clientCtx, out.Bytes()).(*types.MsgRegisterAccount)
	require.True(t, ok)
	require.Equal(t, clientCtx.GetFromAddress().String(), msg.Sender)
	require.Equal(t, uint64(7), msg.CodeID)
	require.JSONEq(t, `{"pubkey":"AQID"}`, string(msg.Msg))
	require.Equal(t, sdk.NewCoins(sdk.NewInt64Coin("uxion", 25)), msg.Funds)
	require.Equal(t, []byte("hello"), msg.Salt)
}

func TestUpdateParamsGeneratesTx(t *testing.T) {
	clientCtx, out := newGenerateOnlyClientContext(t)
	cmd := subcommand(t, cli.GetTxCmd(), "update-params")
	params := types.Params{AllowAllCodeIDs: false, AllowedCodeIDs: []uint64{3}, MaxGasBefore: 111, MaxGasAfter: 222}
	paramsJSON, err := json.Marshal(params)
	require.NoError(t, err)

	require.NoError(t, cli.UpdateParams(clientCtx, cmd.Flags(), []string{string(paramsJSON)}))

	msg, ok := decodeGeneratedTx(t, clientCtx, out.Bytes()).(*types.MsgUpdateParams)
	require.True(t, ok)
	require.Equal(t, clientCtx.GetFromAddress().String(), msg.Sender)
	require.Equal(t, &params, msg.Params)
}

func TestTxCommandsRejectMalformedNode(t *testing.T) {
	encCfg := xionapp.MakeEncodingConfig(t)
	clientCtx := client.Context{}.WithCodec(encCfg.Codec).WithHomeDir(t.TempDir())

	for _, tc := range []struct {
		name string
		args []string
	}{
		{name: "register", args: []string{"1", "{}"}},
		{name: "update-params", args: []string{"{}"}},
		{name: "guardian-approve", args: []string{"frozen", "frozen"}},
		{name: "set-account-keys", args: []string{"ml-dsa-65:AA=="}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := subcommand(t, cli.GetTxCmd(), tc.name)
			withClientContext(cmd, clientCtx)
			require.NoError(t, cmd.Flags().Set(flags.FlagKeyringBackend, "test"))
			require.NoError(t, cmd.Flags().Set(flags.FlagNode, "://bad"))

			err := cmd.RunE(cmd, tc.args)
			require.ErrorContains(t, err, "missing protocol scheme")
		})
	}
}

func TestQueryClassicalPolicyPrintsResponse(t *testing.T) {
	want := &types.QueryClassicalPolicyResponse{
		Policy: types.ClassicalPolicy{SmartAccounts: types.CLASSICAL_MODE_FROZEN, BaseAccounts: types.CLASSICAL_MODE_ALLOWED},
	}
	clientCtx, out := newQueryClientContext(t, &stubQueryServer{classical: want})

	cmd := subcommand(t, cli.GetQueryCmd(), "classical-policy")
	withClientContext(cmd, clientCtx)

	require.NoError(t, cmd.RunE(cmd, nil))

	var printed types.QueryClassicalPolicyResponse
	require.NoError(t, clientCtx.Codec.UnmarshalJSON(out.Bytes(), &printed))
	require.Equal(t, want.Policy, printed.Policy)
}

func TestGuardianApproveGeneratesTx(t *testing.T) {
	clientCtx, out := newGenerateOnlyClientContext(t)
	cmd := subcommand(t, cli.GetTxCmd(), "guardian-approve")

	require.NoError(t, cli.GuardianApprove(clientCtx, cmd.Flags(), []string{"Frozen", "allowed"}))

	msg, ok := decodeGeneratedTx(t, clientCtx, out.Bytes()).(*types.MsgGuardianApprove)
	require.True(t, ok)
	require.Equal(t, clientCtx.GetFromAddress().String(), msg.Guardian)
	require.Equal(t, types.ClassicalPolicy{SmartAccounts: types.CLASSICAL_MODE_FROZEN, BaseAccounts: types.CLASSICAL_MODE_ALLOWED}, msg.Target)
}

func TestGuardianApproveRejectsUnknownModes(t *testing.T) {
	clientCtx, _ := newGenerateOnlyClientContext(t)
	cmd := subcommand(t, cli.GetTxCmd(), "guardian-approve")

	require.ErrorContains(t, cli.GuardianApprove(clientCtx, cmd.Flags(), []string{"enroll_only", "frozen"}), "smart accounts")
	require.ErrorContains(t, cli.GuardianApprove(clientCtx, cmd.Flags(), []string{"frozen", "nope"}), "base accounts")

	mode, err := cli.ParseClassicalMode(" ALLOWED ")
	require.NoError(t, err)
	require.Equal(t, types.CLASSICAL_MODE_ALLOWED, mode)
}

func TestQueryAccountsByAuthenticatorPrintsResponse(t *testing.T) {
	account := sdk.AccAddress("indexed-account-addr")
	srv := &stubQueryServer{byAuthenticator: &types.QueryAccountsByAuthenticatorResponse{
		Accounts:      []types.AccountAuthenticatorRef{{Address: account.String(), AuthenticatorId: 3}},
		IndexComplete: true,
	}}
	clientCtx, out := newQueryClientContext(t, srv)

	cmd := subcommand(t, cli.GetQueryCmd(), "accounts-by-authenticator")
	withClientContext(cmd, clientCtx)
	require.NoError(t, cmd.Flags().Set(flags.FlagLimit, "7"))
	// The response prints next_key in base64, and the flag takes it as printed.
	nextKey := []byte{0x00, 0xff, 0x10}
	require.NoError(t, cmd.Flags().Set(flags.FlagPageKey, base64.StdEncoding.EncodeToString(nextKey)))

	const lookup = `{"Jwt":{"aud":"a","sub":"s"}}`
	require.NoError(t, cmd.RunE(cmd, []string{lookup}))

	require.Equal(t, []byte(lookup), srv.byAuthenticatorReq.Authenticator)
	require.Equal(t, uint64(7), srv.byAuthenticatorReq.Pagination.Limit)
	require.Equal(t, nextKey, srv.byAuthenticatorReq.Pagination.Key)
	var printed types.QueryAccountsByAuthenticatorResponse
	require.NoError(t, clientCtx.Codec.UnmarshalJSON(out.Bytes(), &printed))
	require.Equal(t, srv.byAuthenticator.Accounts, printed.Accounts)
	require.True(t, printed.IndexComplete)
}

func TestQueryAccountsByAuthenticatorRejectsBadPagination(t *testing.T) {
	clientCtx, _ := newQueryClientContext(t, &stubQueryServer{})
	cmd := subcommand(t, cli.GetQueryCmd(), "accounts-by-authenticator")
	withClientContext(cmd, clientCtx)
	require.NoError(t, cmd.Flags().Set(flags.FlagPage, "2"))
	require.NoError(t, cmd.Flags().Set(flags.FlagOffset, "3"))

	require.Error(t, cmd.RunE(cmd, []string{`{"Jwt":{"aud":"a","sub":"s"}}`}))
}

func TestQueryAccountsByAuthenticatorRejectsBadPageKey(t *testing.T) {
	clientCtx, _ := newQueryClientContext(t, &stubQueryServer{})
	cmd := subcommand(t, cli.GetQueryCmd(), "accounts-by-authenticator")
	withClientContext(cmd, clientCtx)
	require.NoError(t, cmd.Flags().Set(flags.FlagPageKey, "not base64"))

	require.Error(t, cmd.RunE(cmd, []string{`{"Jwt":{"aud":"a","sub":"s"}}`}))
}

func TestQueryAuthenticatorIndexStatusPrintsResponse(t *testing.T) {
	want := types.AuthenticatorIndexState{
		Status:          types.AuthenticatorIndexState_STATUS_RUNNING,
		Cursor:          []byte("cursor"),
		Visited:         10,
		IndexedAccounts: 4,
		StartedHeight:   100,
	}
	clientCtx, out := newQueryClientContext(t, &stubQueryServer{indexStatus: &types.QueryAuthenticatorIndexStatusResponse{State: want}})

	cmd := subcommand(t, cli.GetQueryCmd(), "authenticator-index-status")
	withClientContext(cmd, clientCtx)

	require.NoError(t, cmd.RunE(cmd, nil))

	var printed types.QueryAuthenticatorIndexStatusResponse
	require.NoError(t, clientCtx.Codec.UnmarshalJSON(out.Bytes(), &printed))
	require.Equal(t, want, printed.State)
}

func TestSetAccountKeysGeneratesTx(t *testing.T) {
	clientCtx, out := newGenerateOnlyClientContext(t)
	clientCtx = clientCtx.WithChainID("proof-chain")
	key65, err := mldsa65.GenPrivKey()
	require.NoError(t, err)
	pub87, key87, err := mldsa87.GenerateKey(nil)
	require.NoError(t, err)
	b64 := base64.StdEncoding.EncodeToString
	arg65, arg87 := "ml-dsa-65:"+b64(key65.PubKey().Bytes()), "ML-DSA-87:"+b64(pub87.Bytes())

	// Sign the bytes the helper command prints, as an outside signer does.
	proofCmd := subcommand(t, cli.GetTxCmd(), "account-keys-proof-bytes")
	require.Error(t, proofCmd.RunE(proofCmd, []string{clientCtx.GetFromAddress().String(), arg65}), "the chain ID is required")
	require.NoError(t, proofCmd.Flags().Set(flags.FlagChainID, "proof-chain"))
	require.NoError(t, proofCmd.Flags().Set("threshold", "2"))
	var printedBytes bytes.Buffer
	proofCmd.SetOut(&printedBytes)
	require.NoError(t, proofCmd.RunE(proofCmd, []string{clientCtx.GetFromAddress().String(), arg65, arg87}))
	toSign, err := base64.StdEncoding.DecodeString(strings.TrimSpace(printedBytes.String()))
	require.NoError(t, err)
	proof65, err := key65.Sign(toSign)
	require.NoError(t, err)
	proof87 := make([]byte, mldsa87.SignatureSize)
	require.NoError(t, mldsa87.SignTo(key87, toSign, nil, false, proof87))

	cmd := subcommand(t, cli.GetTxCmd(), "set-account-keys")
	require.NoError(t, cmd.Flags().Set("threshold", "2"))
	require.NoError(t, cli.SetAccountKeys(clientCtx, cmd.Flags(), []string{arg65 + ":" + b64(proof65), arg87 + ":" + b64(proof87)}))

	msg, ok := decodeGeneratedTx(t, clientCtx, out.Bytes()).(*types.MsgSetAccountKeys)
	require.True(t, ok)
	require.Equal(t, &types.MsgSetAccountKeys{
		Address:   clientCtx.GetFromAddress().String(),
		Threshold: 2,
		Keys: []types.AccountKey{
			{Scheme: types.KEY_SCHEME_ML_DSA_65, Key: key65.PubKey().Bytes()},
			{Scheme: types.KEY_SCHEME_ML_DSA_87, Key: pub87.Bytes()},
		},
		Proofs: [][]byte{proof65, proof87},
	}, msg)

	// A wrong proof is caught before anything is sent.
	err = cli.SetAccountKeys(clientCtx, cmd.Flags(), []string{arg65 + ":" + b64(proof65), arg87 + ":" + b64(proof65)})
	require.ErrorIs(t, err, types.ErrAccountKeyProof)
	require.Error(t, cli.SetAccountKeys(clientCtx, cmd.Flags(), []string{arg65}))
	require.Error(t, cli.SetAccountKeys(clientCtx, cmd.Flags(), []string{arg65 + ":!!"}))
}

func TestParseAccountKeyRejectsBadInput(t *testing.T) {
	key65 := base64.StdEncoding.EncodeToString(make([]byte, 1952))
	for _, arg := range []string{"", key65, "ml-dsa-44:" + key65, "ml-dsa-87:" + key65, "ml-dsa-65:!!", "ml-dsa-65:"} {
		_, err := cli.ParseAccountKey(arg)
		require.Error(t, err, arg)
	}
}

func TestQueryAccountKeysPrintsResponse(t *testing.T) {
	account := sdk.AccAddress("account-with-pq-keys")
	srv := &stubQueryServer{accountKeys: &types.QueryAccountKeysResponse{AccountKeys: types.AccountKeys{
		Address: account.String(), Threshold: 1,
		Keys: []types.AccountKey{{Scheme: types.KEY_SCHEME_ML_DSA_87, Key: []byte{1, 2, 3}}},
	}}}
	clientCtx, out := newQueryClientContext(t, srv)
	cmd := subcommand(t, cli.GetQueryCmd(), "account-keys")
	withClientContext(cmd, clientCtx)

	require.NoError(t, cmd.RunE(cmd, []string{account.String()}))

	require.Equal(t, account.String(), srv.accountKeysReq.Address)
	var printed types.QueryAccountKeysResponse
	require.NoError(t, clientCtx.Codec.UnmarshalJSON(out.Bytes(), &printed))
	require.Equal(t, srv.accountKeys.AccountKeys, printed.AccountKeys)
}

func TestAccountKeysCommandsRejectBadInput(t *testing.T) {
	clientCtx, _ := newGenerateOnlyClientContext(t)
	cmd := subcommand(t, cli.GetTxCmd(), "set-account-keys")
	require.ErrorContains(t, cli.SetAccountKeys(clientCtx, cmd.Flags(), []string{"no-colon"}), "expected scheme")

	key := "ml-dsa-65:" + base64.StdEncoding.EncodeToString(make([]byte, 1950))
	_, err := cli.ParseAccountKey(key + base64.StdEncoding.EncodeToString(make([]byte, 2)) + "!")
	require.ErrorContains(t, err, "base64")

	good := "ml-dsa-65:" + base64.StdEncoding.EncodeToString(make([]byte, 1952))
	proofCmd := subcommand(t, cli.GetTxCmd(), "account-keys-proof-bytes")
	require.NoError(t, proofCmd.Flags().Set(flags.FlagChainID, "c"))
	addr := clientCtx.GetFromAddress().String()
	require.NoError(t, proofCmd.RunE(proofCmd, []string{addr, good}))
	require.Error(t, proofCmd.RunE(proofCmd, []string{"xion1nope", good}))
	require.NoError(t, proofCmd.Flags().Set("threshold", "2"))
	require.Error(t, proofCmd.RunE(proofCmd, []string{addr, good}))
}

// Without a chain ID a correct proof cannot verify. The error must name the
// missing chain ID, not the proof.
func TestSetAccountKeysNeedsAChainID(t *testing.T) {
	clientCtx, _ := newGenerateOnlyClientContext(t)
	priv, err := mldsa65.GenPrivKey()
	require.NoError(t, err)
	key := types.AccountKey{Scheme: types.KEY_SCHEME_ML_DSA_65, Key: priv.PubKey().Bytes()}
	proof, err := priv.Sign(types.AccountKeysProofBytes("test-chain", types.AccountKeys{
		Address: clientCtx.GetFromAddress().String(), Threshold: 1, Keys: []types.AccountKey{key},
	}))
	require.NoError(t, err)
	b64 := base64.StdEncoding.EncodeToString
	arg := "ml-dsa-65:" + b64(key.Key) + ":" + b64(proof)

	cmd := subcommand(t, cli.GetTxCmd(), "set-account-keys")
	require.NoError(t, cli.SetAccountKeys(clientCtx, cmd.Flags(), []string{arg}))
	err = cli.SetAccountKeys(clientCtx.WithChainID(""), cmd.Flags(), []string{arg})
	require.ErrorContains(t, err, "chain-id is required")
}

// DecodeString returns what it decoded before an error, so a valid proof with
// junk after it passes unless the error is checked.
func TestSetAccountKeysRejectsJunkAfterAProof(t *testing.T) {
	clientCtx, _ := newGenerateOnlyClientContext(t)
	priv, err := mldsa65.GenPrivKey()
	require.NoError(t, err)
	key := types.AccountKey{Scheme: types.KEY_SCHEME_ML_DSA_65, Key: priv.PubKey().Bytes()}
	proof, err := priv.Sign(types.AccountKeysProofBytes(clientCtx.ChainID, types.AccountKeys{
		Address: clientCtx.GetFromAddress().String(), Threshold: 1, Keys: []types.AccountKey{key},
	}))
	require.NoError(t, err)
	b64 := base64.StdEncoding.EncodeToString
	arg := "ml-dsa-65:" + b64(key.Key) + ":" + b64(proof)
	cmd := subcommand(t, cli.GetTxCmd(), "set-account-keys")
	require.NoError(t, cli.SetAccountKeys(clientCtx, cmd.Flags(), []string{arg}))
	require.ErrorContains(t, cli.SetAccountKeys(clientCtx, cmd.Flags(), []string{arg + "!"}), "base64")
}

// The SDK refuses a chain ID with --offline --generate-only, and the proofs
// need one. The command must work with both flags anyway.
func TestSetAccountKeysOfflineGenerateOnly(t *testing.T) {
	clientCtx, out := newGenerateOnlyClientContext(t)
	priv, err := mldsa65.GenPrivKey()
	require.NoError(t, err)
	key := types.AccountKey{Scheme: types.KEY_SCHEME_ML_DSA_65, Key: priv.PubKey().Bytes()}
	proof, err := priv.Sign(types.AccountKeysProofBytes("test-chain", types.AccountKeys{
		Address: clientCtx.GetFromAddress().String(), Threshold: 1, Keys: []types.AccountKey{key},
	}))
	require.NoError(t, err)
	b64 := base64.StdEncoding.EncodeToString
	cmd := subcommand(t, cli.GetTxCmd(), "set-account-keys")
	require.NoError(t, cmd.Flags().Set(flags.FlagAccountNumber, "1"))
	require.NoError(t, cmd.Flags().Set(flags.FlagSequence, "0"))
	require.NoError(t, cli.SetAccountKeys(clientCtx.WithOffline(true), cmd.Flags(), []string{"ml-dsa-65:" + b64(key.Key) + ":" + b64(proof)}))
	require.Contains(t, out.String(), "MsgSetAccountKeys")
}
