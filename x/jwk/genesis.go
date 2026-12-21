package jwk

import (
	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/burnt-labs/xion/x/jwk/keeper"
	"github.com/burnt-labs/xion/x/jwk/types"
)

// InitGenesis initializes the module's state from a provided genesis state.
func InitGenesis(ctx sdk.Context, k keeper.Keeper, genState types.GenesisState) {
	// Set all the audience
	for _, elem := range genState.AudienceList {
		k.SetAudience(ctx, elem)
	}
	for _, elem := range genState.AudienceClaimList {
		k.SetAudienceClaim(ctx, elem.AudHash, sdk.MustAccAddressFromBech32(elem.Signer))
	}
	for _, elem := range genState.RetiredAudienceList {
		k.SetRetiredAudience(ctx, elem.AudHash, sdk.MustAccAddressFromBech32(elem.Signer))
	}
	for _, ti := range genState.TrustedIssuers {
		k.SetTrustedIssuer(ctx, ti)
	}
	for _, t := range genState.TrackedJwks {
		k.SetTrackedJWKS(ctx, t)
	}
	// this line is used by starport scaffolding # genesis/module/init
	if err := k.SetParams(ctx, genState.Params); err != nil {
		panic(err)
	}
}

// ExportGenesis returns the module's exported genesis
func ExportGenesis(ctx sdk.Context, k keeper.Keeper) *types.GenesisState {
	genesis := types.DefaultGenesis()
	genesis.Params = k.GetParams(ctx)

	genesis.AudienceList = k.GetAllAudience(ctx)
	genesis.AudienceClaimList = k.GetAllAudienceClaims(ctx)
	genesis.RetiredAudienceList = k.GetAllRetiredAudiences(ctx)
	genesis.TrustedIssuers = k.GetAllTrustedIssuers(ctx)
	genesis.TrackedJwks = k.GetAllTrackedJWKS(ctx)
	// this line is used by starport scaffolding # genesis/module/export

	return genesis
}
