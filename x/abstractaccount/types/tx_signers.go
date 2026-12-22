package types

import (
	"bytes"

	sdk "github.com/cosmos/cosmos-sdk/types"
)

// txSignersKey is the context key under which the ante handler records the
// signers of the transaction being executed.
type txSignersKey struct{}

// WithTxSigners returns ctx carrying the addresses that sign the transaction
// itself. The ante handler sets it, and the messages of that transaction see
// it. A message dispatched on someone's behalf (authz MsgExec, a contract,
// interchain accounts, governance) runs as its signer without that signer
// being among these addresses.
func WithTxSigners(ctx sdk.Context, signers [][]byte) sdk.Context {
	return ctx.WithValue(txSignersKey{}, signers)
}

// IsTxSigner reports whether addr signs the transaction being executed. It is
// false when no signers were recorded.
func IsTxSigner(ctx sdk.Context, addr sdk.AccAddress) bool {
	signers, _ := ctx.Value(txSignersKey{}).([][]byte)
	for _, signer := range signers {
		if bytes.Equal(signer, addr) {
			return true
		}
	}
	return false
}
