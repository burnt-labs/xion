package abstractaccount_test

import (
	"testing"

	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"
	"github.com/stretchr/testify/require"

	"github.com/cosmos/cosmos-sdk/store/v2/prefix"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	"github.com/cosmos/cosmos-sdk/x/authz"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"

	xionapp "github.com/burnt-labs/xion/app"
	"github.com/burnt-labs/xion/x/abstractaccount"
	"github.com/burnt-labs/xion/x/abstractaccount/authenticator"
	"github.com/burnt-labs/xion/x/abstractaccount/keeper"
	"github.com/burnt-labs/xion/x/abstractaccount/types"
)

const postIndexJwt = `{"Jwt":{"aud":"post","sub":"index"}}`

// contractWithAuthenticator writes an authenticator into address's contract
// state; asAbstractAccount also stores address as an AbstractAccount.
func contractWithAuthenticator(app *xionapp.WasmApp, ctx sdk.Context, raw string, asAbstractAccount bool) sdk.AccAddress {
	address := xionapp.RandomAccAddress()
	if asAbstractAccount {
		base := app.AccountKeeper.NewAccount(ctx, authtypes.NewBaseAccountWithAddress(address))
		app.AccountKeeper.SetAccount(ctx, types.NewAbstractAccountFromAccount(base))
	}
	store := prefix.NewStore(ctx.KVStore(app.GetKey(wasmtypes.StoreKey)), wasmtypes.GetContractStorePrefix(address))
	store.Set(keeper.ContractAuthenticatorKey(0), []byte(raw))
	return address
}

func indexed(t *testing.T, app *xionapp.WasmApp, ctx sdk.Context, account sdk.AccAddress) bool {
	t.Helper()
	ref, err := authenticator.LookupRefKey([]byte(postIndexJwt))
	require.NoError(t, err)
	return app.AbstractAccountKeeper.HasAuthenticatorIndexEntry(ctx, ref, account, 0)
}

func txWith(t *testing.T, app *xionapp.WasmApp, msgs ...sdk.Msg) sdk.Tx {
	t.Helper()
	builder := app.TxConfig().NewTxBuilder()
	require.NoError(t, builder.SetMsgs(msgs...))
	return builder.GetTx()
}

func execute(contract sdk.AccAddress) *wasmtypes.MsgExecuteContract {
	return &wasmtypes.MsgExecuteContract{Sender: contract.String(), Contract: contract.String(), Msg: []byte("{}")}
}

// nestExec wraps msg in depth levels of authz.MsgExec.
func nestExec(msg sdk.Msg, depth int) sdk.Msg {
	for range depth {
		exec := authz.NewMsgExec(xionapp.RandomAccAddress(), []sdk.Msg{msg})
		msg = &exec
	}
	return msg
}

func TestPostIndexReconcilesExecutedAccounts(t *testing.T) {
	for name, tc := range map[string]struct {
		msg     func(account sdk.AccAddress) sdk.Msg
		indexed bool
	}{
		"execute":                  {func(a sdk.AccAddress) sdk.Msg { return execute(a) }, true},
		"migrate":                  {func(a sdk.AccAddress) sdk.Msg { return &wasmtypes.MsgMigrateContract{Contract: a.String()} }, true},
		"execute in an authz exec": {func(a sdk.AccAddress) sdk.Msg { return nestExec(execute(a), 1) }, true},
		"three exec levels deep":   {func(a sdk.AccAddress) sdk.Msg { return nestExec(execute(a), 3) }, true},
		"four exec levels deep":    {func(a sdk.AccAddress) sdk.Msg { return nestExec(execute(a), 4) }, false},
		"another message":          {func(a sdk.AccAddress) sdk.Msg { return banktypes.NewMsgSend(a, a, sdk.NewCoins()) }, false},
		"invalid contract address": {func(sdk.AccAddress) sdk.Msg { return &wasmtypes.MsgExecuteContract{Contract: "xion1invalid"} }, false},
	} {
		t.Run(name, func(t *testing.T) {
			app := xionapp.Setup(t)
			ctx := app.NewContext(false)
			account := contractWithAuthenticator(app, ctx, postIndexJwt, true)

			decorator := abstractaccount.NewIndexReconcileDecorator(app.AbstractAccountKeeper)
			_, err := decorator.PostHandle(ctx, txWith(t, app, tc.msg(account)), false, true, postTerminator)
			require.NoError(t, err)
			require.Equal(t, tc.indexed, indexed(t, app, ctx, account))
		})
	}
}

func TestPostIndexSkipsFailedTransactions(t *testing.T) {
	app := xionapp.Setup(t)
	ctx := app.NewContext(false)
	account := contractWithAuthenticator(app, ctx, postIndexJwt, true)
	store := ctx.KVStore(app.GetKey(types.StoreKey))

	decorator := abstractaccount.NewIndexReconcileDecorator(app.AbstractAccountKeeper)
	nextCalled := false
	_, err := decorator.PostHandle(ctx, txWith(t, app, nestExec(execute(account), 1)), false, false,
		func(ctx sdk.Context, _ sdk.Tx, _, success bool) (sdk.Context, error) {
			nextCalled = true
			require.False(t, success)
			return ctx, nil
		})
	require.NoError(t, err)
	require.True(t, nextCalled)
	for _, p := range [][]byte{types.KeyAuthenticatorIndexPrefix, types.KeyAccountAuthenticatorPrefix} {
		iter := storetypes.KVStorePrefixIterator(store, p)
		require.False(t, iter.Valid(), "a failed transaction writes no index entry")
		require.NoError(t, iter.Close())
	}
}

func TestPostIndexIgnoresContractsThatAreNotAccounts(t *testing.T) {
	app := xionapp.Setup(t)
	ctx := app.NewContext(false)
	contract := contractWithAuthenticator(app, ctx, postIndexJwt, false)

	decorator := abstractaccount.NewIndexReconcileDecorator(app.AbstractAccountKeeper)
	_, err := decorator.PostHandle(ctx, txWith(t, app, execute(contract)), false, true, postTerminator)
	require.NoError(t, err)
	require.False(t, indexed(t, app, ctx, contract))
}

func TestPostIndexLogsReconcileErrors(t *testing.T) {
	app := xionapp.Setup(t)
	ctx := app.NewContext(false)
	broken := contractWithAuthenticator(app, ctx, "", true)
	healthy := contractWithAuthenticator(app, ctx, postIndexJwt, true)

	decorator := abstractaccount.NewIndexReconcileDecorator(app.AbstractAccountKeeper)
	_, err := decorator.PostHandle(ctx, txWith(t, app, execute(broken), execute(healthy)), false, true, postTerminator)
	require.NoError(t, err, "an account the index cannot read does not fail the transaction")
	require.True(t, indexed(t, app, ctx, healthy))
}

func TestPostIndexRunsOutOfGasLikeAnyWrite(t *testing.T) {
	app := xionapp.Setup(t)
	ctx := app.NewContext(false)
	account := contractWithAuthenticator(app, ctx, postIndexJwt, true)

	decorator := abstractaccount.NewIndexReconcileDecorator(app.AbstractAccountKeeper)
	limited := ctx.WithGasMeter(storetypes.NewGasMeter(2_000))
	require.Panics(t, func() {
		_, _ = decorator.PostHandle(limited, txWith(t, app, execute(account)), false, true, postTerminator)
	})
}

func TestTouchedContractsKeepsFirstSeenOrder(t *testing.T) {
	a, b := xionapp.RandomAccAddress(), xionapp.RandomAccAddress()
	msgs := []sdk.Msg{
		execute(b),
		nestExec(execute(a), 2),
		&wasmtypes.MsgMigrateContract{Contract: b.String()},
		execute(a),
	}
	require.Equal(t, []sdk.AccAddress{b, a}, abstractaccount.TouchedContracts(msgs))
}
