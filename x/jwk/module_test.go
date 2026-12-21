package jwk_test

import (
	"crypto/sha256"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/cosmos/cosmos-sdk/client"
	"github.com/cosmos/cosmos-sdk/codec"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	"github.com/cosmos/cosmos-sdk/runtime"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	"github.com/cosmos/cosmos-sdk/testutil"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	govtypes "github.com/cosmos/cosmos-sdk/x/gov/types"

	"github.com/burnt-labs/xion/x/jwk"
	"github.com/burnt-labs/xion/x/jwk/keeper"
	"github.com/burnt-labs/xion/x/jwk/types"
)

func setupModuleTest(t testing.TB) (jwk.AppModule, sdk.Context, keeper.Keeper) {
	storeKey := storetypes.NewKVStoreKey(types.StoreKey)
	tkey := storetypes.NewTransientStoreKey("transient_test")

	ctx := testutil.DefaultContextWithDB(t, storeKey, tkey)

	// Create codec
	cdc := codec.NewProtoCodec(codectypes.NewInterfaceRegistry())

	k := keeper.NewKeeper(
		cdc,
		storeKey,
		authtypes.NewModuleAddress(govtypes.ModuleName).String(),
	)

	// Initialize with default params
	require.NoError(t, k.SetParams(ctx.Ctx, types.DefaultParams()))

	appModule := jwk.NewAppModule(cdc, k, runtime.NewKVStoreService(storeKey), codec.NewLegacyAmino())
	return appModule, ctx.Ctx, k
}

func TestJWKModule(t *testing.T) {
	// Create codec
	cdc := codec.NewProtoCodec(codectypes.NewInterfaceRegistry())

	// Test NewAppModuleBasic
	appModuleBasic := jwk.NewAppModuleBasic(cdc)
	require.NotNil(t, appModuleBasic)

	// Test Name
	require.Equal(t, types.ModuleName, appModuleBasic.Name())

	// Test RegisterLegacyAminoCodec
	amino := codec.NewLegacyAmino()
	require.NotPanics(t, func() {
		appModuleBasic.RegisterLegacyAminoCodec(amino)
	})

	// Test RegisterInterfaces
	registry := codectypes.NewInterfaceRegistry()
	require.NotPanics(t, func() {
		appModuleBasic.RegisterInterfaces(registry)
	})

	// Test DefaultGenesis
	genesis := appModuleBasic.DefaultGenesis(cdc)
	require.NotNil(t, genesis)

	// Test ValidateGenesis
	err := appModuleBasic.ValidateGenesis(cdc, nil, genesis)
	require.NoError(t, err)

	// Test ValidateGenesis with invalid data
	invalidGenesis := []byte(`{"invalid": "data"}`)
	err = appModuleBasic.ValidateGenesis(cdc, nil, invalidGenesis)
	require.Error(t, err)

	// Test GetTxCmd
	txCmd := appModuleBasic.GetTxCmd()
	require.NotNil(t, txCmd)

	// Test GetQueryCmd
	queryCmd := appModuleBasic.GetQueryCmd()
	require.NotNil(t, queryCmd)
}

func TestAppModule(t *testing.T) {
	appModule, ctx, k := setupModuleTest(t)

	// Test ConsensusVersion
	require.Equal(t, uint64(6), appModule.ConsensusVersion())

	// Test IsOnePerModuleType and IsAppModule (these just need to not panic)
	require.NotPanics(t, func() {
		appModule.IsOnePerModuleType()
	})
	require.NotPanics(t, func() {
		appModule.IsAppModule()
	})

	// Test InitGenesis
	cdc := codec.NewProtoCodec(codectypes.NewInterfaceRegistry())
	admin := authtypes.NewModuleAddress(govtypes.ModuleName).String()

	genState := types.GenesisState{
		Params: types.DefaultParams(),
		AudienceList: []types.Audience{
			{
				Aud:   "test-audience",
				Admin: admin,
				Key:   `{"kty":"RSA","use":"sig","alg":"RS256","n":"0vx7agoebGcQSuuPiLJXZptN9nndrQmbXEps2aiAFbWhM78LhWx4cbbfAAtVT86zwu1RK7aPFFxuhDR1L6tSoc_BJECPebWKRXjBZCiFV4n3oknjhMstn64tZ_2W-5JsGY4Hc5n9yBXArwl93lqt7_RN5w6Cf0h4QyQ5v-65YGjQR0_FDW2QvzqY368QQMicAtaSqzs8KJZgnYb9c7d0zgdAZHzu6qMQvRL5hajrn1n91CbOpbIS","e":"AQAB","kid":"test-key"}`,
			},
		},
	}

	genBytes, err := cdc.MarshalJSON(&genState)
	require.NoError(t, err)

	validatorUpdates := appModule.InitGenesis(ctx, cdc, genBytes)
	require.Empty(t, validatorUpdates)

	// Verify the genesis state was set
	audience, found := k.GetAudience(ctx, "test-audience")
	require.True(t, found)
	require.Equal(t, "test-audience", audience.Aud)

	// Test ExportGenesis
	exportedBytes := appModule.ExportGenesis(ctx, cdc)
	require.NotNil(t, exportedBytes)

	var exportedGenState types.GenesisState
	err = cdc.UnmarshalJSON(exportedBytes, &exportedGenState)
	require.NoError(t, err)
	require.Len(t, exportedGenState.AudienceList, 1)
	require.Equal(t, "test-audience", exportedGenState.AudienceList[0].Aud)
}

func TestJWKAppModule(t *testing.T) {
	// Create a basic app module for testing
	appModule := jwk.AppModule{}

	// Test IsOnePerModuleType - just verify it doesn't panic
	require.NotPanics(t, func() {
		appModule.IsOnePerModuleType()
	})

	// Test IsAppModule - just verify it doesn't panic
	require.NotPanics(t, func() {
		appModule.IsAppModule()
	})

	// Test ConsensusVersion
	version := appModule.ConsensusVersion()
	require.Equal(t, uint64(6), version)

	// Note: RegisterServices requires a proper configurator to work,
	// so we skip testing it with nil to avoid panics
}

func TestJWKAppModuleBasicGRPC(t *testing.T) {
	appModuleBasic := jwk.NewAppModuleBasic(nil)
	require.NotNil(t, appModuleBasic)

	// Note: RegisterGRPCGatewayRoutes requires proper setup to avoid panics,
	// so we just test that the function exists and can be called with proper setup.
	// The actual implementation currently does register routes, so nil parameters cause panics.
}

// Additional tests for full module coverage

func TestModuleFunctions(t *testing.T) {
	// Test module creation and basic properties
	cdc := codec.NewProtoCodec(codectypes.NewInterfaceRegistry())
	appModuleBasic := jwk.NewAppModuleBasic(cdc)

	// Test basic functions
	require.Equal(t, "jwk", appModuleBasic.Name())

	// Test that these don't panic
	require.NotPanics(t, func() {
		appModuleBasic.RegisterLegacyAminoCodec(codec.NewLegacyAmino())
	})

	require.NotPanics(t, func() {
		reg := codectypes.NewInterfaceRegistry()
		appModuleBasic.RegisterInterfaces(reg)
	})

	// Test genesis functions
	defaultGen := appModuleBasic.DefaultGenesis(cdc)
	require.NotNil(t, defaultGen)

	var txConfig client.TxEncodingConfig
	err := appModuleBasic.ValidateGenesis(cdc, txConfig, defaultGen)
	require.NoError(t, err)

	// Test command functions
	txCmd := appModuleBasic.GetTxCmd()
	require.NotNil(t, txCmd)

	queryCmd := appModuleBasic.GetQueryCmd()
	require.NotNil(t, queryCmd)
}

func TestAppModuleProperties(t *testing.T) {
	appModule, _, _ := setupModuleTest(t)

	// Test module functions
	require.Equal(t, uint64(6), appModule.ConsensusVersion())

	// Test that these don't panic
	require.NotPanics(t, func() {
		appModule.IsOnePerModuleType()
	})

	require.NotPanics(t, func() {
		appModule.IsAppModule()
	})
}

// Audience claims and retired names survive a JSON genesis export and import
// through the module's own entry points, and still restrict who can claim.
func TestAppModuleGenesisRoundTripClaimsAndRetired(t *testing.T) {
	cdc := codec.NewProtoCodec(codectypes.NewInterfaceRegistry())

	src, srcCtx, srcKeeper := setupModuleTest(t)

	signerOne := authtypes.NewModuleAddress("admin-one")
	signerTwo := authtypes.NewModuleAddress("admin-two")
	formerAdmin := authtypes.NewModuleAddress("former-admin")
	appOneHash := sha256.Sum256([]byte("app-one"))
	appTwoHash := sha256.Sum256([]byte("app-two"))
	retiredHash := sha256.Sum256([]byte("app-three"))

	params := types.DefaultParams()
	params.AllowPublicClaims = true
	require.NoError(t, srcKeeper.SetParams(srcCtx, params))
	srcKeeper.SetAudienceClaim(srcCtx, appOneHash[:], signerOne)
	srcKeeper.SetAudienceClaim(srcCtx, appTwoHash[:], signerTwo)
	srcKeeper.SetRetiredAudience(srcCtx, retiredHash[:], formerAdmin)

	exported := src.ExportGenesis(srcCtx, cdc)
	require.NoError(t, jwk.AppModuleBasic{}.ValidateGenesis(cdc, nil, exported))

	var decoded types.GenesisState
	require.NoError(t, cdc.UnmarshalJSON(exported, &decoded))
	require.Len(t, decoded.AudienceClaimList, 2)
	require.Equal(t, []types.AudienceClaimEntry{{AudHash: retiredHash[:], Signer: formerAdmin.String()}}, decoded.RetiredAudienceList)

	dst, dstCtx, dstKeeper := setupModuleTest(t)
	require.NotPanics(t, func() { dst.InitGenesis(dstCtx, cdc, exported) })

	claim, found := dstKeeper.GetAudienceClaim(dstCtx, appOneHash[:])
	require.True(t, found)
	require.Equal(t, signerOne.String(), claim.Signer)
	claim, found = dstKeeper.GetAudienceClaim(dstCtx, appTwoHash[:])
	require.True(t, found)
	require.Equal(t, signerTwo.String(), claim.Signer)
	require.True(t, dstKeeper.IsRetiredAudience(dstCtx, retiredHash[:]))
	require.False(t, dstKeeper.IsRetiredAudience(dstCtx, appOneHash[:]))
	require.True(t, dstKeeper.GetParams(dstCtx).AllowPublicClaims)

	msgServer := keeper.NewMsgServerImpl(dstKeeper)

	// A claimed name stays with its holder.
	_, err := msgServer.CreateAudienceClaim(dstCtx, &types.MsgCreateAudienceClaim{Admin: signerTwo.String(), AudHash: appOneHash[:]})
	require.ErrorContains(t, err, "audience already claimed")

	// A retired name stays closed to ordinary accounts, public claims or not.
	_, err = msgServer.CreateAudienceClaim(dstCtx, &types.MsgCreateAudienceClaim{Admin: formerAdmin.String(), AudHash: retiredHash[:]})
	require.ErrorContains(t, err, "audience name is retired")

	// The module authority can still claim a retired name.
	authority := authtypes.NewModuleAddress(govtypes.ModuleName).String()
	_, err = msgServer.CreateAudienceClaim(dstCtx, &types.MsgCreateAudienceClaim{Admin: authority, AudHash: retiredHash[:]})
	require.NoError(t, err)

	// A second export carries the same entries.
	reexported := dst.ExportGenesis(dstCtx, cdc)
	var again types.GenesisState
	require.NoError(t, cdc.UnmarshalJSON(reexported, &again))
	require.Len(t, again.AudienceClaimList, 3)
	require.Equal(t, decoded.RetiredAudienceList, again.RetiredAudienceList)
}
