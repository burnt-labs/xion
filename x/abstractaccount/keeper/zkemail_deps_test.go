package keeper_test

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"cosmossdk.io/collections"

	sdk "github.com/cosmos/cosmos-sdk/types"

	xionapp "github.com/burnt-labs/xion/app"
	"github.com/burnt-labs/xion/x/abstractaccount/authenticator"
	"github.com/burnt-labs/xion/x/abstractaccount/keeper"
	dkimtypes "github.com/burnt-labs/xion/x/dkim/types"
	zktypes "github.com/burnt-labs/xion/x/zk/types"
)

// zkEmailGmailKey is the DKIM key of the domain the e2e ZKEmail proofs were
// made for.
const zkEmailGmailKey = "MIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8AMIIBCgKCAQEAntvSKT1hkqhKe0xcaZ0x+QbouDsJuBfby/S82jxsoC/SodmfmVs2D1KAH3mi1AqdMdU12h2VfETeOJkgGYq5ljd996AJ7ud2SyOLQmlhaNHH7Lx+Mdab8/zDN1SdxPARDgcM7AsRECHwQ15R20FaKUABGu4NTbR2fDKnYwiq5jQyBkLWP+LgGOgfUF4T4HZb2PY2bQtEP6QeqOtcW4rrsH24L7XhD+HSZb1hsitrE0VPbhJzxDwI4JF815XMnSVjZgYUXP8CxI1Y0FONlqtQYgsorZ9apoW1KPQe8brSSlRsi9sXB/tu56LmG7tEDNmrZ5XUwQYUUADBOu7t1niwXwIDAQAB"

type zkEmailFixture struct {
	app       *xionapp.WasmApp
	ctx       sdk.Context
	signBytes []byte
	cred      []byte
	salt      string
}

// newZKEmailFixture loads the e2e transaction proof, reads the sign bytes it
// commits to and stores the DKIM key it was made with.
func newZKEmailFixture(t *testing.T) zkEmailFixture {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "e2e_tests", "testdata", "keys", "zk-transaction.json"))
	require.NoError(t, err)
	// the e2e file is indented; the credential is its compact form
	var s struct {
		Proof struct {
			PiA      []string   `json:"pi_a"`
			PiB      [][]string `json:"pi_b"`
			PiC      []string   `json:"pi_c"`
			Protocol string     `json:"protocol"`
			Curve    string     `json:"curve"`
		} `json:"proof"`
		PublicInputs []string `json:"publicInputs"`
	}
	require.NoError(t, json.Unmarshal(raw, &s))
	cred, err := json.Marshal(s)
	require.NoError(t, err)

	r := dkimtypes.DefaultPublicInputIndices().TxBytesRange
	parts, err := dkimtypes.ConvertStringArrayToBigInt(s.PublicInputs[r.Start:r.End])
	require.NoError(t, err)
	command, err := dkimtypes.ConvertBigIntArrayToString(parts)
	require.NoError(t, err)
	signBytes, err := base64.RawURLEncoding.DecodeString(command)
	require.NoError(t, err)

	app := xionapp.Setup(t)
	ctx := app.NewContext(false).WithBlockTime(time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC))
	hash, err := dkimtypes.ComputePoseidonHash(zkEmailGmailKey)
	require.NoError(t, err)
	require.NoError(t, app.DkimKeeper.DkimPubKeys.Set(ctx, collections.Join("gmail.com", "selector1"), dkimtypes.DkimPubKey{
		Domain: "gmail.com", Selector: "selector1", PubKey: zkEmailGmailKey, PoseidonHash: hash.Bytes(),
	}))
	return zkEmailFixture{app: app, ctx: ctx, signBytes: signBytes, cred: cred, salt: s.PublicInputs[dkimtypes.DefaultEmailHashIndex]}
}

func (f zkEmailFixture) stored(t *testing.T, salt string, hosts string) authenticator.Authenticator {
	t.Helper()
	raw := `{"ZKEmail":{"email_salt":"` + salt + `"`
	if hosts != "" {
		raw += `,"allowed_email_hosts":` + hosts
	}
	a, err := authenticator.Parse([]byte(raw + `}}`))
	require.NoError(t, err)
	return a
}

func TestZKEmailVerifierOverDKIM(t *testing.T) {
	f := newZKEmailFixture(t)
	v := keeper.NewZKEmailVerifier(f.app.DkimKeeper)
	good := f.stored(t, f.salt, `["kushal@burnt.com"]`)

	check := func(name string, a authenticator.Authenticator, signBytes, cred []byte, wantOutcome authenticator.Outcome, wantReason authenticator.Reason) {
		t.Helper()
		ctx, _ := f.ctx.CacheContext()
		outcome, reason := v.VerifyZKEmail(ctx, a, signBytes, cred)
		require.Equal(t, wantOutcome, outcome, name)
		require.Equal(t, wantReason, reason, name)
	}

	check("valid", good, f.signBytes, f.cred, authenticator.OutcomeAccept, authenticator.ReasonOK)

	flipped := append([]byte{}, f.signBytes...)
	flipped[10] ^= 1
	check("other sign bytes", good, flipped, f.cred, authenticator.OutcomeReject, authenticator.ReasonZKEmailRejected)
	check("other email salt", f.stored(t, "1", `["kushal@burnt.com"]`), f.signBytes, f.cred, authenticator.OutcomeReject, authenticator.ReasonZKEmailRejected)
	check("host not allowed", f.stored(t, f.salt, `["someone@burnt.com"]`), f.signBytes, f.cred, authenticator.OutcomeReject, authenticator.ReasonZKEmailRejected)
	check("stored value without hosts", f.stored(t, f.salt, ""), f.signBytes, f.cred, authenticator.OutcomeReject, authenticator.ReasonUnparseableAuthenticator)
	check("non-canonical credential", good, f.signBytes, append(append([]byte{}, f.cred...), ' '), authenticator.OutcomeReject, authenticator.ReasonHardeningZKProof)

	// the verifying key x/dkim is configured with
	params, err := f.app.DkimKeeper.GetParams(f.ctx)
	require.NoError(t, err)
	vkey, err := f.app.ZkKeeper.GetVKeyByID(f.ctx, params.VkeyIdentifier)
	require.NoError(t, err)

	t.Run("verifying key of another proof system", func(t *testing.T) {
		ctx, _ := f.ctx.CacheContext()
		other := vkey
		other.ProofSystem = zktypes.ProofSystem_PROOF_SYSTEM_ULTRA_HONK_ZK
		require.NoError(t, f.app.ZkKeeper.VKeys.Set(ctx, params.VkeyIdentifier, other))
		outcome, reason := v.VerifyZKEmail(ctx, good, f.signBytes, f.cred)
		require.Equal(t, authenticator.OutcomeReject, outcome)
		require.Equal(t, authenticator.ReasonHardeningZKProof, reason)

		other.ProofSystem = zktypes.ProofSystem_PROOF_SYSTEM_GROTH16
		require.NoError(t, f.app.ZkKeeper.VKeys.Set(ctx, params.VkeyIdentifier, other))
		outcome, _ = v.VerifyZKEmail(ctx, good, f.signBytes, f.cred)
		require.Equal(t, authenticator.OutcomeAccept, outcome)
	})

	t.Run("no verifying key", func(t *testing.T) {
		ctx, _ := f.ctx.CacheContext()
		require.NoError(t, f.app.ZkKeeper.VKeys.Remove(ctx, params.VkeyIdentifier))
		outcome, reason := v.VerifyZKEmail(ctx, good, f.signBytes, f.cred)
		require.Equal(t, authenticator.OutcomeReject, outcome)
		require.Equal(t, authenticator.ReasonZKEmailRejected, reason)
	})

	t.Run("unreadable params", func(t *testing.T) {
		ctx, _ := f.ctx.CacheContext()
		ctx.KVStore(f.app.GetKey(dkimtypes.StoreKey)).Set(dkimtypes.ParamsKey, []byte{0xff})
		_, err := f.app.DkimKeeper.GetParams(ctx)
		require.Error(t, err)
		outcome, reason := v.VerifyZKEmail(ctx, good, f.signBytes, f.cred)
		require.Equal(t, authenticator.OutcomeReject, outcome)
		require.Equal(t, authenticator.ReasonZKEmailRejected, reason)
	})
}
