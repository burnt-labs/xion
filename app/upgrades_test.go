package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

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
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	"github.com/cosmos/cosmos-sdk/testutil/mock"
	simtestutil "github.com/cosmos/cosmos-sdk/testutil/sims"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	upgradetypes "github.com/cosmos/cosmos-sdk/x/upgrade/types"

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
// with its key and admin, the migrated jwk params, and no trusted issuer.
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
}
