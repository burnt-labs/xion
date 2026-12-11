package jwk_test

import (
	"crypto/sha256"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/cosmos/cosmos-sdk/codec"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	"github.com/cosmos/cosmos-sdk/testutil"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	govtypes "github.com/cosmos/cosmos-sdk/x/gov/types"

	"github.com/burnt-labs/xion/x/jwk"
	"github.com/burnt-labs/xion/x/jwk/keeper"
	"github.com/burnt-labs/xion/x/jwk/types"
)

func setupKeeperForGenesis(t testing.TB) (keeper.Keeper, sdk.Context) {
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

	return k, ctx.Ctx
}

func TestInitGenesis(t *testing.T) {
	k, ctx := setupKeeperForGenesis(t)

	admin := authtypes.NewModuleAddress(govtypes.ModuleName).String()

	// Create a genesis state with test data
	genState := types.GenesisState{
		Params: types.Params{
			DeploymentGas: 1000000,
			TimeOffset:    1500,
		},
		AudienceList: []types.Audience{
			{
				Aud:   "audience1",
				Admin: admin,
				Key:   "key1",
			},
			{
				Aud:   "audience2",
				Admin: admin,
				Key:   "key2",
			},
		},
	}

	// Test InitGenesis
	require.NotPanics(t, func() {
		jwk.InitGenesis(ctx, k, genState)
	})

	// Verify params were set
	params := k.GetParams(ctx)
	require.Equal(t, genState.Params, params)

	// Verify audiences were set
	audience1, found := k.GetAudience(ctx, "audience1")
	require.True(t, found)
	require.Equal(t, genState.AudienceList[0], audience1)

	audience2, found := k.GetAudience(ctx, "audience2")
	require.True(t, found)
	require.Equal(t, genState.AudienceList[1], audience2)

	// Verify all audiences
	allAudiences := k.GetAllAudience(ctx)
	require.Len(t, allAudiences, 2)
}

func TestInitGenesisInvalidParams(t *testing.T) {
	k, ctx := setupKeeperForGenesis(t)
	before := types.NewParams(45_000_000_000, 20_000)
	require.NoError(t, k.SetParams(ctx, before))
	genState := types.DefaultGenesis()
	genState.Params.DeploymentGas = 0

	require.Panics(t, func() {
		jwk.InitGenesis(ctx, k, *genState)
	})
	require.Equal(t, before, k.GetParams(ctx))
}

func TestExportGenesis(t *testing.T) {
	k, ctx := setupKeeperForGenesis(t)

	admin := authtypes.NewModuleAddress(govtypes.ModuleName).String()

	// Set up test data
	customParams := types.Params{
		DeploymentGas: 2000000,
		TimeOffset:    2000,
	}
	require.NoError(t, k.SetParams(ctx, customParams))

	audiences := []types.Audience{
		{
			Aud:   "test-audience-1",
			Admin: admin,
			Key:   "test-key-1",
		},
		{
			Aud:   "test-audience-2",
			Admin: admin,
			Key:   "test-key-2",
		},
	}

	for _, audience := range audiences {
		k.SetAudience(ctx, audience)
	}

	// Test ExportGenesis
	exportedGenesis := jwk.ExportGenesis(ctx, k)
	require.NotNil(t, exportedGenesis)

	// Verify exported params
	require.Equal(t, customParams, exportedGenesis.Params)

	// Verify exported audiences
	require.Len(t, exportedGenesis.AudienceList, 2)
	require.Contains(t, exportedGenesis.AudienceList, audiences[0])
	require.Contains(t, exportedGenesis.AudienceList, audiences[1])
}

func TestGenesisRoundTrip(t *testing.T) {
	k1, ctx1 := setupKeeperForGenesis(t)

	admin := authtypes.NewModuleAddress(govtypes.ModuleName).String()

	// Set up initial state
	originalParams := types.Params{
		DeploymentGas: 3000000,
		TimeOffset:    3000,
	}
	require.NoError(t, k1.SetParams(ctx1, originalParams))

	originalAudiences := []types.Audience{
		{
			Aud:   "round-trip-1",
			Admin: admin,
			Key:   "round-trip-key-1",
		},
		{
			Aud:   "round-trip-2",
			Admin: admin,
			Key:   "round-trip-key-2",
		},
	}

	for _, audience := range originalAudiences {
		k1.SetAudience(ctx1, audience)
	}

	// Export genesis from first keeper
	exportedGenesis := jwk.ExportGenesis(ctx1, k1)

	// Create second keeper and import genesis
	k2, ctx2 := setupKeeperForGenesis(t)
	jwk.InitGenesis(ctx2, k2, *exportedGenesis)

	// Export genesis from second keeper
	reExportedGenesis := jwk.ExportGenesis(ctx2, k2)

	// Verify the round trip preserved all data
	require.Equal(t, exportedGenesis.Params, reExportedGenesis.Params)
	require.Equal(t, len(exportedGenesis.AudienceList), len(reExportedGenesis.AudienceList))

	for _, originalAudience := range exportedGenesis.AudienceList {
		require.Contains(t, reExportedGenesis.AudienceList, originalAudience)
	}
}

func TestGenesisValidation(t *testing.T) {
	validAdmin := authtypes.NewModuleAddress(govtypes.ModuleName).String()
	validKey := `{"kty":"RSA","use":"sig","kid":"test","alg":"RS256","n":"0vx7agoebGcQSuuPiLJXZptN9nndrQmbXEps2aiAFbWhM78LhWx4cbbfAAtVT86zwu1RK7aPFFxuhDR1L6tSoc_BJECPebWKRXjBZCiFV4n3oknjhMstn64tZ_2W-5JsGY4Hc5n9yBXArwl93lqt7_RN5w6Cf0h4QyQ5v-65YGjQR0_FDW2QvzqY368QQMicAtaSqzs8KJZgnYb9c7d0zgdAZHzu6qMQvRL5hajrn1n91CbOpbISD08qNLyrdkt-bFTWhAI4vMQFh6WeZu0fM4lFd2NcRwr3XPksINHaQ-G_xBniIqbw0Ls1jF44-csFCur-kEgU8awapJzKnqDKgw","e":"AQAB"}`

	tests := []struct {
		name      string
		genesis   types.GenesisState
		expectErr bool
	}{
		{
			name: "valid genesis",
			genesis: types.GenesisState{
				Params: types.DefaultParams(),
				AudienceList: []types.Audience{
					{
						Admin: validAdmin,
						Aud:   "audience1",
						Key:   validKey,
					},
				},
			},
			expectErr: false,
		},
		{
			name: "invalid admin address",
			genesis: types.GenesisState{
				Params: types.DefaultParams(),
				AudienceList: []types.Audience{
					{
						Admin: "invalid-address",
						Aud:   "audience1",
						Key:   validKey,
					},
				},
			},
			expectErr: true,
		},
		{
			name: "invalid JWK key in genesis",
			genesis: types.GenesisState{
				Params: types.DefaultParams(),
				AudienceList: []types.Audience{
					{
						Admin: validAdmin,
						Aud:   "audience1",
						Key:   "not-valid-json",
					},
				},
			},
			expectErr: true,
		},
		{
			name: "duplicate audience",
			genesis: types.GenesisState{
				Params: types.DefaultParams(),
				AudienceList: []types.Audience{
					{
						Admin: validAdmin,
						Aud:   "audience1",
						Key:   validKey,
					},
					{
						Admin: validAdmin,
						Aud:   "audience1", // Duplicate
						Key:   validKey,
					},
				},
			},
			expectErr: true,
		},
		{
			name: "empty audience list",
			genesis: types.GenesisState{
				Params:       types.DefaultParams(),
				AudienceList: []types.Audience{},
			},
			expectErr: false,
		},
		{
			name: "invalid params",
			genesis: types.GenesisState{
				Params: types.Params{
					DeploymentGas: 0, // Invalid
					TimeOffset:    30000,
				},
				AudienceList: []types.Audience{},
			},
			expectErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.genesis.Validate()
			if tt.expectErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestGenesisRoundTripClaimsAndRetired(t *testing.T) {
	k1, ctx1 := setupKeeperForGenesis(t)

	signerOne := authtypes.NewModuleAddress("admin-one")
	signerTwo := authtypes.NewModuleAddress("admin-two")
	formerAdmin := authtypes.NewModuleAddress("former-admin")

	appOneHash := sha256.Sum256([]byte("app-one"))
	appTwoHash := sha256.Sum256([]byte("app-two"))
	retiredHash := sha256.Sum256([]byte("app-three"))

	k1.SetAudienceClaim(ctx1, appOneHash[:], signerOne)
	k1.SetAudienceClaim(ctx1, appTwoHash[:], signerTwo)
	k1.SetRetiredAudience(ctx1, retiredHash[:], formerAdmin)

	exported := jwk.ExportGenesis(ctx1, k1)
	require.Len(t, exported.AudienceClaimList, 2)
	require.Contains(t, exported.AudienceClaimList, types.AudienceClaimEntry{AudHash: appOneHash[:], Signer: signerOne.String()})
	require.Contains(t, exported.AudienceClaimList, types.AudienceClaimEntry{AudHash: appTwoHash[:], Signer: signerTwo.String()})
	require.Equal(t, []types.AudienceClaimEntry{{AudHash: retiredHash[:], Signer: formerAdmin.String()}}, exported.RetiredAudienceList)
	require.NoError(t, exported.Validate())

	k2, ctx2 := setupKeeperForGenesis(t)
	jwk.InitGenesis(ctx2, k2, *exported)

	claim, found := k2.GetAudienceClaim(ctx2, appOneHash[:])
	require.True(t, found)
	require.Equal(t, signerOne.String(), claim.Signer)

	claim, found = k2.GetAudienceClaim(ctx2, appTwoHash[:])
	require.True(t, found)
	require.Equal(t, signerTwo.String(), claim.Signer)

	require.True(t, k2.IsRetiredAudience(ctx2, retiredHash[:]))
	require.False(t, k2.IsRetiredAudience(ctx2, appOneHash[:]))
	_, found = k2.GetAudienceClaim(ctx2, retiredHash[:])
	require.False(t, found)

	require.Equal(t, exported.RetiredAudienceList, k2.GetAllRetiredAudiences(ctx2))
	require.ElementsMatch(t, exported.AudienceClaimList, k2.GetAllAudienceClaims(ctx2))
}
