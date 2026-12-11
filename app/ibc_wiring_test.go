package app

import (
	"testing"

	"github.com/stretchr/testify/require"

	ibccallbacks "github.com/cosmos/ibc-go/v11/modules/apps/callbacks"
)

// TestTransferKeeperSendsThroughCallbacks pins the transfer stack's send path.
// The stack builder points the transfer keeper's ICS4 wrapper at the callbacks
// middleware, so packets sent by the transfer keeper go through the callbacks
// middleware's src_callback validation. Wiring the transfer keeper straight to
// the channel keeper would skip it.
func TestTransferKeeperSendsThroughCallbacks(t *testing.T) {
	gapp := Setup(t)

	w := gapp.TransferKeeper.GetICS4Wrapper()
	_, ok := w.(*ibccallbacks.IBCMiddleware)
	require.True(t, ok, "transfer keeper ICS4 wrapper is %T", w)
}
