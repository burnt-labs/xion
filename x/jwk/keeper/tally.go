package keeper

import (
	"bytes"
	"crypto/sha256"

	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/burnt-labs/xion/x/jwk/types"
)

// VoteInput is one vote of an extended commit, as the tally sees it.
type VoteInput struct {
	// ConsAddress is the validator's consensus address.
	ConsAddress []byte
	// Power is the validator's voting power in the commit.
	Power int64
	// Committed is true for a BlockIDFlagCommit vote. Only committed votes
	// carry signed extensions; every vote counts in the total power.
	Committed bool
	// Ext is the decoded extension; nil when it was empty, undecodable or of
	// another version, which counts as abstaining for every issuer.
	Ext *types.JWKSVoteExtension
}

// IssuerTallyState is what the tally needs to know about one trusted issuer.
type IssuerTallyState struct {
	ID            string
	Pinned        bool
	CommittedHash []byte
}

// TallyState is the committed state the tally runs against.
type TallyState struct {
	// Issuers are sorted by ID ascending.
	Issuers []IssuerTallyState
	// MaxKeys is the max_keys_per_issuer param.
	MaxKeys uint32
}

// TallyState reads the trusted issuers, their committed set hashes and the
// key cap from state.
func (k Keeper) TallyState(ctx sdk.Context) TallyState {
	issuers := k.GetAllTrustedIssuers(ctx)
	state := TallyState{
		Issuers: make([]IssuerTallyState, 0, len(issuers)),
		MaxKeys: k.GetParams(ctx).MaxKeysPerIssuer,
	}
	for _, ti := range issuers {
		its := IssuerTallyState{ID: ti.Id, Pinned: ti.Pinned}
		if tracked, found := k.GetTrackedJWKS(ctx, ti.Id); found {
			its.CommittedHash = tracked.SetHash
		}
		state.Issuers = append(state.Issuers, its)
	}
	return state
}

// Tally returns the key-set updates a supermajority of voting power agreed
// on, sorted by issuer id. For each issuer that is not pinned it sums the
// power of committed votes per reported set hash against the power of every
// vote. A hash wins with more than 2/3 of that total (3·power > 2·total); at
// most one can. The winner becomes an update only when it differs from the
// committed hash and a winning vote carries canonical key-set bytes that hash
// to it and parse under ParseCanonicalJWKS with state.MaxKeys.
//
// Tally is a pure function of its inputs: it iterates issuers in state order
// and votes in commit order and uses integer arithmetic only.
func Tally(state TallyState, votes []VoteInput) []types.TrackedSetUpdate {
	var total int64
	for _, v := range votes {
		total += v.Power
	}
	if total <= 0 {
		return nil
	}

	reported := reportedObservations(votes)
	var updates []types.TrackedSetUpdate
	for _, issuer := range state.Issuers {
		if issuer.Pinned {
			continue
		}
		winner, ok := winningHash(issuer.ID, votes, reported, total)
		if !ok || bytes.Equal(winner, issuer.CommittedHash) {
			continue
		}
		set := winningSet(issuer.ID, winner, votes, reported, state.MaxKeys)
		if set == nil {
			continue
		}
		updates = append(updates, types.TrackedSetUpdate{
			IssuerId:      issuer.ID,
			SetHash:       append([]byte(nil), winner...),
			CanonicalJwks: set,
		})
	}
	return updates
}

// Observations returns, per issuer in state, every vote's reported set hash
// and power in commit order. A vote that is not a commit vote, carries no
// valid extension or leaves the issuer out gets an empty hash (abstained).
func Observations(state TallyState, votes []VoteInput, height int64) map[string][]types.ValidatorObservation {
	reported := reportedObservations(votes)
	out := make(map[string][]types.ValidatorObservation, len(state.Issuers))
	for _, issuer := range state.Issuers {
		obs := make([]types.ValidatorObservation, 0, len(votes))
		for i, v := range votes {
			o := types.ValidatorObservation{
				ValidatorConsAddress: append([]byte(nil), v.ConsAddress...),
				IssuerId:             issuer.ID,
				Power:                v.Power,
				RecordedHeight:       height,
			}
			if r, ok := reported[i][issuer.ID]; ok {
				o.SetHash = append([]byte(nil), r.SetHash...)
			}
			obs = append(obs, o)
		}
		out[issuer.ID] = obs
	}
	return out
}

// reportedObservations indexes each committed vote's well-formed
// observations by issuer id. A vote whose extension lists an issuer twice or
// out of order abstains for every issuer; an observation whose hash is not
// 32 bytes is ignored.
func reportedObservations(votes []VoteInput) []map[string]types.IssuerObservation {
	reported := make([]map[string]types.IssuerObservation, len(votes))
	for i, v := range votes {
		if !v.Committed || v.Ext == nil {
			continue
		}
		m := make(map[string]types.IssuerObservation, len(v.Ext.Observations))
		prev := ""
		wellFormed := true
		for j, o := range v.Ext.Observations {
			if j > 0 && o.IssuerId <= prev {
				wellFormed = false
				break
			}
			prev = o.IssuerId
			if len(o.SetHash) != sha256.Size {
				continue
			}
			m[o.IssuerId] = o
		}
		if wellFormed {
			reported[i] = m
		}
	}
	return reported
}

// winningHash returns the hash reported by committed votes holding more than
// 2/3 of total power for the issuer, if there is one.
func winningHash(issuerID string, votes []VoteInput, reported []map[string]types.IssuerObservation, total int64) ([]byte, bool) {
	type tallied struct {
		hash  []byte
		power int64
	}
	var hashes []tallied
	for i, v := range votes {
		o, ok := reported[i][issuerID]
		if !ok {
			continue
		}
		found := false
		for h := range hashes {
			if bytes.Equal(hashes[h].hash, o.SetHash) {
				hashes[h].power += v.Power
				found = true
				break
			}
		}
		if !found {
			hashes = append(hashes, tallied{hash: o.SetHash, power: v.Power})
		}
	}
	for _, h := range hashes {
		// CometBFT caps total power at MaxInt64/8, so 3·power cannot overflow.
		if 3*h.power > 2*total {
			return h.hash, true
		}
	}
	return nil, false
}

// winningSet returns the first canonical key set, in commit order, that a
// vote for the winning hash carried and that hashes to it and parses. All
// such bytes are identical, so the first one decides.
func winningSet(issuerID string, winner []byte, votes []VoteInput, reported []map[string]types.IssuerObservation, maxKeys uint32) []byte {
	for i := range votes {
		o, ok := reported[i][issuerID]
		if !ok || len(o.CanonicalJwks) == 0 || !bytes.Equal(o.SetHash, winner) {
			continue
		}
		sum := sha256.Sum256(o.CanonicalJwks)
		if !bytes.Equal(sum[:], winner) {
			continue
		}
		if _, err := types.ParseCanonicalJWKS(o.CanonicalJwks, maxKeys); err != nil {
			return nil
		}
		return append([]byte(nil), o.CanonicalJwks...)
	}
	return nil
}
