package abci_test

import (
	"bytes"
	"context"
	"fmt"
	"sort"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	abci "github.com/cometbft/cometbft/abci/types"
	cmted25519 "github.com/cometbft/cometbft/crypto/ed25519"
	cryptoenc "github.com/cometbft/cometbft/crypto/encoding"
	cmtprotocrypto "github.com/cometbft/cometbft/proto/tendermint/crypto"
	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"

	protoio "github.com/cosmos/gogoproto/io"

	"cosmossdk.io/core/comet"
	coreheader "cosmossdk.io/core/header"

	sdk "github.com/cosmos/cosmos-sdk/types"

	jwkabci "github.com/burnt-labs/xion/x/jwk/abci"
	"github.com/burnt-labs/xion/x/jwk/keeper"
	"github.com/burnt-labs/xion/x/jwk/types"
)

const propChainID = "jwk-proposal-test"

// testValidator is a CometBFT validator with its signing key.
type testValidator struct {
	priv  cmted25519.PrivKey
	addr  []byte
	power int64
}

// valStore serves validators' consensus keys to ValidateVoteExtensions.
type valStore struct {
	keys   map[string]cmtprotocrypto.PublicKey
	panics bool
}

func (s *valStore) GetPubKeyByConsAddr(_ context.Context, addr sdk.ConsAddress) (cmtprotocrypto.PublicKey, error) {
	if s.panics {
		panic("validator store exploded")
	}
	pk, ok := s.keys[string(addr)]
	if !ok {
		return cmtprotocrypto.PublicKey{}, fmt.Errorf("unknown validator %X", []byte(addr))
	}
	return pk, nil
}

// newValidators returns validators with the given powers in CometBFT's commit
// order (power descending, then address ascending) and a store for them.
func newValidators(t *testing.T, powers ...int64) ([]testValidator, *valStore) {
	t.Helper()
	vals := make([]testValidator, len(powers))
	store := &valStore{keys: map[string]cmtprotocrypto.PublicKey{}}
	for i, p := range powers {
		priv := cmted25519.GenPrivKey()
		pk, err := cryptoenc.PubKeyToProto(priv.PubKey())
		require.NoError(t, err)
		vals[i] = testValidator{priv: priv, addr: priv.PubKey().Address(), power: p}
		store.keys[string(vals[i].addr)] = pk
	}
	sort.Slice(vals, func(i, j int) bool {
		if vals[i].power != vals[j].power {
			return vals[i].power > vals[j].power
		}
		return string(vals[i].addr) < string(vals[j].addr)
	})
	return vals, store
}

// signedCommit builds the extended commit for height-1 votes as CometBFT
// hands it to the proposer at height: every vote is a commit vote whose
// extension is signed over the CanonicalVoteExtension bytes
// ValidateVoteExtensions checks.
func signedCommit(t *testing.T, vals []testValidator, height int64, exts [][]byte) abci.ExtendedCommitInfo {
	t.Helper()
	eci := abci.ExtendedCommitInfo{Round: 0}
	for i, v := range vals {
		var buf bytes.Buffer
		require.NoError(t, protoio.NewDelimitedWriter(&buf).WriteMsg(&cmtproto.CanonicalVoteExtension{
			Extension: exts[i], Height: height - 1, Round: 0, ChainId: propChainID,
		}))
		sig, err := v.priv.Sign(buf.Bytes())
		require.NoError(t, err)
		eci.Votes = append(eci.Votes, abci.ExtendedVoteInfo{
			Validator:          abci.Validator{Address: v.addr, Power: v.power},
			BlockIdFlag:        cmtproto.BlockIDFlagCommit,
			VoteExtension:      exts[i],
			ExtensionSignature: sig,
		})
	}
	return eci
}

// lastCommit drops the extensions, as in a block's LastCommit.
func lastCommit(eci abci.ExtendedCommitInfo) abci.CommitInfo {
	ci := abci.CommitInfo{Round: eci.Round}
	for _, v := range eci.Votes {
		ci.Votes = append(ci.Votes, abci.VoteInfo{Validator: v.Validator, BlockIdFlag: v.BlockIdFlag})
	}
	return ci
}

// blockInfo is the comet.BlockInfo baseapp puts on the context.
type blockInfo struct{ lc abci.CommitInfo }

func (b blockInfo) GetEvidence() comet.EvidenceList { return nil }
func (b blockInfo) GetValidatorsHash() []byte       { return nil }
func (b blockInfo) GetProposerAddress() []byte      { return nil }
func (b blockInfo) GetLastCommit() comet.CommitInfo { return commitInfo{b.lc} }

type commitInfo struct{ ci abci.CommitInfo }

func (c commitInfo) Round() int32           { return c.ci.Round }
func (c commitInfo) Votes() comet.VoteInfos { return voteInfos(c.ci.Votes) }

type voteInfos []abci.VoteInfo

func (v voteInfos) Len() int                 { return len(v) }
func (v voteInfos) Get(i int) comet.VoteInfo { return voteInfo{v[i]} }

type voteInfo struct{ v abci.VoteInfo }

func (v voteInfo) Validator() comet.Validator        { return validatorInfo{v.v.Validator} }
func (v voteInfo) GetBlockIDFlag() comet.BlockIDFlag { return comet.BlockIDFlag(v.v.BlockIdFlag) }

type validatorInfo struct{ v abci.Validator }

func (v validatorInfo) Address() []byte { return v.v.Address }
func (v validatorInfo) Power() int64    { return v.v.Power }

// propEnv is a keeper with trusted issuer "test" committed to set K1, four
// validators of power 10, and vote extensions enabled from height 2.
type propEnv struct {
	k        keeper.Keeper
	base     sdk.Context
	vals     []testValidator
	vs       *valStore
	k1, k2   *types.CanonicalJWKS
	prepared []*abci.RequestPrepareProposal
	processd []*abci.RequestProcessProposal
	h        *jwkabci.ProposalHandler
}

var propTime = time.Unix(1_800_000_000, 0).UTC()

func newPropEnv(t *testing.T) *propEnv {
	t.Helper()
	k, ctx := setupKeeper(t)
	ctx = ctx.WithBlockTime(propTime).WithBlockHeight(1)
	addIssuer(t, k, ctx, "test", false)
	e := &propEnv{k: k, base: ctx, k1: akpSet(t, 1, 1), k2: akpSet(t, 2, 2)}
	commit(t, k, ctx, "test", e.k1)
	e.vals, e.vs = newValidators(t, 10, 10, 10, 10)
	prepare := func(_ sdk.Context, req *abci.RequestPrepareProposal) (*abci.ResponsePrepareProposal, error) {
		e.prepared = append(e.prepared, req)
		return &abci.ResponsePrepareProposal{Txs: req.Txs}, nil
	}
	process := func(_ sdk.Context, req *abci.RequestProcessProposal) (*abci.ResponseProcessProposal, error) {
		e.processd = append(e.processd, req)
		return &abci.ResponseProcessProposal{Status: abci.ResponseProcessProposal_ACCEPT}, nil
	}
	e.h = jwkabci.NewProposalHandler(k, e.vs, prepare, process, nil)
	return e
}

// ctxAt returns the context baseapp builds for a block at height whose last
// commit is lc, with vote extensions enabled from enableHeight.
func (e *propEnv) ctxAt(height int64, lc abci.CommitInfo, enableHeight int64) sdk.Context {
	return e.base.
		WithBlockHeight(height).
		WithBlockTime(propTime.Add(time.Duration(height) * time.Second)).
		WithHeaderInfo(coreheader.Info{ChainID: propChainID, Height: height, Time: propTime}).
		WithConsensusParams(cmtproto.ConsensusParams{Abci: &cmtproto.ABCIParams{VoteExtensionsEnableHeight: enableHeight}}).
		WithCometInfo(blockInfo{lc: lc})
}

// ext encodes a vote extension reporting set for issuer "test" (nil: empty).
func ext(t *testing.T, set *types.CanonicalJWKS, full bool) []byte {
	t.Helper()
	if set == nil {
		return []byte{}
	}
	o := types.IssuerObservation{IssuerId: "test", SetHash: set.Hash[:]}
	if full {
		o.CanonicalJwks = set.Bytes
	}
	bz, err := (&types.JWKSVoteExtension{Version: 1, Observations: []types.IssuerObservation{o}}).Marshal()
	require.NoError(t, err)
	return bz
}

// k2Exts has three validators report K2 and one K1.
func (e *propEnv) k2Exts(t *testing.T) [][]byte {
	return [][]byte{ext(t, e.k2, true), ext(t, e.k2, false), ext(t, e.k2, true), ext(t, e.k1, false)}
}

func (e *propEnv) prepare(t *testing.T, height int64, eci abci.ExtendedCommitInfo, maxTxBytes int64, enableHeight int64) [][]byte {
	t.Helper()
	ctx := e.ctxAt(height, lastCommit(eci), enableHeight)
	resp, err := e.h.PrepareProposal()(ctx, &abci.RequestPrepareProposal{
		Height: height, MaxTxBytes: maxTxBytes, LocalLastCommit: eci, Txs: [][]byte{{0x0a, 0x01}},
	})
	require.NoError(t, err)
	return resp.Txs
}

func (e *propEnv) process(t *testing.T, height int64, eci abci.ExtendedCommitInfo, txs [][]byte, enableHeight int64) abci.ResponseProcessProposal_ProposalStatus {
	t.Helper()
	ctx := e.ctxAt(height, lastCommit(eci), enableHeight)
	resp, err := e.h.ProcessProposal()(ctx, &abci.RequestProcessProposal{Height: height, Txs: txs, ProposedLastCommit: lastCommit(eci)})
	require.NoError(t, err)
	return resp.Status
}

func (e *propEnv) preBlock(height int64, eci abci.ExtendedCommitInfo, txs [][]byte) sdk.Context {
	ctx := e.ctxAt(height, lastCommit(eci), 2).WithEventManager(sdk.NewEventManager())
	e.h.PreBlock(ctx, &abci.RequestFinalizeBlock{Height: height, Txs: txs, DecidedLastCommit: lastCommit(eci)})
	return ctx
}

func (e *propEnv) committedHash(t *testing.T) []byte {
	t.Helper()
	tracked, found := e.k.GetTrackedJWKS(e.base, "test")
	require.True(t, found)
	return tracked.SetHash
}

func TestPrepareProposalInjectsAgreedUpdate(t *testing.T) {
	e := newPropEnv(t)
	eci := signedCommit(t, e.vals, 7, e.k2Exts(t))
	txs := e.prepare(t, 7, eci, 1<<20, 2)
	require.Len(t, txs, 2)
	require.Equal(t, []byte{0x0a, 0x01}, txs[1])

	inj, ok, err := jwkabci.DecodeInjection(txs[0])
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, []types.TrackedSetUpdate{{IssuerId: "test", SetHash: e.k2.Hash[:], CanonicalJwks: e.k2.Bytes}}, inj.Updates)
	var got abci.ExtendedCommitInfo
	require.NoError(t, got.Unmarshal(inj.ExtendedCommitInfo))
	require.Equal(t, eci, got)

	// The wrapped handler gets the tx bytes the blob leaves.
	require.Len(t, e.prepared, 1)
	require.Less(t, e.prepared[0].MaxTxBytes, int64(1<<20)-int64(len(txs[0])+1))

	// Every validator accepts it, and the wrapped handler sees only the rest.
	require.Equal(t, abci.ResponseProcessProposal_ACCEPT, e.process(t, 7, eci, txs, 2))
	require.Equal(t, [][]byte{{0x0a, 0x01}}, e.processd[len(e.processd)-1].Txs)

	// PreBlock commits K2 and retires K1.
	ctx := e.preBlock(7, eci, txs)
	tracked, _ := e.k.GetTrackedJWKS(ctx, "test")
	require.Equal(t, e.k2.Hash[:], tracked.SetHash)
	require.Len(t, tracked.Retiring, 1)
	require.Equal(t, e.k1.Keys[0].Kid, tracked.Retiring[0].Kid)
	require.Equal(t, int64(7), tracked.UpdatedHeight)
	events := ctx.EventManager().Events()
	require.Len(t, events, 1)
	require.Equal(t, jwkabci.EventTypeTrackedJWKSUpdated, events[0].Type)

	obs := e.k.GetValidatorObservations(ctx, "test")
	require.Len(t, obs, 4)
}

func TestPrepareProposalWithoutInjection(t *testing.T) {
	e := newPropEnv(t)
	k2 := signedCommit(t, e.vals, 7, e.k2Exts(t))

	// Vote extensions not enabled for the height.
	require.Len(t, e.prepare(t, 7, k2, 1<<20, 0), 1)
	require.Len(t, e.prepare(t, 7, k2, 1<<20, 7), 1)

	// A local commit whose signatures do not verify.
	bad := signedCommit(t, e.vals, 7, e.k2Exts(t))
	bad.Votes[0].VoteExtension = ext(t, e.k1, true)
	require.Len(t, e.prepare(t, 7, bad, 1<<20, 2), 1)

	// Agreement on the committed set, off the observation schedule.
	same := signedCommit(t, e.vals, 7, [][]byte{ext(t, e.k1, false), ext(t, e.k1, false), ext(t, e.k1, false), {}})
	require.Len(t, e.prepare(t, 7, same, 1<<20, 2), 1)

	// The blob would take more than a quarter of the block.
	require.Len(t, e.prepare(t, 7, k2, 400, 2), 1)

	// A panic in the jwk path is contained.
	e.vs.panics = true
	require.Len(t, e.prepare(t, 7, k2, 1<<20, 2), 1)
}

func TestPrepareProposalObservationRound(t *testing.T) {
	e := newPropEnv(t)
	same := signedCommit(t, e.vals, 100, [][]byte{ext(t, e.k1, false), ext(t, e.k1, false), {}, ext(t, e.k1, false)})
	txs := e.prepare(t, 100, same, 1<<20, 2)
	require.Len(t, txs, 2)
	inj, ok, err := jwkabci.DecodeInjection(txs[0])
	require.NoError(t, err)
	require.True(t, ok)
	require.Empty(t, inj.Updates)
	require.Equal(t, abci.ResponseProcessProposal_ACCEPT, e.process(t, 100, same, txs, 2))

	ctx := e.preBlock(100, same, txs)
	require.Equal(t, e.k1.Hash[:], e.committedHash(t))
	obs := e.k.GetValidatorObservations(ctx, "test")
	require.Len(t, obs, 4)
	abstained := 0
	for _, o := range obs {
		require.Equal(t, int64(10), o.Power)
		require.Equal(t, int64(100), o.RecordedHeight)
		if len(o.SetHash) == 0 {
			abstained++
		} else {
			require.Equal(t, e.k1.Hash[:], o.SetHash)
		}
	}
	require.Equal(t, 1, abstained)

	// No trusted issuer: nothing to observe, so nothing is injected.
	e.k.RemoveTrustedIssuer(e.base, "test")
	require.Len(t, e.prepare(t, 100, same, 1<<20, 2), 1)
}

func TestProcessProposalRejectsBadInjection(t *testing.T) {
	e := newPropEnv(t)
	eci := signedCommit(t, e.vals, 7, e.k2Exts(t))
	good := e.prepare(t, 7, eci, 1<<20, 2)
	require.Len(t, good, 2)

	encode := func(eci abci.ExtendedCommitInfo, updates []types.TrackedSetUpdate) []byte {
		bz, err := eci.Marshal()
		require.NoError(t, err)
		blob, err := jwkabci.EncodeInjection(&types.JWKSInjection{ExtendedCommitInfo: bz, Updates: updates})
		require.NoError(t, err)
		return blob
	}
	k3 := akpSet(t, 3, 1)
	split := signedCommit(t, e.vals, 7, [][]byte{ext(t, e.k2, true), ext(t, e.k2, true), ext(t, e.k1, false), ext(t, e.k1, false)})
	flipped := signedCommit(t, e.vals, 7, e.k2Exts(t))
	flipped.Votes[1].VoteExtension = append([]byte(nil), flipped.Votes[1].VoteExtension...)
	flipped.Votes[1].VoteExtension[len(flipped.Votes[1].VoteExtension)-1] ^= 0x01
	k2Update := []types.TrackedSetUpdate{{IssuerId: "test", SetHash: e.k2.Hash[:], CanonicalJwks: e.k2.Bytes}}

	cases := []struct {
		name   string
		eci    abci.ExtendedCommitInfo
		txs    [][]byte
		enable int64
	}{
		{"swapped set", eci, [][]byte{encode(eci, []types.TrackedSetUpdate{{IssuerId: "test", SetHash: k3.Hash[:], CanonicalJwks: k3.Bytes}})}, 2},
		{"update the tally does not support", split, [][]byte{encode(split, k2Update)}, 2},
		{"flipped extension byte", flipped, [][]byte{encode(flipped, k2Update)}, 2},
		{"injection at index 1", eci, [][]byte{{0x0a, 0x01}, good[0]}, 2},
		{"second injection", eci, [][]byte{good[0], good[0]}, 2},
		{"vote extensions not enabled", eci, good, 7},
		{"vote extensions never enabled", eci, good, 0},
		{"empty injection off schedule", eci, [][]byte{encode(split, nil)}, 2},
		{"undecodable blob", eci, [][]byte{append(append([]byte(nil), jwkabci.InjectionPrefix...), 0xff)}, 2},
		{"undecodable commit", eci, [][]byte{func() []byte {
			blob, err := jwkabci.EncodeInjection(&types.JWKSInjection{ExtendedCommitInfo: []byte{0xff}})
			require.NoError(t, err)
			return blob
		}()}, 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, abci.ResponseProcessProposal_REJECT, e.process(t, 7, tc.eci, tc.txs, tc.enable))
		})
	}

	// A commit whose flags differ from the block's last commit.
	lc := lastCommit(eci)
	lc.Votes[3].BlockIdFlag = cmtproto.BlockIDFlagAbsent
	ctx := e.ctxAt(7, lc, 2)
	resp, err := e.h.ProcessProposal()(ctx, &abci.RequestProcessProposal{Height: 7, Txs: good})
	require.NoError(t, err)
	require.Equal(t, abci.ResponseProcessProposal_REJECT, resp.Status)

	// A proposal without an injection is never rejected for leaving out an update.
	require.Equal(t, abci.ResponseProcessProposal_ACCEPT, e.process(t, 7, eci, [][]byte{{0x0a, 0x01}}, 2))
	require.Equal(t, abci.ResponseProcessProposal_ACCEPT, e.process(t, 7, eci, nil, 2))
}

func TestPreBlockDoesNotTrustProposal(t *testing.T) {
	e := newPropEnv(t)
	k3 := akpSet(t, 3, 1)
	eci := signedCommit(t, e.vals, 7, e.k2Exts(t))
	bz, err := eci.Marshal()
	require.NoError(t, err)
	swapped, err := jwkabci.EncodeInjection(&types.JWKSInjection{ExtendedCommitInfo: bz, Updates: []types.TrackedSetUpdate{{IssuerId: "test", SetHash: k3.Hash[:], CanonicalJwks: k3.Bytes}}})
	require.NoError(t, err)

	flipped := signedCommit(t, e.vals, 7, e.k2Exts(t))
	flipped.Votes[0].ExtensionSignature[0] ^= 0x01
	fbz, err := flipped.Marshal()
	require.NoError(t, err)
	badSig, err := jwkabci.EncodeInjection(&types.JWKSInjection{ExtendedCommitInfo: fbz, Updates: []types.TrackedSetUpdate{{IssuerId: "test", SetHash: e.k2.Hash[:], CanonicalJwks: e.k2.Bytes}}})
	require.NoError(t, err)

	for name, tx := range map[string][]byte{"swapped set": swapped, "bad signature": badSig} {
		t.Run(name, func(t *testing.T) {
			ctx := e.preBlock(7, eci, [][]byte{tx})
			require.Equal(t, e.k1.Hash[:], e.committedHash(t))
			require.Empty(t, ctx.EventManager().Events())
			require.Empty(t, e.k.GetValidatorObservations(ctx, "test"))
		})
	}

	// A panic is contained and changes nothing.
	good := e.prepare(t, 7, eci, 1<<20, 2)
	e.vs.panics = true
	require.NotPanics(t, func() { e.preBlock(7, eci, good) })
	require.Equal(t, e.k1.Hash[:], e.committedHash(t))

	// A nil request is tolerated.
	require.NotPanics(t, func() { e.h.PreBlock(e.base, nil) })
}

func TestPreBlockPrunesRetiring(t *testing.T) {
	e := newPropEnv(t)
	eci := signedCommit(t, e.vals, 7, e.k2Exts(t))
	txs := e.prepare(t, 7, eci, 1<<20, 2)
	e.preBlock(7, eci, txs)
	tracked, _ := e.k.GetTrackedJWKS(e.base, "test")
	require.Len(t, tracked.Retiring, 1)

	// A block after the grace period with no injection prunes K1.
	until := tracked.Retiring[0].Until
	ctx := e.base.WithBlockTime(until).WithBlockHeight(8).WithConsensusParams(cmtproto.ConsensusParams{})
	e.h.PreBlock(ctx, &abci.RequestFinalizeBlock{Height: 8})
	tracked, _ = e.k.GetTrackedJWKS(e.base, "test")
	require.Empty(t, tracked.Retiring)
}

func TestDecodeVotes(t *testing.T) {
	e := newPropEnv(t)
	v2, err := (&types.JWKSVoteExtension{Version: 2}).Marshal()
	require.NoError(t, err)
	eci := signedCommit(t, e.vals, 7, [][]byte{ext(t, e.k2, true), {}, {0xff, 0xff}, v2})
	votes := jwkabci.DecodeVotes(eci)
	require.Len(t, votes, 4)
	require.NotNil(t, votes[0].Ext)
	require.True(t, votes[0].Committed)
	require.Equal(t, int64(10), votes[0].Power)
	require.Equal(t, e.vals[0].addr, votes[0].ConsAddress)
	require.Nil(t, votes[1].Ext, "empty extension abstains")
	require.Nil(t, votes[2].Ext, "undecodable extension abstains")
	require.Nil(t, votes[3].Ext, "another version abstains")
}
