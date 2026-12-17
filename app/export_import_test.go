package app

import (
	"testing"

	"github.com/stretchr/testify/require"

	abci "github.com/cometbft/cometbft/abci/types"
	cmttypes "github.com/cometbft/cometbft/types"

	sdkmath "cosmossdk.io/math"

	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	"github.com/cosmos/cosmos-sdk/testutil/mock"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"

	aatypes "github.com/burnt-labs/xion/x/abstractaccount/types"
)

// TestExportImportWithAbstractAccount exports a chain that holds an abstract
// account and starts a fresh app from that export, checking that the account
// comes back as an AbstractAccount with the same address and number.
func TestExportImportWithAbstractAccount(t *testing.T) {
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

	// Commit the genesis block, then write the abstract account into the
	// check state, which is the state the export reads.
	_, err = gapp.Commit()
	require.NoError(t, err)

	ctx := gapp.NewContext(true)
	aaAddr := RandomAccAddress()
	aaAcc := gapp.AccountKeeper.NewAccount(ctx, aatypes.NewAbstractAccount(aaAddr.String(), 0, 0))
	accNum := aaAcc.GetAccountNumber()
	gapp.AccountKeeper.SetAccount(ctx, aaAcc)

	exported, err := gapp.ExportAppStateAndValidators(false, nil, nil)
	require.NoError(t, err)
	require.NotEmpty(t, exported.Validators)

	validators := make([]abci.ValidatorUpdate, len(exported.Validators))
	for i, v := range exported.Validators {
		validators[i] = cmttypes.TM2PB.NewValidatorUpdate(v.PubKey, v.Power)
	}

	newApp, _ := setup(t, chainID, false, 5)
	require.NotPanics(t, func() {
		_, err = newApp.InitChain(&abci.RequestInitChain{
			ChainId:         chainID,
			Validators:      validators,
			ConsensusParams: &exported.ConsensusParams,
			InitialHeight:   exported.Height + 1,
			AppStateBytes:   exported.AppState,
		})
	})
	require.NoError(t, err)

	imported := newApp.AccountKeeper.GetAccount(newApp.NewContext(false), aaAddr)
	require.NotNil(t, imported, "abstract account missing after import")
	importedAA, ok := imported.(*aatypes.AbstractAccount)
	require.True(t, ok, "imported account is %T, want *AbstractAccount", imported)
	require.Equal(t, aaAddr.String(), importedAA.GetAddress().String())
	require.Equal(t, accNum, importedAA.GetAccountNumber())
}
