package types_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/burnt-labs/xion/x/abstractaccount/types"
)

func TestTxSigners(t *testing.T) {
	signer := sdk.AccAddress("signer______________")
	other := sdk.AccAddress("other_______________")
	ctx := sdk.Context{}.WithContext(context.Background())

	require.False(t, types.IsTxSigner(ctx, signer), "nothing recorded")

	ctx = types.WithTxSigners(ctx, [][]byte{other, signer})
	require.True(t, types.IsTxSigner(ctx, signer))
	require.True(t, types.IsTxSigner(ctx, other))
	require.False(t, types.IsTxSigner(ctx, sdk.AccAddress("granter_____________")))

	require.False(t, types.IsTxSigner(types.WithTxSigners(ctx, nil), signer), "recorded empty")
}

func TestIsTxMsg(t *testing.T) {
	ctx := sdk.Context{}.WithContext(context.Background())
	own := &types.MsgGuardianApprove{Guardian: "a"}
	second := &types.MsgGuardianApprove{Guardian: "b"}
	dispatched := &types.MsgGuardianApprove{Guardian: "a"}

	require.False(t, types.IsTxMsg(ctx, own), "nothing recorded")

	ctx = types.WithTxMsgs(ctx, []sdk.Msg{own, second})
	require.True(t, types.IsTxMsg(ctx, own))
	require.True(t, types.IsTxMsg(ctx, second))
	require.Equal(t, own, dispatched)
	require.False(t, types.IsTxMsg(ctx, dispatched), "a copy with the same content is not the transaction's message")
}
