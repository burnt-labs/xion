package types

import (
	"bytes"

	sdk "github.com/cosmos/cosmos-sdk/types"
)

// accountKeySignersKey is the context key under which the ante handler records
// the signers whose signature is by their registered keys.
type accountKeySignersKey struct{}

// WithAccountKeySigners returns ctx carrying the addresses whose signature on
// the transaction is by the keys they registered with MsgSetAccountKeys.
func WithAccountKeySigners(ctx sdk.Context, signers map[string]struct{}) sdk.Context {
	return ctx.WithValue(accountKeySignersKey{}, signers)
}

// SignedWithAccountKeys reports whether addr signs the transaction being
// executed with its registered keys. It is false when nothing was recorded.
func SignedWithAccountKeys(ctx sdk.Context, addr sdk.AccAddress) bool {
	signers, _ := ctx.Value(accountKeySignersKey{}).(map[string]struct{})
	_, ok := signers[string(addr)]
	return ok
}

// txMsgsKey is the context key under which the ante handler records the
// messages of the transaction being executed.
type txMsgsKey struct{}

// WithTxMsgs returns ctx carrying the transaction's own messages.
func WithTxMsgs(ctx sdk.Context, msgs []sdk.Msg) sdk.Context {
	return ctx.WithValue(txMsgsKey{}, msgs)
}

// IsTxMsg reports whether msg is one of the transaction's own messages, which
// its signers signed for. A message dispatched while the transaction runs
// (authz MsgExec, a contract, interchain accounts, governance) is not, even
// when it acts for one of the transaction's signers: the signer checks above
// and below look at the transaction, and cannot tell the two apart.
//
// It compares identity, not content: msg must be the decoded message itself.
func IsTxMsg(ctx sdk.Context, msg sdk.Msg) bool {
	msgs, _ := ctx.Value(txMsgsKey{}).([]sdk.Msg)
	for _, own := range msgs {
		if own == msg {
			return true
		}
	}
	return false
}

// txSignersKey is the context key under which the ante handler records the
// signers of the transaction being executed.
type txSignersKey struct{}

// WithTxSigners returns ctx carrying the addresses that sign the transaction
// itself. The ante handler sets it, and the messages of that transaction see
// it. So do messages dispatched while it runs (authz MsgExec, a contract,
// interchain accounts, governance), whose own signer may or may not be among
// these addresses. IsTxMsg tells the two apart.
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
