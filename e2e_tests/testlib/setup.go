package testlib

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/moby/moby/client"
	"github.com/stretchr/testify/require"

	interchaintest "github.com/cosmos/interchaintest/v11"
	"github.com/cosmos/interchaintest/v11/chain/cosmos"
	"github.com/cosmos/interchaintest/v11/ibc"
	"github.com/cosmos/interchaintest/v11/testreporter"
	"github.com/cosmos/interchaintest/v11/testutil"

	"cosmossdk.io/math"

	sdk "github.com/cosmos/cosmos-sdk/types"
	moduletestutil "github.com/cosmos/cosmos-sdk/types/module/testutil"

	xionapp "github.com/burnt-labs/xion/app"
	"github.com/burnt-labs/xion/e2e_tests/testlib/dockerports"
)

func init() {
	// Set the bech32 prefix for all tests that import testlib
	// This must be done before any app initialization
	config := sdk.GetConfig()
	config.SetBech32PrefixForAccount("xion", "xionpub")
}

type TestData struct {
	xionChain *cosmos.CosmosChain
	ctx       context.Context
	client    *client.Client
}

var (
	defaultMinGasPrices            = sdk.DecCoins{sdk.NewDecCoin("uxion", math.ZeroInt())}
	defaultIbcClientTrustingPeriod = "336h" // 14 days
	localAddressDerivationHash     = "e2VOlcNezIiL+UJ8UDpJVFV8R27Fa43YH4mJpqfJHNk="

	// UpgradeGenesisKVMods configures genesis for chains that boot an older
	// released image (upgrade tests). It must only reference params that
	// release already knows about.
	UpgradeGenesisKVMods = []cosmos.GenesisKV{
		// Gov module - short proposals
		cosmos.NewGenesisKV("app_state.gov.params.voting_period", "10s"),
		cosmos.NewGenesisKV("app_state.gov.params.max_deposit_period", "10s"),
		cosmos.NewGenesisKV("app_state.gov.params.min_deposit.0.denom", "uxion"),
		cosmos.NewGenesisKV("app_state.gov.params.min_deposit.0.amount", "100"),

		// Mint module - inflation parameters
		cosmos.NewGenesisKV("app_state.mint.params.blocks_per_year", "13892511"),
		cosmos.NewGenesisKV("app_state.mint.params.mint_denom", "uxion"),

		// Abstract account module
		cosmos.NewGenesisKV("app_state.abstractaccount.params.allowed_code_ids", []int64{1}),
		cosmos.NewGenesisKV("app_state.abstractaccount.params.allow_all_code_ids", false),

		// Packet forward middleware
		// cosmos.NewGenesisKV("app_state.packetfowardmiddleware.params.fee_percentage", "0.0"),
	}
	CurrentGenesisKVMods = append(
		append([]cosmos.GenesisKV{}, DefaultGenesisKVMods...),
		// Preserve the address namespace used by the checked-in xion_account.wasm
		// proof fixtures. setup_test.go verifies this value against the artifact.
		cosmos.NewGenesisKV("app_state.abstractaccount.params.address_derivation_hash", localAddressDerivationHash),
		cosmos.NewGenesisKV("app_state.abstractaccount.params.registration_enabled", true),
		// e2e tests create audience claims from ordinary test accounts.
		cosmos.NewGenesisKV("app_state.jwk.params.allow_public_claims", true),
	)

	// DefaultGenesisKVMods is the genesis baseline for tests that run only the
	// current image; upgrade tests must keep to UpgradeGenesisKVMods, since the
	// upgrade handler is what turns vote extensions on for them.
	//
	// Every suite built on it runs with vote extensions on from height 2, as
	// x/jwk's trusted-issuer tracking needs and as networks run after the v37
	// upgrade. The slice is clipped so the suites that append their own mods
	// to it never share its backing array.
	DefaultGenesisKVMods = slices.Clip(append(append([]cosmos.GenesisKV{}, UpgradeGenesisKVMods...),
		cosmos.NewGenesisKV("consensus.params.abci.vote_extensions_enable_height", "2"),
	))

	// DeployerMnemonic is a test mnemonic used across e2e tests
	DeployerMnemonic = "decorate corn happy degree artist trouble color mountain shadow hazard canal zone hunt unfold deny glove famous area arrow cup under sadness salute item"
)

func BuildXionChain(t *testing.T) *cosmos.CosmosChain {
	return BuildXionChainWithSpec(t, XionLocalChainSpec(t, 3, 1))
}

var dockerSetupMu sync.Mutex

// DockerSetup wraps interchaintest.DockerSetup so parallel tests create their networks one at a time.
// interchaintest lists the used subnets and then creates a random 172.x /24, so two parallel tests can
// pick the same subnet and one panics with "Pool overlaps with other one on this address space".
//
// The returned client asks Docker to publish only explicitly bound ports, so Docker does not
// pick a host port that interchaintest is about to bind for a node (see dockerports).
func DockerSetup(t *testing.T) (*client.Client, string) {
	dockerSetupMu.Lock()
	defer dockerSetupMu.Unlock()
	cli, network := interchaintest.DockerSetup(t)
	require.NoError(t, dockerports.ExplicitOnly(cli))
	return cli, network
}

// BuildXionChainWithSpec builds a Xion chain using a chain spec
func BuildXionChainWithSpec(t *testing.T, spec *interchaintest.ChainSpec) *cosmos.CosmosChain {
	client, network := DockerSetup(t)
	return BuildXionChainOnNetwork(t, spec, client, network)
}

// BuildXionChainOnNetwork builds a Xion chain on a Docker network the test
// already set up with DockerSetup, for tests that start their own containers
// (such as a JWKS server) on that network before the chain.
func BuildXionChainOnNetwork(t *testing.T, spec *interchaintest.ChainSpec, client *client.Client, network string) *cosmos.CosmosChain {
	ctx := t.Context()

	chains := interchaintest.CreateChainsWithChainSpecs(t, []*interchaintest.ChainSpec{spec})

	xion := chains[0].(*cosmos.CosmosChain)

	// Prep Interchain
	ic := interchaintest.NewInterchain().
		AddChain(xion)

	// Log location
	f, err := interchaintest.CreateLogFile(fmt.Sprintf("%d.json", time.Now().Unix()))
	require.NoError(t, err)

	// Reporter/logs
	rep := testreporter.NewReporter(f)
	eRep := rep.RelayerExecReporter(t)

	// Build Interchain
	require.NoError(t, ic.Build(ctx, eRep, interchaintest.InterchainBuildOptions{
		TestName:  t.Name(),
		Client:    client,
		NetworkID: network,
		// Use empty string to disable block database to avoid SQLite lock contention in parallel tests
		BlockDatabaseFile: "",

		SkipPathCreation: false,
	},
	),
	)
	return xion
}

// XionChainSpec returns a chain spec for Xion with configurable validators and full nodes
func XionLocalChainSpec(t *testing.T, numVals int, numFn int) *interchaintest.ChainSpec {
	imageTag, err := GetXionImage()
	if err != nil {
		t.Fatalf("Failed to get XION image: %v", err)
	}
	imageTagComponents := strings.Split(imageTag, ":")
	chainSpec := XionChainSpec(numVals, numFn)
	chainSpec.Version = imageTagComponents[1]
	chainSpec.ChainConfig.EncodingConfig = XionEncodingConfig(t)
	chainSpec.ChainConfig.Images = []ibc.DockerImage{
		{
			Repository: imageTagComponents[0],
			Version:    imageTagComponents[1],
			UIDGID:     "1000:1000",
		},
	}
	chainSpec.ChainConfig.ModifyGenesis = cosmos.ModifyGenesis(CurrentGenesisKVMods)
	chainSpec.ChainConfig.AdditionalStartArgs = []string{
		"--consensus.timeout_commit=1s",
	}
	// Enable indexer for testing
	chainSpec.ChainConfig.ConfigFileOverrides = map[string]any{
		"config/app.toml": testutil.Toml{
			"indexer": testutil.Toml{
				"enabled": true,
			},
		},
	}
	return chainSpec
}

func XionEncodingConfig(t *testing.T) *moduletestutil.TestEncodingConfig {
	// Get encoding config directly from the Xion app
	appEncoding := xionapp.MakeEncodingConfig(t)

	// Convert to TestEncodingConfig format
	return &moduletestutil.TestEncodingConfig{
		InterfaceRegistry: appEncoding.InterfaceRegistry,
		Codec:             appEncoding.Codec,
		TxConfig:          appEncoding.TxConfig,
		Amino:             appEncoding.Amino,
	}
}

// GetXionImage returns the xion docker image to use for tests.
// If XION_IMAGE env var is set, it returns that value.
// Otherwise, returns the latest released image from GHCR.
func GetXionImage() (string, error) {
	imageTag, found := os.LookupEnv("XION_IMAGE")
	if found {
		return imageTag, nil
	}
	// Default to latest release from GHCR
	// In CI, XION_IMAGE is set by GitHub Actions
	parts, err := GetLatestReleaseImageComponents()
	if err != nil {
		return "", err
	}
	return parts[0] + ":" + parts[1], nil
}

// GetXionImageTagComponents returns the repository and version components of the xion image.
func GetXionImageTagComponents() ([]string, error) {
	imageTag, err := GetXionImage()
	if err != nil {
		return []string{}, err
	}
	return strings.Split(imageTag, ":"), nil
}

// XionChainSpec returns a chain spec for Xion using manually built configuration
func XionChainSpec(numVals int, numFn int) *interchaintest.ChainSpec {
	chainSpec := &interchaintest.ChainSpec{
		Name:          "xion",
		NumValidators: &numVals,
		NumFullNodes:  &numFn,
		ChainConfig: ibc.ChainConfig{
			Type:           "cosmos",
			Name:           "xion",
			ChainID:        "xion-1",
			Bin:            "xiond",
			Bech32Prefix:   "xion",
			Denom:          "uxion",
			GasPrices:      "0.0uxion",
			GasAdjustment:  2.0,
			TrustingPeriod: "336h",
			NoHostMount:    false,
			Images: []ibc.DockerImage{
				{
					Repository: "ghcr.io/burnt-labs/xion/xion",
					Version:    "latest",
					UIDGID:     "1000:1000",
				},
			},
		},
	}
	return chainSpec
}

// OsmosisChainSpec returns a chain spec for Osmosis using manually built configuration
func OsmosisChainSpec(numVals int, numFn int) *interchaintest.ChainSpec {
	return &interchaintest.ChainSpec{
		Name:          "osmosis",
		NumValidators: &numVals,
		NumFullNodes:  &numFn,
		ChainConfig: ibc.ChainConfig{
			Type:           "cosmos",
			Name:           "osmosis",
			ChainID:        "localosmo-1",
			Bin:            "osmosisd",
			Bech32Prefix:   "osmo",
			Denom:          "uosmo",
			GasPrices:      "0.0025uosmo",
			GasAdjustment:  1.3,
			TrustingPeriod: "336h",
			NoHostMount:    false,
			Images: []ibc.DockerImage{
				{
					// heighliner moved from strangelove-ventures to amygdala-labs.
					// GitHub redirects the repository, but ghcr package namespaces
					// do not, so the old path started refusing anonymous pulls and
					// this chain's containers failed before any assertion ran.
					//
					// Pinned rather than "latest": the counterparty version is part
					// of what this test exercises, so it should move in a commit.
					Repository: "ghcr.io/amygdala-labs/heighliner/osmosis",
					Version:    "v29.0.1",
					UIDGID:     "1025:1025",
				},
			},
		},
	}
}
