package app

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	abci "github.com/cometbft/cometbft/abci/types"
	cmttypes "github.com/cometbft/cometbft/types"

	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/x/authz"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	"github.com/cosmos/cosmos-sdk/x/feegrant"
)

// TestExportImportKeepsDenomMetadataAndDropsExpiredGrants starts a fresh app
// from an export whose genesis time is later than the export. Token factory
// denoms keep their bank metadata, and only the grants and allowances that are
// no longer valid at the genesis time are left out.
func TestExportImportKeepsDenomMetadataAndDropsExpiredGrants(t *testing.T) {
	gapp := Setup(t)
	_, err := gapp.Commit()
	require.NoError(t, err)
	ctx := gapp.NewContext(true).WithBlockTime(time.Now().UTC())

	genesisTime := ctx.BlockTime().Add(time.Hour).Truncate(time.Second)
	expiries := map[string]*time.Time{"never": nil}
	for name, at := range map[string]time.Time{
		"before":  genesisTime.Add(-time.Second),
		"exactly": genesisTime,
		"after":   genesisTime.Add(time.Second),
	} {
		expiries[name] = &at
	}

	creator := RandomAccAddress()
	params := gapp.TokenFactoryKeeper.GetParams(ctx)
	params.DenomCreationFee = nil
	require.NoError(t, gapp.TokenFactoryKeeper.SetParams(ctx, params))
	denom, err := gapp.TokenFactoryKeeper.CreateDenom(ctx, creator.String(), "verusd")
	require.NoError(t, err)
	metadata := banktypes.Metadata{
		Description: "Verona USD",
		DenomUnits:  []*banktypes.DenomUnit{{Denom: denom, Exponent: 0, Aliases: []string{"uverusd"}}, {Denom: "verUSD", Exponent: 6}},
		Base:        denom,
		Display:     "verUSD",
		Name:        "Verona USD",
		Symbol:      "verUSD",
	}
	gapp.BankKeeper.SetDenomMetaData(ctx, metadata)

	feegrantKeeper := gapp.FeeGrantKeeper.SetBankKeeper(gapp.BankKeeper)
	granter := RandomAccAddress()
	grantees := map[string]sdk.AccAddress{}
	msgType := sdk.MsgTypeURL(&banktypes.MsgSend{})
	for name, expiry := range expiries {
		grantee := RandomAccAddress()
		grantees[name] = grantee
		require.NoError(t, gapp.AuthzKeeper.SaveGrant(ctx, grantee, granter, authz.NewGenericAuthorization(msgType), expiry))
		require.NoError(t, feegrantKeeper.GrantAllowance(ctx, granter, grantee, &feegrant.BasicAllowance{Expiration: expiry}))
	}

	// The import creates the account of a grantee that has none.
	gapp.AccountKeeper.RemoveAccount(ctx, gapp.AccountKeeper.GetAccount(ctx, grantees["never"]))

	exported, err := gapp.ExportAppStateAndValidators(false, nil, nil)
	require.NoError(t, err)
	validators := make([]abci.ValidatorUpdate, len(exported.Validators))
	for i, v := range exported.Validators {
		validators[i] = cmttypes.TM2PB.NewValidatorUpdate(v.PubKey, v.Power)
	}

	const chainID = "testing"
	newApp, _ := setup(t, chainID, false, 5)
	require.NotPanics(t, func() {
		_, err = newApp.InitChain(&abci.RequestInitChain{
			ChainId:         chainID,
			Time:            genesisTime,
			Validators:      validators,
			ConsensusParams: &exported.ConsensusParams,
			InitialHeight:   exported.Height + 1,
			AppStateBytes:   exported.AppState,
		})
	})
	require.NoError(t, err)
	newCtx := newApp.NewContext(false)

	require.NotNil(t, newApp.AccountKeeper.GetAccount(newCtx, grantees["never"]))

	got, found := newApp.BankKeeper.GetDenomMetaData(newCtx, denom)
	require.True(t, found)
	require.Equal(t, metadata, got)
	admin, err := newApp.TokenFactoryKeeper.GetAuthorityMetadata(newCtx, denom)
	require.NoError(t, err)
	require.Equal(t, creator.String(), admin.Admin)

	grants := map[string]*time.Time{}
	newApp.AuthzKeeper.IterateGrants(newCtx, func(_, grantee sdk.AccAddress, grant authz.Grant) bool {
		grants[grantee.String()] = grant.Expiration
		return false
	})
	require.Equal(t, map[string]*time.Time{
		grantees["never"].String(): nil,
		grantees["after"].String(): expiries["after"],
	}, grants)

	allowances := map[string]*time.Time{}
	require.NoError(t, newApp.FeeGrantKeeper.IterateAllFeeAllowances(newCtx, func(grant feegrant.Grant) bool {
		allowance, err := grant.GetGrant()
		require.NoError(t, err)
		allowances[grant.Grantee], err = allowance.ExpiresAt()
		require.NoError(t, err)
		return false
	}))
	require.Equal(t, map[string]*time.Time{
		grantees["never"].String():   nil,
		grantees["exactly"].String(): expiries["exactly"],
		grantees["after"].String():   expiries["after"],
	}, allowances)
}
