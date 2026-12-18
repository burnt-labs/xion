package e2e_dkim

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"strconv"
	"strings"
	"testing"
	"time"

	"cosmossdk.io/math"

	"github.com/burnt-labs/xion/e2e_tests/testlib"
	"github.com/burnt-labs/xion/x/dkim/types"
	dkimTypes "github.com/burnt-labs/xion/x/dkim/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	govModule "github.com/cosmos/cosmos-sdk/x/gov/types"
	govv1 "github.com/cosmos/cosmos-sdk/x/gov/types/v1"
	"github.com/cosmos/interchaintest/v11"
	"github.com/cosmos/interchaintest/v11/chain/cosmos"
	"github.com/cosmos/interchaintest/v11/ibc"
	"github.com/icza/dyno"
	"github.com/stretchr/testify/require"
)

// TestDKIMModule tests basic DKIM query operations.
// This test builds its own chain and uses the shared assertion functions.
func TestDKIMModule(t *testing.T) {
	ctx := t.Context()
	if testing.Short() {
		t.Skip("skipping in short mode")
	}

	// Set bech32 prefix before building chain
	config := sdk.GetConfig()
	config.SetBech32PrefixForAccount("xion", "xionpub")

	xion := testlib.BuildXionChain(t)

	// Use proposal tracker starting at 1 for standalone tests
	proposalTracker := testlib.NewProposalTracker(1)

	testlib.RunDKIMModuleAssertions(t, testlib.DKIMAssertionConfig{
		Chain:           xion,
		Ctx:             ctx,
		User:            nil, // Will create and fund a new user
		ProposalTracker: proposalTracker,
		TestData:        testlib.DefaultDKIMTestData(),
	})
}

// TestDKIMGovernance tests adding and removing DKIM records via governance proposals.
// This test builds its own chain and uses the shared assertion functions.
func TestDKIMGovernance(t *testing.T) {
	ctx := t.Context()
	if testing.Short() {
		t.Skip("skipping in short mode")
	}

	// Set bech32 prefix before building chain
	config := sdk.GetConfig()
	config.SetBech32PrefixForAccount("xion", "xionpub")

	xion := testlib.BuildXionChain(t)

	// Use proposal tracker starting at 1 for standalone tests
	proposalTracker := testlib.NewProposalTracker(1)

	testlib.RunDKIMGovernanceAssertions(t, testlib.DKIMAssertionConfig{
		Chain:           xion,
		Ctx:             ctx,
		User:            nil, // Will create and fund a new user
		ProposalTracker: proposalTracker,
		TestData:        testlib.DefaultDKIMTestData(),
	})
}

// TestDKIMPubKeyMaxSize ensures oversized DKIM pubkeys are rejected.
func TestDKIMPubKeyMaxSize(t *testing.T) {
	ctx := t.Context()
	if testing.Short() {
		t.Skip("skipping in short mode")
	}

	config := sdk.GetConfig()
	config.SetBech32PrefixForAccount("xion", "xionpub")

	xion := testlib.BuildXionChain(t)
	proposalTracker := testlib.NewProposalTracker(1)

	// Fund a user to submit the proposal.
	users := interchaintest.GetAndFundTestUsers(t, ctx, "dkim-max-size", math.NewInt(10_000_000_000), xion)
	chainUser := users[0]

	// Craft an oversized base64 key.
	// The MaxPubkeySizeBytes param checks the DECODED size, not the encoded base64 length.
	// Base64 encoding adds ~33% overhead, so decoded size = encoded_length * 3/4
	basePubKey := []byte("MIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8AMIIBCgKCAQEAv3bzh5rabT+IWegVAoGnS/kRO2kbgr+jls+Gm5S/bsYYCS/MFsWBuegRE8yHwfiyT5Q90KzwZGkeGL609yrgZKJDHv4TM2kmybi4Kr/CsnhjVojMM7iZVu2Ncx/i/PaCEJzo94dcd4nIS+GXrFnRxU/vIilLojJ01W+jwuxrrkNg8zx6a9wWRwdQUYGUIbGkYazPdYUd/8M8rviLwT9qsnJcM4b3Ie/gtcYzsL5LhuvhfbhRVNGXEMADasx++xxfbIpPr5AgpnZo+6rA1UCUfwZT83Q2pAybaOcpjGUEWpP8h30Gi5xiUBR8rLjweG3MtYlnqTHSyiHGUt9JSCXGPQIDAQAB")
	// Calculate the decoded size (base64 encoded length * 3/4)
	decodedSize := uint64(len(basePubKey) * 3 / 4)
	// Set maxSize param to be smaller than the decoded size to ensure our key is oversized
	updatedParams := dkimTypes.Params{
		VkeyIdentifier:     uint64(1),
		MaxPubkeySizeBytes: decodedSize - 1,
		PublicInputIndices: dkimTypes.DefaultPublicInputIndices(),
	}
	updateParamsMsg := &dkimTypes.MsgUpdateParams{
		Authority: testlib.GetModuleAddress(t, xion, ctx, govModule.ModuleName),
		Params:    updatedParams,
	}
	proposalID := proposalTracker.NextID()
	err := testlib.SubmitAndPassProposal(t, ctx, xion, chainUser, []cosmos.ProtoMessage{updateParamsMsg}, "Update DKIM Params", "Set max pubkey size smaller to trigger oversize", "", proposalID)
	require.NoError(t, err)
	// make sure params were updated
	paramsRes := queryDkimParams(t, ctx, xion)
	require.Equal(t, updatedParams.MaxPubkeySizeBytes, paramsRes.MaxPubkeySizeBytes)
	govModAddress := testlib.GetModuleAddress(t, xion, ctx, govModule.ModuleName)
	oversizedMsg := &dkimTypes.MsgAddDkimPubKeys{
		Authority: govModAddress,
		DkimPubkeys: []dkimTypes.DkimPubKey{{
			Domain:       "oversize.example.com",
			Selector:     "too-big",
			PubKey:       string(basePubKey),
			PoseidonHash: []byte("hash"),
		}},
	}
	require.NoError(t, oversizedMsg.ValidateBasic())

	proposal, err := xion.BuildProposal(
		[]cosmos.ProtoMessage{oversizedMsg},
		"Oversized DKIM key",
		"Oversized DKIM key should be rejected",
		"",
		"500000000"+xion.Config().Denom,
		chainUser.FormattedAddress(),
		false,
	)
	require.NoError(t, err)

	// Submit proposal (should go into voting), then vote yes and confirm it fails execution.
	proposalID = proposalTracker.NextID()
	submitHash, err := xion.SubmitProposal(ctx, chainUser.KeyName(), proposal)
	require.NoError(t, err)
	t.Logf("Submitted oversized DKIM proposal tx: %v", submitHash)

	prop, err := xion.GovQueryProposalV1(ctx, proposalID)
	require.NoError(t, err)
	require.Equal(t, proposalID, prop.Id)
	require.Equal(t, govv1.StatusVotingPeriod, prop.Status)

	err = xion.VoteOnProposalAllValidators(ctx, prop.Id, cosmos.ProposalVoteYes)
	require.NoError(t, err, "failed to submit votes")

	startHeight, err := xion.Height(ctx)
	require.NoError(t, err)

	failedProp, err := cosmos.PollForProposalStatusV1(ctx, xion, startHeight, startHeight+15, proposalID, govv1.StatusFailed)
	require.NoError(t, err, "proposal should fail due to oversized pubkey")
	require.Equal(t, proposalID, failedProp.Id, "polled proposal mismatch")
}

func queryDkimParams(t *testing.T, ctx context.Context, chain *cosmos.CosmosChain) types.Params {
	resp, err := testlib.ExecQuery(t, ctx, chain.GetNode(), "dkim", "params")
	require.NoError(t, err)

	paramsVal, err := dyno.Get(resp, "params")
	require.NoError(t, err)

	maxKeySize, err := dyno.GetString(paramsVal, "max_pubkey_size_bytes")
	require.NoError(t, err)
	maxSize, err := strconv.ParseUint(maxKeySize, 10, 64)
	require.NoError(t, err)

	return types.Params{
		MaxPubkeySizeBytes: maxSize,
	}
}

func TestDKIMRevokedKeyCannotBeReadded(t *testing.T) {
	ctx := t.Context()
	if testing.Short() {
		t.Skip("skipping in short mode")
	}

	config := sdk.GetConfig()
	config.SetBech32PrefixForAccount("xion", "xionpub")

	xion := testlib.BuildXionChain(t)
	proposalTracker := testlib.NewProposalTracker(1)

	// Fund a user to submit proposals and send revoke tx.
	users := interchaintest.GetAndFundTestUsers(t, ctx, "dkim-revoke", math.NewInt(10_000_000_000), xion)
	chainUser := users[0]

	govModAddress := testlib.GetModuleAddress(t, xion, ctx, govModule.ModuleName)

	// Generate RSA keypair (2048 bits) and derive DKIM-formatted pub/priv strings.
	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)

	pubKeyDER := x509.MarshalPKCS1PublicKey(&privateKey.PublicKey)
	pubKeyPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PUBLIC KEY",
		Bytes: pubKeyDER,
	})
	pubKeyBody, _ := strings.CutPrefix(string(pubKeyPEM), "-----BEGIN RSA PUBLIC KEY-----\n")
	pubKeyBody, _ = strings.CutSuffix(pubKeyBody, "\n-----END RSA PUBLIC KEY-----\n")
	pubKey := strings.ReplaceAll(pubKeyBody, "\n", "")
	hash, err := dkimTypes.ComputePoseidonHash(pubKey)
	require.NoError(t, err)

	privKeyPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(privateKey),
	})
	privKeyBody, _ := strings.CutPrefix(string(privKeyPEM), "-----BEGIN RSA PRIVATE KEY-----\n")
	privKeyBody, _ = strings.CutSuffix(privKeyBody, "\n-----END RSA PRIVATE KEY-----\n")
	privKey := strings.ReplaceAll(privKeyBody, "\n", "")

	// Add the key via governance.
	addMsg := &dkimTypes.MsgAddDkimPubKeys{
		Authority: govModAddress,
		DkimPubkeys: []dkimTypes.DkimPubKey{
			{
				Domain:       "revoked.com",
				Selector:     "dkim1",
				PubKey:       pubKey,
				PoseidonHash: []byte(hash.String()),
			},
		},
	}
	require.NoError(t, addMsg.ValidateBasic())

	addProposalID := proposalTracker.NextID()
	err = testlib.SubmitAndPassProposal(t, ctx, xion, chainUser, []cosmos.ProtoMessage{addMsg}, "Add DKIM key", "Add DKIM key", "Add DKIM key", addProposalID)
	require.NoError(t, err)

	// A direct revoke from an ordinary account is rejected: revocation is
	// governance-only. The record stays registered.
	_, err = testlib.ExecTx(t, ctx, xion.GetNode(), chainUser.KeyName(), "dkim", "revoke-dkim", "revoked.com", privKey)
	require.Error(t, err, "revoke from a non-authority signer must be rejected")
	t.Logf("direct revoke rejected: %v", err)
	_, err = testlib.ExecQuery(t, ctx, xion.GetNode(), "dkim", "dkim-pubkey", "revoked.com", "dkim1")
	require.NoError(t, err, "record must remain after a rejected revoke")

	// Governance revokes the key.
	revokeMsg := &dkimTypes.MsgRevokeDkimPubKey{
		Signer:  govModAddress,
		Domain:  "revoked.com",
		PrivKey: privKeyPEM,
	}
	require.NoError(t, revokeMsg.ValidateBasic())
	revokeProposalID := proposalTracker.NextID()
	err = testlib.SubmitAndPassProposal(t, ctx, xion, chainUser, []cosmos.ProtoMessage{revokeMsg}, "Revoke DKIM key", "Revoke DKIM key", "Revoke DKIM key", revokeProposalID)
	require.NoError(t, err)
	_, err = testlib.ExecQuery(t, ctx, xion.GetNode(), "dkim", "dkim-pubkey", "revoked.com", "dkim1")
	require.Error(t, err, "record must be removed by the revoke proposal")

	// Attempt to re-add the same pubkey under a different domain/selector; should fail.
	readdMsg := &dkimTypes.MsgAddDkimPubKeys{
		Authority: govModAddress,
		DkimPubkeys: []dkimTypes.DkimPubKey{
			{
				Domain:       "other.com",
				Selector:     "dkim2",
				PubKey:       pubKey,
				PoseidonHash: []byte(hash.String()),
			},
		},
	}
	require.NoError(t, readdMsg.ValidateBasic())

	readdProposalID := proposalTracker.NextID()
	err = submitAndVoteProposalWithGas(t, ctx, xion, chainUser, []cosmos.ProtoMessage{readdMsg}, readdProposalID)
	require.NoError(t, err)
	propInfo, err := xion.GovQueryProposalV1(ctx, readdProposalID)
	require.NoError(t, err)
	require.Equal(t, govv1.StatusFailed, propInfo.Status, "proposal should be rejected due to revoked key")

	// A second proposal unrevokes the key and registers the record again.
	unrevokeMsg := &dkimTypes.MsgUnrevokeDkimPubKey{
		Authority: govModAddress,
		PubKey:    pubKey,
	}
	require.NoError(t, unrevokeMsg.ValidateBasic())
	restoreProposalID := proposalTracker.NextID()
	err = testlib.SubmitAndPassProposal(t, ctx, xion, chainUser, []cosmos.ProtoMessage{unrevokeMsg, addMsg}, "Restore DKIM key", "Restore DKIM key", "Restore DKIM key", restoreProposalID)
	require.NoError(t, err)
	_, err = testlib.ExecQuery(t, ctx, xion.GetNode(), "dkim", "dkim-pubkey", "revoked.com", "dkim1")
	require.NoError(t, err, "record must be registered again after the restore proposal")
}

// submitAndPassProposalWithGas submits a proposal,
// votes yes with all validators, and waits for the proposal to pass.
func submitAndVoteProposalWithGas(
	t *testing.T,
	ctx context.Context,
	chain *cosmos.CosmosChain,
	proposer ibc.Wallet,
	proposalMsgs []cosmos.ProtoMessage,
	proposalID uint64,
) error {
	prop, err := chain.BuildProposal(
		proposalMsgs,
		"test proposal",
		"test proposal",
		"",
		"500000000"+chain.Config().Denom,
		proposer.FormattedAddress(),
		false,
	)
	require.NoError(t, err)

	_, err = chain.SubmitProposal(ctx, proposer.KeyName(), prop)
	if err != nil {
		return err
	}

	propInfo, err := chain.GovQueryProposalV1(ctx, proposalID)
	if err != nil {
		return err
	}
	require.Equal(t, propInfo.Status, govv1.StatusVotingPeriod)

	err = chain.VoteOnProposalAllValidators(ctx, propInfo.Id, cosmos.ProposalVoteYes)
	require.NoError(t, err, "failed to submit votes")

	require.Eventuallyf(t, func() bool {
		proposalInfo, err := chain.GovQueryProposalV1(ctx, proposalID)
		if err != nil {
			require.NoError(t, err)
		} else {
			if proposalInfo.Status != govv1.StatusVotingPeriod {
				return true
			}
			t.Logf("Waiting for proposal %d to reach PASSED, current status: %s", proposalID, proposalInfo.Status)
		}
		return false
	}, time.Second*18, time.Second*6, "proposal did not pass")

	return nil
}
