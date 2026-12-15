package abstractaccount

import (
	sdk "github.com/cosmos/cosmos-sdk/types"
)

// CheckClassicalPolicy exposes checkClassicalPolicy to the external test
// package.
func (d BeforeTxDecorator) CheckClassicalPolicy(ctx sdk.Context, tx sdk.Tx, simulate bool) error {
	return d.checkClassicalPolicy(ctx, tx, simulate)
}
