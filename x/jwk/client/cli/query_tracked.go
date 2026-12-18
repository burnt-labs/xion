package cli

import (
	"github.com/spf13/cobra"

	"github.com/cosmos/cosmos-sdk/client"
	"github.com/cosmos/cosmos-sdk/client/flags"

	"github.com/burnt-labs/xion/x/jwk/types"
)

// CmdTrustedIssuers lists the trusted JWT issuers.
func CmdTrustedIssuers() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "trusted-issuers",
		Short: "list the trusted JWT issuers",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			clientCtx, err := client.GetClientQueryContext(cmd)
			if err != nil {
				return err
			}
			pageReq, err := client.ReadPageRequest(cmd.Flags())
			if err != nil {
				return err
			}
			res, err := types.NewQueryClient(clientCtx).TrustedIssuers(cmd.Context(), &types.QueryTrustedIssuersRequest{Pagination: pageReq})
			if err != nil {
				return err
			}
			return clientCtx.PrintProto(res)
		},
	}

	flags.AddPaginationFlagsToCmd(cmd, cmd.Use)
	flags.AddQueryFlagsToCmd(cmd)
	return cmd
}

// CmdTrackedJWKS shows a trusted issuer and its committed key set.
func CmdTrackedJWKS() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "tracked-jwks [issuer-id]",
		Short: "show a trusted issuer and the key set validators agreed on",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			clientCtx, err := client.GetClientQueryContext(cmd)
			if err != nil {
				return err
			}
			res, err := types.NewQueryClient(clientCtx).TrackedJWKS(cmd.Context(), &types.QueryTrackedJWKSRequest{IssuerId: args[0]})
			if err != nil {
				return err
			}
			return clientCtx.PrintProto(res)
		},
	}

	flags.AddQueryFlagsToCmd(cmd)
	return cmd
}

// CmdValidatorObservations shows each validator's latest recorded key set
// hash for a trusted issuer.
func CmdValidatorObservations() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "validator-observations [issuer-id]",
		Short: "show each validator's latest recorded key set hash for a trusted issuer",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			clientCtx, err := client.GetClientQueryContext(cmd)
			if err != nil {
				return err
			}
			res, err := types.NewQueryClient(clientCtx).ValidatorObservations(cmd.Context(), &types.QueryValidatorObservationsRequest{IssuerId: args[0]})
			if err != nil {
				return err
			}
			return clientCtx.PrintProto(res)
		},
	}

	flags.AddQueryFlagsToCmd(cmd)
	return cmd
}
