package testlib

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestEffectiveDep(t *testing.T) {
	t.Parallel()

	require.Equal(t, "github.com/cosmos/ibc-go/v11@v11.2.0",
		effectiveDep("github.com/cosmos/ibc-go/v11@v11.2.0"))
	require.Equal(t, "github.com/cosmos/ibc-go/v11@v11.0.0-20261019144822-2757a8778d05",
		effectiveDep("github.com/cosmos/ibc-go/v11@v11.2.0 => github.com/cosmos/ibc-go/v11@v11.0.0-20261019144822-2757a8778d05"))
}

func TestHarnessModuleVersionFindsIBCGo(t *testing.T) {
	t.Parallel()

	got, err := HarnessModuleVersion(IBCGoModule)
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(got, IBCGoModule+"@"), got)

	_, err = HarnessModuleVersion("example.com/not/a/dependency")
	require.Error(t, err)
}

func TestExportedSendSequences(t *testing.T) {
	t.Parallel()

	doc := []byte(`{"app_state":{"ibc":{"channel_genesis":{"send_sequences":[
		{"port_id":"transfer","channel_id":"channel-0","sequence":"42"},
		{"port_id":"transfer","channel_id":"channel-1","sequence":43}]}}}}`)
	got, err := ExportedSendSequences(doc)
	require.NoError(t, err)
	require.Equal(t, map[ChannelEnd]uint64{
		{PortID: "transfer", ChannelID: "channel-0"}: 42,
		{PortID: "transfer", ChannelID: "channel-1"}: 43,
	}, got)

	empty, err := ExportedSendSequences([]byte(`{"app_state":{"ibc":{"channel_genesis":{}}}}`))
	require.NoError(t, err)
	require.Empty(t, empty)
}
