package authenticator_test

import (
	"encoding/hex"
	"encoding/json"
	"math/big"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	sdk "github.com/cosmos/cosmos-sdk/types"
	signingtypes "github.com/cosmos/cosmos-sdk/types/tx/signing"

	"github.com/burnt-labs/xion/x/abstractaccount/authenticator"
	"github.com/burnt-labs/xion/x/abstractaccount/internal/parity"
	"github.com/burnt-labs/xion/x/abstractaccount/keeper"
	dkimtypes "github.com/burnt-labs/xion/x/dkim/types"
)

// zkEmailCases is the ZKEmail parity corpus: the e2e proofs and their
// variants on every deployed code.
func zkEmailCases(t testing.TB) []parity.Case {
	t.Helper()
	cases := parity.LoadCorpus(t, "ZKEmail", "synthetic", "testnet")
	require.NotEmpty(t, cases)
	return cases
}

func zkEmailRegistry(h *parity.Harness) *authenticator.Registry {
	return authenticator.NewRegistry(authenticator.Deps{ZKEmail: keeper.NewZKEmailVerifier(h.App.DkimKeeper)})
}

// zkEmailVerdict is the native verdict for c against the account state the
// harness imported.
func zkEmailVerdict(t testing.TB, h *parity.Harness, reg *authenticator.Registry, ctx sdk.Context, c parity.Case) authenticator.Verdict {
	t.Helper()
	account, err := sdk.AccAddressFromBech32(c.Account)
	require.NoError(t, err)
	k := h.App.AbstractAccountKeeper
	_, checksum, ok := k.AccountCodeChecksum(ctx, account)
	require.True(t, ok, c.ID)
	require.Equal(t, c.CodeChecksum, hex.EncodeToString(checksum), c.ID)
	profile, ok := authenticator.ProfileForChecksum(checksum)
	require.True(t, ok, c.ID)
	return authenticator.VerifyBeforeTx(authenticator.Input{
		Ctx:       ctx,
		Account:   account,
		Profile:   profile,
		SignMode:  signingtypes.SignMode_SIGN_MODE_DIRECT,
		SignBytes: c.SignBytes,
		Cred:      c.CredBytes,
	}, k.NativeLookup(ctx, account), reg)
}

// isNonCanonicalVariant reports whether c is a credential the deployed code
// accepts but that is not in canonical form.
func isNonCanonicalVariant(c parity.Case) bool {
	return strings.Contains(c.Source, "/noncanonical-")
}

// TestZKEmailParity runs every ZKEmail case through the deployed code and the
// native verifier. Native verification must accept exactly what the code
// accepts, except the non-canonical credentials, which it rejects with the
// hardening reason.
func TestZKEmailParity(t *testing.T) {
	cases := zkEmailCases(t)
	h := parity.New(t, cases)
	reg := zkEmailRegistry(h)
	nonCanonical := 0
	h.Run(t, cases, func(ctx sdk.Context, c parity.Case) bool {
		v := zkEmailVerdict(t, h, reg, ctx, c)
		require.NotEqual(t, authenticator.OutcomeUnsupported, v.Outcome, c.ID)
		if isNonCanonicalVariant(c) {
			nonCanonical++
			require.Equal(t, authenticator.ReasonHardeningZKProof, v.Reason, c.ID)
			// the deployed code accepts it: count the hardening reject as
			// the mirror's accept
			return c.Expect == parity.ExpectAccept
		}
		if v.Outcome == authenticator.OutcomeAccept {
			require.Equal(t, authenticator.GasZKEmail, v.Gas, c.ID)
		}
		return v.Outcome == authenticator.OutcomeAccept
	})
	require.Positive(t, nonCanonical)
}

// TestZKEmailProfilesMatchCorpus pins every profile's ZKEmail flag to the
// deployed code's verdict on the valid e2e proof.
func TestZKEmailProfilesMatchCorpus(t *testing.T) {
	manifest, err := parity.LoadManifest(filepath.Join(parity.PackageDir(), "testdata", "wasm"))
	require.NoError(t, err)
	valid := map[string]parity.Case{}
	for _, c := range zkEmailCases(t) {
		if strings.HasSuffix(c.ID, ":zkemail:valid") {
			valid[c.CodeChecksum] = c
		}
	}
	for _, e := range manifest {
		checksum, err := hex.DecodeString(e.SHA256)
		require.NoError(t, err)
		p, ok := authenticator.ProfileForChecksum(checksum)
		require.True(t, ok, e.File)
		c, ok := valid[e.SHA256]
		require.True(t, ok, "no valid ZKEmail case for %s", e.File)
		require.Equal(t, c.Expect == parity.ExpectAccept, p.ZKEmail, e.File)
	}
}

// TestZKEmailCommandEncodingMatchesContract shows which encoding of the sign
// bytes the deployed code compares with the proof: x/dkim reports a
// tx-bytes mismatch (code 1115) for every other encoding and gets past that
// check (to the proof) for the unpadded URL-safe base64 that
// authenticator.ZKEmailCommand produces.
func TestZKEmailCommandEncodingMatchesContract(t *testing.T) {
	var base parity.Case
	for _, c := range zkEmailCases(t) {
		if c.ID == "testnet-1880:zkemail:valid" {
			base = c
		}
	}
	require.NotEmpty(t, base.ID)
	var cred map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(base.CredBytes[1:], &cred))
	var inputs []string
	require.NoError(t, json.Unmarshal(cred["publicInputs"], &inputs))

	// sign bytes whose base64 forms differ in alphabet and padding
	signBytes := append([]byte{0xfb, 0xff, 0xbf}, base.SignBytes[:len(base.SignBytes)-len(base.SignBytes)%3]...)
	signBytes = append(signBytes, 0xfb)
	commands := map[string]string{
		"url-unpadded": authenticator.ZKEmailCommand(signBytes),
		"url-padded":   authenticator.ZKEmailCommand(signBytes) + "==",
		"std-unpadded": strings.NewReplacer("-", "+", "_", "/").Replace(authenticator.ZKEmailCommand(signBytes)),
		"std-padded":   strings.NewReplacer("-", "+", "_", "/").Replace(authenticator.ZKEmailCommand(signBytes)) + "==",
	}
	h := parity.New(t, []parity.Case{base})
	r := dkimtypes.DefaultPublicInputIndices().TxBytesRange
	for name, command := range commands {
		ins := append([]string{}, inputs...)
		copy(ins[r.Start:r.End], encodeFieldString(t, command, int(r.End-r.Start)))
		insJSON, err := json.Marshal(ins)
		require.NoError(t, err)
		cred["publicInputs"] = insJSON
		credJSON, err := json.Marshal(cred)
		require.NoError(t, err)

		c := base
		c.SignBytes = signBytes
		c.CredBytes = append([]byte{base.CredBytes[0]}, credJSON...)
		accept, _, err := h.ContractVerdict(c)
		require.False(t, accept, name)
		require.Error(t, err, name)
		mismatch := strings.Contains(err.Error(), "codespace: dkim, code: 1115")
		require.Equal(t, name != "url-unpadded", mismatch, "%s: %v", name, err)
	}
}

// encodeFieldString packs s into n field elements, 31 little-endian bytes
// each, the layout x/dkim decodes public inputs with.
func encodeFieldString(t testing.TB, s string, n int) []string {
	t.Helper()
	require.LessOrEqual(t, len(s), 31*n)
	out := make([]string, n)
	for i := range out {
		var chunk []byte
		if lo := i * 31; lo < len(s) {
			chunk = []byte(s[lo:min(lo+31, len(s))])
		}
		be := make([]byte, len(chunk))
		for j, b := range chunk {
			be[len(chunk)-1-j] = b
		}
		out[i] = new(big.Int).SetBytes(be).String()
	}
	return out
}
