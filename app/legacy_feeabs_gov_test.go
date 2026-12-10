package app

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	abci "github.com/cometbft/cometbft/abci/types"

	gogoproto "github.com/cosmos/gogoproto/proto"

	sdkmath "cosmossdk.io/math"

	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	simtestutil "github.com/cosmos/cosmos-sdk/testutil/sims"
	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"
	"github.com/cosmos/cosmos-sdk/types/query"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	govkeeper "github.com/cosmos/cosmos-sdk/x/gov/keeper"
	govv1 "github.com/cosmos/cosmos-sdk/x/gov/types/v1"

	legacyfeeabs "github.com/burnt-labs/xion/app/legacy/feeabs"
)

const legacyFeeabsGovAuthority = "xion10d07y265gmmuvt4z0w9aw880jnsr700jctf8qc"

// legacyFeeabsHostZone is shaped like the host zone mainnet proposal 38 added.
var legacyFeeabsHostZone = legacyfeeabs.HostChainFeeAbsConfig{
	IbcDenom:                "ibc/ED07A3391A112B175915CD8FAF43A2DA8E4790EDE12566649D0C2F97716B8518",
	OsmosisPoolTokenDenomIn: "uosmo",
	PoolId:                  1,
	Status:                  legacyfeeabs.HostChainFeeAbsStatus_HOST_CHAIN_FEE_ABS_STATUS_UPDATED,
}

// legacyFeeabsMsgs returns one populated value of each of the seven retired
// fee abstraction sdk.Msg types, signed by signer.
func legacyFeeabsMsgs(signer string) []sdk.Msg {
	return []sdk.Msg{
		&legacyfeeabs.MsgSendQueryIbcDenomTWAP{Sender: signer},
		&legacyfeeabs.MsgSwapCrossChain{Sender: signer, IbcDenom: legacyFeeabsHostZone.IbcDenom},
		&legacyfeeabs.MsgFundFeeAbsModuleAccount{Sender: signer, Amount: sdk.NewCoins(sdk.NewInt64Coin("uxion", 1000))},
		&legacyfeeabs.MsgUpdateParams{Authority: signer, Params: legacyfeeabs.Params{
			NativeIbcedInOsmosis:         "ibc/C053D637CCA2A2BA030E2C5EE1B28A16F71CCB0E45E8BE52766DC1B241B77878",
			OsmosisQueryTwapPath:         "/osmosis.twap.v1beta1.Query/ArithmeticTwapToNow",
			ChainName:                    "xion-mainnet-1",
			IbcTransferChannel:           "channel-1",
			IbcQueryIcqChannel:           "channel-2",
			OsmosisCrosschainSwapAddress: "osmo1crosschainswap",
		}},
		&legacyfeeabs.MsgAddHostZone{Authority: signer, HostChainConfig: legacyFeeabsHostZone},
		&legacyfeeabs.MsgUpdateHostZone{Authority: signer, HostChainConfig: legacyFeeabsHostZone},
		&legacyfeeabs.MsgRemoveHostZone{Authority: signer, IbcDenom: legacyFeeabsHostZone.IbcDenom},
	}
}

// legacyFeeabsContents returns one populated value of each of the three
// retired fee abstraction v1beta1 proposal Content types.
func legacyFeeabsContents() []gogoproto.Message {
	zone := legacyFeeabsHostZone
	return []gogoproto.Message{
		&legacyfeeabs.AddHostZoneProposal{Title: "add host zone", Description: "osmosis", HostChainConfig: &zone},
		&legacyfeeabs.DeleteHostZoneProposal{Title: "delete host zone", Description: "osmosis", IbcDenom: zone.IbcDenom},
		&legacyfeeabs.SetHostZoneProposal{Title: "set host zone", Description: "osmosis", HostChainConfig: &zone},
	}
}

// legacyFeeabsTypeURLs returns the type URLs a proposal stored on chain may
// carry for msg: the current one and the alias from before the proto package
// was renamed.
func legacyFeeabsTypeURLs(msg gogoproto.Message) []string {
	name := gogoproto.MessageName(msg)
	return []string{
		"/" + name,
		"/feeabstraction." + strings.TrimPrefix(name, "xion."),
	}
}

// TestLegacyFeeabsGovQueries stores proposals whose messages are the retired
// fee abstraction types, under both type URL forms, the way governance history
// on xion-mainnet-1 and xion-testnet-2 holds them. The real gov query server
// must return each one alone and all of them through a paginated listing,
// with every message decoded intact.
func TestLegacyFeeabsGovQueries(t *testing.T) {
	type fixture struct {
		typeURL string // URL of the fee abstraction type as stored
		wire    []byte // the fee abstraction message's protobuf bytes
		want    gogoproto.Message
		content bool // carried by MsgExecLegacyContent rather than as a Msg
	}

	var fixtures []fixture
	for _, msg := range legacyFeeabsMsgs(legacyFeeabsGovAuthority) {
		wire, err := gogoproto.Marshal(msg)
		require.NoError(t, err)
		for _, url := range legacyFeeabsTypeURLs(msg) {
			fixtures = append(fixtures, fixture{typeURL: url, wire: wire, want: msg})
		}
	}
	for _, content := range legacyFeeabsContents() {
		wire, err := gogoproto.Marshal(content)
		require.NoError(t, err)
		for _, url := range legacyFeeabsTypeURLs(content) {
			fixtures = append(fixtures, fixture{typeURL: url, wire: wire, want: content, content: true})
		}
	}
	require.Len(t, fixtures, 20)

	gapp := Setup(t)
	ctx := gapp.NewContext(false)
	server := govkeeper.NewQueryServer(&gapp.GovKeeper)

	for i, f := range fixtures {
		// Anys built from raw bytes, as read back from the store. Never use
		// NewAnyWithValue here: its cached value would skip the decode under test.
		stored := &codectypes.Any{TypeUrl: f.typeURL, Value: f.wire}
		if f.content {
			exec, err := gogoproto.Marshal(&govv1.MsgExecLegacyContent{Content: stored, Authority: legacyFeeabsGovAuthority})
			require.NoError(t, err)
			stored = &codectypes.Any{TypeUrl: "/cosmos.gov.v1.MsgExecLegacyContent", Value: exec}
		}
		id := uint64(i + 1)
		require.NoError(t, gapp.GovKeeper.Proposals.Set(ctx, id, govv1.Proposal{
			Id:       id,
			Status:   govv1.StatusPassed,
			Messages: []*codectypes.Any{stored},
		}))
	}

	// checkDecoded asserts that a queried proposal carries fixture f's message,
	// decoded to the right type with its bytes and fields intact. Decoding
	// reports a message stored under the old /feeabstraction.* alias under the
	// current /xion.feeabs.* URL, in the response and in its JSON rendering.
	checkDecoded := func(t *testing.T, f fixture, proposal *govv1.Proposal) {
		t.Helper()
		reported := "/" + gogoproto.MessageName(f.want)
		msgs, err := proposal.GetMsgs()
		require.NoError(t, err)
		require.Len(t, msgs, 1)

		var got gogoproto.Message = msgs[0]
		if f.content {
			exec, ok := msgs[0].(*govv1.MsgExecLegacyContent)
			require.True(t, ok, "message is %T", msgs[0])
			require.Equal(t, reported, exec.Content.TypeUrl)
			got, ok = exec.Content.GetCachedValue().(gogoproto.Message)
			require.True(t, ok, "content is %T", exec.Content.GetCachedValue())
		} else {
			require.Equal(t, reported, proposal.Messages[0].TypeUrl)
		}
		require.Equal(t, f.want, got)
		wire, err := gogoproto.Marshal(got)
		require.NoError(t, err)
		require.Equal(t, f.wire, wire)

		rendered, err := gapp.AppCodec().MarshalJSON(proposal)
		require.NoError(t, err)
		var decoded struct {
			Messages []struct {
				Type    string `json:"@type"`
				Content *struct {
					Type string `json:"@type"`
				} `json:"content"`
			} `json:"messages"`
		}
		require.NoError(t, json.Unmarshal(rendered, &decoded))
		require.Len(t, decoded.Messages, 1)
		if f.content {
			require.Equal(t, "/cosmos.gov.v1.MsgExecLegacyContent", decoded.Messages[0].Type)
			require.NotNil(t, decoded.Messages[0].Content)
			require.Equal(t, reported, decoded.Messages[0].Content.Type)
		} else {
			require.Equal(t, reported, decoded.Messages[0].Type)
		}
	}

	for i, f := range fixtures {
		t.Run("single "+f.typeURL, func(t *testing.T) {
			single, err := server.Proposal(ctx, &govv1.QueryProposalRequest{ProposalId: uint64(i + 1)})
			require.NoError(t, err)
			require.Equal(t, uint64(i+1), single.Proposal.Id)
			checkDecoded(t, f, single.Proposal)
		})
	}

	var (
		listed []*govv1.Proposal
		pages  int
		key    []byte
	)
	for {
		page, err := server.Proposals(ctx, &govv1.QueryProposalsRequest{
			Pagination: &query.PageRequest{Limit: 7, Key: key},
		})
		require.NoError(t, err)
		require.LessOrEqual(t, len(page.Proposals), 7)
		_, err = gapp.AppCodec().MarshalJSON(page)
		require.NoError(t, err)
		listed = append(listed, page.Proposals...)
		pages++
		require.NotNil(t, page.Pagination)
		if len(page.Pagination.NextKey) == 0 {
			break
		}
		key = page.Pagination.NextKey
	}
	require.Equal(t, 3, pages)
	require.Len(t, listed, len(fixtures))
	for i, f := range fixtures {
		require.Equal(t, uint64(i+1), listed[i].Id)
		checkDecoded(t, f, listed[i])
	}
}

// TestLegacyFeeabsMsgHasNoHandler checks that the retired fee abstraction
// types decode but can never execute: no Msg service handler exists under
// either type URL, and gov has no legacy route for their proposal contents.
func TestLegacyFeeabsMsgHasNoHandler(t *testing.T) {
	gapp := Setup(t)
	router := gapp.MsgServiceRouter()

	msgs := legacyFeeabsMsgs(legacyFeeabsGovAuthority)
	require.Len(t, msgs, 7)
	for _, msg := range msgs {
		require.Nil(t, router.Handler(msg), "%T", msg)
		for _, url := range legacyFeeabsTypeURLs(msg) {
			require.Nil(t, router.HandlerByTypeURL(url), url)
		}
	}

	contents := legacyFeeabsContents()
	require.Len(t, contents, 3)
	for _, content := range contents {
		route := content.(interface{ ProposalRoute() string }).ProposalRoute()
		require.False(t, gapp.GovKeeper.LegacyRouter().HasRoute(route), "%T routes to %q", content, route)
	}
}

// TestLegacyFeeabsMsgTxRejected sends each retired fee abstraction Msg in a
// signed transaction from a funded account. CheckTx and block execution both
// reject it for having no handler, while a bank send from the same account in
// the same block succeeds.
func TestLegacyFeeabsMsgTxRejected(t *testing.T) {
	priv := secp256k1.GenPrivKey()
	addr := sdk.AccAddress(priv.PubKey().Address())
	coins := sdk.NewCoins(sdk.NewCoin(sdk.DefaultBondDenom, sdkmath.NewInt(1_000_000_000)))
	gapp := SetupWithBalances(t, []banktypes.Balance{{Address: addr.String(), Coins: coins}})
	ctx := gapp.NewContext(false)
	acc := gapp.AccountKeeper.GetAccount(ctx, addr)
	require.NotNil(t, acc)

	txCfg := gapp.TxConfig()
	encode := func(msg sdk.Msg, seq uint64) []byte {
		tx, err := simtestutil.GenSignedMockTx(
			rand.New(rand.NewSource(int64(seq))),
			txCfg,
			[]sdk.Msg{msg},
			sdk.NewCoins(),
			simtestutil.DefaultGenTxGas,
			"testing",
			[]uint64{acc.GetAccountNumber()},
			[]uint64{seq},
			priv,
		)
		require.NoError(t, err)
		bz, err := txCfg.TxEncoder()(tx)
		require.NoError(t, err)
		return bz
	}

	control := encode(&banktypes.MsgSend{
		FromAddress: addr.String(),
		ToAddress:   RandomAccAddress().String(),
		Amount:      sdk.NewCoins(sdk.NewInt64Coin(sdk.DefaultBondDenom, 1)),
	}, acc.GetSequence())
	checked, err := gapp.CheckTx(&abci.RequestCheckTx{Tx: control, Type: abci.CheckTxType_New})
	require.NoError(t, err)
	require.Zero(t, checked.Code, checked.Log)

	msgs := legacyFeeabsMsgs(addr.String())
	txs := [][]byte{control}
	for _, msg := range msgs {
		// The rejection comes before the ante handler, so the sequence is never
		// consumed; the next sequence after the control send is always valid.
		bz := encode(msg, acc.GetSequence()+1)
		checked, err := gapp.CheckTx(&abci.RequestCheckTx{Tx: bz, Type: abci.CheckTxType_New})
		require.NoError(t, err)
		require.Equal(t, sdkerrors.ErrUnknownRequest.ABCICode(), checked.Code, "%T: %s", msg, checked.Log)
		require.Contains(t, checked.Log, "no message handler found")
		txs = append(txs, bz)
	}

	res, err := gapp.FinalizeBlock(&abci.RequestFinalizeBlock{
		Height: gapp.LastBlockHeight() + 1,
		Time:   time.Now().UTC(),
		Txs:    txs,
	})
	require.NoError(t, err)
	require.Len(t, res.TxResults, len(txs))
	require.Zero(t, res.TxResults[0].Code, res.TxResults[0].Log)
	for i, msg := range msgs {
		result := res.TxResults[i+1]
		require.Equal(t, sdkerrors.ErrUnknownRequest.Codespace(), result.Codespace, "%T", msg)
		require.Equal(t, sdkerrors.ErrUnknownRequest.ABCICode(), result.Code, "%T: %s", msg, result.Log)
		require.Contains(t, result.Log, fmt.Sprintf("no message handler found for %T", msg))
	}
}
