package app

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	channeltypes "github.com/cosmos/ibc-go/v11/modules/core/04-channel/types"
	ibcexported "github.com/cosmos/ibc-go/v11/modules/core/exported"
	ibctypes "github.com/cosmos/ibc-go/v11/modules/core/types"

	sdk "github.com/cosmos/cosmos-sdk/types"
	upgradetypes "github.com/cosmos/cosmos-sdk/x/upgrade/types"
)

// Live xion chains (v32 through v34) keep an IBC channel's next send sequence
// under the IBC v2 key, which carries the channel ID only:
// "nextSequenceSend/" + "/" + channelID. The v1 layout,
// "nextSequenceSend/ports/<port>/channels/<channel>", holds nothing on chain.
// A binary that reads the v1 key finds no send sequence for any existing
// channel, so outbound packets fail and genesis export drops the sequences.
const (
	v34SendSeqKeyPrefix = "nextSequenceSend//"
	v1SendSeqKeyPrefix  = "nextSequenceSend/ports/"
)

var v34SendSequences = []struct {
	channelID string
	sequence  uint64
}{
	{"channel-0", 42},
	{"channel-1", 43},
}

func setOpenTransferChannel(ctx sdk.Context, gapp *WasmApp, channelID string) {
	counterparty := channeltypes.NewCounterparty("transfer", channelID)
	channel := channeltypes.NewChannel(channeltypes.OPEN, channeltypes.UNORDERED, counterparty, []string{"connection-0"}, "ics20-1")
	gapp.IBCKeeper.ChannelKeeper.SetChannel(ctx, "transfer", channelID, channel)
}

// TestV35UpgradeKeepsV34SendSequences writes two channels' next send sequences
// the way v34 stores them, runs the v35 upgrade handler, and checks that the
// channel keeper still finds both and that genesis export carries both.
func TestV35UpgradeKeepsV34SendSequences(t *testing.T) {
	gapp := Setup(t)
	_, err := gapp.Commit()
	require.NoError(t, err)

	// The check state is the state ExportAppStateAndValidators reads.
	ctx := gapp.NewContext(true)
	store := ctx.KVStore(gapp.GetKey(ibcexported.StoreKey))
	for _, s := range v34SendSequences {
		setOpenTransferChannel(ctx, gapp, s.channelID)
		store.Set([]byte(v34SendSeqKeyPrefix+s.channelID), sdk.Uint64ToBigEndian(s.sequence))
	}

	fromVM := gapp.ModuleManager.GetVersionMap()
	_, err = gapp.NextUpgradeHandler(ctx, upgradetypes.Plan{Name: UpgradeName, Height: ctx.BlockHeight()}, fromVM)
	require.NoError(t, err)

	for _, s := range v34SendSequences {
		got, found := gapp.IBCKeeper.ChannelKeeper.GetNextSequenceSend(ctx, "transfer", s.channelID)
		require.True(t, found, "no next send sequence for %s after the upgrade", s.channelID)
		require.Equal(t, s.sequence, got, "next send sequence for %s", s.channelID)
	}

	exported, err := gapp.ExportAppStateAndValidators(false, nil, nil)
	require.NoError(t, err)
	var appState map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(exported.AppState, &appState))
	var ibcGenesis ibctypes.GenesisState
	gapp.AppCodec().MustUnmarshalJSON(appState[ibcexported.ModuleName], &ibcGenesis)

	exportedSeqs := map[string]uint64{}
	for _, ps := range ibcGenesis.ChannelGenesis.SendSequences {
		require.Equal(t, "transfer", ps.PortId)
		exportedSeqs[ps.ChannelId] = ps.Sequence
	}
	require.Len(t, exportedSeqs, len(v34SendSequences), "exported send_sequences: %v", ibcGenesis.ChannelGenesis.SendSequences)
	for _, s := range v34SendSequences {
		require.Equal(t, s.sequence, exportedSeqs[s.channelID], "exported send sequence for %s", s.channelID)
	}
}

// TestChannelKeeperWritesSendSequenceUnderV34Key guards the store layout
// itself: whatever ibc-go version the binary builds, the channel keeper must
// write a channel's next send sequence under the key live chains already use
// and never under the v1 key. An ibc-go bump that moves the key without a
// store migration fails here instead of on chain.
func TestChannelKeeperWritesSendSequenceUnderV34Key(t *testing.T) {
	gapp := Setup(t)
	ctx := gapp.NewContext(false)

	gapp.IBCKeeper.ChannelKeeper.SetNextSequenceSend(ctx, "transfer", "channel-7", 99)

	store := ctx.KVStore(gapp.GetKey(ibcexported.StoreKey))
	require.Equal(t, sdk.Uint64ToBigEndian(99), store.Get([]byte(v34SendSeqKeyPrefix+"channel-7")),
		"next send sequence not stored under the v2 key live chains use")

	iter := store.Iterator([]byte(v1SendSeqKeyPrefix), storePrefixEnd(v1SendSeqKeyPrefix))
	defer iter.Close()
	if iter.Valid() {
		t.Fatalf("next send sequence stored under the v1 key %q", string(iter.Key()))
	}
}

func storePrefixEnd(prefix string) []byte {
	end := []byte(prefix)
	end[len(end)-1]++
	return end
}
