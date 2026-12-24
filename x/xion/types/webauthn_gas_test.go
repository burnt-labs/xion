package types_test

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/decred/dcrd/dcrec/secp256k1/v4"
	"github.com/decred/dcrd/dcrec/secp256k1/v4/ecdsa"
	"github.com/go-webauthn/webauthn/protocol/webauthncbor"
	"github.com/go-webauthn/webauthn/protocol/webauthncose"
	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/stretchr/testify/require"

	"github.com/burnt-labs/xion/internal/webauthntest"
	"github.com/burnt-labs/xion/x/xion/types"
)

// largestRSAExponent is the largest RSA public exponent crypto/rsa verifies
// with. It is prime, and all 31 of its bits are set, so it is also the slowest.
const largestRSAExponent = 1<<31 - 1

func TestWebAuthnVerifyGas(t *testing.T) {
	base := types.WebAuthnVerifyBaseGas
	require.Equal(t, base, types.WebAuthnVerifyGas(0, nil))
	require.Equal(t, base, types.WebAuthnVerifyGas(-5, nil))
	require.Equal(t, base+700+300, types.WebAuthnVerifyGas(700, make([]byte, 300)))
	// lengths count up to the request size limit
	limit := uint64(types.MaxWebAuthDataSize)
	require.Equal(t, base+2*limit, types.WebAuthnVerifyGas(types.MaxWebAuthDataSize, make([]byte, types.MaxWebAuthDataSize)))
	require.Equal(t, base+2*limit, types.WebAuthnVerifyGas(10*types.MaxWebAuthDataSize, make([]byte, types.MaxWebAuthDataSize+1)))
}

// Every key here verifies, and pays the surcharge of its type.
func TestWebAuthnVerifyGasByKeyType(t *testing.T) {
	const bits = types.MaxWebAuthnRSAKeyBits
	for _, tc := range []struct {
		name      string
		a         *webauthntest.Authenticator
		surcharge uint64
	}{
		{"ES256", webauthntest.NewES256(t, nil), 0},
		{"EdDSA", webauthntest.NewEdDSA(t), 0},
		{"RS256-2048", webauthntest.NewRS256(t, 2048), 0},
		{"RS256-4096", webauthntest.NewRS256(t, bits), 0},
		{"RS256-4096 exponent 3", webauthntest.NewRS256WithExponent(t, bits, 3), 0},
		{"RS256-4096 next prime exponent after 65537", webauthntest.NewRS256WithExponent(t, bits, 65_539), types.WebAuthnRSAExponentSurchargeGas},
		{"RS256-4096 largest exponent", webauthntest.NewRS256WithExponent(t, bits, largestRSAExponent), types.WebAuthnRSAExponentSurchargeGas},
		{"ES384", webauthntest.NewES384(t), types.WebAuthnES384SurchargeGas},
		{"ES512", webauthntest.NewES512(t), types.WebAuthnES512SurchargeGas},
	} {
		t.Run(tc.name, func(t *testing.T) {
			challenge := base64.RawURLEncoding.EncodeToString([]byte("gas " + tc.name))
			credential, assertion := tc.a.Credential(), tc.a.Assertion(challenge, assertRP, nil)
			require.NoError(t, types.VerifyWebAuthnAssertion(assertCtx(), assertRP, assertAccount, challenge, credential, assertion))
			want := types.WebAuthnVerifyBaseGas + uint64(len(assertion)+len(credential)) + tc.surcharge
			require.Equal(t, want, types.WebAuthnVerifyGas(len(assertion), credential))
		})
	}
}

// The surcharge follows the fields verification reads.
func TestWebAuthnVerifyGasReadsTheKeyAsVerificationDoes(t *testing.T) {
	ec2 := func(alg webauthncose.COSEAlgorithmIdentifier, curve webauthncose.COSEEllipticCurve) any {
		return webauthncose.EC2PublicKeyData{
			PublicKeyData: webauthncose.PublicKeyData{KeyType: int64(webauthncose.EllipticKey), Algorithm: int64(alg)},
			Curve:         int64(curve),
			XCoord:        make([]byte, 32),
			YCoord:        make([]byte, 32),
		}
	}
	rsaKey := func(alg webauthncose.COSEAlgorithmIdentifier, exponent ...byte) any {
		return webauthncose.RSAPublicKeyData{
			PublicKeyData: webauthncose.PublicKeyData{KeyType: int64(webauthncose.RSAKey), Algorithm: int64(alg)},
			Modulus:       make([]byte, 256),
			Exponent:      exponent,
		}
	}
	for _, tc := range []struct {
		name      string
		key       any
		surcharge uint64
	}{
		{"ES512 algorithm with a P-256 curve field", ec2(webauthncose.AlgES512, webauthncose.P256), types.WebAuthnES512SurchargeGas},
		{"ES384 algorithm with a P-256 curve field", ec2(webauthncose.AlgES384, webauthncose.P256), types.WebAuthnES384SurchargeGas},
		{"ES256 algorithm with a P-521 curve field", ec2(webauthncose.AlgES256, webauthncose.P521), 0},
		{"ES256K", ec2(webauthncose.AlgES256K, webauthncose.Secp256k1), 0},
		{"65537 with leading zeros", rsaKey(webauthncose.AlgRS256, 0, 0, 0, 0, 0, 0, 1, 0, 1), 0},
		{"65538", rsaKey(webauthncose.AlgRS256, 1, 0, 2), types.WebAuthnRSAExponentSurchargeGas},
		{"PS256 with a large exponent", rsaKey(webauthncose.AlgPS256, 0x7f, 0xff, 0xff, 0xff), types.WebAuthnRSAExponentSurchargeGas},
		{"exponent of more than 64 bits", rsaKey(webauthncose.AlgRS256, 1, 0, 0, 0, 0, 0, 0, 0, 0), types.WebAuthnRSAExponentSurchargeGas},
		{"no exponent", rsaKey(webauthncose.AlgRS256), 0},
		{"key that is not COSE", "text", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cose, err := webauthncbor.Marshal(tc.key)
			require.NoError(t, err)
			credential, err := json.Marshal(webauthn.Credential{PublicKey: cose})
			require.NoError(t, err)
			require.Equal(t, types.WebAuthnVerifyBaseGas+uint64(len(credential))+tc.surcharge, types.WebAuthnVerifyGas(0, credential))
		})
	}
	garbage := []byte("not json")
	require.Equal(t, types.WebAuthnVerifyBaseGas+uint64(len(garbage)), types.WebAuthnVerifyGas(0, garbage))
}

// The benchmarks below price WebAuthnVerifyGas: the base and the key type
// surcharges against the SDK's secp256k1 check (1,000 gas), the per-byte rate
// from a large assertion. Each iteration also computes the charge, as the
// query does.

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
	var gas uint64
	for i := 0; i < b.N; i++ {
		gas = types.WebAuthnVerifyGas(len(assertion), credential)
		if err := types.VerifyWebAuthnAssertion(ctx, assertRP, assertAccount, challenge, credential, assertion); err != nil {
			b.Fatal(err)
		}
	}
	// after the loop: ResetTimer clears metrics reported before it
	b.ReportMetric(float64(len(assertion)+len(credential)), "request-bytes")
	b.ReportMetric(float64(gas), "gas")
}

func BenchmarkWebAuthnVerify(b *testing.B) {
	b.Run("ES256", func(b *testing.B) { benchmarkAssertion(b, webauthntest.NewES256(b, nil), nil) })
	b.Run("EdDSA", func(b *testing.B) { benchmarkAssertion(b, webauthntest.NewEdDSA(b), nil) })
	b.Run("RS256-2048", func(b *testing.B) { benchmarkAssertion(b, webauthntest.NewRS256(b, 2048), nil) })
	b.Run("RS256-4096", func(b *testing.B) { benchmarkAssertion(b, webauthntest.NewRS256(b, types.MaxWebAuthnRSAKeyBits), nil) })
	b.Run("RS256-4096-large-exponent", func(b *testing.B) {
		benchmarkAssertion(b, webauthntest.NewRS256WithExponent(b, types.MaxWebAuthnRSAKeyBits, largestRSAExponent), nil)
	})
	b.Run("ES384", func(b *testing.B) { benchmarkAssertion(b, webauthntest.NewES384(b), nil) })
	b.Run("ES512", func(b *testing.B) { benchmarkAssertion(b, webauthntest.NewES512(b), nil) })
	// about 40 KB of client data: the difference to ES256 is the per-byte cost
	b.Run("ES256-large", func(b *testing.B) {
		benchmarkAssertion(b, webauthntest.NewES256(b, nil), map[string]any{"padding": strings.Repeat("x", 30_000)})
	})
}
