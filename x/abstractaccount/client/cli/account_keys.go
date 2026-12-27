package cli

import (
	"encoding/base64"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/cosmos/cosmos-sdk/client"
	"github.com/cosmos/cosmos-sdk/client/flags"
	"github.com/cosmos/cosmos-sdk/client/tx"

	"github.com/burnt-labs/xion/x/abstractaccount/types"
)

const flagThreshold = "threshold"

func setAccountKeysCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "set-account-keys [scheme:base64-public-key:base64-proof]...",
		Short: "Register post-quantum keys for a regular account, keeping its address",
		Long: `Register post-quantum keys for a regular account, or replace the ones it has.
The account keeps its address, and its own key keeps working. Each key is
ml-dsa-65:<public key>:<proof> or ml-dsa-87:<public key>:<proof>, in base64. The
proof is the key's signature over the bytes that account-keys-proof-bytes prints
for the same keys and threshold.

An account with a single key registers one key. A multisig registers its members'
keys with --threshold at least the number of signatures it needs today, counting
those inside nested multisigs.

Keep the new keys safe. Only a transaction signed with them can replace them,
which this command cannot produce: use --generate-only and sign it elsewhere.`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			clientCtx, err := client.GetClientTxContext(cmd)
			if err != nil {
				return err
			}
			return SetAccountKeys(clientCtx, cmd.Flags(), args)
		},
		SilenceUsage: true,
	}

	flags.AddTxFlagsToCmd(cmd)
	cmd.Flags().Uint32(flagThreshold, 1, "Number of the keys that must sign")

	return cmd
}

// SetAccountKeys checks the proofs, then builds and broadcasts a
// MsgSetAccountKeys.
func SetAccountKeys(clientCtx client.Context, flagSet *pflag.FlagSet, args []string) error {
	if clientCtx.ChainID == "" {
		return fmt.Errorf("--%s is required", flags.FlagChainID)
	}
	threshold, err := flagSet.GetUint32(flagThreshold)
	if err != nil {
		return fmt.Errorf("threshold: %w", err)
	}
	msg := &types.MsgSetAccountKeys{Address: clientCtx.GetFromAddress().String(), Threshold: threshold}
	for i, arg := range args {
		cut := strings.LastIndex(arg, ":")
		if strings.Count(arg, ":") != 2 {
			return fmt.Errorf("key %d: expected scheme:base64-public-key:base64-proof", i)
		}
		key, err := ParseAccountKey(arg[:cut])
		if err != nil {
			return fmt.Errorf("key %d: %w", i, err)
		}
		proof, err := base64.StdEncoding.DecodeString(arg[cut+1:])
		if err != nil {
			return fmt.Errorf("key %d: proof: %w", i, err)
		}
		msg.Keys = append(msg.Keys, key)
		msg.Proofs = append(msg.Proofs, proof)
	}

	if err := msg.VerifyProofs(clientCtx.ChainID, func(uint64) {}); err != nil {
		return err
	}
	if clientCtx.Offline && clientCtx.GenerateOnly {
		// The proofs needed the chain ID; the SDK refuses one with these flags.
		clientCtx = clientCtx.WithChainID("")
	}
	return tx.GenerateOrBroadcastTxCLI(clientCtx, flagSet, msg)
}

func accountKeysProofBytesCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "account-keys-proof-bytes [address] [scheme:base64-public-key]...",
		Short: "Print the bytes each key signs to be registered with set-account-keys",
		Long: `Print, in base64, the bytes that each key signs to be registered with
set-account-keys. Sign them in pure mode with an empty context, without hashing
them first. This command works offline.`,
		Args: cobra.MinimumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			chainID, err := cmd.Flags().GetString(flags.FlagChainID)
			if err != nil {
				return err
			}
			if chainID == "" {
				return fmt.Errorf("--%s is required", flags.FlagChainID)
			}
			threshold, err := cmd.Flags().GetUint32(flagThreshold)
			if err != nil {
				return err
			}
			keys := types.AccountKeys{Address: args[0], Threshold: threshold}
			for i, arg := range args[1:] {
				key, err := ParseAccountKey(arg)
				if err != nil {
					return fmt.Errorf("key %d: %w", i, err)
				}
				keys.Keys = append(keys.Keys, key)
			}
			if err := keys.Validate(); err != nil {
				return err
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), base64.StdEncoding.EncodeToString(types.AccountKeysProofBytes(chainID, keys)))
			return err
		},
		SilenceUsage: true,
	}

	cmd.Flags().String(flags.FlagChainID, "", "The chain the keys are registered on")
	cmd.Flags().Uint32(flagThreshold, 1, "Number of the keys that must sign")

	return cmd
}

// ParseAccountKey parses scheme:base64-public-key.
func ParseAccountKey(arg string) (types.AccountKey, error) {
	name, encoded, ok := strings.Cut(arg, ":")
	if !ok {
		return types.AccountKey{}, fmt.Errorf("expected scheme:base64-public-key")
	}
	var scheme types.KeyScheme
	switch strings.ToLower(name) {
	case "ml-dsa-65":
		scheme = types.KEY_SCHEME_ML_DSA_65
	case "ml-dsa-87":
		scheme = types.KEY_SCHEME_ML_DSA_87
	default:
		return types.AccountKey{}, fmt.Errorf("unknown scheme %q, expected ml-dsa-65 or ml-dsa-87", name)
	}
	bz, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return types.AccountKey{}, fmt.Errorf("public key: %w", err)
	}
	key := types.AccountKey{Scheme: scheme, Key: bz}
	return key, key.Validate()
}

func accountKeysCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "account-keys [address]",
		Short: "Query the post-quantum keys registered for a regular account",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			clientCtx, err := client.GetClientQueryContext(cmd)
			if err != nil {
				return err
			}
			res, err := types.NewQueryClient(clientCtx).AccountKeys(cmd.Context(), &types.QueryAccountKeysRequest{Address: args[0]})
			if err != nil {
				return err
			}
			return clientCtx.PrintProto(res)
		},
	}

	flags.AddQueryFlagsToCmd(cmd)

	return cmd
}
