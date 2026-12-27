package app

import (
	"bytes"
	"encoding/json"
	"testing"

	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"
	"github.com/stretchr/testify/require"

	abci "github.com/cometbft/cometbft/abci/types"
	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"
	cmttypes "github.com/cometbft/cometbft/types"

	connectiontypes "github.com/cosmos/ibc-go/v11/modules/core/03-connection/types"
	channeltypes "github.com/cosmos/ibc-go/v11/modules/core/04-channel/types"
	commitmenttypes "github.com/cosmos/ibc-go/v11/modules/core/23-commitment/types"
	ibcexported "github.com/cosmos/ibc-go/v11/modules/core/exported"

	sdkmath "cosmossdk.io/math"

	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	"github.com/cosmos/cosmos-sdk/testutil/mock"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	govtypes "github.com/cosmos/cosmos-sdk/x/gov/types"
	upgradetypes "github.com/cosmos/cosmos-sdk/x/upgrade/types"
)

const repairChainID = "testing"

// newRepairTestApp starts a one-validator chain with a funded account and
// commits genesis, so the check state is ready for an export.
func newRepairTestApp(t *testing.T) (*WasmApp, sdk.AccAddress) {
	t.Helper()
	pubKey, err := mock.NewPV().GetPubKey()
	require.NoError(t, err)
	valSet := cmttypes.NewValidatorSet([]*cmttypes.Validator{cmttypes.NewValidator(pubKey, 1)})

	key := secp256k1.GenPrivKey()
	acc := authtypes.NewBaseAccount(key.PubKey().Address().Bytes(), key.PubKey(), 0, 0)
	balance := banktypes.Balance{
		Address: acc.GetAddress().String(),
		Coins:   sdk.NewCoins(sdk.NewCoin(sdk.DefaultBondDenom, sdkmath.NewInt(100000000000000))),
	}
	gapp := SetupWithGenesisValSet(t, valSet, []authtypes.GenesisAccount{acc}, repairChainID, nil, balance)
	_, err = gapp.Commit()
	require.NoError(t, err)
	return gapp, acc.GetAddress()
}

// importExport starts a fresh app from an export, the way a chain restarts
// from an exported genesis file.
func importExport(t *testing.T, exported json.RawMessage, validators []abci.ValidatorUpdate, height int64, params *cmtproto.ConsensusParams) *WasmApp {
	t.Helper()
	newApp, _ := setup(t, repairChainID, false, 5)
	var err error
	require.NotPanics(t, func() {
		_, err = newApp.InitChain(&abci.RequestInitChain{
			ChainId:         repairChainID,
			Validators:      validators,
			ConsensusParams: params,
			InitialHeight:   height + 1,
			AppStateBytes:   exported,
		})
	})
	require.NoError(t, err)
	return newApp
}

func exportAndImport(t *testing.T, gapp *WasmApp, modules []string) *WasmApp {
	t.Helper()
	exported, err := gapp.ExportAppStateAndValidators(false, nil, modules)
	require.NoError(t, err)
	validators := make([]abci.ValidatorUpdate, len(exported.Validators))
	for i, v := range exported.Validators {
		validators[i] = cmttypes.TM2PB.NewValidatorUpdate(v.PubKey, v.Power)
	}
	params := exported.ConsensusParams
	return importExport(t, exported.AppState, validators, exported.Height, &params)
}

// storeEmptyExtensionContract writes a ContractInfo whose extension is an Any
// with no type URL and no value, byte for byte what the v25 fixer left on
// 3,331 mainnet and 1,106 testnet contracts.
func storeEmptyExtensionContract(t *testing.T, ctx sdk.Context, gapp *WasmApp, addr sdk.AccAddress) {
	t.Helper()
	info := wasmtypes.ContractInfo{
		CodeID:     5,
		Creator:    RandomAccAddress().String(),
		Label:      "abstractaccount/1",
		Created:    &wasmtypes.AbsoluteTxPosition{BlockHeight: 13442707},
		IBC2PortID: "wasm2" + addr.String(),
		Extension:  &codectypes.Any{},
	}
	bz := gapp.AppCodec().MustMarshal(&info)
	require.True(t, bytes.Contains(bz, []byte{0x3a, 0x00, 0x42}), "fixture must store field 7 as an empty Any: %x", bz)
	ctx.KVStore(gapp.GetKey(wasmtypes.StoreKey)).Set(wasmtypes.GetContractAddressKey(addr), bz)

	_, err := gapp.AppCodec().MarshalJSON(&info)
	require.ErrorContains(t, err, "unable to resolve type URL", "fixture must reproduce the live export panic")
}

// TestExportClearsEmptyContractExtension exports wasm state holding a contract
// with an empty extension Any. Before the fix x/wasm ExportGenesis panicked
// with `unable to resolve type URL ""`.
func TestExportClearsEmptyContractExtension(t *testing.T) {
	gapp, _ := newRepairTestApp(t)
	ctx := gapp.NewContext(true)
	bad := RandomAccAddress()
	storeEmptyExtensionContract(t, ctx, gapp, bad)

	var exported []byte
	require.NotPanics(t, func() {
		res, err := gapp.ExportAppStateAndValidators(false, nil, []string{wasmtypes.ModuleName})
		require.NoError(t, err)
		exported = res.AppState
	})

	var appState map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(exported, &appState))
	var gs wasmtypes.GenesisState
	gapp.AppCodec().MustUnmarshalJSON(appState[wasmtypes.ModuleName], &gs)
	require.Len(t, gs.Contracts, 1)
	require.Equal(t, bad.String(), gs.Contracts[0].ContractAddress)
	require.Nil(t, gs.Contracts[0].ContractInfo.Extension)
	require.Equal(t, uint64(5), gs.Contracts[0].ContractInfo.CodeID)
	require.Equal(t, "wasm2"+bad.String(), gs.Contracts[0].ContractInfo.IBC2PortID)
}

// TestUpgradeClearsEmptyContractExtension runs the upgrade handler over one
// contract with an empty extension and one without: the first loses the empty
// Any (and so queries and exports again), the second is untouched.
func TestUpgradeClearsEmptyContractExtension(t *testing.T) {
	gapp, _ := newRepairTestApp(t)
	ctx := gapp.NewContext(true)
	store := ctx.KVStore(gapp.GetKey(wasmtypes.StoreKey))

	bad := RandomAccAddress()
	storeEmptyExtensionContract(t, ctx, gapp, bad)
	good := RandomAccAddress()
	goodInfo := wasmtypes.ContractInfo{CodeID: 7, Creator: RandomAccAddress().String(), Label: "fine", Created: &wasmtypes.AbsoluteTxPosition{BlockHeight: 1}}
	goodBz := gapp.AppCodec().MustMarshal(&goodInfo)
	store.Set(wasmtypes.GetContractAddressKey(good), goodBz)

	_, err := gapp.NextUpgradeHandler(ctx, upgradetypes.Plan{Name: UpgradeName, Height: ctx.BlockHeight()}, gapp.ModuleManager.GetVersionMap())
	require.NoError(t, err)

	fixed := gapp.WasmKeeper.GetContractInfo(ctx, bad)
	require.NotNil(t, fixed)
	require.Nil(t, fixed.Extension)
	require.Equal(t, "wasm2"+bad.String(), fixed.IBC2PortID)
	require.Equal(t, uint64(13442707), fixed.Created.BlockHeight)
	require.False(t, bytes.Contains(store.Get(wasmtypes.GetContractAddressKey(bad)), []byte{0x3a, 0x00}))
	_, err = gapp.AppCodec().MarshalJSON(fixed)
	require.NoError(t, err)

	require.Equal(t, goodBz, store.Get(wasmtypes.GetContractAddressKey(good)), "contract without an extension was rewritten")
}

// TestExportImportGovBalanceBeyondDeposits sends coins straight to the gov
// module account, as six MsgSends did on xion-testnet-2, then exports and
// imports. x/gov InitGenesis used to panic ("expected module account was
// 60000uxion but we got"). The export now moves the excess to the community
// pool, so the import succeeds and total supply is unchanged.
func TestExportImportGovBalanceBeyondDeposits(t *testing.T) {
	gapp, funded := newRepairTestApp(t)
	ctx := gapp.NewContext(true)
	govAddr := authtypes.NewModuleAddress(govtypes.ModuleName)
	sent := sdk.NewCoins(sdk.NewInt64Coin(sdk.DefaultBondDenom, 60000))
	require.NoError(t, gapp.BankKeeper.SendCoins(ctx, funded, govAddr, sent))

	poolBefore, err := gapp.DistrKeeper.FeePool.Get(ctx)
	require.NoError(t, err)
	supplyBefore := gapp.BankKeeper.GetSupply(ctx, sdk.DefaultBondDenom)

	imported := exportAndImport(t, gapp, nil)
	ictx := imported.NewContext(false)

	require.True(t, imported.BankKeeper.GetAllBalances(ictx, govAddr).IsZero(), "gov module account keeps coins no deposit accounts for")
	poolAfter, err := imported.DistrKeeper.FeePool.Get(ictx)
	require.NoError(t, err)
	require.Equal(t,
		poolBefore.CommunityPool.Add(sdk.NewDecCoinsFromCoins(sent...)...).String(),
		poolAfter.CommunityPool.String())
	require.Equal(t, supplyBefore, imported.BankKeeper.GetSupply(ictx, sdk.DefaultBondDenom))
}

// TestExportImportRestoresIBCChannelAliases exports an OPEN UNORDERED channel
// with its IBC v2 aliases and checks that both come back after the import.
// ibc-go's client v2 and channel v2 genesis don't export them, so before the
// fix the imported chain lost clients/<channel>/counterparty and <channel>alias.
func TestExportImportRestoresIBCChannelAliases(t *testing.T) {
	gapp, _ := newRepairTestApp(t)
	ctx := gapp.NewContext(true)

	const clientID, connectionID, channelID = "07-tendermint-0", "connection-0", "channel-0"
	gapp.IBCKeeper.ConnectionKeeper.SetConnection(ctx, connectionID, connectiontypes.NewConnectionEnd(
		connectiontypes.OPEN, clientID,
		connectiontypes.NewCounterparty("07-tendermint-9", "connection-9", commitmenttypes.NewMerklePrefix([]byte("ibc"))),
		connectiontypes.GetCompatibleVersions(), 0,
	))
	gapp.IBCKeeper.ChannelKeeper.SetChannel(ctx, "transfer", channelID, channeltypes.NewChannel(
		channeltypes.OPEN, channeltypes.UNORDERED, channeltypes.NewCounterparty("transfer", "channel-9"),
		[]string{connectionID}, "ics20-1"))
	gapp.IBCKeeper.ChannelKeeper.SetNextSequenceSend(ctx, "transfer", channelID, 1)
	gapp.IBCKeeper.ChannelKeeper.SetNextSequenceRecv(ctx, "transfer", channelID, 1)
	gapp.IBCKeeper.ChannelKeeper.SetNextSequenceAck(ctx, "transfer", channelID, 1)
	// A closed channel gets no aliases.
	gapp.IBCKeeper.ChannelKeeper.SetChannel(ctx, "transfer", "channel-1", channeltypes.NewChannel(
		channeltypes.CLOSED, channeltypes.UNORDERED, channeltypes.NewCounterparty("transfer", "channel-8"),
		[]string{connectionID}, "ics20-1"))
	gapp.IBCKeeper.ChannelKeeper.SetNextSequenceSend(ctx, "transfer", "channel-1", 1)
	gapp.IBCKeeper.ChannelKeeper.SetNextSequenceRecv(ctx, "transfer", "channel-1", 1)
	gapp.IBCKeeper.ChannelKeeper.SetNextSequenceAck(ctx, "transfer", "channel-1", 1)

	// What the handshake (and ibc-go's v11 store migration) writes on chain.
	require.Equal(t, 1, gapp.restoreIBCChannelAliases(ctx))
	wantCounterparty, ok := gapp.IBCKeeper.ClientV2Keeper.GetClientCounterparty(ctx, channelID)
	require.True(t, ok)
	require.Equal(t, "channel-9", wantCounterparty.ClientId)
	src := ctx.KVStore(gapp.GetKey(ibcexported.StoreKey))
	wantCounterpartyBz := src.Get([]byte("clients/" + channelID + "/counterparty"))
	require.NotEmpty(t, wantCounterpartyBz)
	require.Equal(t, []byte(clientID), src.Get([]byte(channelID+"alias")))

	imported := exportAndImport(t, gapp, nil)
	ictx := imported.NewContext(false)
	dst := ictx.KVStore(imported.GetKey(ibcexported.StoreKey))
	require.Equal(t, wantCounterpartyBz, dst.Get([]byte("clients/"+channelID+"/counterparty")), "client v2 counterparty alias lost on import")
	require.Equal(t, []byte(clientID), dst.Get([]byte(channelID+"alias")), "channel v2 alias lost on import")
	require.Nil(t, dst.Get([]byte("clients/channel-1/counterparty")), "closed channel got a counterparty alias")
	require.Nil(t, dst.Get([]byte("channel-1alias")), "closed channel got an alias")

	// The imported chain resolves the alias the way IBC v2 packet handling does.
	base, ok := imported.IBCKeeper.ChannelKeeperV2.GetClientForAlias(ictx, channelID)
	require.True(t, ok)
	require.Equal(t, clientID, base)
}
