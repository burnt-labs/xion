package e2e_aa

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"sort"
	"strings"
	"testing"
	"time"

	"cosmossdk.io/math"
	"github.com/cosmos/cosmos-sdk/crypto/keyring"
	"github.com/cosmos/cosmos-sdk/types"
	ibctest "github.com/cosmos/interchaintest/v11"
	"github.com/cosmos/interchaintest/v11/chain/cosmos"
	"github.com/cosmos/interchaintest/v11/testutil"
	"github.com/stretchr/testify/require"

	"github.com/burnt-labs/xion/e2e_tests/testlib"
	aatypes "github.com/burnt-labs/xion/x/abstractaccount/types"
)

const classicalRejected = "classical signature rejected"

// TestAAClassicalFreeze installs a 2-of-3 guardian set of ML-DSA-65 accounts by
// governance, freezes classical signatures with two guardian approvals, and
// checks that classical signers (a secp256k1 account, a smart account with a
// Secp256K1 authenticator, an authz grantee) are rejected while an ML-DSA-65
// account still transacts and no guardian can loosen the policy.
func TestAAClassicalFreeze(t *testing.T) {
	ctx := t.Context()
	if testing.Short() {
		t.Skip("skipping in short mode")
	}
	t.Parallel()

	xion := testlib.BuildXionChain(t)
	node := xion.GetNode()
	chainID := xion.Config().ChainID
	denom := xion.Config().Denom

	config := types.GetConfig()
	config.SetBech32PrefixForAccount("xion", "xionpub")

	user, err := ibctest.GetAndFundTestUserWithMnemonic(ctx, "default", testlib.DeployerMnemonic, math.NewInt(10_000_000_000), xion)
	require.NoError(t, err)
	require.NoError(t, testutil.WaitForBlocks(ctx, 2, xion))

	recipient := "recipient"
	require.NoError(t, xion.CreateKey(ctx, recipient))
	recipientBytes, err := xion.GetAddress(ctx, recipient)
	require.NoError(t, err)
	recipientAddr, err := types.Bech32ifyAddressBytes(xion.Config().Bech32Prefix, recipientBytes)
	require.NoError(t, err)

	send := func(keyName, from, to, amount string) error {
		_, err := testlib.ExecTx(t, ctx, node, keyName, "bank", "send", from, to, amount, "--chain-id", chainID)
		return err
	}

	// 1. Three ML-DSA-65 guardian keys, funded, each with its public key on
	// chain after one send.
	guardianKeys := map[string]string{}
	for _, name := range []string{"g1", "g2", "g3"} {
		_, _, err := node.ExecBin(ctx, "keys", "add", name, "--key-type", "ml_dsa_65", "--keyring-backend", keyring.BackendTest, "--output", "json")
		require.NoError(t, err, "xiond must accept --key-type ml_dsa_65")
		addr, err := testlib.ExecBinStr(t, ctx, node, "keys", "show", name, "-a", "--keyring-backend", keyring.BackendTest)
		require.NoError(t, err)
		guardianKeys[name] = strings.TrimSpace(addr)
		require.NoError(t, send(user.KeyName(), user.FormattedAddress(), guardianKeys[name], fmt.Sprintf("100000000%s", denom)))
	}
	for name, addr := range guardianKeys {
		require.NoError(t, send(name, addr, addr, fmt.Sprintf("1%s", denom)), "ML-DSA-65 account %s must transact", name)
	}

	// 2. Governance installs the guardian set.
	guardians := []string{guardianKeys["g1"], guardianKeys["g2"], guardianKeys["g3"]}
	sort.Strings(guardians)
	require.NoError(t, testlib.SubmitAndPassProposal(t, ctx, xion, user, []cosmos.ProtoMessage{
		&aatypes.MsgUpdateGuardianSet{
			Authority:   testlib.Authority,
			GuardianSet: aatypes.GuardianSet{Guardians: guardians, Threshold: 2, ApprovalTtl: 24 * time.Hour},
		},
	}, "install classical-policy guardians", "2-of-3 ML-DSA-65 guardians", "", 1))

	policy := queryClassicalPolicy(t, ctx, xion)
	require.Equal(t, "CLASSICAL_MODE_ALLOWED", policy.smart)
	require.Equal(t, "CLASSICAL_MODE_ALLOWED", policy.base)
	require.Equal(t, guardians, policy.guardians)

	// 3. Before the freeze: a smart account with a Secp256K1 authenticator and
	// an authz grant from g3 to the secp256k1 user.
	codeID, err := xion.StoreContract(ctx, user.FormattedAddress(),
		testlib.IntegrationTestPath("testdata", "contracts", "account_updatable-aarch64.wasm"))
	require.NoError(t, err)
	registerHash, err := testlib.ExecTx(t, ctx, node, user.KeyName(),
		"xion", "register", codeID, user.KeyName(),
		"--funds", fmt.Sprintf("100000%s", denom),
		"--salt", "classical-freeze",
		"--authenticator", "Secp256K1",
		"--chain-id", chainID,
	)
	require.NoError(t, err)
	txDetails, err := testlib.ExecQuery(t, ctx, node, "tx", registerHash)
	require.NoError(t, err)
	aaAddr := testlib.GetAAContractAddress(t, txDetails)

	aaSendPath := uploadJSON(t, ctx, node, "aa-send", testlib.RawJSONMsgSend(t, aaAddr, recipientAddr, denom))
	aaSign := func() error {
		_, err := testlib.ExecTx(t, ctx, node, user.KeyName(), "xion", "sign", user.KeyName(), aaAddr, aaSendPath, "--chain-id", chainID)
		return err
	}
	require.NoError(t, aaSign(), "smart account sends before the freeze")

	_, err = testlib.ExecTx(t, ctx, node, "g3", "authz", "grant", user.FormattedAddress(), "send",
		"--spend-limit", fmt.Sprintf("1000%s", denom), "--chain-id", chainID)
	require.NoError(t, err)
	execMsg, err := testlib.GenerateTx(t, ctx, node, "g3", "bank", "send", guardianKeys["g3"], recipientAddr, fmt.Sprintf("1%s", denom), "--chain-id", chainID)
	require.NoError(t, err)
	execPath := uploadJSON(t, ctx, node, "authz-exec", []byte(execMsg))
	authzExec := func() error {
		_, err := testlib.ExecTx(t, ctx, node, user.KeyName(), "authz", "exec", execPath, "--chain-id", chainID)
		return err
	}
	require.NoError(t, authzExec(), "authz exec works before the freeze")

	// 4. One approval (m-1) changes nothing.
	_, err = testlib.ExecTx(t, ctx, node, "g1", "abstract-account", "guardian-approve", "frozen", "frozen", "--chain-id", chainID)
	require.NoError(t, err)
	policy = queryClassicalPolicy(t, ctx, xion)
	require.Equal(t, "CLASSICAL_MODE_ALLOWED", policy.smart)
	require.Equal(t, "CLASSICAL_MODE_ALLOWED", policy.base)
	require.Equal(t, 1, policy.approvals)
	require.NoError(t, send(user.KeyName(), user.FormattedAddress(), recipientAddr, fmt.Sprintf("1%s", denom)), "secp256k1 still sends after one approval")

	// 5. The second approval (m) freezes both classes.
	_, err = testlib.ExecTx(t, ctx, node, "g2", "abstract-account", "guardian-approve", "frozen", "frozen", "--chain-id", chainID)
	require.NoError(t, err)
	policy = queryClassicalPolicy(t, ctx, xion)
	require.Equal(t, "CLASSICAL_MODE_FROZEN", policy.smart)
	require.Equal(t, "CLASSICAL_MODE_FROZEN", policy.base)
	require.Equal(t, 0, policy.approvals)

	// 6. Under the freeze.
	err = send(user.KeyName(), user.FormattedAddress(), recipientAddr, fmt.Sprintf("1%s", denom))
	require.ErrorContains(t, err, classicalRejected, "secp256k1 bank send")

	require.ErrorContains(t, aaSign(), classicalRejected, "smart account with a Secp256K1 authenticator")

	require.ErrorContains(t, authzExec(), classicalRejected, "secp256k1 authz grantee")

	require.NoError(t, send("g3", guardianKeys["g3"], recipientAddr, fmt.Sprintf("1%s", denom)), "ML-DSA-65 account still sends")

	_, err = testlib.ExecTx(t, ctx, node, "g1", "abstract-account", "guardian-approve", "allowed", "allowed", "--chain-id", chainID)
	require.ErrorContains(t, err, "guardians can only tighten")
}

type classicalPolicyView struct {
	smart, base string
	guardians   []string
	approvals   int
}

func queryClassicalPolicy(t *testing.T, ctx context.Context, xion *cosmos.CosmosChain) classicalPolicyView {
	t.Helper()
	res, err := testlib.ExecQuery(t, ctx, xion.GetNode(), "abstract-account", "classical-policy")
	require.NoError(t, err)
	bz, err := json.Marshal(res)
	require.NoError(t, err)
	var parsed struct {
		Policy struct {
			SmartAccounts string `json:"smart_accounts"`
			BaseAccounts  string `json:"base_accounts"`
		} `json:"policy"`
		GuardianSet struct {
			Guardians []string `json:"guardians"`
		} `json:"guardian_set"`
		Approvals []json.RawMessage `json:"approvals"`
	}
	require.NoError(t, json.Unmarshal(bz, &parsed), string(bz))
	return classicalPolicyView{
		smart:     parsed.Policy.SmartAccounts,
		base:      parsed.Policy.BaseAccounts,
		guardians: parsed.GuardianSet.Guardians,
		approvals: len(parsed.Approvals),
	}
}

// uploadJSON writes bz into the node's home and returns its path there.
func uploadJSON(t *testing.T, ctx context.Context, node *cosmos.ChainNode, prefix string, bz []byte) string {
	t.Helper()
	require.True(t, json.Valid(bz), string(bz))
	f, err := os.CreateTemp("", "*-"+prefix+".json")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.Remove(f.Name()) })
	_, err = f.Write(bz)
	require.NoError(t, err)
	require.NoError(t, f.Close())
	require.NoError(t, testlib.UploadFileToContainer(t, ctx, node, f))
	return path.Join(node.HomeDir(), path.Base(f.Name()))
}
