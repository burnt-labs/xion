package abstractaccount

import (
	sdk "github.com/cosmos/cosmos-sdk/types"
)

// CheckClassicalPolicy exposes checkClassicalPolicy to the external test
// package.
func (d BeforeTxDecorator) CheckClassicalPolicy(ctx sdk.Context, tx sdk.Tx, simulate bool) error {
	return d.checkClassicalPolicy(ctx, tx, simulate)
}

// TouchedContracts exposes touchedContracts to the external test package.
func TouchedContracts(msgs []sdk.Msg) []sdk.AccAddress {
	return touchedContracts(msgs, 0, map[string]struct{}{}, nil)
}
