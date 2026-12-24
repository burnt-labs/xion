package app

import (
	"fmt"
	"strings"

	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"
	"github.com/spf13/cast"

	serverconfig "github.com/cosmos/cosmos-sdk/server/config"
	servertypes "github.com/cosmos/cosmos-sdk/server/types"

	"github.com/burnt-labs/xion/indexer"
	aa "github.com/burnt-labs/xion/x/abstractaccount"
	jwkfetcher "github.com/burnt-labs/xion/x/jwk/fetcher"
)

// app.toml keys of the [abstractaccount] section.
const (
	FlagAbstractAccountShadowVerify         = "abstractaccount.shadow-verify"
	FlagAbstractAccountShadowRecordDir      = "abstractaccount.shadow-record-dir"
	FlagAbstractAccountShadowRecordMaxBytes = "abstractaccount.shadow-record-max-bytes"
)

// CustomConfig defines a custom app.toml configuration file
// that contains default wasm configuration, indexer configuration,
// abstract-account shadow verification and the x/jwk JWKS fetcher configuration
type CustomConfig struct {
	serverconfig.Config
	Wasm            wasmtypes.NodeConfig `mapstructure:"wasm" json:"wasm"`
	Indexer         indexer.Config       `mapstructure:"config" json:"config"`
	AbstractAccount aa.ShadowConfig      `mapstructure:"abstractaccount" json:"abstractaccount"`
	JWKFetcher      jwkfetcher.Config    `mapstructure:"jwk-fetcher" json:"jwk-fetcher"`
}

func CustomconfigTemplate(config wasmtypes.NodeConfig) string {
	return serverconfig.DefaultConfigTemplate + wasmtypes.ConfigTemplate(config) + indexer.DefaultConfigTemplate() +
		AbstractAccountConfigTemplate(aa.DefaultShadowConfig()) +
		jwkfetcher.DefaultConfigTemplate()
}

// AbstractAccountConfigTemplate returns the [abstractaccount] section of
// app.toml for c.
func AbstractAccountConfigTemplate(c aa.ShadowConfig) string {
	return fmt.Sprintf(`
[abstractaccount]
# Re-verify smart-account transactions natively and compare with the account contract.
# Never changes a transaction result. "check" (default): mempool checks only;
# "check+finalize": also during block execution (monitoring nodes, not validators); "off".
shadow-verify = %q
shadow-record-dir = %q
shadow-record-max-bytes = %d
`, string(c.Mode), c.RecordDir, c.RecordMaxBytes)
}

// ReadShadowConfig reads the [abstractaccount] section from the app options.
// Absent keys keep aa.DefaultShadowConfig's values; an unknown mode or a
// malformed value is an error.
func ReadShadowConfig(opts servertypes.AppOptions) (aa.ShadowConfig, error) {
	cfg := aa.DefaultShadowConfig()
	if v := opts.Get(FlagAbstractAccountShadowVerify); v != nil {
		mode, err := cast.ToStringE(v)
		if err != nil {
			return cfg, fmt.Errorf("%s: %w", FlagAbstractAccountShadowVerify, err)
		}
		cfg.Mode = aa.ShadowMode(strings.TrimSpace(mode))
	}
	if v := opts.Get(FlagAbstractAccountShadowRecordDir); v != nil {
		dir, err := cast.ToStringE(v)
		if err != nil {
			return cfg, fmt.Errorf("%s: %w", FlagAbstractAccountShadowRecordDir, err)
		}
		cfg.RecordDir = dir
	}
	if v := opts.Get(FlagAbstractAccountShadowRecordMaxBytes); v != nil {
		n, err := cast.ToInt64E(v)
		if err != nil {
			return cfg, fmt.Errorf("%s: %w", FlagAbstractAccountShadowRecordMaxBytes, err)
		}
		cfg.RecordMaxBytes = n
	}
	return cfg, cfg.Validate()
}

func DefaultConfig() (string, any) {
	// Default SDK config params
	serverConfig := serverconfig.DefaultConfig()
	serverConfig.MinGasPrices = "0uxion"

	// Default x/wasm configuration
	wasmConfig := wasmtypes.DefaultNodeConfig()
	simulationLimit := uint64(50_000_00)
	wasmConfig.SimulationGasLimit = &simulationLimit // 50M Gas
	wasmConfig.SmartQueryGasLimit = 50_000_00        // 50M Gas
	wasmConfig.MemoryCacheSize = 1024                // 1GB memory caache

	// Default Indexer Params
	indexerConfig := indexer.DefaultConfig()
	customConfig := CustomConfig{
		Config:          *serverConfig,
		Wasm:            wasmConfig,
		Indexer:         indexerConfig,
		AbstractAccount: aa.DefaultShadowConfig(),
		JWKFetcher:      jwkfetcher.DefaultConfig(),
	}

	return CustomconfigTemplate(wasmConfig), customConfig
}
