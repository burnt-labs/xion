package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/cosmos/cosmos-sdk/client"
	"github.com/cosmos/cosmos-sdk/client/flags"

	"github.com/burnt-labs/xion/x/abstractaccount/types"
)

func GetQueryCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:                        "abstract-account",
		Short:                      "Querying commands for the abstract-account module",
		DisableFlagParsing:         true,
		SuggestionsMinimumDistance: 2,
	}

	cmd.AddCommand(
		paramsCmd(),
		accountAddressCmd(),
		classicalPolicyCmd(),
		accountsByAuthenticatorCmd(),
		authenticatorIndexStatusCmd(),
		accountKeysCmd(),
	)

	return cmd
}

func accountAddressCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "account-address [sender] --salt [string]",
		Short: "Query the registered or predicted abstract account address",
		Args:  cobra.ExactArgs(1),
		RunE:  queryAccountAddress,
	}

	cmd.Flags().String(flagSalt, "", "Salt value used in determining account address")
	flags.AddQueryFlagsToCmd(cmd)

	return cmd
}

func queryAccountAddress(cmd *cobra.Command, args []string) error {
	clientCtx, err := client.GetClientQueryContext(cmd)
	if err != nil {
		return err
	}
	salt, err := cmd.Flags().GetString(flagSalt)
	if err != nil {
		return fmt.Errorf("salt: %s", err)
	}

	res, err := types.NewQueryClient(clientCtx).AccountAddress(cmd.Context(), &types.QueryAccountAddressRequest{
		Sender: args[0],
		Salt:   []byte(salt),
	})
	if err != nil {
		return err
	}

	return clientCtx.PrintProto(res)
}

func paramsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "params",
		Short: "Query the module's parameters",
		Args:  cobra.NoArgs,
		RunE:  queryParams,
	}

	flags.AddQueryFlagsToCmd(cmd)

	return cmd
}

func queryParams(cmd *cobra.Command, _ []string) error {
	clientCtx, err := client.GetClientQueryContext(cmd)
	if err != nil {
		return err
	}

	ctx := cmd.Context()
	queryClient := types.NewQueryClient(clientCtx)

	res, err := queryClient.Params(ctx, &types.QueryParamsRequest{})
	if err != nil {
		return err
	}

	return clientCtx.PrintProto(res.Params)
}

func classicalPolicyCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "classical-policy",
		Short: "Query the classical signature policy, guardian set and pending approvals",
		Args:  cobra.NoArgs,
		RunE:  queryClassicalPolicy,
	}

	flags.AddQueryFlagsToCmd(cmd)

	return cmd
}

func queryClassicalPolicy(cmd *cobra.Command, _ []string) error {
	clientCtx, err := client.GetClientQueryContext(cmd)
	if err != nil {
		return err
	}

	res, err := types.NewQueryClient(clientCtx).ClassicalPolicy(cmd.Context(), &types.QueryClassicalPolicyRequest{})
	if err != nil {
		return err
	}

	return clientCtx.PrintProto(res)
}

func accountsByAuthenticatorCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "accounts-by-authenticator [authenticator-json]",
		Short: "Query the accounts that hold an authenticator",
		Long: `Query the accounts that hold an authenticator, with the id each holds it under.
The authenticator is given as the account contract stores it, for example
{"Secp256K1":{"pubkey":"<base64>"}}, or for a passkey as
{"Passkey":{"credential_id":"<base64url>"}}.

A page has at most 100 accounts. To read the next one, pass the next_key of the
response as --page-key. --page, --offset and --count-total are not supported.`,
		Args: cobra.ExactArgs(1),
		RunE: queryAccountsByAuthenticator,
	}

	flags.AddQueryFlagsToCmd(cmd)
	flags.AddPaginationFlagsToCmd(cmd, "accounts-by-authenticator")

	return cmd
}

func queryAccountsByAuthenticator(cmd *cobra.Command, args []string) error {
	clientCtx, err := client.GetClientQueryContext(cmd)
	if err != nil {
		return err
	}
	flagSet, err := client.FlagSetWithPageKeyDecoded(cmd.Flags())
	if err != nil {
		return err
	}
	pageReq, err := client.ReadPageRequest(flagSet)
	if err != nil {
		return err
	}

	res, err := types.NewQueryClient(clientCtx).AccountsByAuthenticator(cmd.Context(), &types.QueryAccountsByAuthenticatorRequest{
		Authenticator: []byte(args[0]),
		Pagination:    pageReq,
	})
	if err != nil {
		return err
	}

	return clientCtx.PrintProto(res)
}

func authenticatorIndexStatusCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "authenticator-index-status",
		Short: "Query the progress of the authenticator index sweep",
		Args:  cobra.NoArgs,
		RunE:  queryAuthenticatorIndexStatus,
	}

	flags.AddQueryFlagsToCmd(cmd)

	return cmd
}

func queryAuthenticatorIndexStatus(cmd *cobra.Command, _ []string) error {
	clientCtx, err := client.GetClientQueryContext(cmd)
	if err != nil {
		return err
	}

	res, err := types.NewQueryClient(clientCtx).AuthenticatorIndexStatus(cmd.Context(), &types.QueryAuthenticatorIndexStatusRequest{})
	if err != nil {
		return err
	}

	return clientCtx.PrintProto(res)
}
