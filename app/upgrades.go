package app

import (
	"context"
	"fmt"

	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"
	cmttypes "github.com/cometbft/cometbft/types"

	"github.com/cosmos/cosmos-sdk/baseapp"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdktypes "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/module"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	upgradetypes "github.com/cosmos/cosmos-sdk/x/upgrade/types"

	aatypes "github.com/burnt-labs/xion/x/abstractaccount/types"
)

const UpgradeName = "v37"

// The legacy x/params store, read by the globalfee 2->3 and jwk 3->4
// migrations. Both networks ran them in v32; removing the store takes a store
// deletion in an upgrade plus dropping it from the jwk and globalfee wiring.
const legacyParamsStoreKey = "params"

func (app *WasmApp) RegisterUpgradeHandlers() {
	upgradeInfo, err := app.UpgradeKeeper.ReadUpgradeInfoFromDisk()
	if err != nil {
		panic(fmt.Sprintf("failed to read upgrade info from disk %s", err))
	}

	// Set UpgradeHandler to NextUpgradeHandler
	app.Logger().Info("setting upgrade handler", "name", UpgradeName)
	app.UpgradeKeeper.SetUpgradeHandler(UpgradeName, app.NextUpgradeHandler)

	// Set if we see the correct upgrade name on startup
	if upgradeInfo.Name == UpgradeName && !app.UpgradeKeeper.IsSkipHeight(upgradeInfo.Height) {
		app.Logger().Info("upgrade info", "name", upgradeInfo.Name, "height", upgradeInfo.Height)
		app.SetStoreLoader(app.NextStoreLoader(upgradeInfo))
	}
}

// NextStoreLoader is the store loader that is called during the upgrade process.
func (app *WasmApp) NextStoreLoader(upgradeInfo upgradetypes.Plan) (storeLoader baseapp.StoreLoader) {
	storeUpgrades := nextStoreUpgrades()
	if len(storeUpgrades.Added) != 0 {
		app.Logger().Info("upgrade", upgradeInfo.Name, "will add stores", storeUpgrades.Added)
	}
	if len(storeUpgrades.Renamed) != 0 {
		app.Logger().Info("upgrade", upgradeInfo.Name, "will rename stores", storeUpgrades.Renamed)
	}
	if len(storeUpgrades.Deleted) != 0 {
		app.Logger().Info("upgrade", upgradeInfo.Name, "will delete stores", storeUpgrades.Deleted)
	}
	storeLoader = upgradetypes.UpgradeStoreLoader(upgradeInfo.Height, &storeUpgrades)
	return storeLoader
}

// nextStoreUpgrades lists the stores the upgrade adds, renames, or deletes. v37
// changes none; v32 already deleted the retired module stores.
func nextStoreUpgrades() storetypes.StoreUpgrades {
	return storetypes.StoreUpgrades{
		Added:   []string{},
		Renamed: []storetypes.StoreRename{},
		Deleted: []string{},
	}
}

// getExistingStoreNames returns a map of store names that already exist in the database.
func (app *WasmApp) getExistingStoreNames() map[string]bool {
	existingStores := make(map[string]bool)

	cms := app.CommitMultiStore()
	latestVersion := cms.LatestVersion()
	if latestVersion == 0 {
		return existingStores
	}

	if rootStore, ok := cms.(interface {
		GetCommitInfo(ver int64) (*storetypes.CommitInfo, error)
	}); ok {
		commitInfo, err := rootStore.GetCommitInfo(latestVersion)
		if err != nil {
			app.Logger().Error("failed to get commit info", "version", latestVersion, "error", err)
			return existingStores
		}
		for _, storeInfo := range commitInfo.GetStoreInfos() {
			existingStores[storeInfo.Name] = true
		}
	}

	return existingStores
}

// NextUpgradeHandler is the upgrade handler that is called during the upgrade process.
func (app *WasmApp) NextUpgradeHandler(ctx context.Context, plan upgradetypes.Plan, fromVM module.VersionMap) (vm module.VersionMap, err error) {
	sdkCtx := sdktypes.UnwrapSDKContext(ctx)
	sdkCtx.Logger().Info("running module migrations", "name", plan.Name)

	// Drop the empty ContractInfo extensions the v25 fixer wrote, which break
	// genesis export and the contract-info query for those contracts.
	cleared := app.clearEmptyContractExtensions(sdkCtx)
	sdkCtx.Logger().Info("cleared empty wasm contract extensions", "contracts", cleared)

	// Initialize module if not already initialized
	// if !app.isModuleInitialized(ctx, app.<module>Keeper.Params) {
	// 	sdkCtx.Logger().Info("initializing <module> module")
	// 	<module>Genesis := <module>types.DefaultGenesisState()
	// 	app.<module>Keeper.InitGenesis(sdkCtx, <module>Genesis)
	// }

	// Run the migrations for all modules
	migrations, err := app.ModuleManager.RunMigrations(ctx, app.Configurator(), fromVM)
	if err != nil {
		panic(fmt.Sprintf("failed to run migrations: %s", err))
	}

	if err := app.enableVoteExtensions(sdkCtx); err != nil {
		return nil, err
	}
	app.setVeronaDenomMetadata(sdkCtx)

	// Index the authenticators of every existing abstract account, a batch at
	// the end of each block. A chain that ran v36 has already started this
	// sweep: a finished one stays finished, and a running one goes on from its
	// cursor.
	if app.AbstractAccountKeeper.GetAuthenticatorIndexState(sdkCtx).Status == aatypes.AuthenticatorIndexState_STATUS_UNSPECIFIED {
		app.AbstractAccountKeeper.StartAuthenticatorIndexBackfill(sdkCtx)
	}

	sdkCtx.Logger().Info("upgrade complete", "name", plan.Name)
	return migrations, err
}

// enableVoteExtensions turns vote extensions on from the block after the
// upgrade, which x/jwk's trusted-issuer tracking needs. A chain that already
// has an enable height keeps it. CometBFT never lets vote extensions be
// turned off again, so the new height is checked with CometBFT's own update
// rule before it is stored.
func (app *WasmApp) enableVoteExtensions(ctx sdktypes.Context) error {
	params, err := app.ConsensusParamsKeeper.ParamsStore.Get(ctx)
	if err != nil {
		return fmt.Errorf("failed to read consensus params: %w", err)
	}

	var current int64
	if params.Abci != nil {
		current = params.Abci.VoteExtensionsEnableHeight
	}
	if current != 0 {
		ctx.Logger().Info("vote extensions already scheduled", "enable_height", current)
		return nil
	}

	enableHeight := ctx.BlockHeight() + 1
	params.Abci = &cmtproto.ABCIParams{VoteExtensionsEnableHeight: enableHeight}
	old := cmttypes.ConsensusParams{ABCI: cmttypes.ABCIParams{VoteExtensionsEnableHeight: current}}
	if err := old.ValidateUpdate(&params, ctx.BlockHeight()); err != nil {
		return fmt.Errorf("failed to enable vote extensions: %w", err)
	}
	if err := app.ConsensusParamsKeeper.ParamsStore.Set(ctx, params); err != nil {
		return fmt.Errorf("failed to store consensus params: %w", err)
	}

	ctx.Logger().Info("vote extensions enabled", "enable_height", enableHeight)
	return nil
}

// setVeronaDenomMetadata names the native token Verona in its bank metadata, the
// record wallets and explorers read the name, symbol and display unit from. The
// denom itself stays uxion, so balances, supply, staking and fees don't change.
func (app *WasmApp) setVeronaDenomMetadata(ctx sdktypes.Context) {
	app.BankKeeper.SetDenomMetaData(ctx, veronaDenomMetadata())
	ctx.Logger().Info("set Verona denom metadata", "denom", "uxion")
}

// veronaDenomMetadata is the whole record rather than a patch of the stored
// one, so the result doesn't depend on what a chain held before. The uxion and
// mxion units are the ones both networks have had since v31. XION stays an
// alias of the display unit.
func veronaDenomMetadata() banktypes.Metadata {
	return banktypes.Metadata{
		Description: "The native token of the Verona network.",
		Base:        "uxion",
		Display:     "VERONA",
		Name:        "Verona",
		Symbol:      "VERONA",
		DenomUnits: []*banktypes.DenomUnit{
			{Denom: "uxion", Exponent: 0, Aliases: []string{"microxion", "uverona", "microverona"}},
			{Denom: "mxion", Exponent: 3, Aliases: []string{"millixion", "mverona", "milliverona"}},
			{Denom: "VERONA", Exponent: 6, Aliases: []string{"XION", "xion", "verona"}},
		},
	}
}

// isModuleInitialized checks if a module has been initialized by checking if its params exist.
func (app *WasmApp) isModuleInitialized(ctx context.Context, params interface {
	Has(context.Context) (bool, error)
},
) bool {
	has, err := params.Has(ctx)
	if err != nil {
		// If there's an error checking, assume not initialized
		return false
	}
	return has
}
