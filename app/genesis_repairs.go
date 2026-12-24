package app

import (
	"fmt"

	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"

	channeltypes "github.com/cosmos/ibc-go/v11/modules/core/04-channel/types"

	"cosmossdk.io/collections"

	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	govtypes "github.com/cosmos/cosmos-sdk/x/gov/types"
	govv1 "github.com/cosmos/cosmos-sdk/x/gov/types/v1"
)

// This file keeps live xion state exportable and importable as a genesis file.
// Each repair below covers state that the chain holds today but that a module's
// ExportGenesis or InitGenesis cannot carry across on its own.

// clearEmptyContractExtensions removes the ContractInfo extension from every
// contract whose extension is an Any with neither a type URL nor a value.
//
// The v25 upgrade repaired contracts damaged by the wasmd v0.61 field 7/8 swap
// by writing an empty Any (bytes 3a 00) into field 7. Such an Any carries no
// data, but the JSON codec cannot resolve its empty type URL, so x/wasm
// ExportGenesis panics ("unable to resolve type URL \"\"") and the contract-info
// gRPC/REST query fails for these contracts. At v35, 3,331 mainnet and 1,106
// testnet contracts hold one; none holds a non-empty extension.
//
// It returns the number of contracts it rewrote.
func (app *WasmApp) clearEmptyContractExtensions(ctx sdk.Context) int {
	type entry struct {
		addr sdk.AccAddress
		info wasmtypes.ContractInfo
	}
	var fix []entry
	app.WasmKeeper.IterateContractInfo(ctx, func(addr sdk.AccAddress, info wasmtypes.ContractInfo) bool {
		if isEmptyAny(info) {
			fix = append(fix, entry{addr, info})
		}
		return false
	})

	// Write after the iteration closes, not while it is open.
	store := ctx.KVStore(app.GetKey(wasmtypes.StoreKey))
	for _, e := range fix {
		e.info.Extension = nil
		// The same write wasmd's keeper makes when it stores a ContractInfo.
		store.Set(wasmtypes.GetContractAddressKey(e.addr), app.appCodec.MustMarshal(&e.info))
	}
	return len(fix)
}

func isEmptyAny(info wasmtypes.ContractInfo) bool {
	return info.Extension != nil && info.Extension.TypeUrl == "" && len(info.Extension.Value) == 0
}

// sweepGovExcessToCommunityPool moves any balance the gov module account holds
// beyond the sum of its proposal deposits into the community pool, and returns
// the amount moved.
//
// The gov module account accepts plain bank sends (BlockedAddresses leaves it
// open), but x/gov InitGenesis panics unless its balance equals the sum of the
// deposits. xion-testnet-2 holds 60,000 uxion there from six 10,000 uxion
// MsgSends in February 2026. Export runs this on its throwaway context only, so
// live state is untouched and the exported genesis keeps total supply.
func (app *WasmApp) sweepGovExcessToCommunityPool(ctx sdk.Context) (sdk.Coins, error) {
	govAddr := authtypes.NewModuleAddress(govtypes.ModuleName)
	deposits := sdk.NewCoins()
	err := app.GovKeeper.Deposits.Walk(ctx, nil, func(_ collections.Pair[uint64, sdk.AccAddress], d govv1.Deposit) (bool, error) {
		deposits = deposits.Add(d.Amount...)
		return false, nil
	})
	if err != nil {
		return nil, fmt.Errorf("read gov deposits: %w", err)
	}

	balance := app.BankKeeper.GetAllBalances(ctx, govAddr)
	excess, negative := balance.SafeSub(deposits...)
	if negative {
		// Deposits exceed the balance. Moving coins can't fix that, so leave it
		// for x/gov InitGenesis to report.
		return sdk.NewCoins(), nil
	}
	if excess.IsZero() {
		return excess, nil
	}
	if err := app.DistrKeeper.FundCommunityPool(ctx, excess, govAddr); err != nil {
		return nil, fmt.Errorf("move %s from the gov module account to the community pool: %w", excess, err)
	}
	return excess, nil
}

// restoreIBCChannelAliases writes the IBC v2 aliases of every OPEN UNORDERED v1
// channel: the client v2 counterparty under the channel ID
// (clients/<channel>/counterparty) and the channel v2 alias to the connection's
// client (<channel>alias).
//
// The ibc-go source xion runs writes both when a channel opens (and wrote them
// for existing channels in its v11 store migration), but neither the client v2
// nor the channel v2 genesis exports them, so an import would drop them: 28 of
// each on mainnet and 24 on testnet at v35. Both are derived from v1 channel
// and connection state, so InitChainer rebuilds them the same way the
// handshake does. It returns the number of channels it aliased.
func (app *WasmApp) restoreIBCChannelAliases(ctx sdk.Context) int {
	n := 0
	app.IBCKeeper.ChannelKeeper.IterateChannels(ctx, func(ic channeltypes.IdentifiedChannel) bool {
		counterparty, ok := app.IBCKeeper.ChannelKeeper.GetV2Counterparty(ctx, ic.PortId, ic.ChannelId)
		if !ok {
			return false
		}
		connection, ok := app.IBCKeeper.ConnectionKeeper.GetConnection(ctx, ic.ConnectionHops[0])
		if !ok {
			panic(fmt.Sprintf("connection %s of channel %s/%s not found", ic.ConnectionHops[0], ic.PortId, ic.ChannelId))
		}
		app.IBCKeeper.ClientV2Keeper.SetClientCounterparty(ctx, ic.ChannelId, counterparty)
		app.IBCKeeper.ChannelKeeperV2.SetClientForAlias(ctx, ic.ChannelId, connection.ClientId)
		n++
		return false
	})
	return n
}
