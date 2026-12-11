package keeper

import (
	sdk "github.com/cosmos/cosmos-sdk/types"

	v2 "github.com/burnt-labs/xion/x/dkim/migrations/v2"
	v3 "github.com/burnt-labs/xion/x/dkim/migrations/v3"
)

// Migrator is a struct for handling in-place store migrations.
type Migrator struct {
	keeper Keeper
}

// NewMigrator returns a new Migrator.
func NewMigrator(keeper Keeper) Migrator {
	return Migrator{keeper: keeper}
}

// Migrate1to2 migrates from version 1 to 2.
func (m Migrator) Migrate1to2(ctx sdk.Context) error {
	return v2.MigrateStore(ctx, m.keeper.Params, m.keeper.DkimPubKeys)
}

// Migrate2to3 migrates from version 2 to 3. It registers Yahoo's 2048-bit
// s2048 DKIM key, then removes every record whose RSA key is below the
// minimum size.
func (m Migrator) Migrate2to3(ctx sdk.Context) error {
	return v3.MigrateStore(ctx, m.keeper.Params, m.keeper.DkimPubKeys, m.keeper.RevokedKeys)
}
