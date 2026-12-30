package abstractaccount_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/cosmos/cosmos-sdk/crypto/keyring"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	txsigning "github.com/cosmos/cosmos-sdk/types/tx/signing"
	authsigning "github.com/cosmos/cosmos-sdk/x/auth/signing"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"

	xionapp "github.com/burnt-labs/xion/app"
	"github.com/burnt-labs/xion/x/abstractaccount"
	"github.com/burnt-labs/xion/x/abstractaccount/testdata"
	"github.com/burnt-labs/xion/x/abstractaccount/types"
)

// observation is one ObserveBeforeTx call.
type observation struct {
	signer      sdk.AccAddress
	sig         *txsigning.SignatureV2
	simulate    bool
	contractErr error
	contractGas storetypes.Gas
}

type recordingObserver struct {
	calls []observation
}

func (o *recordingObserver) ObserveBeforeTx(
	_ sdk.Context, _ sdk.Tx, signerAcc *types.AbstractAccount,
	sig *txsigning.SignatureV2, simulate bool, contractErr error, contractGas storetypes.Gas,
) {
	o.calls = append(o.calls, observation{signerAcc.GetAddress(), sig, simulate, contractErr, contractGas})
}

type panickingObserver struct{ calls int }

func (o *panickingObserver) ObserveBeforeTx(
	sdk.Context, sdk.Tx, *types.AbstractAccount, *txsigning.SignatureV2, bool, error, storetypes.Gas,
) {
	o.calls++
	panic("observer failure")
}

// observerFixture is an abstract account with a correctly signed tx, a tx
// signed by another key, and an unsigned tx.
type observerFixture struct {
	app        *xionapp.WasmApp
	ctx        sdk.Context
	absAcc     *types.AbstractAccount
	goodTx     authsigning.Tx
	wrongKeyTx authsigning.Tx
	unsignedTx authsigning.Tx
}

func newObserverFixture(t *testing.T) observerFixture {
	t.Helper()
	app := xionapp.Setup(t)
	keybase := keyring.NewInMemory(app.AppCodec())
	ctx := app.NewContext(false).WithBlockTime(time.Now()).WithChainID(mockChainID)

	acc1, err := makeMockAccount(app, ctx, keybase, "test1")
	require.NoError(t, err)
	acc2, err := makeMockAccount(app, ctx, keybase, "test2")
	require.NoError(t, err)

	absAcc, err := storeCodeAndRegisterAccount(
		ctx, app, acc1.GetAddress(), testdata.AccountWasm,
		&BaseInstantiateMsg{PubKey: acc1.GetPubKey().Bytes()}, sdk.NewCoins(),
	)
	require.NoError(t, err)

	msg := banktypes.NewMsgSend(absAcc.GetAddress(), acc2.GetAddress(), sdk.NewCoins())
	build := func(keyName string, sign bool) authsigning.Tx {
		tx, err := prepareTx(ctx, app, keybase, []sdk.Msg{msg}, []Signer{{keyName: keyName, acc: absAcc}}, mockChainID, sign)
		require.NoError(t, err)
		return tx
	}

	return observerFixture{
		app:        app,
		ctx:        ctx,
		absAcc:     absAcc,
		goodTx:     build("test1", true),
		wrongKeyTx: build("test2", true),
		unsignedTx: build("test1", false),
	}
}

// run executes the decorator on a cache of the fixture's state with a fresh
// gas meter, and returns the gas the ante step consumed and its error.
func (f observerFixture) run(tx sdk.Tx, simulate bool, opts ...abstractaccount.BeforeTxOption) (storetypes.Gas, error) {
	ctx, _ := f.ctx.CacheContext()
	ctx = ctx.WithGasMeter(storetypes.NewGasMeter(10_000_000))
	decorator := abstractaccount.NewBeforeTxDecorator(f.app.AbstractAccountKeeper, f.app.AccountKeeper, f.app.TxConfig().SignModeHandler(), opts...)
	_, err := decorator.AnteHandle(ctx, tx, simulate, anteTerminator)
	return ctx.GasMeter().GasConsumed(), err
}

func TestTxObserverSeesTheContractResult(t *testing.T) {
	f := newObserverFixture(t)
	observer := &recordingObserver{}

	_, err := f.run(f.goodTx, false, abstractaccount.WithTxObserver(observer))
	require.NoError(t, err)
	require.Len(t, observer.calls, 1)
	got := observer.calls[0]
	require.Equal(t, f.absAcc.GetAddress(), got.signer)
	require.NoError(t, got.contractErr)
	require.False(t, got.simulate)
	require.NotNil(t, got.sig)
	require.Greater(t, got.contractGas, storetypes.Gas(0), "the observer sees the gas the contract call used")

	_, err = f.run(f.wrongKeyTx, false, abstractaccount.WithTxObserver(observer))
	require.Error(t, err)
	require.Len(t, observer.calls, 2)
	require.Error(t, observer.calls[1].contractErr)
	require.Equal(t, err.Error(), observer.calls[1].contractErr.Error(), "the observer sees the error the decorator returns")

	_, err = f.run(f.unsignedTx, true, abstractaccount.WithTxObserver(observer))
	require.NoError(t, err)
	require.Len(t, observer.calls, 3)
	require.True(t, observer.calls[2].simulate)
	require.NoError(t, observer.calls[2].contractErr)
}

func TestTxObserverCannotChangeTheResult(t *testing.T) {
	f := newObserverFixture(t)

	for name, tx := range map[string]sdk.Tx{"correct key": f.goodTx, "wrong key": f.wrongKeyTx, "unsigned": f.unsignedTx} {
		t.Run(name, func(t *testing.T) {
			wantGas, wantErr := f.run(tx, false)

			recording := &recordingObserver{}
			gas, err := f.run(tx, false, abstractaccount.WithTxObserver(recording))
			require.Equal(t, wantGas, gas)
			requireSameError(t, wantErr, err)
			require.Len(t, recording.calls, 1)

			panicking := &panickingObserver{}
			require.NotPanics(t, func() {
				gas, err = f.run(tx, false, abstractaccount.WithTxObserver(panicking))
			})
			require.Equal(t, 1, panicking.calls)
			require.Equal(t, wantGas, gas)
			requireSameError(t, wantErr, err)
		})
	}
}

func TestTxObserverSkipsNonAbstractAccountTxs(t *testing.T) {
	f := newObserverFixture(t)
	observer := &recordingObserver{}

	// a tx with no signer is not an abstract-account tx
	tx := f.app.TxConfig().NewTxBuilder().GetTx()
	_, _ = f.run(tx, false, abstractaccount.WithTxObserver(observer))
	require.Empty(t, observer.calls)
}

func requireSameError(t *testing.T, want, got error) {
	t.Helper()
	if want == nil {
		require.NoError(t, got)
		return
	}
	require.Error(t, got)
	require.Equal(t, want.Error(), got.Error())
}
