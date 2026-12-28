package e2e_app

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"

	interchaintest "github.com/cosmos/interchaintest/v11"
	"github.com/cosmos/interchaintest/v11/chain/cosmos"
	"github.com/cosmos/interchaintest/v11/ibc"
	"github.com/cosmos/interchaintest/v11/testutil"

	"cosmossdk.io/math"

	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	consensustypes "github.com/cosmos/cosmos-sdk/x/consensus/types"
	govtypes "github.com/cosmos/cosmos-sdk/x/gov/types"
	govv1 "github.com/cosmos/cosmos-sdk/x/gov/types/v1"
	slashingtypes "github.com/cosmos/cosmos-sdk/x/slashing/types"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"

	"github.com/burnt-labs/xion/e2e_tests/testlib"
)

const (
	ed25519KeyType = "ed25519"
	mlDsa65KeyType = "ml_dsa_65"
	// mlDsa65SignatureSize is the ML-DSA-65 signature length (FIPS 204).
	mlDsa65SignatureSize = 3309
	// rotationHome is the second node home, inside the validator's volume,
	// where the new ML-DSA-65 key is generated.
	rotationHome = "rot"
)

// privValidatorKey is the part of priv_validator_key.json the test reads.
type privValidatorKey struct {
	Address string `json:"address"`
	PubKey  struct {
		Type string `json:"type"`
	} `json:"pub_key"`
}

// TestAppConsensusKeyRotation enables ML-DSA-65 validator consensus keys by
// governance on a running chain, rotates every validator to them, and checks
// how the allowed key types gate validator keys afterwards.
func TestAppConsensusKeyRotation(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping in short mode")
	}
	ctx := t.Context()

	xion, proposer, proposals, first := enableMlDsaAndRotateFirst(t, testlib.XionLocalChainSpec(t, 4, 0))
	rotated := []rotation{first}
	for i := 1; i < 3; i++ {
		rotated = append(rotated, rotateToMlDsa(t, xion, i))
	}

	// Validator 3 still signs with ed25519, so removing ed25519 must fail at
	// execution instead of halting the chain at that validator's next power change.
	failed := submitAndFailProposal(t, xion, proposer,
		keyTypesUpdate(t, xion.GetNode(), mlDsa65KeyType), proposals.NextID())
	require.Contains(t, failed.FailedReason, "still uses consensus key type ed25519")
	require.Equal(t, []string{ed25519KeyType, mlDsa65KeyType}, queryConsensusParams(t, xion.GetNode()).Validator.PubKeyTypes)

	rotated = append(rotated, rotateToMlDsa(t, xion, 3))
	require.NoError(t, testutil.WaitForBlocks(ctx, 5, xion))
	for _, r := range rotated {
		requireRotated(t, xion, r, len(rotated))
	}

	// With no ed25519 validator left, removing ed25519 executes.
	require.NoError(t, testlib.SubmitAndPassProposal(t, ctx, xion, proposer,
		[]cosmos.ProtoMessage{keyTypesUpdate(t, xion.GetNode(), mlDsa65KeyType)},
		"Allow only ML-DSA-65 validator consensus keys", "Removes ed25519 from the allowed validator key types.", "", proposals.NextID()))
	require.Equal(t, []string{mlDsa65KeyType}, queryConsensusParams(t, xion.GetNode()).Validator.PubKeyTypes)

	// A new ed25519 validator is now refused, and the chain keeps going.
	ed25519PubKey := newConsensusPubKey(t, xion.GetNode(), "ed", ed25519KeyType)
	_, err := createValidator(t, xion.GetNode(), proposer, ed25519PubKey)
	require.ErrorContains(t, err, "validator pubkey type is not supported")
	require.ErrorContains(t, err, "got: ed25519")
	require.NoError(t, testutil.WaitForBlocks(ctx, 5, xion))
	for _, r := range rotated {
		requireSigning(t, xion, r)
	}
}

// TestAppConsensusKeyRotationOnReleasedImage runs the enable-and-rotate steps
// on the release image the networks run (XION_FROM_IMAGE), which shows whether
// a network can adopt ML-DSA-65 keys by governance alone, without a binary
// upgrade. That image predates the key-type guard, so the removal steps of
// TestAppConsensusKeyRotation are not run here.
func TestAppConsensusKeyRotationOnReleasedImage(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping in short mode")
	}
	ref := strings.TrimSpace(os.Getenv(testlib.XionFromImageEnv))
	if ref == "" {
		t.Skipf("%s not set", testlib.XionFromImageEnv)
	}
	parts, err := testlib.SplitImageRef(ref)
	require.NoError(t, err)

	spec := testlib.XionLocalChainSpec(t, 4, 0)
	spec.Version = parts[1]
	spec.Images = []ibc.DockerImage{{Repository: parts[0], Version: parts[1], UIDGID: "1000:1000"}}
	// Only params the released image knows.
	spec.ModifyGenesis = cosmos.ModifyGenesis(testlib.UpgradeGenesisKVMods)
	t.Logf("running on %s", ref)

	enableMlDsaAndRotateFirst(t, spec)
}

// enableMlDsaAndRotateFirst starts a four-validator chain from spec, allows
// ML-DSA-65 keys by governance and rotates validator 0 to one.
func enableMlDsaAndRotateFirst(t *testing.T, spec *interchaintest.ChainSpec) (*cosmos.CosmosChain, ibc.Wallet, *testlib.ProposalTracker, rotation) {
	t.Helper()
	ctx := t.Context()

	xion := testlib.BuildXionChainWithSpec(t, spec)
	require.Len(t, xion.Validators, 4)

	users := interchaintest.GetAndFundTestUsers(t, ctx, "consensus-keys", math.NewInt(10_000_000_000), xion)
	proposer := users[0]
	require.NoError(t, testutil.WaitForBlocks(ctx, 2, xion))
	proposals := testlib.NewProposalTracker(1)

	require.Equal(t, []string{ed25519KeyType}, queryConsensusParams(t, xion.GetNode()).Validator.PubKeyTypes)

	// Enabling ML-DSA-65 is a param change; no node restarts in between.
	startHeight, err := xion.Height(ctx)
	require.NoError(t, err)
	require.NoError(t, testlib.SubmitAndPassProposal(t, ctx, xion, proposer,
		[]cosmos.ProtoMessage{keyTypesUpdate(t, xion.GetNode(), ed25519KeyType, mlDsa65KeyType)},
		"Allow ML-DSA-65 validator consensus keys", "Adds ml_dsa_65 to the allowed validator key types.", "", proposals.NextID()))
	require.Equal(t, []string{ed25519KeyType, mlDsa65KeyType}, queryConsensusParams(t, xion.GetNode()).Validator.PubKeyTypes)
	endHeight, err := xion.Height(ctx)
	require.NoError(t, err)
	t.Logf("ml_dsa_65 allowed between heights %d and %d, no restart between proposal and params change", startHeight, endHeight)

	first := rotateToMlDsa(t, xion, 0)
	require.NoError(t, testutil.WaitForBlocks(ctx, 20, xion))
	requireRotated(t, xion, first, 1)
	return xion, proposer, proposals, first
}

type rotation struct {
	index   int
	oldAddr string // hex, upper case, as in priv_validator_key.json and RPC
	newAddr string
}

// queryConsensusParams reads the consensus params over gRPC.
func queryConsensusParams(t *testing.T, node *cosmos.ChainNode) *cmtproto.ConsensusParams {
	t.Helper()
	res, err := consensustypes.NewQueryClient(node.GrpcConn).Params(t.Context(), &consensustypes.QueryParamsRequest{})
	require.NoError(t, err)
	require.NotNil(t, res.Params)
	return res.Params
}

// keyTypesUpdate builds a consensus MsgUpdateParams that keeps the live block,
// evidence and ABCI params and sets the allowed validator key types.
func keyTypesUpdate(t *testing.T, node *cosmos.ChainNode, keyTypes ...string) *consensustypes.MsgUpdateParams {
	t.Helper()
	cur := queryConsensusParams(t, node)
	return &consensustypes.MsgUpdateParams{
		Authority: authtypes.NewModuleAddress(govtypes.ModuleName).String(),
		Block:     cur.Block,
		Evidence:  cur.Evidence,
		Validator: &cmtproto.ValidatorParams{PubKeyTypes: keyTypes},
		Abci:      cur.Abci,
	}
}

// submitAndFailProposal submits a proposal, votes yes with every validator and
// returns it once it is out of the voting period, requiring it to have failed
// at execution.
func submitAndFailProposal(t *testing.T, chain *cosmos.CosmosChain, proposer ibc.Wallet, msg cosmos.ProtoMessage, proposalID uint64) *govv1.Proposal {
	t.Helper()
	ctx := t.Context()
	prop, err := chain.BuildProposal([]cosmos.ProtoMessage{msg},
		"Allow only ML-DSA-65 validator consensus keys", "Removes ed25519 while a validator still uses it.", "",
		"500000000"+chain.Config().Denom, proposer.FormattedAddress(), false)
	require.NoError(t, err)
	_, err = chain.SubmitProposal(ctx, proposer.KeyName(), prop)
	require.NoError(t, err)
	require.NoError(t, chain.VoteOnProposalAllValidators(ctx, proposalID, cosmos.ProposalVoteYes))

	var out *govv1.Proposal
	require.Eventually(t, func() bool {
		p, err := chain.GovQueryProposalV1(ctx, proposalID)
		if err != nil || p.Status == govv1.StatusVotingPeriod || p.Status == govv1.StatusDepositPeriod {
			return false
		}
		out = p
		return true
	}, time.Minute, time.Second, "proposal %d never left the voting period", proposalID)
	require.Equal(t, govv1.StatusFailed, out.Status, "proposal %d: %s", proposalID, out.FailedReason)
	t.Logf("proposal %d failed at execution: %s", proposalID, out.FailedReason)
	return out
}

// newConsensusPubKey creates a second home on the node with a fresh consensus
// key of the given type and returns the key as the CLI's pubkey JSON.
func newConsensusPubKey(t *testing.T, node *cosmos.ChainNode, home, algo string) string {
	t.Helper()
	ctx := t.Context()
	dir := path.Join(node.HomeDir(), home)
	_, stderr, err := node.Exec(ctx, []string{
		node.Chain.Config().Bin, "init", home,
		"--chain-id", node.Chain.Config().ChainID,
		"--consensus-key-algo", algo,
		"--home", dir,
	}, node.Chain.Config().Env)
	require.NoError(t, err, string(stderr))
	stdout, stderr, err := node.Exec(ctx, []string{
		node.Chain.Config().Bin, "comet", "show-validator", "--home", dir,
	}, node.Chain.Config().Env)
	require.NoError(t, err, string(stderr))
	return strings.TrimSpace(string(stdout))
}

func readPrivValidatorKey(t *testing.T, node *cosmos.ChainNode, relPath string) privValidatorKey {
	t.Helper()
	bz, err := node.ReadFile(t.Context(), relPath)
	require.NoError(t, err)
	var key privValidatorKey
	require.NoError(t, json.Unmarshal(bz, &key))
	return key
}

// rotateToMlDsa rotates validator i to a new ML-DSA-65 key and cuts the node
// over to it with a restart, keeping its signing state file.
func rotateToMlDsa(t *testing.T, chain *cosmos.CosmosChain, i int) rotation {
	t.Helper()
	ctx := t.Context()
	node := chain.Validators[i]
	// Query through a validator that is not restarted below.
	other := chain.Validators[(i+1)%len(chain.Validators)]

	oldKey := readPrivValidatorKey(t, node, "config/priv_validator_key.json")
	require.Contains(t, oldKey.PubKey.Type, "Ed25519")

	pubKey := newConsensusPubKey(t, node, rotationHome, mlDsa65KeyType)
	require.Contains(t, pubKey, "/cosmos.crypto.mldsa65.PubKey")
	newKey := readPrivValidatorKey(t, node, path.Join(rotationHome, "config/priv_validator_key.json"))
	require.Contains(t, newKey.PubKey.Type, "MlDsa65")

	stakingParams, err := stakingtypes.NewQueryClient(other.GrpcConn).Params(ctx, &stakingtypes.QueryParamsRequest{})
	require.NoError(t, err)
	fee := stakingParams.Params.KeyRotationFee
	require.True(t, fee.IsPositive())

	operator, err := node.AccountKeyBech32(ctx, "validator")
	require.NoError(t, err)
	before, err := chain.GetBalance(ctx, operator, fee.Denom)
	require.NoError(t, err)

	_, err = node.ExecTx(ctx, "validator", "staking", "rotate-cons-pub-key", pubKey, "--gas", "auto")
	require.NoError(t, err)

	after, err := chain.GetBalance(ctx, operator, fee.Denom)
	require.NoError(t, err)
	require.True(t, before.Sub(after).GTE(fee.Amount), "rotation fee not charged: before %s after %s fee %s", before, after, fee)
	t.Logf("validator %d rotated %s -> %s, fee %s", i, oldKey.Address, newKey.Address, fee)

	// Cut over: the node signs with the new key from its restart on.
	newKeyJSON, err := node.ReadFile(ctx, path.Join(rotationHome, "config/priv_validator_key.json"))
	require.NoError(t, err)
	require.NoError(t, node.StopContainer(ctx))
	require.NoError(t, node.WriteFile(ctx, newKeyJSON, "config/priv_validator_key.json"))
	require.NoError(t, node.StartContainer(ctx))

	r := rotation{index: i, oldAddr: strings.ToUpper(oldKey.Address), newAddr: strings.ToUpper(newKey.Address)}
	// The next rotation stops another validator; this one must be signing again
	// first, or the chain loses 2/3.
	requireSigning(t, chain, r)
	return r
}

// requireSigning waits until a block's last commit carries the validator's
// new-key signature. Heights and blocks come from one node, which may trail
// the others by a block.
func requireSigning(t *testing.T, chain *cosmos.CosmosChain, r rotation) {
	t.Helper()
	ctx := t.Context()
	node := chain.Validators[(r.index+1)%len(chain.Validators)]
	require.Eventually(t, func() bool {
		h, err := node.Height(ctx)
		if err != nil {
			return false
		}
		block, err := node.Client.Block(ctx, &h)
		if err != nil {
			return false
		}
		for _, s := range block.Block.LastCommit.Signatures {
			if strings.EqualFold(hex.EncodeToString(s.ValidatorAddress), r.newAddr) && len(s.Signature) > 0 {
				return true
			}
		}
		return false
	}, 90*time.Second, time.Second, "validator %d never signed with its new key", r.index)
}

// requireRotated checks a rotated validator from the outside: CometBFT's
// validator set, its slashing record, and the last five commits.
func requireRotated(t *testing.T, chain *cosmos.CosmosChain, r rotation, wantMlDsa int) {
	t.Helper()
	ctx := t.Context()
	node := chain.Validators[(r.index+1)%len(chain.Validators)]

	height, err := node.Height(ctx)
	require.NoError(t, err)

	// (a) The set lists the new key and not the old one.
	page, perPage := 1, 100
	vals, err := node.Client.Validators(ctx, &height, &page, &perPage)
	require.NoError(t, err)
	mlDsa := 0
	var found bool
	for _, v := range vals.Validators {
		addr := strings.ToUpper(hex.EncodeToString(v.Address))
		require.NotEqual(t, r.oldAddr, addr, "old key of validator %d is still in the set", r.index)
		if v.PubKey.Type() == mlDsa65KeyType {
			mlDsa++
		}
		if addr == r.newAddr {
			found = true
			require.Equal(t, mlDsa65KeyType, v.PubKey.Type())
		}
	}
	require.True(t, found, "new key of validator %d is not in the set", r.index)
	require.Equal(t, wantMlDsa, mlDsa)

	// (b) Not jailed for the downtime of the cutover.
	newAddrBz, err := hex.DecodeString(r.newAddr)
	require.NoError(t, err)
	consAddr, err := sdk.Bech32ifyAddressBytes("xionvalcons", newAddrBz)
	require.NoError(t, err)
	info, err := slashingtypes.NewQueryClient(node.GrpcConn).SigningInfo(ctx, &slashingtypes.QuerySigningInfoRequest{ConsAddress: consAddr})
	require.NoError(t, err)
	require.False(t, info.ValSigningInfo.Tombstoned)
	require.False(t, info.ValSigningInfo.JailedUntil.After(time.Unix(0, 0)), "validator %d jailed until %s", r.index, info.ValSigningInfo.JailedUntil)
	t.Logf("validator %d: missed_blocks_counter %d after cutover", r.index, info.ValSigningInfo.MissedBlocksCounter)

	// (c) The last five commits carry its ML-DSA-65 signature and never the
	// old key. A commit can miss a late vote, so one signature is enough.
	signed := 0
	for h := height - 4; h <= height; h++ {
		block, err := node.Client.Block(ctx, &h)
		require.NoError(t, err)
		for _, s := range block.Block.LastCommit.Signatures {
			addr := strings.ToUpper(hex.EncodeToString(s.ValidatorAddress))
			require.NotEqual(t, r.oldAddr, addr, "old key of validator %d signed block %d", r.index, h-1)
			if addr == r.newAddr && len(s.Signature) > 0 {
				require.Len(t, s.Signature, mlDsa65SignatureSize)
				signed++
			}
		}
	}
	require.Positive(t, signed, "validator %d signed none of the last five commits", r.index)
	t.Logf("validator %d: signed %d of the last 5 commits", r.index, signed)

	// (d) The chain keeps going.
	require.NoError(t, testutil.WaitForBlocks(ctx, 2, chain))
	after, err := node.Height(ctx)
	require.NoError(t, err)
	require.Greater(t, after, height)
}

// createValidator submits a MsgCreateValidator for the given consensus key.
func createValidator(t *testing.T, node *cosmos.ChainNode, from ibc.Wallet, pubKey string) (string, error) {
	t.Helper()
	ctx := t.Context()
	bz, err := json.Marshal(map[string]any{
		"pubkey":                     json.RawMessage(pubKey),
		"amount":                     fmt.Sprintf("1000000%s", node.Chain.Config().Denom),
		"moniker":                    "ed25519-after-removal",
		"commission-rate":            "0.1",
		"commission-max-rate":        "0.2",
		"commission-max-change-rate": "0.01",
		"min-self-delegation":        "1",
	})
	require.NoError(t, err)
	require.NoError(t, node.WriteFile(ctx, bz, "create-validator.json"))
	return node.ExecTx(ctx, from.KeyName(), "staking", "create-validator", path.Join(node.HomeDir(), "create-validator.json"))
}
