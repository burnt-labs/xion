package abstractaccount

import (
	"fmt"

	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	txsigning "github.com/cosmos/cosmos-sdk/types/tx/signing"

	"github.com/burnt-labs/xion/x/abstractaccount/types"
)

// TxObserver sees every abstract-account tx after the contract's before_tx ran. It must not
// return errors, panic, or touch ctx's gas meter, event manager or stores.
type TxObserver interface {
	ObserveBeforeTx(ctx sdk.Context, tx sdk.Tx, signerAcc *types.AbstractAccount,
		sig *txsigning.SignatureV2, simulate bool, contractErr error, contractGas storetypes.Gas)
}

// BeforeTxOption configures a BeforeTxDecorator.
type BeforeTxOption func(*BeforeTxDecorator)

// WithTxObserver hands every abstract-account tx to o after the account
// contract's before_tx call. The observer cannot change the tx's outcome.
func WithTxObserver(o TxObserver) BeforeTxOption {
	return func(d *BeforeTxDecorator) {
		d.observer = o
	}
}

// observe passes the before_tx result to the observer, if one is set. A
// panic in the observer is logged and swallowed so that it can never change
// the result of the ante chain.
func (d BeforeTxDecorator) observe(
	ctx sdk.Context, tx sdk.Tx, signerAcc *types.AbstractAccount,
	sig *txsigning.SignatureV2, simulate bool, contractErr error, contractGas storetypes.Gas,
) {
	if d.observer == nil {
		return
	}
	defer func() {
		if r := recover(); r != nil {
			d.aak.Logger(ctx).Error("abstractaccount observer panic", "panic", fmt.Sprint(r))
		}
	}()
	d.observer.ObserveBeforeTx(ctx, tx, signerAcc, sig, simulate, contractErr, contractGas)
}
