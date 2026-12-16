package types_test

import (
	"crypto/sha256"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/decred/dcrd/dcrec/secp256k1/v4"
	"github.com/decred/dcrd/dcrec/secp256k1/v4/ecdsa"
	"github.com/stretchr/testify/require"

	"github.com/burnt-labs/xion/internal/webauthntest"
	"github.com/burnt-labs/xion/x/xion/types"
)

func TestWebAuthnVerifyGas(t *testing.T) {
	base := types.WebAuthnVerifyBaseGas
	require.Equal(t, base, types.WebAuthnVerifyGas(0, 0))
	require.Equal(t, base, types.WebAuthnVerifyGas(-5, -1))
	require.Equal(t, base+700+300, types.WebAuthnVerifyGas(700, 300))
	// lengths count up to the request size limit
	limit := uint64(types.MaxWebAuthDataSize)
	require.Equal(t, base+2*limit, types.WebAuthnVerifyGas(types.MaxWebAuthDataSize, types.MaxWebAuthDataSize))
	require.Equal(t, base+2*limit, types.WebAuthnVerifyGas(10*types.MaxWebAuthDataSize, types.MaxWebAuthDataSize+1))
}

// The benchmarks below price WebAuthnVerifyGas: the base against the SDK's
// secp256k1 check (1,000 gas), the per-byte rate from a large assertion.

func BenchmarkSDKSecp256k1Verify(b *testing.B) {
	priv, err := secp256k1.GeneratePrivateKey()
	require.NoError(b, err)
	digest := sha256.Sum256([]byte("reference message"))
	sig := ecdsa.Sign(priv, digest[:])
	pub := priv.PubKey()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if !sig.Verify(digest[:], pub) {
			b.Fatal("reference signature does not verify")
		}
	}
}

func benchmarkAssertion(b *testing.B, a *webauthntest.Authenticator, extra map[string]any) {
	b.Helper()
	challenge := base64.RawURLEncoding.EncodeToString([]byte("benchmark challenge"))
	credential := a.Credential()
	assertion := a.Assertion(challenge, assertRP, extra)
	ctx := assertCtx()
	require.NoError(b, types.VerifyWebAuthnAssertion(ctx, assertRP, assertAccount, challenge, credential, assertion))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := types.VerifyWebAuthnAssertion(ctx, assertRP, assertAccount, challenge, credential, assertion); err != nil {
			b.Fatal(err)
		}
	}
	// after the loop: ResetTimer clears metrics reported before it
	b.ReportMetric(float64(len(assertion)+len(credential)), "request-bytes")
}

func BenchmarkWebAuthnVerify(b *testing.B) {
	b.Run("ES256", func(b *testing.B) { benchmarkAssertion(b, webauthntest.NewES256(b, nil), nil) })
	b.Run("EdDSA", func(b *testing.B) { benchmarkAssertion(b, webauthntest.NewEdDSA(b), nil) })
	b.Run("RS256-2048", func(b *testing.B) { benchmarkAssertion(b, webauthntest.NewRS256(b, 2048), nil) })
	b.Run("RS256-4096", func(b *testing.B) { benchmarkAssertion(b, webauthntest.NewRS256(b, types.MaxWebAuthnRSAKeyBits), nil) })
	// about 40 KB of client data: the difference to ES256 is the per-byte cost
	b.Run("ES256-large", func(b *testing.B) {
		benchmarkAssertion(b, webauthntest.NewES256(b, nil), map[string]any{"padding": strings.Repeat("x", 30_000)})
	})
}
