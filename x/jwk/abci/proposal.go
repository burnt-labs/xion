package abci

import (
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"

	abci "github.com/cometbft/cometbft/abci/types"
	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"
	cmttypes "github.com/cometbft/cometbft/types"

	"cosmossdk.io/core/comet"
	"cosmossdk.io/log/v2"

	"github.com/cosmos/cosmos-sdk/baseapp"
	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/burnt-labs/xion/x/jwk/keeper"
	"github.com/burnt-labs/xion/x/jwk/types"
)

// Event emitted when an issuer's agreed key set is committed.
const (
	EventTypeTrackedJWKSUpdated = "jwk_tracked_jwks_updated"
	AttributeKeyIssuerID        = "issuer_id"
	AttributeKeySetHash         = "set_hash"
)

// ProposalHandler puts the key-set updates that more than 2/3 of voting
// power agreed on into the block (PrepareProposal), makes every validator
// check them against the vote extensions they were tallied from
// (ProcessProposal), and applies them (PreBlock).
//
// The updates travel as one blob at tx index 0: InjectionPrefix followed by
// a JWKSInjection holding the extended commit and the updates. The SDK tx
// decoder rejects the blob, so FinalizeBlock records an ErrTxDecode result
// for it and executes the other transactions as usual.
type ProposalHandler struct {
	k       keeper.Keeper
	vs      baseapp.ValidatorStore
	prepare sdk.PrepareProposalHandler
	process sdk.ProcessProposalHandler
	logger  log.Logger
}

// NewProposalHandler wraps the app's prepare and process handlers. vs looks
// up validators' consensus keys to check vote-extension signatures.
func NewProposalHandler(k keeper.Keeper, vs baseapp.ValidatorStore, prepare sdk.PrepareProposalHandler, process sdk.ProcessProposalHandler, logger log.Logger) *ProposalHandler {
	if logger == nil {
		logger = log.NewNopLogger()
	}
	return &ProposalHandler{k: k, vs: vs, prepare: prepare, process: process, logger: logger.With("module", "x/jwk/abci")}
}

// PrepareProposal injects the key-set updates the local extended commit
// supports, when vote extensions are enabled for the height and there is an
// update or an observation round is due. The blob may take at most a quarter
// of MaxTxBytes, and the wrapped handler gets what is left. Any problem with
// the jwk work is logged and the block is built without the blob.
func (h *ProposalHandler) PrepareProposal() sdk.PrepareProposalHandler {
	return func(ctx sdk.Context, req *abci.RequestPrepareProposal) (*abci.ResponsePrepareProposal, error) {
		blob := h.buildInjection(ctx, req)
		if blob == nil {
			return h.prepare(ctx, req)
		}
		inner := *req
		inner.MaxTxBytes -= cmttypes.ComputeProtoSizeForTxs([]cmttypes.Tx{blob})
		resp, err := h.prepare(ctx, &inner)
		if err != nil {
			return resp, err
		}
		txs := make([][]byte, 0, len(resp.Txs)+1)
		txs = append(txs, blob)
		txs = append(txs, resp.Txs...)
		return &abci.ResponsePrepareProposal{Txs: txs}, nil
	}
}

func (h *ProposalHandler) buildInjection(ctx sdk.Context, req *abci.RequestPrepareProposal) (blob []byte) {
	defer func() {
		if r := recover(); r != nil {
			h.logger.Error("panic building the JWKS injection; proposing without it", "height", req.Height, "panic", fmt.Sprint(r))
			blob = nil
		}
	}()
	if !voteExtensionsEnabled(ctx, req.Height) {
		return nil
	}
	if err := h.checkCommit(ctx, req.LocalLastCommit); err != nil {
		h.logger.Error("local extended commit does not validate; proposing without a JWKS injection", "height", req.Height, "err", err)
		return nil
	}
	state := h.k.TallyState(ctx)
	updates := keeper.Tally(state, DecodeVotes(req.LocalLastCommit))
	if !injectionDue(state, updates, h.k.GetParams(ctx), req.Height) {
		return nil
	}
	eci, err := req.LocalLastCommit.Marshal()
	if err != nil {
		h.logger.Error("cannot encode the extended commit; proposing without a JWKS injection", "height", req.Height, "err", err)
		return nil
	}
	blob, err = EncodeInjection(&types.JWKSInjection{ExtendedCommitInfo: eci, Updates: updates})
	if err != nil {
		h.logger.Error("cannot encode the JWKS injection; proposing without it", "height", req.Height, "err", err)
		return nil
	}
	if int64(len(blob)) > req.MaxTxBytes/4 {
		h.logger.Error("JWKS injection exceeds a quarter of the block's tx bytes; proposing without it", "height", req.Height, "size", len(blob), "max_tx_bytes", req.MaxTxBytes)
		return nil
	}
	return blob
}

// ProcessProposal rejects a proposal that carries the injection prefix at an
// index above 0, or whose injection fails verifyInjection. A proposal
// without an injection is never rejected for leaving out an update. The
// wrapped handler sees the transactions after the injection.
func (h *ProposalHandler) ProcessProposal() sdk.ProcessProposalHandler {
	reject := &abci.ResponseProcessProposal{Status: abci.ResponseProcessProposal_REJECT}
	return func(ctx sdk.Context, req *abci.RequestProcessProposal) (*abci.ResponseProcessProposal, error) {
		for i := 1; i < len(req.Txs); i++ {
			if HasInjectionPrefix(req.Txs[i]) {
				h.logger.Error("rejecting proposal: JWKS injection at a tx index other than 0", "height", req.Height, "index", i)
				return reject, nil
			}
		}
		if len(req.Txs) == 0 || !HasInjectionPrefix(req.Txs[0]) {
			return h.process(ctx, req)
		}
		if _, err := h.verifyInjection(ctx, req.Txs[0], req.Height); err != nil {
			h.logger.Error("rejecting proposal: invalid JWKS injection", "height", req.Height, "err", err)
			return reject, nil
		}
		inner := *req
		inner.Txs = req.Txs[1:]
		return h.process(ctx, &inner)
	}
}

// PreBlock applies a block's key-set injection and prunes expired retiring
// keys. It verifies the injection exactly as ProcessProposal does, because a
// node catching up through blocksync never ran ProcessProposal for the
// block. A failed check or apply is logged and changes no key set; PreBlock
// never panics and never fails the block.
func (h *ProposalHandler) PreBlock(ctx sdk.Context, req *abci.RequestFinalizeBlock) {
	if req == nil {
		req = &abci.RequestFinalizeBlock{Height: ctx.BlockHeight()}
	}
	defer func() {
		if r := recover(); r != nil {
			h.logger.Error("panic in the JWKS pre-blocker; no key-set change applied", "height", req.Height, "panic", fmt.Sprint(r))
		}
	}()
	cctx, write := ctx.CacheContext()
	if len(req.Txs) > 0 && HasInjectionPrefix(req.Txs[0]) {
		if err := h.applyInjection(cctx, req.Txs[0], req.Height); err != nil {
			h.logger.Error("JWKS injection not applied", "height", req.Height, "err", err)
			cctx, write = ctx.CacheContext()
		}
	}
	h.k.PruneRetiring(cctx)
	write()
}

func (h *ProposalHandler) applyInjection(ctx sdk.Context, tx []byte, height int64) error {
	v, err := h.verifyInjection(ctx, tx, height)
	if err != nil {
		return err
	}
	for _, u := range v.updates {
		set, err := types.ParseCanonicalJWKS(u.CanonicalJwks, v.state.MaxKeys)
		if err != nil {
			return fmt.Errorf("issuer %s: %w", u.IssuerId, err)
		}
		if err := h.k.ApplyTrackedSetUpdate(ctx, u.IssuerId, set); err != nil {
			return fmt.Errorf("issuer %s: %w", u.IssuerId, err)
		}
		ctx.EventManager().EmitEvent(sdk.NewEvent(EventTypeTrackedJWKSUpdated,
			sdk.NewAttribute(AttributeKeyIssuerID, u.IssuerId),
			sdk.NewAttribute(AttributeKeySetHash, hex.EncodeToString(u.SetHash)),
		))
		h.logger.Info("committed an agreed JWKS key set", "height", height, "issuer", u.IssuerId, "set_hash", hex.EncodeToString(u.SetHash))
	}
	obs := keeper.Observations(v.state, v.votes, height)
	for _, issuer := range v.state.Issuers {
		h.k.SetValidatorObservations(ctx, issuer.ID, obs[issuer.ID])
	}
	return nil
}

type verifiedInjection struct {
	state   keeper.TallyState
	votes   []keeper.VoteInput
	updates []types.TrackedSetUpdate
}

// verifyInjection checks an injection: vote extensions are enabled for the
// height, the blob and its extended commit decode, the commit's extension
// signatures and power pass baseapp.ValidateVoteExtensions and its vote
// flags match the block's last commit, the updates equal a fresh tally of
// that commit against committed state, and an injection without updates
// falls on the observation schedule.
func (h *ProposalHandler) verifyInjection(ctx sdk.Context, tx []byte, height int64) (*verifiedInjection, error) {
	if !voteExtensionsEnabled(ctx, height) {
		return nil, errors.New("vote extensions are not enabled at this height")
	}
	inj, _, err := DecodeInjection(tx)
	if err != nil {
		return nil, err
	}
	var eci abci.ExtendedCommitInfo
	if err := eci.Unmarshal(inj.ExtendedCommitInfo); err != nil {
		return nil, fmt.Errorf("decode extended commit: %w", err)
	}
	if err := h.checkCommit(ctx, eci); err != nil {
		return nil, err
	}
	state := h.k.TallyState(ctx)
	votes := DecodeVotes(eci)
	want := keeper.Tally(state, votes)
	if !updatesEqual(inj.Updates, want) {
		return nil, errors.New("injected updates differ from the tally of the extended commit")
	}
	if !injectionDue(state, want, h.k.GetParams(ctx), height) {
		return nil, errors.New("injection carries no updates off the observation schedule")
	}
	return &verifiedInjection{state: state, votes: votes, updates: want}, nil
}

// checkCommit validates an extended commit's extension signatures and
// power, and that every vote's flag matches the block's last commit, which
// baseapp.ValidateVoteExtensions does not compare.
func (h *ProposalHandler) checkCommit(ctx sdk.Context, eci abci.ExtendedCommitInfo) error {
	if err := baseapp.ValidateVoteExtensions(ctx, h.vs, 0, "", eci); err != nil {
		return err
	}
	lc := ctx.CometInfo().GetLastCommit()
	for i, v := range eci.Votes {
		if comet.BlockIDFlag(v.BlockIdFlag) != lc.Votes().Get(i).GetBlockIDFlag() {
			return fmt.Errorf("extended commit vote %d flag %d does not match the last commit", i, v.BlockIdFlag)
		}
	}
	return nil
}

// DecodeVotes turns an extended commit into tally inputs. An empty or
// undecodable extension, or one of another version, abstains.
func DecodeVotes(eci abci.ExtendedCommitInfo) []keeper.VoteInput {
	votes := make([]keeper.VoteInput, len(eci.Votes))
	for i, v := range eci.Votes {
		votes[i] = keeper.VoteInput{
			ConsAddress: v.Validator.Address,
			Power:       v.Validator.Power,
			Committed:   v.BlockIdFlag == cmtproto.BlockIDFlagCommit,
		}
		if len(v.VoteExtension) == 0 {
			continue
		}
		var ext types.JWKSVoteExtension
		if err := ext.Unmarshal(v.VoteExtension); err != nil || ext.Version != VoteExtensionVersion {
			continue
		}
		votes[i].Ext = &ext
	}
	return votes
}

// voteExtensionsEnabled mirrors baseapp.ValidateVoteExtensions: a block at
// height H carries extensions only when H is above a non-zero enable height.
func voteExtensionsEnabled(ctx sdk.Context, height int64) bool {
	cp := ctx.ConsensusParams()
	return cp.Abci != nil && cp.Abci.VoteExtensionsEnableHeight != 0 && height > cp.Abci.VoteExtensionsEnableHeight
}

// injectionDue reports whether a block at height carries an injection: it
// has updates, or there is a trusted issuer and observations are due.
func injectionDue(state keeper.TallyState, updates []types.TrackedSetUpdate, params types.Params, height int64) bool {
	if len(updates) > 0 {
		return true
	}
	interval := params.ObservationRecordInterval
	return len(state.Issuers) > 0 && interval > 0 && height > 0 && uint64(height)%interval == 0
}

func updatesEqual(a, b []types.TrackedSetUpdate) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].IssuerId != b[i].IssuerId ||
			!bytes.Equal(a[i].SetHash, b[i].SetHash) ||
			!bytes.Equal(a[i].CanonicalJwks, b[i].CanonicalJwks) {
			return false
		}
	}
	return true
}
