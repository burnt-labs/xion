package keeper_test

import (
	"crypto/sha256"
	"os"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/burnt-labs/xion/x/jwk/keeper"
	"github.com/burnt-labs/xion/x/jwk/types"
)

// tallySet is a canonical key set fixture and its SHA-256, computed here
// over the fixture bytes rather than by the code under test.
type tallySet struct {
	bytes []byte
	hash  []byte
}

func loadTallySet(t *testing.T, name string) tallySet {
	t.Helper()
	bz, err := os.ReadFile("../types/testdata/jwks/" + name)
	require.NoError(t, err)
	sum := sha256.Sum256(bz)
	return tallySet{bytes: bz, hash: sum[:]}
}

// vote builds a committed vote reporting the given observations.
func vote(power int64, obs ...types.IssuerObservation) keeper.VoteInput {
	return keeper.VoteInput{
		ConsAddress: []byte{byte(power), byte(len(obs))},
		Power:       power,
		Committed:   true,
		Ext:         &types.JWKSVoteExtension{Version: 1, Observations: obs},
	}
}

func obsFull(id string, s tallySet) types.IssuerObservation {
	return types.IssuerObservation{IssuerId: id, SetHash: s.hash, CanonicalJwks: s.bytes}
}

func obsHash(id string, s tallySet) types.IssuerObservation {
	return types.IssuerObservation{IssuerId: id, SetHash: s.hash}
}

func TestTally(t *testing.T) {
	k1 := loadTallySet(t, "burnt-mainnet.canonical.json")
	k2 := loadTallySet(t, "two-keys.canonical.json")
	wrongBytes := tallySet{bytes: k1.bytes, hash: k2.hash}
	nonCanonical := append([]byte(" "), k2.bytes...)
	nonCanonicalSum := sha256.Sum256(nonCanonical)
	nonCanon := tallySet{bytes: nonCanonical, hash: nonCanonicalSum[:]}

	state := func(issuers ...keeper.IssuerTallyState) keeper.TallyState {
		return keeper.TallyState{Issuers: issuers, MaxKeys: 4}
	}
	committedK1 := state(keeper.IssuerTallyState{ID: "test", CommittedHash: k1.hash})
	update := func(id string, s tallySet) types.TrackedSetUpdate {
		return types.TrackedSetUpdate{IssuerId: id, SetHash: s.hash, CanonicalJwks: s.bytes}
	}

	cases := []struct {
		name  string
		state keeper.TallyState
		votes []keeper.VoteInput
		want  []types.TrackedSetUpdate
	}{
		{
			name:  "3 of 4 report a new set with its bytes",
			state: committedK1,
			votes: []keeper.VoteInput{vote(10, obsFull("test", k2)), vote(10, obsHash("test", k2)), vote(10, obsHash("test", k2)), vote(10, obsHash("test", k1))},
			want:  []types.TrackedSetUpdate{update("test", k2)},
		},
		{
			name:  "2-2 split",
			state: committedK1,
			votes: []keeper.VoteInput{vote(10, obsFull("test", k2)), vote(10, obsFull("test", k2)), vote(10, obsHash("test", k1)), vote(10, obsHash("test", k1))},
		},
		{
			name:  "3 report the new hash but nobody sent the bytes",
			state: committedK1,
			votes: []keeper.VoteInput{vote(10, obsHash("test", k2)), vote(10, obsHash("test", k2)), vote(10, obsHash("test", k2)), vote(10)},
		},
		{
			name:  "3 report the new hash with bytes that hash to something else",
			state: committedK1,
			votes: []keeper.VoteInput{vote(10, obsFull("test", wrongBytes)), vote(10, obsHash("test", k2)), vote(10, obsHash("test", k2)), vote(10)},
		},
		{
			name:  "3 report a set whose bytes are not canonical",
			state: committedK1,
			votes: []keeper.VoteInput{vote(10, obsFull("test", nonCanon)), vote(10, obsFull("test", nonCanon)), vote(10, obsFull("test", nonCanon)), vote(10)},
		},
		{
			name:  "pinned issuer",
			state: state(keeper.IssuerTallyState{ID: "test", Pinned: true, CommittedHash: k1.hash}),
			votes: []keeper.VoteInput{vote(10, obsFull("test", k2)), vote(10, obsFull("test", k2)), vote(10, obsFull("test", k2)), vote(10)},
		},
		{
			name:  "supermajority reports the committed set",
			state: committedK1,
			votes: []keeper.VoteInput{vote(10, obsFull("test", k1)), vote(10, obsFull("test", k1)), vote(10, obsFull("test", k1)), vote(10, obsFull("test", k1))},
		},
		{
			name:  "absent voters count only in the total",
			state: committedK1,
			votes: []keeper.VoteInput{
				vote(10, obsFull("test", k2)), vote(10, obsFull("test", k2)),
				{ConsAddress: []byte{9}, Power: 10, Committed: false, Ext: &types.JWKSVoteExtension{Version: 1, Observations: []types.IssuerObservation{obsFull("test", k2)}}},
				vote(10, obsHash("test", k1)),
			},
		},
		{
			name:  "one validator holding 40 of 43 power",
			state: committedK1,
			votes: []keeper.VoteInput{vote(40, obsFull("test", k2)), vote(1), vote(1), vote(1)},
			want:  []types.TrackedSetUpdate{update("test", k2)},
		},
		{
			name:  "exactly 2/3 is not enough",
			state: committedK1,
			votes: []keeper.VoteInput{vote(10, obsFull("test", k2)), vote(10, obsFull("test", k2)), vote(10)},
		},
		{
			name:  "an extension listing an issuer twice abstains",
			state: committedK1,
			votes: []keeper.VoteInput{
				vote(10, obsFull("test", k2)), vote(10, obsFull("test", k2)),
				vote(10, obsFull("test", k2), obsFull("test", k2)),
				vote(10),
			},
		},
		{
			name:  "a nil extension abstains",
			state: committedK1,
			votes: []keeper.VoteInput{vote(10, obsFull("test", k2)), vote(10, obsFull("test", k2)), {ConsAddress: []byte{7}, Power: 10, Committed: true}, vote(10)},
		},
		{
			name:  "a hash of the wrong length is ignored",
			state: committedK1,
			votes: []keeper.VoteInput{vote(10, obsFull("test", k2)), vote(10, obsFull("test", k2)), vote(10, types.IssuerObservation{IssuerId: "test", SetHash: k2.hash[:31]}), vote(10)},
		},
		{
			name: "two issuers come out ordered by id",
			state: state(
				keeper.IssuerTallyState{ID: "a", CommittedHash: k1.hash},
				keeper.IssuerTallyState{ID: "b"},
			),
			votes: []keeper.VoteInput{
				vote(10, obsFull("a", k2), obsFull("b", k1)),
				vote(10, obsFull("a", k2), obsFull("b", k1)),
				vote(10, obsFull("a", k2), obsFull("b", k1)),
				vote(10),
			},
			want: []types.TrackedSetUpdate{update("a", k2), update("b", k1)},
		},
		{
			name:  "no voting power",
			state: committedK1,
			votes: nil,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, keeper.Tally(tc.state, tc.votes))
		})
	}
}

func TestObservations(t *testing.T) {
	k1 := loadTallySet(t, "burnt-mainnet.canonical.json")
	k2 := loadTallySet(t, "two-keys.canonical.json")
	state := keeper.TallyState{Issuers: []keeper.IssuerTallyState{{ID: "a"}, {ID: "b", Pinned: true}}, MaxKeys: 4}
	votes := []keeper.VoteInput{
		vote(10, obsFull("a", k2), obsHash("b", k1)),
		vote(20, obsHash("b", k2)),
		{ConsAddress: []byte{3}, Power: 5, Committed: false, Ext: &types.JWKSVoteExtension{Version: 1, Observations: []types.IssuerObservation{obsHash("a", k1)}}},
	}
	got := keeper.Observations(state, votes, 100)
	require.Len(t, got, 2)
	require.Len(t, got["a"], 3)
	require.Equal(t, k2.hash, got["a"][0].SetHash)
	require.Empty(t, got["a"][1].SetHash)
	require.Empty(t, got["a"][2].SetHash, "a vote that is not a commit vote abstains")
	require.Equal(t, int64(20), got["a"][1].Power)
	require.Equal(t, int64(100), got["a"][1].RecordedHeight)
	require.Equal(t, "a", got["a"][1].IssuerId)
	require.Equal(t, k1.hash, got["b"][0].SetHash, "pinned issuers are still observed")
	require.Equal(t, k2.hash, got["b"][1].SetHash)
}

func TestKeeperTallyState(t *testing.T) {
	env := newTrackedEnv(t, "k1")
	_, err := env.srv.SetTrustedIssuer(env.ctx, &types.MsgSetTrustedIssuer{Authority: env.auth, Id: "pinned", JwksUri: "https://jwks.example/p"})
	require.NoError(t, err)
	_, err = env.srv.SetIssuerPinned(env.ctx, &types.MsgSetIssuerPinned{Authority: env.auth, Id: "pinned", Pinned: true})
	require.NoError(t, err)
	set := env.set(t, "k1")
	require.NoError(t, env.k.ApplyTrackedSetUpdate(env.ctx, "test", set))

	state := env.k.TallyState(env.ctx)
	require.Equal(t, uint32(4), state.MaxKeys)
	require.Equal(t, []keeper.IssuerTallyState{
		{ID: "pinned", Pinned: true},
		{ID: "test", CommittedHash: set.Hash[:]},
	}, state.Issuers)
}
