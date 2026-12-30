package benchmarks

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/cometbft/cometbft/crypto"
	"github.com/cometbft/cometbft/crypto/ed25519"
	"github.com/cometbft/cometbft/crypto/mldsa65"
	"github.com/cometbft/cometbft/crypto/tmhash"
	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"
	cmttypes "github.com/cometbft/cometbft/types"
)

// Sizes and verification cost of a block commit signed by validators with
// ed25519 and ML-DSA-65 consensus keys, at XION's current bonded set size
// (25) and its max_validators (35). "mixed" is a set with exactly one ML-DSA-65
// validator, the state of the chain after the first rotation.

const (
	commitChainID = "xion-commit-bench"
	commitHeight  = int64(10)
)

type commitKeyMix struct {
	name  string
	mlDsa func(i, n int) bool
}

var commitKeyMixes = []commitKeyMix{
	{name: "ed25519", mlDsa: func(int, int) bool { return false }},
	{name: "ml_dsa_65", mlDsa: func(int, int) bool { return true }},
	{name: "mixed", mlDsa: func(i, _ int) bool { return i == 0 }},
}

type signedCommit struct {
	vals    *cmttypes.ValidatorSet
	blockID cmttypes.BlockID
	commit  *cmttypes.Commit
	votes   []*cmttypes.Vote
}

func newCommitKey(tb testing.TB, mlDsa bool) crypto.PrivKey {
	tb.Helper()
	if !mlDsa {
		return ed25519.GenPrivKey()
	}
	k, err := mldsa65.GenPrivKey()
	require.NoError(tb, err)
	return k
}

// buildSignedCommit builds a validator set of n equal-power validators and a
// commit in which every one of them signed the same block.
func buildSignedCommit(tb testing.TB, n int, mlDsa func(i, n int) bool) signedCommit {
	tb.Helper()

	privs := make(map[string]crypto.PrivKey, n)
	vals := make([]*cmttypes.Validator, n)
	for i := 0; i < n; i++ {
		pk := newCommitKey(tb, mlDsa(i, n))
		vals[i] = cmttypes.NewValidator(pk.PubKey(), 10)
		privs[string(pk.PubKey().Address())] = pk
	}
	vs := cmttypes.NewValidatorSet(vals)

	blockID := cmttypes.BlockID{
		Hash:          tmhash.Sum([]byte("block")),
		PartSetHeader: cmttypes.PartSetHeader{Total: 1, Hash: tmhash.Sum([]byte("parts"))},
	}
	now := time.Unix(1_800_000_000, 0).UTC()

	sigs := make([]cmttypes.CommitSig, n)
	votes := make([]*cmttypes.Vote, n)
	for i, v := range vs.Validators {
		vote := &cmttypes.Vote{
			Type:             cmtproto.PrecommitType,
			Height:           commitHeight,
			Round:            0,
			BlockID:          blockID,
			Timestamp:        now,
			ValidatorAddress: v.Address,
			ValidatorIndex:   int32(i),
		}
		sig, err := privs[string(v.Address)].Sign(cmttypes.VoteSignBytes(commitChainID, vote.ToProto()))
		require.NoError(tb, err)
		vote.Signature = sig
		votes[i] = vote
		sigs[i] = vote.CommitSig()
	}

	commit := &cmttypes.Commit{Height: commitHeight, Round: 0, BlockID: blockID, Signatures: sigs}
	require.NoError(tb, commit.ValidateBasic())
	require.NoError(tb, vs.VerifyCommit(commitChainID, blockID, commitHeight, commit))
	return signedCommit{vals: vs, blockID: blockID, commit: commit, votes: votes}
}

func (c signedCommit) commitBytes() int { return c.commit.ToProto().Size() }

func (c signedCommit) valsetBytes(tb testing.TB) int {
	tb.Helper()
	pb, err := c.vals.ToProto()
	require.NoError(tb, err)
	return pb.Size()
}

func (c signedCommit) voteBytes() int { return c.votes[len(c.votes)-1].ToProto().Size() }

// TestCommitSizeBounds pins the commit sizes the ML-DSA-65 rollout plans
// around, so a change in key, signature or encoding size shows up here.
func TestCommitSizeBounds(t *testing.T) {
	cases := []struct {
		mix      commitKeyMix
		n        int
		min, max int
	}{
		// 64-byte signature, 20-byte address, timestamp and framing per signer.
		{commitKeyMixes[0], 25, 2_400, 3_000},
		{commitKeyMixes[0], 35, 3_400, 4_200},
		// 3309-byte signature plus the same per-signer overhead.
		{commitKeyMixes[1], 25, 83_000, 85_000},
		{commitKeyMixes[1], 35, 116_000, 119_000},
	}
	for _, tc := range cases {
		t.Run(fmt.Sprintf("%s/%d", tc.mix.name, tc.n), func(t *testing.T) {
			c := buildSignedCommit(t, tc.n, tc.mix.mlDsa)
			size := c.commitBytes()
			t.Logf("commit_bytes=%d valset_bytes=%d vote_bytes=%d max_commit_bytes=%d",
				size, c.valsetBytes(t), c.voteBytes(), cmttypes.MaxCommitBytes(tc.n))
			require.GreaterOrEqual(t, size, tc.min)
			require.LessOrEqual(t, size, tc.max)
			// CometBFT reserves room for an ML-DSA-65 signature from every
			// validator, so no block size parameter has to change.
			require.LessOrEqual(t, int64(size), cmttypes.MaxCommitBytes(tc.n))
		})
	}

	for _, n := range []int{25, 35} {
		c := buildSignedCommit(t, n, commitKeyMixes[1].mlDsa)
		for _, s := range c.commit.Signatures {
			require.Len(t, s.Signature, mldsa65.SignatureSize)
		}
	}
}

// BenchmarkCommitVerify measures full commit verification (every signature,
// as a node does for each block) and light verification (2/3 of the power, as
// an IBC light client does on each update) and reports the encoded sizes.
func BenchmarkCommitVerify(b *testing.B) {
	for _, mix := range commitKeyMixes {
		for _, n := range []int{25, 35} {
			c := buildSignedCommit(b, n, mix.mlDsa)
			report := func(b *testing.B) {
				b.ReportMetric(float64(c.commitBytes()), "commit_bytes")
				b.ReportMetric(float64(c.valsetBytes(b)), "valset_bytes")
				b.ReportMetric(float64(c.voteBytes()), "vote_bytes")
			}
			b.Run(fmt.Sprintf("full/%s/%d", mix.name, n), func(b *testing.B) {
				for b.Loop() {
					if err := c.vals.VerifyCommit(commitChainID, c.blockID, commitHeight, c.commit); err != nil {
						b.Fatal(err)
					}
				}
				report(b)
			})
			b.Run(fmt.Sprintf("light/%s/%d", mix.name, n), func(b *testing.B) {
				for b.Loop() {
					if err := c.vals.VerifyCommitLight(commitChainID, c.blockID, commitHeight, c.commit); err != nil {
						b.Fatal(err)
					}
				}
				report(b)
			})
		}
	}
}
