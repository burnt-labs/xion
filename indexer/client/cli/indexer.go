package cmd

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/rs/zerolog"
	"github.com/spf13/cobra"

	dbm "github.com/cosmos/cosmos-db"

	"cosmossdk.io/log/v2"

	"github.com/cosmos/cosmos-sdk/client"
	"github.com/cosmos/cosmos-sdk/client/flags"
	"github.com/cosmos/cosmos-sdk/server"
	servertypes "github.com/cosmos/cosmos-sdk/server/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/x/authz"
	"github.com/cosmos/cosmos-sdk/x/feegrant"

	xionapp "github.com/burnt-labs/xion/app"
	"github.com/burnt-labs/xion/indexer"
	indexerauthz "github.com/burnt-labs/xion/indexer/authz"
	indexerfeegrant "github.com/burnt-labs/xion/indexer/feegrant"
)

const FlagAppDBBackend = "app-db-backend"

func Indexer(appCreator servertypes.AppCreator, defaultNodeHome string) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "indexer",
		Short: "indexer",
		Long: `
		Indexer support for xion. Indexing Authz and FeeGrant grants and allowances with streaming support.
		`,

		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return cmd.Help()
		},
	}

	cmd.AddCommand(ReIndex(appCreator, defaultNodeHome))
	cmd.AddCommand(QueryGrantsByGrantee())
	cmd.AddCommand(QueryGrantsByGranter())
	cmd.AddCommand(QueryAllowancesByGrantee())
	cmd.AddCommand(QueryAllowancesByGranter())
	return cmd
}

func ReIndex(appCreator servertypes.AppCreator, defaultNodeHome string) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "re-index",
		Short: "Rebuild the authz and fee grant index from chain state",
		Long: `Rebuild the authz and fee grant index from chain state. Stop the node first.

--app-db-backend must be the backend the node uses. Opening the application
database with another one can damage it.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			serverCtx := server.GetServerContextFromCmd(cmd)
			config := serverCtx.Config

			homeDir, _ := cmd.Flags().GetString(flags.FlagHome)
			config.SetRoot(homeDir)

			if _, err := os.Stat(config.GenesisFile()); os.IsNotExist(err) {
				return err
			}

			db, err := openDB(config.RootDir, server.GetAppDBBackend(serverCtx.Viper))
			if err != nil {
				return err
			}

			logger := log.NewLogger(cmd.OutOrStdout(), log.LevelOption(zerolog.ErrorLevel))

			// The index is replaced only once the app has started on the chain
			// state it is rebuilt from. The app itself does not open the index.
			serverCtx.Viper.Set("indexer.enabled", false)
			app := appCreator(logger, db, serverCtx.Viper)
			wasmApp := app.(*xionapp.WasmApp)

			err = indexer.Rebuild(homeDir, wasmApp.LastBlockHeight(), wasmApp.AppCodec(), wasmApp.AccountKeeper.AddressCodec(), logger, func(index *indexer.StreamService) error {
				return reIndex(wasmApp, index)
			})
			if err != nil {
				err = fmt.Errorf("the index is incomplete, run re-index again: %w", err)
			}
			// Closing the app closes the application database.
			return errors.Join(err, wasmApp.Close())
		},
	}
	cmd.Flags().String(flags.FlagHome, defaultNodeHome, "The application home directory")
	cmd.Flags().String(FlagAppDBBackend, "", "The type of database for application and snapshots databases")
	return cmd
}

// reIndex copies every authz grant and fee allowance from chain state to the
// index.
func reIndex(wasmApp *xionapp.WasmApp, index *indexer.StreamService) error {
	ctx := wasmApp.NewContext(true)

	var indexErr error
	totalAuthz := 0
	wasmApp.AuthzKeeper.IterateGrants(ctx, func(granter, grantee sdk.AccAddress, grant authz.Grant) bool {
		authorization, err := grant.GetAuthorization()
		if err == nil {
			err = index.AuthzHandler().SetGrant(ctx, granter, grantee, authorization.MsgTypeURL(), grant)
		}
		if err != nil {
			indexErr = fmt.Errorf("authz grant from %s to %s: %w", granter, grantee, err)
			return true
		}
		totalAuthz++
		return false
	})
	if indexErr != nil {
		return indexErr
	}

	totalFeeGrant := 0
	addressCodec := wasmApp.AccountKeeper.AddressCodec()
	err := wasmApp.FeeGrantKeeper.IterateAllFeeAllowances(ctx, func(grant feegrant.Grant) bool {
		granter, granterErr := addressCodec.StringToBytes(grant.Granter)
		grantee, err := addressCodec.StringToBytes(grant.Grantee)
		if err = errors.Join(granterErr, err); err == nil {
			err = index.FeeGrantHandler().SetGrant(ctx, granter, grantee, grant)
		}
		if err != nil {
			indexErr = fmt.Errorf("fee allowance from %s to %s: %w", grant.Granter, grant.Grantee, err)
			return true
		}
		totalFeeGrant++
		return false
	})
	if err = errors.Join(err, indexErr); err != nil {
		return err
	}
	slog.Info("totals", "authz grants", totalAuthz, "fee grants", totalFeeGrant)
	return nil
}

func QueryGrantsByGrantee() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "query-grants-by-grantee [grantee]",
		Short: "query authz grants by grantee",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			grantee := args[0]

			clientCtx, err := client.GetClientQueryContext(cmd)
			if err != nil {
				return err
			}

			queryClient := indexerauthz.NewQueryClient(clientCtx)
			res, err := queryClient.GranteeGrants(cmd.Context(), &indexerauthz.QueryGranteeGrantsRequest{
				Grantee: grantee,
			})
			if err != nil {
				return err
			}
			return clientCtx.PrintProto(res)
		},
	}

	flags.AddQueryFlagsToCmd(cmd)

	return cmd
}

func QueryGrantsByGranter() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "query-grants-by-granter [granter]",
		Short: "query grants by granter",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			granter := args[0]

			clientCtx, err := client.GetClientQueryContext(cmd)
			if err != nil {
				return err
			}

			queryClient := indexerauthz.NewQueryClient(clientCtx)
			res, err := queryClient.GranterGrants(cmd.Context(), &indexerauthz.QueryGranterGrantsRequest{
				Granter: granter,
			})
			if err != nil {
				return err
			}
			return clientCtx.PrintProto(res)
		},
	}

	flags.AddQueryFlagsToCmd(cmd)

	return cmd
}

func QueryAllowancesByGrantee() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "query-allowances-by-grantee [grantee]",
		Short: "query fee grant allowances by grantee",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			grantee := args[0]

			clientCtx, err := client.GetClientQueryContext(cmd)
			if err != nil {
				return err
			}

			queryClient := indexerfeegrant.NewQueryClient(clientCtx)
			res, err := queryClient.Allowances(cmd.Context(), &indexerfeegrant.QueryAllowancesRequest{
				Grantee: grantee,
			})
			if err != nil {
				return err
			}
			return clientCtx.PrintProto(res)
		},
	}

	flags.AddQueryFlagsToCmd(cmd)

	return cmd
}

func QueryAllowancesByGranter() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "query-allowances-by-granter [granter]",
		Short: "query allowances by granter",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			granter := args[0]

			clientCtx, err := client.GetClientQueryContext(cmd)
			if err != nil {
				return err
			}

			queryClient := indexerfeegrant.NewQueryClient(clientCtx)
			res, err := queryClient.AllowancesByGranter(cmd.Context(), &indexerfeegrant.QueryAllowancesByGranterRequest{
				Granter: granter,
			})
			if err != nil {
				return err
			}
			return clientCtx.PrintProto(res)
		},
	}

	flags.AddQueryFlagsToCmd(cmd)

	return cmd
}

func openDB(rootDir string, backendType dbm.BackendType) (dbm.DB, error) {
	dataDir := filepath.Join(rootDir, "data")
	return dbm.NewDB("application", backendType, dataDir)
}
