package app

import (
	"strings"
	"testing"

	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"

	simtestutil "github.com/cosmos/cosmos-sdk/testutil/sims"

	"github.com/burnt-labs/xion/indexer"
	aa "github.com/burnt-labs/xion/x/abstractaccount"
	aatypes "github.com/burnt-labs/xion/x/abstractaccount/types"
	jwkfetcher "github.com/burnt-labs/xion/x/jwk/fetcher"
)

func TestCustomconfigTemplate(t *testing.T) {
	// Create a default wasm config
	wasmConfig := wasmtypes.DefaultNodeConfig()

	// Test the template generation
	template := CustomconfigTemplate(wasmConfig)

	// Verify template is not empty
	require.NotEmpty(t, template)

	// Verify it contains wasm configuration markers
	require.Contains(t, template, "wasm", "Template should contain wasm configuration")

	// Verify it's a valid template with expected sections
	require.True(t, strings.Contains(template, "[") && strings.Contains(template, "]"),
		"Template should contain TOML sections")
}

func TestDefaultConfig(t *testing.T) {
	// Call DefaultConfig
	template, configInterface := DefaultConfig()

	// Verify template is returned
	require.NotEmpty(t, template)
	require.NotNil(t, configInterface)

	// Type assert to CustomConfig
	customConfig, ok := configInterface.(CustomConfig)
	require.True(t, ok, "Config should be of type CustomConfig")

	// Verify MinGasPrices is set correctly
	require.Equal(t, "0uxion", customConfig.MinGasPrices)

	// Verify Wasm config is set
	require.NotNil(t, customConfig.Wasm)
	require.NotNil(t, customConfig.Wasm.SimulationGasLimit)
	require.Equal(t, uint64(50_000_00), *customConfig.Wasm.SimulationGasLimit)
	require.Equal(t, uint64(50_000_00), customConfig.Wasm.SmartQueryGasLimit)
	require.Equal(t, uint32(1024), customConfig.Wasm.MemoryCacheSize)

	// Verify Indexer config is set
	require.NotNil(t, customConfig.Indexer)
	expectedIndexerConfig := indexer.DefaultConfig()
	require.Equal(t, expectedIndexerConfig.Enabled, customConfig.Indexer.Enabled)

	// Verify template contains wasm configuration
	require.Contains(t, template, "wasm")

	// Verify the jwk fetcher section is written with its defaults
	require.Equal(t, jwkfetcher.DefaultConfig(), customConfig.JWKFetcher)
	require.Contains(t, template, "\n[jwk-fetcher]\n")
	require.Contains(t, template, jwkfetcher.DefaultConfigTemplate())
}

func TestCustomConfig(t *testing.T) {
	// Test that CustomConfig struct can be created
	config := CustomConfig{
		Indexer: indexer.Config{
			Enabled: true,
		},
	}

	require.True(t, config.Indexer.Enabled)
}

func TestAbstractAccountConfigSection(t *testing.T) {
	template := CustomconfigTemplate(wasmtypes.DefaultNodeConfig())
	require.Contains(t, template, "[abstractaccount]")
	require.Contains(t, template, `shadow-verify = "check"`)
	require.Contains(t, template, `shadow-record-dir = "data/abstractaccount-shadow"`)
	require.Contains(t, template, "shadow-record-max-bytes = 67108864")

	_, cfg := DefaultConfig()
	require.Equal(t, aa.DefaultShadowConfig(), cfg.(CustomConfig).AbstractAccount)

	// The rendered section reads back as the configuration it was made from.
	for _, want := range []aa.ShadowConfig{
		aa.DefaultShadowConfig(),
		{Mode: aa.ShadowCheckFinalize, RecordDir: "/var/lib/xion/shadow", RecordMaxBytes: 1024},
		{Mode: aa.ShadowOff, RecordDir: "", RecordMaxBytes: 0},
	} {
		v := viper.New()
		v.SetConfigType("toml")
		require.NoError(t, v.ReadConfig(strings.NewReader(AbstractAccountConfigTemplate(want))))
		got, err := ReadShadowConfig(v)
		require.NoError(t, err)
		require.Equal(t, want, got)
	}
}

func TestReadShadowConfig(t *testing.T) {
	got, err := ReadShadowConfig(simtestutil.AppOptionsMap{})
	require.NoError(t, err)
	require.Equal(t, aa.DefaultShadowConfig(), got, "absent keys keep the defaults")

	got, err = ReadShadowConfig(simtestutil.AppOptionsMap{
		FlagAbstractAccountShadowVerify:         " check+finalize ",
		FlagAbstractAccountShadowRecordDir:      "shadow",
		FlagAbstractAccountShadowRecordMaxBytes: "4096",
	})
	require.NoError(t, err)
	require.Equal(t, aa.ShadowConfig{Mode: aa.ShadowCheckFinalize, RecordDir: "shadow", RecordMaxBytes: 4096}, got)

	for name, opts := range map[string]simtestutil.AppOptionsMap{
		"unknown mode":       {FlagAbstractAccountShadowVerify: "finalize"},
		"empty mode":         {FlagAbstractAccountShadowVerify: ""},
		"negative size":      {FlagAbstractAccountShadowRecordMaxBytes: -1},
		"malformed size":     {FlagAbstractAccountShadowRecordMaxBytes: "lots"},
		"malformed mode":     {FlagAbstractAccountShadowVerify: []int{1}},
		"malformed location": {FlagAbstractAccountShadowRecordDir: []int{1}},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := ReadShadowConfig(opts)
			require.Error(t, err)
		})
	}
	_, err = ReadShadowConfig(simtestutil.AppOptionsMap{FlagAbstractAccountShadowVerify: "finalize"})
	require.ErrorIs(t, err, aatypes.ErrNativeVerifierConfig)
}
