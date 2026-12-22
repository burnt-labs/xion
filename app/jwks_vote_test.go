package app

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"math/rand"
	"strings"
	"testing"
	"time"

	"github.com/cloudflare/circl/sign/mldsa/mldsa65"
	"github.com/stretchr/testify/require"

	abci "github.com/cometbft/cometbft/abci/types"
	cmtcrypto "github.com/cometbft/cometbft/crypto"
	cmted25519 "github.com/cometbft/cometbft/crypto/ed25519"
	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"
	cmttypes "github.com/cometbft/cometbft/types"

	protoio "github.com/cosmos/gogoproto/io"

	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	cryptotypes "github.com/cosmos/cosmos-sdk/crypto/types"
	simtestutil "github.com/cosmos/cosmos-sdk/testutil/sims"
	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"

	jwkabci "github.com/burnt-labs/xion/x/jwk/abci"
	jwktypes "github.com/burnt-labs/xion/x/jwk/types"
)

const veChainID = "jwks-vote-test"

// veHarness drives a WasmApp through PrepareProposal, ProcessProposal,
// FinalizeBlock and Commit as four equal-power validators with real
// vote-extension signatures. Vote extensions are enabled from height 2, and
// trusted issuer "test" starts with key set k1 committed in genesis.
type veHarness struct {
	app    *WasmApp
	vals   []*cmttypes.Validator // CometBFT commit order
	privs  map[string]cmtcrypto.PrivKey
	valSet *cmttypes.ValidatorSet
	k1, k2 *jwktypes.CanonicalJWKS
	k3     *jwktypes.CanonicalJWKS
	payer  sdk.AccAddress
	payKey cryptotypes.PrivKey
	sent   uint64
}

// veKeySet returns a canonical set of n ML-DSA-65 keys derived from seed.
func veKeySet(t *testing.T, seed byte, n int) *jwktypes.CanonicalJWKS {
	t.Helper()
	members := make([]string, 0, n)
	for i := 0; i < n; i++ {
		pk, _ := mldsa65.NewKeyFromSeed(&[32]byte{seed, byte(i)})
		bz, err := json.Marshal(map[string]string{"kty": "AKP", "alg": "ML-DSA-65", "pub": base64.RawURLEncoding.EncodeToString(pk.Bytes())})
		require.NoError(t, err)
		members = append(members, string(bz))
	}
	set, err := jwktypes.ParseTrackedJWKS([]byte(`{"keys":[`+strings.Join(members, ",")+`]}`), jwktypes.MaxTrackedKeysHardCap)
	require.NoError(t, err)
	return set
}

func newVEHarness(t *testing.T, observationInterval uint64) *veHarness {
	t.Helper()
	h := &veHarness{
		privs: map[string]cmtcrypto.PrivKey{},
		k1:    veKeySet(t, 1, 1),
		k2:    veKeySet(t, 2, 2),
		k3:    veKeySet(t, 3, 1),
	}
	validators := make([]*cmttypes.Validator, 4)
	for i := range validators {
		priv := cmted25519.GenPrivKey()
		validators[i] = cmttypes.NewValidator(priv.PubKey(), 10)
		h.privs[string(priv.PubKey().Address())] = priv
	}
	h.valSet = cmttypes.NewValidatorSet(validators)
	h.vals = h.valSet.Validators

	h.payKey = secp256k1.GenPrivKey()
	h.payer = sdk.AccAddress(h.payKey.PubKey().Address())
	acc := authtypes.NewBaseAccount(h.payer, h.payKey.PubKey(), 0, 0)
	balance := banktypes.Balance{Address: h.payer.String(), Coins: sdk.NewCoins(sdk.NewInt64Coin(sdk.DefaultBondDenom, 1_000_000_000_000))}

	h.app = SetupWithGenesisValSetVE(t, h.valSet, []authtypes.GenesisAccount{acc}, veChainID, nil, 2, func(app *WasmApp, gs GenesisState) {
		var jwkGen jwktypes.GenesisState
		cdc := app.AppCodec()
		cdc.MustUnmarshalJSON(gs[jwktypes.ModuleName], &jwkGen)
		jwkGen.Params.ObservationRecordInterval = observationInterval
		jwkGen.TrustedIssuers = []jwktypes.TrustedIssuer{{Id: "test", JwksUri: "https://jwks.example/jwks"}}
		jwkGen.TrackedJwks = []jwktypes.TrackedJWKS{{
			IssuerId:    "test",
			Keys:        h.k1.Keys,
			SetHash:     h.k1.Hash[:],
			UpdatedTime: VEGenesisTime,
		}}
		gs[jwktypes.ModuleName] = cdc.MustMarshalJSON(&jwkGen)
	}, balance)
	return h
}

// ext encodes a vote extension reporting set for "test"; nil means empty.
func (h *veHarness) ext(t *testing.T, set *jwktypes.CanonicalJWKS) []byte {
	t.Helper()
	if set == nil {
		return []byte{}
	}
	bz, err := (&jwktypes.JWKSVoteExtension{Version: 1, Observations: []jwktypes.IssuerObservation{{
		IssuerId: "test", SetHash: set.Hash[:], CanonicalJwks: set.Bytes,
	}}}).Marshal()
	require.NoError(t, err)
	return bz
}

// signedExtCommit returns the extended commit a proposer at height receives:
// the height-1 votes in commit order, each committed vote's extension signed
// over the CanonicalVoteExtension bytes ValidateVoteExtensions checks.
func (h *veHarness) signedExtCommit(t *testing.T, height int64, exts [][]byte) abci.ExtendedCommitInfo {
	t.Helper()
	eci := abci.ExtendedCommitInfo{Round: 0}
	for i, v := range h.vals {
		vote := abci.ExtendedVoteInfo{
			Validator:   abci.Validator{Address: v.Address, Power: v.VotingPower},
			BlockIdFlag: cmtproto.BlockIDFlagCommit,
		}
		if exts != nil {
			var buf bytes.Buffer
			require.NoError(t, protoio.NewDelimitedWriter(&buf).WriteMsg(&cmtproto.CanonicalVoteExtension{
				Extension: exts[i], Height: height - 1, Round: 0, ChainId: veChainID,
			}))
			sig, err := h.privs[string(v.Address)].Sign(buf.Bytes())
			require.NoError(t, err)
			vote.VoteExtension = exts[i]
			vote.ExtensionSignature = sig
		}
		eci.Votes = append(eci.Votes, vote)
	}
	return eci
}

func lastCommitFromExt(eci abci.ExtendedCommitInfo) abci.CommitInfo {
	ci := abci.CommitInfo{Round: eci.Round}
	for _, v := range eci.Votes {
		ci.Votes = append(ci.Votes, abci.VoteInfo{Validator: v.Validator, BlockIdFlag: v.BlockIdFlag})
	}
	return ci
}

func (h *veHarness) height() int64 { return h.app.LastBlockHeight() + 1 }

func (h *veHarness) blockTime(height int64) time.Time {
	return VEGenesisTime.Add(time.Duration(height-1) * 5 * time.Second)
}

func blockHash(height int64) []byte {
	var b [8]byte
	binary.BigEndian.PutUint64(b[:], uint64(height))
	sum := sha256.Sum256(append([]byte("jwks-vote-test/"), b[:]...))
	return sum[:]
}

// commitExts returns the extended commit for the next block: exts signed
// when vote extensions were enabled for the previous height, none before.
func (h *veHarness) commitExts(t *testing.T, exts [][]byte) abci.ExtendedCommitInfo {
	t.Helper()
	if h.height() <= 2 {
		return h.signedExtCommit(t, h.height(), nil)
	}
	if exts == nil {
		exts = [][]byte{{}, {}, {}, {}}
	}
	return h.signedExtCommit(t, h.height(), exts)
}

func (h *veHarness) prepare(t *testing.T, eci abci.ExtendedCommitInfo, txs [][]byte, maxTxBytes int64) [][]byte {
	t.Helper()
	height := h.height()
	resp, err := h.app.PrepareProposal(&abci.RequestPrepareProposal{
		Height: height, Time: h.blockTime(height), MaxTxBytes: maxTxBytes, Txs: txs,
		LocalLastCommit: eci, ProposerAddress: h.vals[0].Address, NextValidatorsHash: h.valSet.Hash(),
	})
	require.NoError(t, err)
	return resp.Txs
}

func (h *veHarness) process(t *testing.T, eci abci.ExtendedCommitInfo, txs [][]byte) abci.ResponseProcessProposal_ProposalStatus {
	t.Helper()
	height := h.height()
	resp, err := h.app.ProcessProposal(&abci.RequestProcessProposal{
		Height: height, Time: h.blockTime(height), Hash: blockHash(height), Txs: txs,
		ProposedLastCommit: lastCommitFromExt(eci), ProposerAddress: h.vals[0].Address, NextValidatorsHash: h.valSet.Hash(),
	})
	require.NoError(t, err)
	return resp.Status
}

func (h *veHarness) finalize(t *testing.T, eci abci.ExtendedCommitInfo, txs [][]byte) *abci.ResponseFinalizeBlock {
	t.Helper()
	height := h.height()
	res, err := h.app.FinalizeBlock(&abci.RequestFinalizeBlock{
		Height: height, Time: h.blockTime(height), Hash: blockHash(height), Txs: txs,
		DecidedLastCommit: lastCommitFromExt(eci), ProposerAddress: h.vals[0].Address, NextValidatorsHash: h.valSet.Hash(),
	})
	require.NoError(t, err)
	_, err = h.app.Commit()
	require.NoError(t, err)
	return res
}

// round runs one honest block: prepare, process (must accept), finalize and
// commit. It returns the block's txs and results.
func (h *veHarness) round(t *testing.T, exts [][]byte, txs [][]byte) ([][]byte, *abci.ResponseFinalizeBlock) {
	t.Helper()
	eci := h.commitExts(t, exts)
	block := h.prepare(t, eci, txs, 1<<20)
	require.Equal(t, abci.ResponseProcessProposal_ACCEPT, h.process(t, eci, block))
	return block, h.finalize(t, eci, block)
}

// send returns a signed bank transfer from the funded genesis account.
func (h *veHarness) send(t *testing.T) []byte {
	t.Helper()
	ctx := h.app.NewContext(true)
	account := h.app.AccountKeeper.GetAccount(ctx, h.payer)
	msg := &banktypes.MsgSend{FromAddress: h.payer.String(), ToAddress: RandomAccAddress().String(), Amount: sdk.NewCoins(sdk.NewInt64Coin(sdk.DefaultBondDenom, 1))}
	tx, err := simtestutil.GenSignedMockTx(rand.New(rand.NewSource(int64(h.sent)+1)), h.app.TxConfig(), []sdk.Msg{msg},
		sdk.NewCoins(sdk.NewInt64Coin(sdk.DefaultBondDenom, 25_000)), 200_000, veChainID,
		[]uint64{account.GetAccountNumber()}, []uint64{account.GetSequence()}, h.payKey)
	require.NoError(t, err)
	h.sent++
	bz, err := h.app.TxConfig().TxEncoder()(tx)
	require.NoError(t, err)
	return bz
}

func (h *veHarness) tracked(t *testing.T) jwktypes.TrackedJWKS {
	t.Helper()
	tracked, found := h.app.JwkKeeper.GetTrackedJWKS(h.app.NewContext(true), "test")
	require.True(t, found)
	return tracked
}

func (h *veHarness) exts(t *testing.T, sets ...*jwktypes.CanonicalJWKS) [][]byte {
	t.Helper()
	out := make([][]byte, len(sets))
	for i, s := range sets {
		out[i] = h.ext(t, s)
	}
	return out
}

// TestJWKSAgreementCommitsUpdate: when 3 of 4 validators report K2, the next
// block carries the injection at index 0, K2 becomes the committed set with
// K1 retiring, the blob gets a decode-error result, and the block's other
// transactions succeed.
func TestJWKSAgreementCommitsUpdate(t *testing.T) {
	h := newVEHarness(t, 100)
	h.round(t, nil, nil) // height 2: extensions enabled from here
	require.Equal(t, int64(3), h.height())

	block, res := h.round(t, h.exts(t, h.k2, h.k2, h.k1, h.k2), [][]byte{h.send(t)})
	require.Len(t, block, 2)
	require.True(t, jwkabci.HasInjectionPrefix(block[0]))
	inj, ok, err := jwkabci.DecodeInjection(block[0])
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, []jwktypes.TrackedSetUpdate{{IssuerId: "test", SetHash: h.k2.Hash[:], CanonicalJwks: h.k2.Bytes}}, inj.Updates)

	require.Len(t, res.TxResults, 2)
	require.Equal(t, sdkerrors.ErrTxDecode.ABCICode(), res.TxResults[0].Code)
	require.Equal(t, sdkerrors.ErrTxDecode.Codespace(), res.TxResults[0].Codespace)
	require.Equal(t, uint32(0), res.TxResults[1].Code, res.TxResults[1].Log)

	tracked := h.tracked(t)
	require.Equal(t, h.k2.Hash[:], tracked.SetHash)
	require.Equal(t, int64(3), tracked.UpdatedHeight)
	require.Len(t, tracked.Retiring, 1)
	require.Equal(t, h.k1.Keys[0].Kid, tracked.Retiring[0].Kid)
	require.Equal(t, h.blockTime(3).Add(time.Hour), tracked.Retiring[0].Until)

	found := false
	for _, ev := range res.Events {
		if ev.Type == jwkabci.EventTypeTrackedJWKSUpdated {
			found = true
		}
	}
	require.True(t, found, "the update emits an event")

	// Once K2 is committed, the same reports carry no further update.
	block, _ = h.round(t, h.exts(t, h.k2, h.k2, h.k2, h.k2), nil)
	require.Empty(t, block)
}

// TestJWKSSplitUnderTwoThirds: 2 of 4 reporting K2 is not enough.
func TestJWKSSplitUnderTwoThirds(t *testing.T) {
	h := newVEHarness(t, 100)
	h.round(t, nil, nil)
	for i := 0; i < 5; i++ {
		block, _ := h.round(t, h.exts(t, h.k2, h.k1, h.k2, h.k1), nil)
		require.Empty(t, block, "round %d", i)
		require.Equal(t, h.k1.Hash[:], h.tracked(t).SetHash)
	}
}

// TestJWKSAllAbstain: empty extensions change nothing and every proposal is
// accepted.
func TestJWKSAllAbstain(t *testing.T) {
	h := newVEHarness(t, 100)
	h.round(t, nil, nil)
	for i := 0; i < 5; i++ {
		block, res := h.round(t, h.exts(t, nil, nil, nil, nil), [][]byte{h.send(t)})
		require.Len(t, block, 1)
		require.Equal(t, uint32(0), res.TxResults[0].Code, res.TxResults[0].Log)
		require.Equal(t, h.k1.Hash[:], h.tracked(t).SetHash)
	}
}

// TestJWKSBadProposerRejected: every validator rejects a proposal whose
// injection the extended commit does not support.
func TestJWKSBadProposerRejected(t *testing.T) {
	h := newVEHarness(t, 100)

	// Height 2: vote extensions are not enabled yet, so any injection is
	// rejected. Build one from a correctly signed commit at height 2.
	early := h.signedExtCommit(t, 2, h.exts(t, h.k2, h.k2, h.k2, h.k2))
	earlyBlob := encodeInjection(t, early, []jwktypes.TrackedSetUpdate{{IssuerId: "test", SetHash: h.k2.Hash[:], CanonicalJwks: h.k2.Bytes}})
	plain := h.signedExtCommit(t, 2, nil)
	require.Equal(t, abci.ResponseProcessProposal_REJECT, h.process(t, plain, [][]byte{earlyBlob}))
	h.round(t, nil, nil)

	eci := h.commitExts(t, h.exts(t, h.k2, h.k2, h.k2, h.k1))
	honest := h.prepare(t, eci, [][]byte{h.send(t)}, 1<<20)
	require.Len(t, honest, 2)
	require.Equal(t, abci.ResponseProcessProposal_ACCEPT, h.process(t, eci, honest))

	// Swapped set: K3 with a matching hash.
	swapped := encodeInjection(t, eci, []jwktypes.TrackedSetUpdate{{IssuerId: "test", SetHash: h.k3.Hash[:], CanonicalJwks: h.k3.Bytes}})
	// Updates the tally does not support: 2 of 4 report K2.
	splitEci := h.commitExts(t, h.exts(t, h.k2, h.k1, h.k2, h.k1))
	unsupported := encodeInjection(t, splitEci, []jwktypes.TrackedSetUpdate{{IssuerId: "test", SetHash: h.k2.Hash[:], CanonicalJwks: h.k2.Bytes}})
	// One extension byte flipped after signing.
	flipped := h.commitExts(t, h.exts(t, h.k2, h.k2, h.k2, h.k1))
	ext := append([]byte(nil), flipped.Votes[2].VoteExtension...)
	ext[len(ext)-1] ^= 0x01
	flipped.Votes[2].VoteExtension = ext
	flippedBlob := encodeInjection(t, flipped, []jwktypes.TrackedSetUpdate{{IssuerId: "test", SetHash: h.k2.Hash[:], CanonicalJwks: h.k2.Bytes}})
	// No updates, off the observation schedule.
	emptyBlob := encodeInjection(t, splitEci, nil)

	for name, tc := range map[string]struct {
		eci abci.ExtendedCommitInfo
		txs [][]byte
	}{
		"swapped set":                  {eci, [][]byte{swapped, honest[1]}},
		"unsupported update":           {splitEci, [][]byte{unsupported, honest[1]}},
		"flipped extension byte":       {flipped, [][]byte{flippedBlob, honest[1]}},
		"injection at index 1":         {eci, [][]byte{honest[1], honest[0]}},
		"empty injection off schedule": {splitEci, [][]byte{emptyBlob}},
	} {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, abci.ResponseProcessProposal_REJECT, h.process(t, tc.eci, tc.txs))
		})
	}

	// The honest block still goes through.
	require.Equal(t, abci.ResponseProcessProposal_ACCEPT, h.process(t, eci, honest))
	h.finalize(t, eci, honest)
	require.Equal(t, h.k2.Hash[:], h.tracked(t).SetHash)
}

// TestJWKSPreBlockerDoesNotTrustProposal: a node catching up through
// blocksync runs FinalizeBlock without ProcessProposal. A mismatched
// injection changes no state there and does not halt the node.
func TestJWKSPreBlockerDoesNotTrustProposal(t *testing.T) {
	h := newVEHarness(t, 100)
	h.round(t, nil, nil)

	eci := h.commitExts(t, h.exts(t, h.k2, h.k2, h.k2, h.k1))
	swapped := encodeInjection(t, eci, []jwktypes.TrackedSetUpdate{{IssuerId: "test", SetHash: h.k3.Hash[:], CanonicalJwks: h.k3.Bytes}})
	res := h.finalize(t, eci, [][]byte{swapped, h.send(t)})
	require.Equal(t, sdkerrors.ErrTxDecode.ABCICode(), res.TxResults[0].Code)
	require.Equal(t, uint32(0), res.TxResults[1].Code, res.TxResults[1].Log)
	require.Equal(t, h.k1.Hash[:], h.tracked(t).SetHash)

	// A flipped signature with otherwise honest updates.
	flipped := h.commitExts(t, h.exts(t, h.k2, h.k2, h.k2, h.k1))
	flipped.Votes[0].ExtensionSignature[0] ^= 0x01
	badSig := encodeInjection(t, flipped, []jwktypes.TrackedSetUpdate{{IssuerId: "test", SetHash: h.k2.Hash[:], CanonicalJwks: h.k2.Bytes}})
	h.finalize(t, flipped, [][]byte{badSig})
	require.Equal(t, h.k1.Hash[:], h.tracked(t).SetHash)
	require.Empty(t, h.app.JwkKeeper.GetValidatorObservations(h.app.NewContext(true), "test"))
}

// TestJWKSObservationsRecorded: on the observation interval the proposer
// injects even without an update, and the query returns every validator's
// hash or abstention with its power.
func TestJWKSObservationsRecorded(t *testing.T) {
	h := newVEHarness(t, 5)
	h.round(t, nil, nil)
	h.round(t, nil, nil) // 3
	h.round(t, nil, nil) // 4
	require.Equal(t, int64(5), h.height())
	block, _ := h.round(t, h.exts(t, h.k1, nil, h.k1, h.k2), nil)
	require.Len(t, block, 1)
	inj, ok, err := jwkabci.DecodeInjection(block[0])
	require.NoError(t, err)
	require.True(t, ok)
	require.Empty(t, inj.Updates)

	resp, err := h.app.JwkKeeper.ValidatorObservations(h.app.NewContext(true), &jwktypes.QueryValidatorObservationsRequest{IssuerId: "test"})
	require.NoError(t, err)
	require.Equal(t, int64(5), resp.RecordedHeight)
	require.Len(t, resp.Observations, 4)
	byAddr := map[string][]byte{}
	for _, o := range resp.Observations {
		require.Equal(t, int64(10), o.Power)
		byAddr[string(o.ValidatorConsAddress)] = o.SetHash
	}
	require.Equal(t, h.k1.Hash[:], byAddr[string(h.vals[0].Address)])
	require.Empty(t, byAddr[string(h.vals[1].Address)], "abstained")
	require.Equal(t, h.k1.Hash[:], byAddr[string(h.vals[2].Address)])
	require.Equal(t, h.k2.Hash[:], byAddr[string(h.vals[3].Address)])
	require.Equal(t, h.k1.Hash[:], h.tracked(t).SetHash)
}

// TestPrepareProposalOversizedInjectionSkipped: an injection larger than a
// quarter of MaxTxBytes is left out and the block is still built.
func TestPrepareProposalOversizedInjectionSkipped(t *testing.T) {
	h := newVEHarness(t, 100)
	h.round(t, nil, nil)
	eci := h.commitExts(t, h.exts(t, h.k2, h.k2, h.k2, h.k2))
	tx := h.send(t)
	block := h.prepare(t, eci, [][]byte{tx}, 8_000)
	require.Equal(t, [][]byte{tx}, block)
	require.Equal(t, abci.ResponseProcessProposal_ACCEPT, h.process(t, eci, block))
	res := h.finalize(t, eci, block)
	require.Equal(t, uint32(0), res.TxResults[0].Code, res.TxResults[0].Log)
	require.Equal(t, h.k1.Hash[:], h.tracked(t).SetHash)
}

func encodeInjection(t *testing.T, eci abci.ExtendedCommitInfo, updates []jwktypes.TrackedSetUpdate) []byte {
	t.Helper()
	bz, err := eci.Marshal()
	require.NoError(t, err)
	blob, err := jwkabci.EncodeInjection(&jwktypes.JWKSInjection{ExtendedCommitInfo: bz, Updates: updates})
	require.NoError(t, err)
	return blob
}
