package abci

import (
	"bytes"
	"fmt"
	"time"

	abci "github.com/cometbft/cometbft/abci/types"

	"cosmossdk.io/log/v2"

	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/burnt-labs/xion/x/jwk/fetcher"
	"github.com/burnt-labs/xion/x/jwk/keeper"
	"github.com/burnt-labs/xion/x/jwk/types"
)

// VoteExtensionVersion is the JWKSVoteExtension version this binary writes.
const VoteExtensionVersion = 1

// VoteExtHandler builds and checks JWKS vote extensions.
type VoteExtHandler struct {
	k      keeper.Keeper
	cache  JWKSCache
	logger log.Logger
	now    func() time.Time
}

// NewVoteExtHandler returns a handler reading observations from cache. now
// is the wall clock used to judge observation freshness; nil means time.Now.
func NewVoteExtHandler(k keeper.Keeper, cache JWKSCache, logger log.Logger, now func() time.Time) *VoteExtHandler {
	if cache == nil {
		cache = NoopCache{}
	}
	if logger == nil {
		logger = log.NewNopLogger()
	}
	if now == nil {
		now = time.Now
	}
	return &VoteExtHandler{k: k, cache: cache, logger: logger.With("module", "x/jwk/abci"), now: now}
}

// ExtendVoteHandler reports this validator's fresh observation of every
// trusted issuer: the set hash always, and the canonical set when it differs
// from the committed one and the issuer is not pinned, while the extension
// stays within types.MaxVoteExtensionBytes. A pinned issuer's set can never
// be committed, so its bytes would only take room from unpinned issuers. An issuer without a fresh observation is left
// out (abstain). It reads only the cache, never fails and never panics: on
// any problem the extension is empty.
func (h *VoteExtHandler) ExtendVoteHandler() sdk.ExtendVoteHandler {
	return func(ctx sdk.Context, req *abci.RequestExtendVote) (resp *abci.ResponseExtendVote, err error) {
		defer func() {
			if r := recover(); r != nil {
				h.logger.Error("panic building the JWKS vote extension; sending an empty one", "height", req.Height, "panic", fmt.Sprint(r))
				resp, err = &abci.ResponseExtendVote{VoteExtension: []byte{}}, nil
			}
		}()
		bz := h.buildExtension(ctx)
		return &abci.ResponseExtendVote{VoteExtension: bz}, nil
	}
}

func (h *VoteExtHandler) buildExtension(ctx sdk.Context) []byte {
	issuers := h.k.GetAllTrustedIssuers(ctx)
	maxKeys := h.k.GetParams(ctx).MaxKeysPerIssuer

	targets := make([]fetcher.Target, 0, len(issuers))
	for _, ti := range issuers {
		targets = append(targets, fetcher.Target{IssuerID: ti.Id, JWKSURI: ti.JwksUri, MaxKeys: maxKeys})
	}
	h.cache.SetTargets(targets)

	now := h.now()
	ext := types.JWKSVoteExtension{Version: VoteExtensionVersion}
	var changed []int // observations whose set differs from committed state
	var sets [][]byte
	for _, ti := range issuers {
		set, ok := h.cache.Observation(ti.Id, now)
		if !ok || set == nil || len(set.Keys) == 0 || uint64(len(set.Keys)) > uint64(maxKeys) {
			continue
		}
		obs := types.IssuerObservation{IssuerId: ti.Id, SetHash: append([]byte(nil), set.Hash[:]...)}
		if tracked, found := h.k.GetTrackedJWKS(ctx, ti.Id); !ti.Pinned && (!found || !bytes.Equal(tracked.SetHash, obs.SetHash)) {
			changed = append(changed, len(ext.Observations))
			sets = append(sets, set.Bytes)
		}
		ext.Observations = append(ext.Observations, obs)
	}
	if len(ext.Observations) == 0 {
		return []byte{}
	}

	// Add full sets in issuer order while the extension stays within the cap;
	// an issuer whose set does not fit is reported by hash only.
	for i, idx := range changed {
		ext.Observations[idx].CanonicalJwks = sets[i]
		if ext.Size() > types.MaxVoteExtensionBytes {
			ext.Observations[idx].CanonicalJwks = nil
		}
	}
	bz, err := ext.Marshal()
	if err != nil || len(bz) > types.MaxVoteExtensionBytes {
		h.logger.Error("cannot encode the JWKS vote extension; sending an empty one", "err", err, "size", len(bz))
		return []byte{}
	}
	return bz
}

// VerifyVoteExtensionHandler accepts an empty extension and any extension
// that decodes as a JWKSVoteExtension within the size cap, whatever its
// version. It rejects only oversize or undecodable payloads, so that a
// difference in what validators observe can never cost a precommit.
func (h *VoteExtHandler) VerifyVoteExtensionHandler() sdk.VerifyVoteExtensionHandler {
	accept := &abci.ResponseVerifyVoteExtension{Status: abci.ResponseVerifyVoteExtension_ACCEPT}
	reject := &abci.ResponseVerifyVoteExtension{Status: abci.ResponseVerifyVoteExtension_REJECT}
	return func(_ sdk.Context, req *abci.RequestVerifyVoteExtension) (resp *abci.ResponseVerifyVoteExtension, err error) {
		defer func() {
			if r := recover(); r != nil {
				h.logger.Error("panic verifying a JWKS vote extension; accepting it", "height", req.Height, "panic", fmt.Sprint(r))
				resp, err = accept, nil
			}
		}()
		if len(req.VoteExtension) == 0 {
			return accept, nil
		}
		if len(req.VoteExtension) > types.MaxVoteExtensionBytes {
			return reject, nil
		}
		var ext types.JWKSVoteExtension
		if err := ext.Unmarshal(req.VoteExtension); err != nil {
			return reject, nil
		}
		return accept, nil
	}
}
