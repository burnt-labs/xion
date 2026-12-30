package e2e_ibc

import (
	"context"
	"encoding/json"
	"strconv"
	"testing"
	"time"

	"github.com/burnt-labs/xion/app"
	"github.com/burnt-labs/xion/e2e_tests/testlib"

	"cosmossdk.io/math"
	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"
	govv1 "github.com/cosmos/cosmos-sdk/x/gov/types/v1"
	"github.com/cosmos/interchaintest/v11/conformance"
	"github.com/cosmos/interchaintest/v11/testutil"

	"github.com/cosmos/interchaintest/v11"
	"github.com/cosmos/interchaintest/v11/chain/cosmos"
	"github.com/cosmos/interchaintest/v11/ibc"
	"github.com/cosmos/interchaintest/v11/testreporter"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap/zaptest"
)

// TestIBCUpgrade runs a Xion software upgrade under live IBC traffic. It
// checks IBC conformance before and after the upgrade, and that the upgrade
// keeps the packet state existing channels carry: every channel's next send
// sequence must read the same after the upgrade, a new transfer on a channel
// used before the upgrade must take the next sequence and be acknowledged,
// and the sequences must survive a node restart and a genesis export and
// import.
func TestIBCUpgrade(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping in short mode")
	}

	t.Parallel()

	xionUpgradeName := app.UpgradeName

	// The "from" image: XION_FROM_IMAGE when CI pins it, otherwise the latest release.
	xionFromImageParts := testlib.RequireUpgradeFromImage(t, xionUpgradeName)

	xionToImageParts, err := testlib.GetXionImageTagComponents()
	require.NoError(t, err)
	require.Len(t, xionToImageParts, 2)

	xionImageTo := xionToImageParts[0]
	xionVersionTo := xionToImageParts[1]

	// Constants for the test
	// Blocks until the upgrade height; the proposal must pass first, so this
	// has to outlast the 10s voting period (9 blocks did not).
	haltHeightDelta := testlib.HaltHeightDelta
	blocksAfterUpgrade := int64(7)

	// Create chain specs using helper functions
	xionChainSpec := testlib.XionChainSpec(3, 1)
	xionChainSpec.Version = xionFromImageParts[1]
	xionChainSpec.Images = []ibc.DockerImage{{
		Repository: xionFromImageParts[0],
		Version:    xionFromImageParts[1],
		UIDGID:     "1000:1000",
	}}
	xionChainSpec.EncodingConfig = testlib.XionEncodingConfig(t)

	// Add additional genesis modifications for IBC test
	xionChainSpec.ChainConfig.ModifyGenesis = cosmos.ModifyGenesis(append(testlib.UpgradeGenesisKVMods,
		// Globalfee - specific to IBC tests
		cosmos.NewGenesisKV("app_state.globalfee.params.minimum_gas_prices", []map[string]string{{"denom": "uxion", "amount": "0"}}),
	))

	osmosisChainSpec := testlib.OsmosisChainSpec(1, 0)

	chains := interchaintest.CreateChainsWithChainSpecs(t, []*interchaintest.ChainSpec{
		xionChainSpec,
		osmosisChainSpec,
	})

	client, network := testlib.DockerSetup(t)

	chain, counterpartyChain := chains[0].(*cosmos.CosmosChain), chains[1].(*cosmos.CosmosChain)

	const (
		testPath    = "ibc-upgrade-test-testPath"
		relayerName = "relayer"
	)

	// Keep the default history window so restarts do not replay the initial handshake.
	rf := interchaintest.NewBuiltinRelayerFactory(
		ibc.CosmosRly,
		zaptest.NewLogger(t),
	)

	r := testlib.KeepRelayerLog(t, client, rf.Build(t, client, network))

	ic := interchaintest.NewInterchain().
		AddChain(chain).
		AddChain(counterpartyChain).
		AddRelayer(r, relayerName).
		AddLink(interchaintest.InterchainLink{
			Chain1:  chain,
			Chain2:  counterpartyChain,
			Relayer: r,
			Path:    testPath,
		})

	ctx := t.Context()

	rep := testreporter.NewNopReporter()

	require.NoError(t, ic.Build(ctx, rep.RelayerExecReporter(t), interchaintest.InterchainBuildOptions{
		TestName:  t.Name(),
		Client:    client,
		NetworkID: network,
		// BlockDatabaseFile: interchaintest.DefaultBlockDatabaseFilepath(),
		SkipPathCreation: false,
	}))
	t.Cleanup(func() {
		_ = ic.Close()
	})

	userFunds := math.NewInt(10_000_000_000)
	users := interchaintest.GetAndFundTestUsers(t, ctx, t.Name(), userFunds, chain, counterpartyChain)
	chainUser, counterpartyUser := users[0], users[1]

	// The transfer channel the path created; it carries traffic across the upgrade.
	transferChannel := findTransferChannel(t, ctx, r, rep, chain)
	t.Logf("transfer channel on %s: %s", chain.Config().ChainID, transferChannel)

	// deploy the account contract from abstract-account module, and pin it
	codeIDStr, err := chain.StoreContract(ctx, chainUser.FormattedAddress(),
		testlib.IntegrationTestPath("testdata", "contracts", "account_updatable-aarch64.wasm"))
	require.NoError(t, err)

	authority, err := chain.UpgradeQueryAuthority(ctx)
	require.NoError(t, err)
	codeID, err := strconv.Atoi(codeIDStr)
	require.NoError(t, err)

	pinCodeMsg := wasmtypes.MsgPinCodes{
		Authority: authority,
		CodeIDs:   []uint64{uint64(codeID)},
	}
	msg, err := chain.Config().EncodingConfig.Codec.MarshalInterfaceJSON(&pinCodeMsg)
	require.NoError(t, err)

	pinCodeTx, err := chain.SubmitProposal(ctx, chainUser.KeyName(), cosmos.TxProposalv1{
		Messages: []json.RawMessage{msg},
		Metadata: "",
		Deposit:  "100uxion",
		Title:    "Pin AA Contract Code",
		Summary:  "To verify that the wasm cache doesn't move or change during upgrade",
	})
	require.NoError(t, err)

	proposalID, err := strconv.Atoi(pinCodeTx.ProposalID)
	require.NoError(t, err)

	require.Eventuallyf(t, func() bool {
		proposalInfo, err := chain.GovQueryProposalV1(ctx, uint64(proposalID))
		if err != nil {
			require.NoError(t, err)
		} else {
			if proposalInfo.Status == govv1.StatusVotingPeriod {
				return true
			}
			t.Logf("Waiting for proposal to enter voting status VOTING, current status: %s", proposalInfo.Status)
		}
		return false
	}, time.Second*11, time.Second, "failed to reach status VOTING after 11s")

	err = chain.VoteOnProposalAllValidators(ctx, uint64(proposalID), cosmos.ProposalVoteYes)
	require.NoError(t, err)

	require.Eventuallyf(t, func() bool {
		proposalInfo, err := chain.GovQueryProposalV1(ctx, uint64(proposalID))
		if err != nil {
			require.NoError(t, err)
		} else {
			if proposalInfo.Status == govv1.StatusPassed {
				return true
			}
			t.Logf("Waiting for proposal to enter voting status PASSED, current status: %s", proposalInfo.Status)
		}
		return false
	}, time.Second*11, time.Second, "failed to reach status PASSED after 11s")

	// Send at least two acknowledged packets on the channel before the
	// upgrade, so its next send sequence is past the initial value of 1.
	for i := 0; i < 2; i++ {
		sendTransferAndRequireAck(t, ctx, chain, r, rep, testPath, transferChannel, chainUser, counterpartyUser.FormattedAddress())
	}

	// test IBC conformance before chain upgrade
	conformance.TestChainPair(t, ctx, client, network, chain, counterpartyChain, rf, rep, r, testPath)

	// Record every channel's next send sequence as the old binary reads it.
	preUpgradeSeqs := testlib.SnapshotNextSequenceSends(t, ctx, chain.GetNode())
	require.Contains(t, preUpgradeSeqs, transferChannel)
	require.Greater(t, preUpgradeSeqs[transferChannel], uint64(2),
		"transfer channel should have sent at least two packets before the upgrade")

	height, err := chain.Height(ctx)
	require.NoError(t, err, "error fetching height before submit upgrade proposal")

	haltHeight := height + haltHeightDelta

	proposal := cosmos.SoftwareUpgradeProposal{
		Deposit:     "500000000" + chain.Config().Denom, // greater than min deposit
		Title:       "Chain Upgrade 1",
		Name:        xionUpgradeName,
		Description: "First chain software upgrade",
		Height:      haltHeight,
	}

	upgradeTx, err := chain.UpgradeProposal(ctx, chainUser.KeyName(), proposal)
	require.NoError(t, err, "error submitting software upgrade proposal tx")

	propId, err := strconv.ParseUint(upgradeTx.ProposalID, 10, 64)
	require.NoError(t, err, "failed to convert proposal ID to uint64")

	err = chain.VoteOnProposalAllValidators(ctx, propId, cosmos.ProposalVoteYes)
	require.NoError(t, err, "failed to submit votes")

	_, err = cosmos.PollForProposalStatusV1(ctx, chain, height, height+haltHeightDelta, propId, govv1.StatusPassed)
	require.NoError(t, err, "proposal status did not change to passed in expected number of blocks")

	height, err = chain.Height(ctx)
	require.NoError(t, err, "error fetching height before upgrade")

	timeoutCtx, timeoutCtxCancel := context.WithTimeout(ctx, time.Second*45)
	defer timeoutCtxCancel()

	// this should timeout due to chain halt at upgrade height.
	_ = testutil.WaitForBlocks(timeoutCtx, int(haltHeight-height)+1, chain)

	height, err = chain.Height(ctx)
	require.NoError(t, err, "error fetching height after chain should have halted")

	// make sure that chain is halted
	require.Equal(t, haltHeight, height, "height is not equal to halt height")

	// bring down nodes to prepare for upgrade
	err = chain.StopAllNodes(ctx)
	require.NoError(t, err, "error stopping node(s)")

	// upgrade version on all nodes
	chain.UpgradeVersion(ctx, client, xionImageTo, xionVersionTo)

	// start all nodes back up.
	// validators reach consensus on first block after upgrade height
	// and chain block production resumes.
	err = chain.StartAllNodes(ctx)
	require.NoError(t, err, "error starting upgraded node(s)")

	timeoutCtx, timeoutCtxCancel = context.WithTimeout(ctx, time.Second*45)
	defer timeoutCtxCancel()

	err = testutil.WaitForBlocks(timeoutCtx, int(blocksAfterUpgrade), chain)
	require.NoError(t, err, "chain did not produce blocks after upgrade")

	// The new binary must read every channel's next send sequence unchanged.
	t.Log("checking next send sequences after the upgrade")
	testlib.RequireNextSequenceSends(t, ctx, chain.GetNode(), preUpgradeSeqs)

	// A new transfer on the pre-upgrade channel takes the next sequence and is acknowledged.
	packet := sendTransferAndRequireAck(t, ctx, chain, r, rep, testPath, transferChannel, chainUser, counterpartyUser.FormattedAddress())
	require.Equal(t, preUpgradeSeqs[transferChannel], packet.Sequence,
		"first transfer after the upgrade should use the channel's pre-upgrade next send sequence")
	wantSeqs := make(map[testlib.ChannelEnd]uint64, len(preUpgradeSeqs))
	for ch, seq := range preUpgradeSeqs {
		wantSeqs[ch] = seq
	}
	wantSeqs[transferChannel]++
	testlib.RequireNextSequenceSends(t, ctx, chain.GetNode(), wantSeqs)

	// Restart the nodes and export genesis while they are down.
	exportHeight, err := chain.Height(ctx)
	require.NoError(t, err, "error fetching height before export")
	require.NoError(t, chain.StopAllNodes(ctx), "error stopping nodes for restart and export")
	exported, err := chain.ExportState(ctx, exportHeight)
	require.NoError(t, err, "error exporting genesis at height %d", exportHeight)
	require.NoError(t, chain.StartAllNodes(ctx), "error restarting nodes")

	timeoutCtx, timeoutCtxCancel = context.WithTimeout(ctx, time.Second*45)
	defer timeoutCtxCancel()
	require.NoError(t, testutil.WaitForBlocks(timeoutCtx, 3, chain), "chain did not produce blocks after restart")

	t.Log("checking next send sequences after a restart")
	testlib.RequireNextSequenceSends(t, ctx, chain.GetNode(), wantSeqs)

	t.Log("checking send_sequences in the exported genesis")
	testlib.RequireExportedSendSequences(t, []byte(exported), wantSeqs)

	// The import runs in-process, so it only speaks for xiond when both
	// compile the same ibc-go.
	t.Log("checking send_sequences survive importing the exported genesis")
	testlib.RequireHarnessMatchesBinary(t, ctx, chain.GetNode(), testlib.IBCGoModule)
	testlib.RequireSendSequencesSurviveImport(t, []byte(exported), wantSeqs)

	// test IBC conformance after chain upgrade on same path
	conformance.TestChainPair(t, ctx, client, network, chain, counterpartyChain, rf, rep, r, testPath)
}

// findTransferChannel returns the chain's transfer channel created with the path.
func findTransferChannel(t *testing.T, ctx context.Context, r ibc.Relayer, rep *testreporter.Reporter, chain *cosmos.CosmosChain) testlib.ChannelEnd {
	t.Helper()
	channels, err := r.GetChannels(ctx, rep.RelayerExecReporter(t), chain.Config().ChainID)
	require.NoError(t, err)
	for _, c := range channels {
		if c.PortID == "transfer" {
			return testlib.ChannelEnd{PortID: c.PortID, ChannelID: c.ChannelID}
		}
	}
	t.Fatalf("no transfer channel on %s: %+v", chain.Config().ChainID, channels)
	return testlib.ChannelEnd{}
}

// sendTransferAndRequireAck sends a transfer over ch, relays it, and requires
// a successful acknowledgement back on the sending chain.
func sendTransferAndRequireAck(
	t *testing.T,
	ctx context.Context,
	chain *cosmos.CosmosChain,
	r ibc.Relayer,
	rep *testreporter.Reporter,
	pathName string,
	ch testlib.ChannelEnd,
	sender ibc.Wallet,
	receiver string,
) ibc.Packet {
	t.Helper()

	tx, err := chain.SendIBCTransfer(ctx, ch.ChannelID, sender.KeyName(), ibc.WalletAmount{
		Address: receiver,
		Denom:   chain.Config().Denom,
		Amount:  math.NewInt(1_000),
	}, ibc.TransferOptions{Port: ch.PortID})
	require.NoError(t, err, "transfer over %s", ch)
	require.NoError(t, tx.Validate(), "transfer over %s", ch)
	t.Logf("sent packet %s sequence %d at height %d", ch, tx.Packet.Sequence, tx.Height)

	require.NoError(t, r.Flush(ctx, rep.RelayerExecReporter(t), pathName, ch.ChannelID), "flush %s", ch)

	ack, err := testutil.PollForAck(ctx, chain, tx.Height, tx.Height+30, tx.Packet)
	require.NoError(t, err, "no acknowledgement for %s sequence %d", ch, tx.Packet.Sequence)
	require.Contains(t, string(ack.Acknowledgement), `"result"`,
		"acknowledgement for %s sequence %d is an error: %s", ch, tx.Packet.Sequence, string(ack.Acknowledgement))
	return tx.Packet
}
