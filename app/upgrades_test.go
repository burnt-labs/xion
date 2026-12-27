package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"
	"github.com/stretchr/testify/require"

	abci "github.com/cometbft/cometbft/abci/types"
	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"
	cmttypes "github.com/cometbft/cometbft/types"

	dbm "github.com/cosmos/cosmos-db"

	"cosmossdk.io/log/v2"
	sdkmath "cosmossdk.io/math"

	"github.com/cosmos/cosmos-sdk/client/flags"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	"github.com/cosmos/cosmos-sdk/server"
	"github.com/cosmos/cosmos-sdk/store/v2/prefix"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	"github.com/cosmos/cosmos-sdk/testutil/mock"
	simtestutil "github.com/cosmos/cosmos-sdk/testutil/sims"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	minttypes "github.com/cosmos/cosmos-sdk/x/mint/types"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"
	upgradetypes "github.com/cosmos/cosmos-sdk/x/upgrade/types"

	"github.com/burnt-labs/xion/x/abstractaccount/authenticator"
	aakeeper "github.com/burnt-labs/xion/x/abstractaccount/keeper"
	aatypes "github.com/burnt-labs/xion/x/abstractaccount/types"
	globalfeetypes "github.com/burnt-labs/xion/x/globalfee/types"
	jwktypes "github.com/burnt-labs/xion/x/jwk/types"
)

// panicMessage runs fn and returns the message of the panic it raised, failing
// the test when fn returns normally.
func panicMessage(t *testing.T, fn func()) string {
	t.Helper()
	var message string
	func() {
		defer func() {
			recovered := recover()
			require.NotNil(t, recovered, "expected a panic")
			message = fmt.Sprint(recovered)
		}()
		fn()
	}()
	return message
}

func writeUpgradeInfo(t *testing.T, home, contents string) {
	t.Helper()
	dataDir := filepath.Join(home, "data")
	require.NoError(t, os.MkdirAll(dataDir, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(dataDir, upgradetypes.UpgradeInfoFilename), []byte(contents), 0o600))
}

// The upgrade info file is read while the app is being built, which is the
// only time a store loader can still be installed.
func TestRegisterUpgradeHandlersUpgradeInfoOnDisk(t *testing.T) {
	pendingUpgrade := fmt.Sprintf(`{"name":%q,"height":100}`, UpgradeName)

	t.Run("unreadable upgrade info aborts startup", func(t *testing.T) {
		home := t.TempDir()
		writeUpgradeInfo(t, home, "{not json")

		message := panicMessage(t, func() {
			NewWasmApp(log.NewNopLogger(), dbm.NewMemDB(), true, simtestutil.AppOptionsMap{flags.FlagHome: home}, nil)
		})
		require.Contains(t, message, "failed to read upgrade info from disk")
	})

	t.Run("pending upgrade installs the store loader", func(t *testing.T) {
		home := t.TempDir()
		writeUpgradeInfo(t, home, pendingUpgrade)

		gapp := NewWasmApp(log.NewNopLogger(), dbm.NewMemDB(), true, simtestutil.AppOptionsMap{flags.FlagHome: home}, nil)
		require.True(t, gapp.UpgradeKeeper.HasHandler(UpgradeName))
		require.False(t, gapp.UpgradeKeeper.IsSkipHeight(100))
	})

	t.Run("skipped height leaves the default store loader", func(t *testing.T) {
		home := t.TempDir()
		writeUpgradeInfo(t, home, pendingUpgrade)
		opts := simtestutil.AppOptionsMap{
			flags.FlagHome:                home,
			server.FlagUnsafeSkipUpgrades: []int{100},
		}

		gapp := NewWasmApp(log.NewNopLogger(), dbm.NewMemDB(), true, opts, nil)
		require.True(t, gapp.UpgradeKeeper.HasHandler(UpgradeName))
		require.True(t, gapp.UpgradeKeeper.IsSkipHeight(100))
	})
}

func TestNextUpgradeHandlerMigrationFailure(t *testing.T) {
	gapp := Setup(t)
	ctx := gapp.NewContext(false)

	// Module versions start at 1; a zero version has no migration to run and
	// the handler must not pretend the upgrade succeeded.
	fromVM := gapp.ModuleManager.GetVersionMap()
	fromVM[banktypes.ModuleName] = 0

	message := panicMessage(t, func() {
		_, _ = gapp.NextUpgradeHandler(ctx, upgradetypes.Plan{Name: UpgradeName, Height: 100}, fromVM)
	})
	require.Contains(t, message, "failed to run migrations")
}

type unavailableParams struct{}

func (unavailableParams) Has(context.Context) (bool, error) {
	return true, errors.New("params store unavailable")
}

func TestIsModuleInitializedTreatsLookupFailureAsUninitialized(t *testing.T) {
	require.False(t, new(WasmApp).isModuleInitialized(context.Background(), unavailableParams{}))
}

// setVoteExtensionsEnableHeight stores consensus params whose ABCI section is
// abci (nil leaves it unset, as on mainnet before v37).
func setVoteExtensionsEnableHeight(t *testing.T, gapp *WasmApp, ctx sdk.Context, abci *cmtproto.ABCIParams) {
	t.Helper()
	params, err := gapp.ConsensusParamsKeeper.ParamsStore.Get(ctx)
	require.NoError(t, err)
	params.Abci = abci
	require.NoError(t, gapp.ConsensusParamsKeeper.ParamsStore.Set(ctx, params))
}

func voteExtensionsEnableHeight(t *testing.T, gapp *WasmApp, ctx sdk.Context) int64 {
	t.Helper()
	params, err := gapp.ConsensusParamsKeeper.ParamsStore.Get(ctx)
	require.NoError(t, err)
	require.NotNil(t, params.Abci, "consensus params carry no ABCI section")
	return params.Abci.VoteExtensionsEnableHeight
}

// rawStorePrefix returns every key/value under pfx, in store order.
func rawStorePrefix(store storetypes.KVStore, pfx []byte) [][2][]byte {
	it := storetypes.KVStorePrefixIterator(store, pfx)
	defer it.Close()
	var out [][2][]byte
	for ; it.Valid(); it.Next() {
		out = append(out, [2][]byte{append([]byte{}, it.Key()...), append([]byte{}, it.Value()...)})
	}
	return out
}

func TestEnableVoteExtensions(t *testing.T) {
	for _, tc := range []struct {
		name string
		abci *cmtproto.ABCIParams
		want int64
	}{
		{name: "unset enables from the next block", abci: nil, want: 101},
		{name: "zero enables from the next block", abci: &cmtproto.ABCIParams{VoteExtensionsEnableHeight: 0}, want: 101},
		{name: "an existing height is kept", abci: &cmtproto.ABCIParams{VoteExtensionsEnableHeight: 50}, want: 50},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gapp := Setup(t)
			ctx := gapp.NewContext(false).WithBlockHeight(100)
			setVoteExtensionsEnableHeight(t, gapp, ctx, tc.abci)

			require.NoError(t, gapp.enableVoteExtensions(ctx))
			require.Equal(t, tc.want, voteExtensionsEnableHeight(t, gapp, ctx))
		})
	}
}

// The v37 handler migrates x/jwk 5 -> 6 without rewriting any audience and
// turns vote extensions on from the block after the upgrade.
func TestNextUpgradeHandlerJWKAndVoteExtensions(t *testing.T) {
	gapp := Setup(t)
	ctx := gapp.NewContext(false).WithBlockHeight(100)
	setVoteExtensionsEnableHeight(t, gapp, ctx, nil)

	admin := sdk.AccAddress(bytes.Repeat([]byte{7}, 20)).String()
	gapp.JwkKeeper.SetAudience(ctx, jwktypes.Audience{Aud: "upgrade-aud-a", Key: `{"kty":"RSA","n":"AQAB","e":"AQAB"}`, Admin: admin})
	gapp.JwkKeeper.SetAudience(ctx, jwktypes.Audience{Aud: "upgrade-aud-b", Key: `{"kty":"OKP","crv":"Ed25519","x":"AA"}`, Admin: admin})
	store := ctx.KVStore(gapp.GetKey(jwktypes.StoreKey))
	// Params as a v36 chain stores them: no tracking fields yet.
	store.Set(jwktypes.ParamsKey, gapp.AppCodec().MustMarshal(&jwktypes.Params{TimeOffset: 7, DeploymentGas: 9}))
	before := rawStorePrefix(store, []byte(jwktypes.AudienceKeyPrefix))
	require.Len(t, before, 2)

	fromVM := gapp.ModuleManager.GetVersionMap()
	fromVM[jwktypes.ModuleName] = 5

	vm, err := gapp.NextUpgradeHandler(ctx, upgradetypes.Plan{Name: UpgradeName, Height: 100}, fromVM)
	require.NoError(t, err)
	require.Equal(t, uint64(6), vm[jwktypes.ModuleName])
	require.Equal(t, before, rawStorePrefix(store, []byte(jwktypes.AudienceKeyPrefix)), "audiences must be byte-identical after the upgrade")
	require.Equal(t, int64(101), voteExtensionsEnableHeight(t, gapp, ctx))

	params := gapp.JwkKeeper.GetParams(ctx)
	require.Equal(t, uint64(7), params.TimeOffset)
	require.Equal(t, uint64(9), params.DeploymentGas)
	require.Equal(t, jwktypes.DefaultParams().JwksKeyGracePeriodSeconds, params.JwksKeyGracePeriodSeconds)
	require.Equal(t, jwktypes.DefaultParams().MaxKeysPerIssuer, params.MaxKeysPerIssuer)
	require.Equal(t, jwktypes.DefaultParams().ObservationRecordInterval, params.ObservationRecordInterval)
	require.Empty(t, gapp.JwkKeeper.GetAllTrustedIssuers(ctx), "the upgrade adds no trusted issuer")
}

// The state the v37 handler leaves behind survives an export and a fresh
// InitChain from that export: the vote-extension enable height, every audience
// with its key and admin, the migrated jwk params, no trusted issuer, and the
// Verona token metadata. This covers ExportAppStateAndValidators only: the
// SDK's export command leaves the ABCI section, and so the enable height, out
// of the genesis file it writes.
func TestNextUpgradeHandlerExportImportRoundTrip(t *testing.T) {
	pubKey, err := mock.NewPV().GetPubKey()
	require.NoError(t, err)
	valSet := cmttypes.NewValidatorSet([]*cmttypes.Validator{cmttypes.NewValidator(pubKey, 1)})

	delegatorKey := secp256k1.GenPrivKey()
	delegator := authtypes.NewBaseAccount(delegatorKey.PubKey().Address().Bytes(), delegatorKey.PubKey(), 0, 0)
	balance := banktypes.Balance{
		Address: delegator.GetAddress().String(),
		Coins:   sdk.NewCoins(sdk.NewCoin(sdk.DefaultBondDenom, sdkmath.NewInt(100000000000000))),
	}
	const chainID = "testing"
	gapp := SetupWithGenesisValSet(t, valSet, []authtypes.GenesisAccount{delegator}, chainID, nil, balance)
	_, err = gapp.Commit()
	require.NoError(t, err)

	// Run the upgrade in the check state, which is the state the export reads.
	ctx := gapp.NewContext(true).WithBlockHeight(100)
	setVoteExtensionsEnableHeight(t, gapp, ctx, nil)

	admin := sdk.AccAddress(bytes.Repeat([]byte{7}, 20)).String()
	audiences := []jwktypes.Audience{
		{Aud: "upgrade-aud-a", Key: `{"kty":"RSA","n":"AQAB","e":"AQAB"}`, Admin: admin},
		{Aud: "upgrade-aud-b", Key: `{"kty":"OKP","crv":"Ed25519","x":"AA"}`, Admin: admin},
	}
	for _, aud := range audiences {
		gapp.JwkKeeper.SetAudience(ctx, aud)
	}
	store := ctx.KVStore(gapp.GetKey(jwktypes.StoreKey))
	store.Set(jwktypes.ParamsKey, gapp.AppCodec().MustMarshal(&jwktypes.Params{TimeOffset: 7, DeploymentGas: 9}))

	fromVM := gapp.ModuleManager.GetVersionMap()
	fromVM[jwktypes.ModuleName] = 5
	_, err = gapp.NextUpgradeHandler(ctx, upgradetypes.Plan{Name: UpgradeName, Height: 100}, fromVM)
	require.NoError(t, err)
	require.Equal(t, int64(101), voteExtensionsEnableHeight(t, gapp, ctx))

	exported, err := gapp.ExportAppStateAndValidators(false, nil, nil)
	require.NoError(t, err)
	require.NotNil(t, exported.ConsensusParams.Abci, "exported consensus params carry no ABCI section")
	require.Equal(t, int64(101), exported.ConsensusParams.Abci.VoteExtensionsEnableHeight)

	validators := make([]abci.ValidatorUpdate, len(exported.Validators))
	for i, v := range exported.Validators {
		validators[i] = cmttypes.TM2PB.NewValidatorUpdate(v.PubKey, v.Power)
	}
	newApp, _ := setup(t, chainID, false, 5)
	_, err = newApp.InitChain(&abci.RequestInitChain{
		ChainId:         chainID,
		Validators:      validators,
		ConsensusParams: &exported.ConsensusParams,
		InitialHeight:   exported.Height + 1,
		AppStateBytes:   exported.AppState,
	})
	require.NoError(t, err)

	newCtx := newApp.NewContext(false)
	require.Equal(t, int64(101), voteExtensionsEnableHeight(t, newApp, newCtx))
	for _, want := range audiences {
		got, found := newApp.JwkKeeper.GetAudience(newCtx, want.Aud)
		require.True(t, found, "audience %s missing after import", want.Aud)
		require.Equal(t, want.Key, got.Key)
		require.Equal(t, want.Admin, got.Admin)
		require.Empty(t, got.IssuerId)
	}
	require.Len(t, newApp.JwkKeeper.GetAllAudience(newCtx), len(audiences))

	params := newApp.JwkKeeper.GetParams(newCtx)
	require.Equal(t, uint64(7), params.TimeOffset)
	require.Equal(t, uint64(9), params.DeploymentGas)
	require.Equal(t, jwktypes.DefaultParams().JwksKeyGracePeriodSeconds, params.JwksKeyGracePeriodSeconds)
	require.Equal(t, jwktypes.DefaultParams().MaxKeysPerIssuer, params.MaxKeysPerIssuer)
	require.Equal(t, jwktypes.DefaultParams().ObservationRecordInterval, params.ObservationRecordInterval)
	require.Empty(t, newApp.JwkKeeper.GetAllTrustedIssuers(newCtx), "the upgrade adds no trusted issuer")

	metadata, found := newApp.BankKeeper.GetDenomMetaData(newCtx, "uxion")
	require.True(t, found, "uxion metadata missing after import")
	require.Equal(t, veronaDenomMetadata(), metadata)
}

// liveUxionMetadata reads a network's uxion metadata as its REST endpoint
// (/cosmos/bank/v1beta1/denoms_metadata/uxion) returned it before v37.
func liveUxionMetadata(t *testing.T, gapp *WasmApp, chainID string) banktypes.Metadata {
	t.Helper()
	bz, err := os.ReadFile(filepath.Join("testdata", "uxion_metadata_"+chainID+".json"))
	require.NoError(t, err)
	var res banktypes.QueryDenomMetadataResponse
	require.NoError(t, gapp.AppCodec().UnmarshalJSON(bz, &res))
	require.Equal(t, "uxion", res.Metadata.Base)
	require.Equal(t, "XION", res.Metadata.Display)
	return res.Metadata
}

// The v37 handler renames the native token to Verona on both networks, writes
// the same record on a chain that has none, and changes nothing else in the
// bank, staking and globalfee stores.
func TestNextUpgradeHandlerVeronaDenomMetadata(t *testing.T) {
	want := banktypes.Metadata{
		Description: "The native token of the Verona network.",
		DenomUnits: []*banktypes.DenomUnit{
			{Denom: "uxion", Exponent: 0, Aliases: []string{"microxion", "uverona", "microverona"}},
			{Denom: "mxion", Exponent: 3, Aliases: []string{"millixion", "mverona", "milliverona"}},
			{Denom: "VERONA", Exponent: 6, Aliases: []string{"XION", "xion", "verona"}},
		},
		Base:    "uxion",
		Display: "VERONA",
		Name:    "Verona",
		Symbol:  "VERONA",
	}

	for _, tc := range []struct {
		name    string
		chainID string
		live    bool
	}{
		{name: "mainnet metadata", chainID: "xion-mainnet-1", live: true},
		{name: "testnet metadata", chainID: "xion-testnet-2", live: true},
		{name: "no metadata", chainID: "xion-local-1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gapp := Setup(t)
			ctx := gapp.NewContext(false).WithChainID(tc.chainID).WithBlockHeight(100)

			holder := sdk.AccAddress(bytes.Repeat([]byte{9}, 20))
			coins := sdk.NewCoins(sdk.NewInt64Coin("uxion", 123456789))
			require.NoError(t, gapp.BankKeeper.MintCoins(ctx, minttypes.ModuleName, coins))
			require.NoError(t, gapp.BankKeeper.SendCoinsFromModuleToAccount(ctx, minttypes.ModuleName, holder, coins))

			stakingParams, err := gapp.StakingKeeper.GetParams(ctx)
			require.NoError(t, err)
			stakingParams.BondDenom = "uxion"
			require.NoError(t, gapp.StakingKeeper.SetParams(ctx, stakingParams))

			other := banktypes.Metadata{
				DenomUnits: []*banktypes.DenomUnit{{Denom: "factory/other"}},
				Base:       "factory/other", Display: "factory/other", Name: "other", Symbol: "OTHER",
			}
			gapp.BankKeeper.SetDenomMetaData(ctx, other)
			if tc.live {
				before := liveUxionMetadata(t, gapp, tc.chainID)
				require.NoError(t, before.Validate())
				require.Equal(t, before.DenomUnits[:2], want.DenomUnits[:2], "the uxion and mxion units must not change")
				gapp.BankKeeper.SetDenomMetaData(ctx, before)
			} else {
				require.False(t, gapp.BankKeeper.HasDenomMetaData(ctx, "uxion"))
			}

			// Every key of the three stores, except the uxion metadata record.
			metadataKey := append(append([]byte{}, banktypes.DenomMetadataPrefix...), "uxion"...)
			snapshot := func() map[string][][2][]byte {
				out := make(map[string][][2][]byte)
				for _, name := range []string{banktypes.StoreKey, stakingtypes.StoreKey, globalfeetypes.StoreKey} {
					for _, kv := range rawStorePrefix(ctx.KVStore(gapp.GetKey(name)), nil) {
						if name == banktypes.StoreKey && bytes.Equal(kv[0], metadataKey) {
							continue
						}
						out[name] = append(out[name], kv)
					}
					require.NotEmpty(t, out[name], "%s store is empty", name)
				}
				return out
			}
			stateBefore := snapshot()
			supplyBefore := gapp.BankKeeper.GetSupply(ctx, "uxion")

			runHandler := func() banktypes.Metadata {
				_, err := gapp.NextUpgradeHandler(ctx, upgradetypes.Plan{Name: UpgradeName, Height: 100}, gapp.ModuleManager.GetVersionMap())
				require.NoError(t, err)
				got, found := gapp.BankKeeper.GetDenomMetaData(ctx, "uxion")
				require.True(t, found)
				return got
			}

			got := runHandler()
			require.NoError(t, got.Validate())
			require.Equal(t, want, got)
			rawMetadata := ctx.KVStore(gapp.GetKey(banktypes.StoreKey)).Get(metadataKey)
			require.NotEmpty(t, rawMetadata, "the metadata key excluded from the snapshot must be the real one")

			require.Equal(t, stateBefore, snapshot(), "only the uxion metadata record may change")
			require.Equal(t, coins, gapp.BankKeeper.GetAllBalances(ctx, holder))
			require.Equal(t, supplyBefore, gapp.BankKeeper.GetSupply(ctx, "uxion"))
			bondDenom, err := gapp.StakingKeeper.BondDenom(ctx)
			require.NoError(t, err)
			require.Equal(t, "uxion", bondDenom)

			require.Equal(t, want, runHandler(), "a second run must change nothing")
			require.Equal(t, rawMetadata, ctx.KVStore(gapp.GetKey(banktypes.StoreKey)).Get(metadataKey))
			require.Equal(t, stateBefore, snapshot())
		})
	}
}

// TestNextUpgradeHandlerStartsTheAuthenticatorIndexSweep runs the upgrade on
// a chain whose abstract accounts predate the authenticator index: the
// handler starts the sweep at the upgrade height, and the module's end
// blocks then index every existing account.
func TestNextUpgradeHandlerStartsTheAuthenticatorIndexSweep(t *testing.T) {
	gapp := Setup(t)
	const upgradeHeight = 100
	ctx := gapp.NewContext(false).WithBlockHeight(upgradeHeight)

	raw := `{"Jwt":{"aud":"upgrade","sub":"existing"}}`
	account := RandomAccAddress()
	base := gapp.AccountKeeper.NewAccount(ctx, authtypes.NewBaseAccountWithAddress(account))
	gapp.AccountKeeper.SetAccount(ctx, aatypes.NewAbstractAccountFromAccount(base))
	prefix.NewStore(ctx.KVStore(gapp.GetKey(wasmtypes.StoreKey)), wasmtypes.GetContractStorePrefix(account)).
		Set(aakeeper.ContractAuthenticatorKey(2), []byte(raw))
	// A chain before this release has no index state.
	ctx.KVStore(gapp.GetKey(aatypes.StoreKey)).Delete(aatypes.KeyAuthenticatorIndexState)

	_, err := gapp.NextUpgradeHandler(ctx, upgradetypes.Plan{Name: UpgradeName, Height: upgradeHeight}, gapp.ModuleManager.GetVersionMap())
	require.NoError(t, err)

	k := gapp.AbstractAccountKeeper
	state := k.GetAuthenticatorIndexState(ctx)
	require.Equal(t, aatypes.AuthenticatorIndexState_STATUS_RUNNING, state.Status)
	require.Empty(t, state.Cursor)
	require.Zero(t, state.Visited)
	require.Equal(t, int64(upgradeHeight), state.StartedHeight)

	ref, err := authenticator.LookupRefKey([]byte(raw))
	require.NoError(t, err)
	require.False(t, k.HasAuthenticatorIndexEntry(ctx, ref, account, 2))

	_, err = gapp.ModuleManager.EndBlock(ctx)
	require.NoError(t, err)
	require.Equal(t, aatypes.AuthenticatorIndexState_STATUS_COMPLETE, k.GetAuthenticatorIndexState(ctx).Status)
	require.True(t, k.HasAuthenticatorIndexEntry(ctx, ref, account, 2))
}

// TestNextUpgradeHandlerKeepsAStartedAuthenticatorIndexSweep runs the upgrade
// on a chain where v36 has started the sweep. A running sweep goes on from its
// cursor and visits no account twice, and a finished one is not repeated.
func TestNextUpgradeHandlerKeepsAStartedAuthenticatorIndexSweep(t *testing.T) {
	gapp := Setup(t)
	const startHeight, upgradeHeight = 50, 100
	ctx := gapp.NewContext(false).WithBlockHeight(startHeight)
	k := gapp.AbstractAccountKeeper
	raw := []byte(`{"Jwt":{"aud":"upgrade","sub":"existing"}}`)
	ref, err := authenticator.LookupRefKey(raw)
	require.NoError(t, err)

	const smartAccounts = 5
	var accounts []sdk.AccAddress
	for range smartAccounts {
		address := RandomAccAddress()
		base := gapp.AccountKeeper.NewAccount(ctx, authtypes.NewBaseAccountWithAddress(address))
		gapp.AccountKeeper.SetAccount(ctx, aatypes.NewAbstractAccountFromAccount(base))
		prefix.NewStore(ctx.KVStore(gapp.GetKey(wasmtypes.StoreKey)), wasmtypes.GetContractStorePrefix(address)).
			Set(aakeeper.ContractAuthenticatorKey(2), raw)
		accounts = append(accounts, address)
	}
	total := uint64(0)
	gapp.AccountKeeper.IterateAccounts(ctx, func(sdk.AccountI) bool { total++; return false })
	upgrade := func() {
		t.Helper()
		_, err := gapp.NextUpgradeHandler(ctx, upgradetypes.Plan{Name: UpgradeName, Height: upgradeHeight}, gapp.ModuleManager.GetVersionMap())
		require.NoError(t, err)
	}

	k.StartAuthenticatorIndexBackfill(ctx)
	require.NoError(t, k.RunAuthenticatorIndexBackfill(ctx, 3))
	running := k.GetAuthenticatorIndexState(ctx)
	require.Equal(t, aatypes.AuthenticatorIndexState_STATUS_RUNNING, running.Status)
	require.NotEmpty(t, running.Cursor)
	require.Equal(t, uint64(3), running.Visited)

	ctx = ctx.WithBlockHeight(upgradeHeight)
	upgrade()
	require.Equal(t, running, k.GetAuthenticatorIndexState(ctx), "a running sweep keeps its progress")

	_, err = gapp.ModuleManager.EndBlock(ctx)
	require.NoError(t, err)
	complete := k.GetAuthenticatorIndexState(ctx)
	require.Equal(t, aatypes.AuthenticatorIndexState_STATUS_COMPLETE, complete.Status)
	require.Equal(t, int64(startHeight), complete.StartedHeight)
	require.Equal(t, total, complete.Visited, "every account is visited once")
	require.Equal(t, uint64(smartAccounts), complete.IndexedAccounts)
	for _, address := range accounts {
		require.True(t, k.HasAuthenticatorIndexEntry(ctx, ref, address, 2))
	}

	ctx = ctx.WithBlockHeight(upgradeHeight + 1)
	upgrade()
	_, err = gapp.ModuleManager.EndBlock(ctx)
	require.NoError(t, err)
	require.Equal(t, complete, k.GetAuthenticatorIndexState(ctx), "a finished sweep is not repeated")
}
