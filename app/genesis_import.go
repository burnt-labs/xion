package app

import (
	"encoding/json"
	"slices"

	"github.com/cosmos/cosmos-sdk/codec"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/module"
	"github.com/cosmos/cosmos-sdk/x/authz"
	authzkeeper "github.com/cosmos/cosmos-sdk/x/authz/keeper"
	authzmodule "github.com/cosmos/cosmos-sdk/x/authz/module"
	"github.com/cosmos/cosmos-sdk/x/feegrant"
	feegrantkeeper "github.com/cosmos/cosmos-sdk/x/feegrant/keeper"
	feegrantmodule "github.com/cosmos/cosmos-sdk/x/feegrant/module"
)

// authzModule is x/authz's AppModule with a genesis import that also skips
// grants expiring exactly at the genesis time. The SDK skips only those that
// expired earlier, and panics on these.
type authzModule struct {
	authzmodule.AppModule
	k authzkeeper.Keeper
}

// feegrantModule is x/feegrant's AppModule with a genesis import that skips
// allowances that expired before the genesis time. The SDK panics on them.
type feegrantModule struct {
	feegrantmodule.AppModule
	k feegrantkeeper.Keeper
}

var (
	_ module.HasGenesis = authzModule{}
	_ module.HasGenesis = feegrantModule{}
)

// InitGenesis implements module.HasGenesis.
func (am authzModule) InitGenesis(ctx sdk.Context, cdc codec.JSONCodec, bz json.RawMessage) {
	var gs authz.GenesisState
	cdc.MustUnmarshalJSON(bz, &gs)

	now := ctx.BlockTime()
	gs.Authorization = slices.DeleteFunc(gs.Authorization, func(g authz.GrantAuthorization) bool {
		return g.Expiration != nil && !g.Expiration.After(now)
	})
	am.k.InitGenesis(ctx, &gs)
}

// InitGenesis implements module.HasGenesis.
func (am feegrantModule) InitGenesis(ctx sdk.Context, cdc codec.JSONCodec, bz json.RawMessage) {
	var gs feegrant.GenesisState
	cdc.MustUnmarshalJSON(bz, &gs)

	now := ctx.BlockTime()
	gs.Allowances = slices.DeleteFunc(gs.Allowances, func(g feegrant.Grant) bool {
		allowance, err := g.GetGrant()
		if err != nil {
			panic(err)
		}
		expiresAt, err := allowance.ExpiresAt()
		if err != nil {
			panic(err)
		}
		return expiresAt != nil && expiresAt.Before(now)
	})
	if err := am.k.InitGenesis(ctx, &gs); err != nil {
		panic(err)
	}
}
