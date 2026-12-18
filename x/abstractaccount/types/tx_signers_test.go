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
