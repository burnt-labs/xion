package app

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	abci "github.com/cometbft/cometbft/abci/types"

	"cosmossdk.io/math"

	cryptotypes "github.com/cosmos/cosmos-sdk/crypto/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/tx/signing"
	authsigning "github.com/cosmos/cosmos-sdk/x/auth/signing"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
)

// signUnorderedTransfer returns an encoded, signed unordered transfer of amount
// stake from payer to recipient that times out at timeout.
func signUnorderedTransfer(t *testing.T, gapp *WasmApp, ctx sdk.Context, payer, recipient sdk.AccAddress, payerPriv cryptotypes.PrivKey, amount int64, timeout time.Time) []byte {
	t.Helper()
	txCfg := gapp.TxConfig()
	account := gapp.AccountKeeper.GetAccount(ctx, payer)
	require.NotNil(t, account)

	builder := txCfg.NewTxBuilder()
	require.NoError(t, builder.SetMsgs(&banktypes.MsgSend{
		FromAddress: payer.String(),
		ToAddress:   recipient.String(),
		Amount:      sdk.NewCoins(sdk.NewInt64Coin("stake", amount)),
	}))
	builder.SetGasLimit(300_000)
	builder.SetFeeAmount(sdk.NewCoins(sdk.NewInt64Coin("stake", 7_500)))
	builder.SetUnordered(true)
	builder.SetTimeoutTimestamp(timeout)

	// Unordered txs are signed with sequence 0.
	signMode := signing.SignMode_SIGN_MODE_DIRECT
	sig := signing.SignatureV2{
		PubKey:   payerPriv.PubKey(),
		Data:     &signing.SingleSignatureData{SignMode: signMode},
		Sequence: 0,
	}
	require.NoError(t, builder.SetSignatures(sig))
	signBytes, err := authsigning.GetSignBytesAdapter(ctx, txCfg.SignModeHandler(), signMode, authsigning.SignerData{
		Address:       payer.String(),
		ChainID:       "testing",
		AccountNumber: account.GetAccountNumber(),
		Sequence:      0,
		PubKey:        payerPriv.PubKey(),
	}, builder.GetTx())
	require.NoError(t, err)
	sigBytes, err := payerPriv.Sign(signBytes)
	require.NoError(t, err)
	sig.Data = &signing.SingleSignatureData{SignMode: signMode, Signature: sigBytes}
	require.NoError(t, builder.SetSignatures(sig))

	txBytes, err := txCfg.TxEncoder()(builder.GetTx())
	require.NoError(t, err)
	return txBytes
}

// TestUnorderedTxRejectedAtExactTimeout runs unordered transfers through
// FinalizeBlock. The auth PreBlock removes every nonce whose timeout is at or
// before the block time, so a block whose time equals a tx's timeout must not
// accept that tx: neither a new one nor a second copy of one already executed,
// whose nonce that block's PreBlock has just removed.
func TestUnorderedTxRejectedAtExactTimeout(t *testing.T) {
	gapp, payer, recipient, payerPriv := setupBlockGasMeterApp(t, -1)
	ctx := gapp.NewContext(true)
	require.True(t, gapp.AccountKeeper.UnorderedTransactionsEnabled())

	// The genesis block time used by setupBlockGasMeterApp.
	genTime := time.Unix(1_800_000_000, 0).UTC()
	timeout := genTime.Add(2 * time.Second)
	proposer := ctx.BlockHeader().ProposerAddress

	finalize := func(blockTime time.Time, txs ...[]byte) *abci.ResponseFinalizeBlock {
		t.Helper()
		res, err := gapp.FinalizeBlock(&abci.RequestFinalizeBlock{
			Height:          gapp.LastBlockHeight() + 1,
			Time:            blockTime,
			Txs:             txs,
			ProposerAddress: proposer,
		})
		require.NoError(t, err)
		require.Len(t, res.TxResults, len(txs))
		_, err = gapp.Commit()
		require.NoError(t, err)
		return res
	}
	balance := func() math.Int {
		return gapp.BankKeeper.GetBalance(gapp.NewContext(true), recipient, "stake").Amount
	}
	hasNonce := func() bool {
		has, err := gapp.AccountKeeper.ContainsUnorderedNonce(gapp.NewContext(true), payer.Bytes(), timeout)
		require.NoError(t, err)
		return has
	}

	first := signUnorderedTransfer(t, gapp, ctx, payer, recipient, payerPriv, 1, timeout)
	fresh := signUnorderedTransfer(t, gapp, ctx, payer, recipient, payerPriv, 2, timeout)

	// A block one second before the timeout executes the tx and records its nonce.
	res := finalize(timeout.Add(-time.Second), first)
	require.Zero(t, res.TxResults[0].Code, res.TxResults[0].Log)
	require.Equal(t, math.NewInt(1), balance())
	require.True(t, hasNonce())

	// In the block whose time equals the timeout, PreBlock removes the nonce
	// and the ante handler rejects both a repeat of the executed tx and a
	// new tx with the same timeout.
	res = finalize(timeout, first, fresh)
	for i, txResult := range res.TxResults {
		require.NotZero(t, txResult.Code, "tx %d was accepted at its timeout", i)
		require.Contains(t, txResult.Log, "timeout_timestamp that has already passed", "tx %d", i)
	}
	require.Equal(t, math.NewInt(1), balance(), "a tx executed at its timeout")
	require.False(t, hasNonce(), "the nonce was not removed at its timeout")
}
