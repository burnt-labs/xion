package e2e_app

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"slices"
	"testing"

	"github.com/lestrrat-go/jwx/v2/jwa"
	"github.com/lestrrat-go/jwx/v2/jwk"
	"github.com/stretchr/testify/require"

	"github.com/cosmos/interchaintest/v11/chain/cosmos"
	"github.com/cosmos/interchaintest/v11/ibc"

	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/burnt-labs/xion/app"
	"github.com/burnt-labs/xion/e2e_tests/testlib"
)

// Non-default globalfee and jwk values, so the post-upgrade equality check fails if the v32
// migrations fall back to defaults instead of reading the legacy params store.
var upgradeGenesisKVMods = append(append([]cosmos.GenesisKV{}, testlib.UpgradeGenesisKVMods...),
	cosmos.NewGenesisKV("app_state.globalfee.params.max_total_bypass_min_fee_msg_gas_usage", "2000000"),
	cosmos.NewGenesisKV("app_state.jwk.params.time_offset", "60000000000"),
)

// xionDenomMetadata is the uxion bank metadata both networks held before v37.
// TestAppUpgradeNetwork starts from it and TestAppUpgradeNetworkWithFeatures
// starts with no uxion metadata, so the v37 handler is tested from both.
var xionDenomMetadata = cosmos.NewGenesisKV("app_state.bank.denom_metadata", []map[string]interface{}{{
	"description": "The native token of the Xion network.",
	"denom_units": []map[string]interface{}{
		{"denom": "uxion", "exponent": 0, "aliases": []string{"microxion", "uverona", "microverona"}},
		{"denom": "mxion", "exponent": 3, "aliases": []string{"millixion", "mverona", "milliverona"}},
		{"denom": "XION", "exponent": 6, "aliases": []string{"xion", "verona", "VERONA"}},
	},
	"base":    "uxion",
	"display": "XION",
	"name":    "xion",
	"symbol":  "XION",
}})

// withUpgradeAudience adds a genesis audience with a fresh RS256 key, so the
// upgrade's audience check compares a real record rather than an empty list.
func withUpgradeAudience(t *testing.T, mods []cosmos.GenesisKV) []cosmos.GenesisKV {
	t.Helper()
	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	publicKey, err := jwk.FromRaw(privateKey.Public())
	require.NoError(t, err)
	require.NoError(t, publicKey.Set(jwk.AlgorithmKey, jwa.RS256))
	keyJSON, err := json.Marshal(publicKey)
	require.NoError(t, err)
	return append(append([]cosmos.GenesisKV{}, mods...),
		cosmos.NewGenesisKV("app_state.jwk.audience_list", []map[string]string{
			{"aud": "upgrade-audience", "key": string(keyJSON), "admin": testlib.Authority},
		}),
	)
}

func TestAppUpgradeNetwork(t *testing.T) {
	t.Parallel()

	// Use the app's UpgradeName constant to ensure consistency with the upgrade handler
	upgradeName := app.UpgradeName

	// Get the "from" image: XION_FROM_IMAGE when CI pins it, otherwise the latest release
	xionFromImageParts := testlib.RequireUpgradeFromImage(t, upgradeName)

	// Get the "to" image (from XION_IMAGE env var) which is where we want to upgrade to
	xionToImageParts, err := testlib.GetXionImageTagComponents()
	require.NoError(t, err)
	require.Len(t, xionToImageParts, 2, "xionToImage should have [repository, version] format")

	xionToRepo := xionToImageParts[0]
	xionToVersion := xionToImageParts[1]

	chainSpec := testlib.XionChainSpec(3, 1)
	chainSpec.ChainID = "xion-testnet-2"
	chainSpec.Version = xionFromImageParts[1]
	chainSpec.Images = []ibc.DockerImage{
		{
			Repository: xionFromImageParts[0],
			Version:    xionFromImageParts[1],
			UIDGID:     "1000:1000",
		},
	}
	chainSpec.ModifyGenesis = cosmos.ModifyGenesis(withUpgradeAudience(t, append(slices.Clip(upgradeGenesisKVMods), xionDenomMetadata)))

	// Build chain starting with the "from" image
	xion := testlib.BuildXionChainWithSpec(t, chainSpec)

	// Upgrade from released version to the image specified by XION_IMAGE
	testlib.CosmosChainUpgradeTest(t, xion, xionToRepo, xionToVersion, upgradeName)

	// Post-upgrade validation: verify all expected modules and stores are present
	ctx := t.Context()
	t.Run("PostUpgrade_ModuleValidation", func(t *testing.T) {
		verifyModulesInitialized(t, ctx, xion)
	})
}

// verifyModulesInitialized checks that all expected modules are properly initialized after upgrade
// by querying their params endpoints.
func verifyModulesInitialized(t *testing.T, ctx context.Context, xion *cosmos.CosmosChain) {
	t.Log("Verifying all expected modules are initialized after upgrade")

	// All modules that expose a params query (verified via `xiond query <module> --help`)
	// This is the complete list - modules without params queries are excluded
	modulesWithParams := map[string]string{
		// Xion-specific modules
		"abstractaccount": "abstract-account",
		"globalfee":       "globalfee",
		"jwk":             "jwk",
		"tokenfactory":    "tokenfactory",
		// New modules added in v26/v27 upgrades
		"zk":   "zk",
		"dkim": "dkim",
		// Core Cosmos SDK modules
		"auth":         "auth",
		"bank":         "bank",
		"consensus":    "consensus",
		"distribution": "distribution",
		"gov":          "gov",
		"mint":         "mint",
		"slashing":     "slashing",
		"staking":      "staking",
		// IBC modules
		"transfer": "ibc-transfer",
		// CosmWasm
		"wasm": "wasm",
	}

	for moduleName, queryCmd := range modulesWithParams {
		moduleName := moduleName
		queryCmd := queryCmd
		t.Run(moduleName+"_params", func(t *testing.T) {
			params, err := testlib.ExecQuery(t, ctx, xion.GetNode(), queryCmd, "params")
			require.NoError(t, err, "%s module params query should succeed", moduleName)
			require.NotNil(t, params, "%s module params should not be nil", moduleName)
		})
	}

	t.Log("All module validations passed")
}

// TestAppUpgradeNetworkWithFeatures tests the upgrade and validates new features post-upgrade.
// This is the comprehensive upgrade test that validates DKIM and ZKEmail features after upgrading.
func TestAppUpgradeNetworkWithFeatures(t *testing.T) {
	t.Parallel()

	// Set bech32 prefix before creating encoding config
	config := sdk.GetConfig()
	config.SetBech32PrefixForAccount("xion", "xionpub")

	// Use the app's UpgradeName constant to ensure consistency with the upgrade handler
	upgradeName := app.UpgradeName

	// Get the "from" image: XION_FROM_IMAGE when CI pins it, otherwise the latest release
	xionFromImageParts := testlib.RequireUpgradeFromImage(t, upgradeName)

	// Get the "to" image (from XION_IMAGE env var) which is where we want to upgrade to
	xionToImageParts, err := testlib.GetXionImageTagComponents()
	require.NoError(t, err)
	require.Len(t, xionToImageParts, 2, "xionToImage should have [repository, version] format")

	xionToRepo := xionToImageParts[0]
	xionToVersion := xionToImageParts[1]

	chainSpec := testlib.XionChainSpec(3, 1)
	// Keep the default local chain ID. The pre-generated ZK proofs are bound
	// to the fixture contract's checksum, which EnableAARegistration installs
	// as the address derivation hash. That hash is immutable once set, so a
	// chain whose history configured another one (xion-testnet-2 after v31)
	// could not take it. TestAppUpgradeNetwork covers the testnet chain ID.
	chainSpec.Version = xionFromImageParts[1]
	chainSpec.Images = []ibc.DockerImage{
		{
			Repository: xionFromImageParts[0],
			Version:    xionFromImageParts[1],
			UIDGID:     "1000:1000",
		},
	}
	chainSpec.ModifyGenesis = testlib.WithZKFixtureAccount(cosmos.ModifyGenesis(upgradeGenesisKVMods), 12)
	// Set encoding config for proper message serialization (needed for DKIM and ZKEmail assertions)
	chainSpec.EncodingConfig = testlib.XionEncodingConfig(t)
	// Use faster block times to ensure proposals pass within timeout windows
	chainSpec.AdditionalStartArgs = []string{
		"--consensus.timeout_commit=1s",
	}

	// Build chain starting with the "from" image
	xion := testlib.BuildXionChainWithSpec(t, chainSpec)

	// Upgrade from current version in repo to local image
	// NOTE: CosmosChainUpgradeTest uses proposal ID 1 for the upgrade
	// It uses a validator to submit the proposal, avoiding creation of a new user account
	// which would shift account numbers and break ZK proof verification.
	testlib.CosmosChainUpgradeTest(t, xion, xionToRepo, xionToVersion, upgradeName)

	// Run post-upgrade feature validations
	// Create a proposal tracker starting at 2 (since upgrade used proposal 1)
	proposalTracker := testlib.NewProposalTracker(2)
	ctx := t.Context()

	// The abstract-account v3 migration leaves registration paused until the
	// chain configures its address derivation hash; do so before any feature
	// test registers an abstract account.
	t.Run("PostUpgrade_EnableAARegistration", func(t *testing.T) {
		testlib.EnableAARegistration(t, ctx, xion, proposalTracker.NextID())
	})

	// Run ZKEmail authenticator assertions
	// NOTE: ZKEmail now seeds its own DKIM record using the proposal tracker
	// User is nil so it will create the "zkemail-test" user with DeployerMnemonic,
	// ensuring the AA contract address matches the pre-generated ZK proofs.
	t.Run("PostUpgrade_ZKEmail", func(t *testing.T) {
		testlib.RunZKEmailAuthenticatorAssertions(t, testlib.ZKEmailAssertionConfig{
			Chain:           xion,
			Ctx:             ctx,
			User:            nil, // Will use DeployerMnemonic for pre-generated proofs
			ProposalTracker: proposalTracker,
		})
	})
	// Run DKIM module assertions
	t.Run("PostUpgrade_DKIM_Module", func(t *testing.T) {
		testlib.RunDKIMModuleAssertions(t, testlib.DKIMAssertionConfig{
			Chain:           xion,
			Ctx:             ctx,
			User:            nil, // Will create and fund a new user
			ProposalTracker: proposalTracker,
			TestData:        testlib.DefaultDKIMTestData(),
		})
	})

	// Run DKIM governance assertions
	t.Run("PostUpgrade_DKIM_Governance", func(t *testing.T) {
		testlib.RunDKIMGovernanceAssertions(t, testlib.DKIMAssertionConfig{
			Chain:           xion,
			Ctx:             ctx,
			User:            nil, // Will create and fund a new user
			ProposalTracker: proposalTracker,
			TestData:        testlib.DefaultDKIMTestData(),
		})
	})
}
