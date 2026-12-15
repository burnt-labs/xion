package types_test

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudflare/circl/sign/mldsa/mldsa65"
	"github.com/lestrrat-go/jwx/v2/jwk"
	"github.com/stretchr/testify/require"

	"github.com/burnt-labs/xion/x/jwk/types"
)

// Expected values below were computed outside the code under test: kids with
// the RFC 7638 Python one-liner from the implementation plan, canonical bytes
// with json.dumps(sort_keys=True, separators=(",", ":")) and hashes with
// sha256sum.
const (
	// burntMainnetKid is the RFC 7638 thumbprint of the live mainnet re-signer key.
	burntMainnetKid = "mPyXEDQOVTra-1tSHZP9wbe0r_Npdnw_jmZuzij0W8E"
	// burntMainnetCanonicalHash = sha256(testdata/jwks/burnt-mainnet.canonical.json).
	burntMainnetCanonicalHash = "940bf3fbbd0ca1e8d7ed6938913e1adfe6a36bdeb936e9f3e6e88fc203e37944"
	// twoKeysCanonicalHash = sha256(testdata/jwks/two-keys.canonical.json).
	twoKeysCanonicalHash = "d2b1ea3db6bc35668c4889991e68a326a0e13f79a3a63ecc8b868efbc3cbbc0b"
)

func readJWKSFixture(t *testing.T, name string) []byte {
	t.Helper()
	bz, err := os.ReadFile(filepath.Join("testdata", "jwks", name))
	require.NoError(t, err)
	return []byte(strings.TrimRight(string(bz), "\n"))
}

func jwksOf(members ...string) []byte {
	return []byte(`{"keys":[` + strings.Join(members, ",") + `]}`)
}

func rsaJWKJSON(t *testing.T, key interface{}, extra map[string]interface{}) string {
	t.Helper()
	k, err := jwk.FromRaw(key)
	require.NoError(t, err)
	bz, err := json.Marshal(k)
	require.NoError(t, err)
	var m map[string]interface{}
	require.NoError(t, json.Unmarshal(bz, &m))
	m["alg"] = "RS256"
	for name, v := range extra {
		m[name] = v
	}
	bz, err = json.Marshal(m)
	require.NoError(t, err)
	return string(bz)
}

func ecJWKJSON(t *testing.T, kid string) string {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	size := 32
	x := base64.RawURLEncoding.EncodeToString(priv.X.FillBytes(make([]byte, size)))
	y := base64.RawURLEncoding.EncodeToString(priv.Y.FillBytes(make([]byte, size)))
	return fmt.Sprintf(`{"alg":"ES256","crv":"P-256","kid":%q,"kty":"EC","x":%q,"y":%q}`, kid, x, y)
}

func TestParseTrackedJWKS(t *testing.T) {
	mainnet := readJWKSFixture(t, "burnt-mainnet.json")
	mainnetCanonical := readJWKSFixture(t, "burnt-mainnet.canonical.json")

	t.Run("live re-signer shape gets the thumbprint kid", func(t *testing.T) {
		set, err := types.ParseTrackedJWKS(mainnet, 4)
		require.NoError(t, err)
		require.Len(t, set.Keys, 1)
		require.Equal(t, burntMainnetKid, set.Keys[0].Kid)
		require.Equal(t, string(mainnetCanonical), string(set.Bytes))
		require.Equal(t, burntMainnetCanonicalHash, hex.EncodeToString(set.Hash[:]))
		require.Equal(t, `{"keys":[`+set.Keys[0].Jwk+`]}`, string(set.Bytes))
	})

	t.Run("reordered members, whitespace, x5c and use sig give the same bytes", func(t *testing.T) {
		set, err := types.ParseTrackedJWKS(readJWKSFixture(t, "burnt-mainnet-reordered.json"), 4)
		require.NoError(t, err)
		require.Equal(t, string(mainnetCanonical), string(set.Bytes))
		require.Equal(t, burntMainnetCanonicalHash, hex.EncodeToString(set.Hash[:]))
		require.NotContains(t, string(set.Bytes), "x5c")
		require.NotContains(t, string(set.Bytes), "use")
	})

	t.Run("enc keys are skipped and keys sort by kid", func(t *testing.T) {
		set, err := types.ParseTrackedJWKS(readJWKSFixture(t, "two-keys-messy.json"), 4)
		require.NoError(t, err)
		require.Equal(t, string(readJWKSFixture(t, "two-keys.canonical.json")), string(set.Bytes))
		require.Equal(t, twoKeysCanonicalHash, hex.EncodeToString(set.Hash[:]))
		require.Equal(t, []string{"a", "b"}, []string{set.Keys[0].Kid, set.Keys[1].Kid})
	})

	t.Run("ML-DSA-65 AKP key is accepted with its thumbprint kid", func(t *testing.T) {
		pk, _ := mldsa65.NewKeyFromSeed(&[32]byte{7})
		pub := base64.RawURLEncoding.EncodeToString(pk.Bytes())
		sum := sha256.Sum256([]byte(`{"alg":"ML-DSA-65","kty":"AKP","pub":"` + pub + `"}`))
		kid := base64.RawURLEncoding.EncodeToString(sum[:])

		set, err := types.ParseTrackedJWKS(jwksOf(`{"pub":"`+pub+`","kty":"AKP","alg":"ML-DSA-65","use":"sig"}`), 4)
		require.NoError(t, err)
		require.Len(t, set.Keys, 1)
		require.Equal(t, kid, set.Keys[0].Kid)
		want := `{"alg":"ML-DSA-65","kid":"` + kid + `","kty":"AKP","pub":"` + pub + `"}`
		require.Equal(t, want, set.Keys[0].Jwk)
		require.Equal(t, sha256.Sum256([]byte(`{"keys":[`+want+`]}`)), set.Hash)
	})

	t.Run("EC key keeps its kid and canonical members", func(t *testing.T) {
		ec := ecJWKJSON(t, "ec-1")
		set, err := types.ParseTrackedJWKS(jwksOf(ec), 4)
		require.NoError(t, err)
		require.Equal(t, ec, set.Keys[0].Jwk)
	})

	t.Run("Ed25519 OKP key gets its RFC 8037 thumbprint kid", func(t *testing.T) {
		pub, _, err := ed25519.GenerateKey(rand.Reader)
		require.NoError(t, err)
		x := base64.RawURLEncoding.EncodeToString(pub)
		sum := sha256.Sum256([]byte(`{"crv":"Ed25519","kty":"OKP","x":"` + x + `"}`))
		kid := base64.RawURLEncoding.EncodeToString(sum[:])

		set, err := types.ParseTrackedJWKS(jwksOf(`{"kty":"OKP","crv":"Ed25519","alg":"EdDSA","x":"`+x+`"}`), 4)
		require.NoError(t, err)
		require.Equal(t, `{"alg":"EdDSA","crv":"Ed25519","kid":"`+kid+`","kty":"OKP","x":"`+x+`"}`, set.Keys[0].Jwk)
	})

	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)

	// A syntactically valid RSA-8192 public key: jwk.ParseKey does not check
	// that n is a product of primes, only its size matters here.
	n8192 := make([]byte, 1024)
	n8192[0] = 0x80
	n8192[1023] = 0x01
	rsa8192 := `{"alg":"RS256","e":"AQAB","kty":"RSA","n":"` + base64.RawURLEncoding.EncodeToString(n8192) + `"}`

	var five []string
	for i := 0; i < 5; i++ {
		five = append(five, ecJWKJSON(t, fmt.Sprintf("k%d", i)))
	}

	rejects := []struct {
		name string
		raw  []byte
		err  error
	}{
		{"private RSA key", jwksOf(rsaJWKJSON(t, priv, nil)), types.ErrInvalidJWK},
		{"RSA-8192", jwksOf(rsa8192), types.ErrInvalidJWK},
		{"max+1 keys", jwksOf(five...), types.ErrInvalidJWK},
		{"empty set", []byte(`{"keys":[]}`), types.ErrEmptyJWKS},
		{"only enc keys", jwksOf(rsaJWKJSON(t, &priv.PublicKey, map[string]interface{}{"use": "enc"})), types.ErrEmptyJWKS},
		{"duplicate kid", jwksOf(rsaWithKid(t, "x"), rsaWithKid(t, "x")), types.ErrInvalidJWK},
		{"duplicate key without kid", jwksOf(mainnetRSAJWK, mainnetRSAJWK), types.ErrInvalidJWK},
		{"HS256", jwksOf(`{"kty":"oct","alg":"HS256","k":"c2VjcmV0"}`), types.ErrInvalidJWK},
		{"invalid JSON", []byte(`{"keys":[`), types.ErrInvalidJWK},
		{"keys is an object", []byte(`{"keys":{}}`), types.ErrInvalidJWK},
		{"no keys member", []byte(`{"kty":"RSA"}`), types.ErrInvalidJWK},
		{"top level is an array", []byte(`[]`), types.ErrInvalidJWK},
		{"member is not an object", jwksOf(`"x"`), types.ErrInvalidJWK},
	}
	for _, tc := range rejects {
		t.Run(tc.name, func(t *testing.T) {
			_, err := types.ParseTrackedJWKS(tc.raw, 4)
			require.ErrorIs(t, err, tc.err)
		})
	}
}

func TestParseCanonicalJWKSRejectsNonCanonical(t *testing.T) {
	canonical := readJWKSFixture(t, "burnt-mainnet.canonical.json")

	set, err := types.ParseCanonicalJWKS(canonical, 4)
	require.NoError(t, err)
	require.Equal(t, burntMainnetCanonicalHash, hex.EncodeToString(set.Hash[:]))

	spaced := []byte(strings.Replace(string(canonical), `{"keys":[`, `{"keys": [`, 1))
	_, err = types.ParseCanonicalJWKS(spaced, 4)
	require.ErrorIs(t, err, types.ErrInvalidJWK)

	_, err = types.ParseCanonicalJWKS(readJWKSFixture(t, "burnt-mainnet.json"), 4)
	require.ErrorIs(t, err, types.ErrInvalidJWK)

	// Canonical but over the per-issuer cap.
	_, err = types.ParseCanonicalJWKS(readJWKSFixture(t, "two-keys.canonical.json"), 1)
	require.ErrorIs(t, err, types.ErrInvalidJWK)
}

func TestParseTrackedKeyAndThumbprint(t *testing.T) {
	set, err := types.ParseTrackedJWKS(readJWKSFixture(t, "burnt-mainnet.json"), 4)
	require.NoError(t, err)

	key, err := types.ParseTrackedKey(set.Keys[0])
	require.NoError(t, err)
	require.Equal(t, burntMainnetKid, key.Kid)

	tp, err := types.KeyThumbprint(key)
	require.NoError(t, err)
	require.Equal(t, burntMainnetKid, tp)

	// The thumbprint of the stored legacy audience key ignores its kid.
	stored, err := types.ParseAudienceKeys(rsaWithKid(t, "anything"))
	require.NoError(t, err)
	tp, err = types.KeyThumbprint(stored.Keys[0])
	require.NoError(t, err)
	require.Equal(t, burntMainnetKid, tp)

	// A stored kid that disagrees with the key's own kid member is refused.
	_, err = types.ParseTrackedKey(types.TrackedKey{Kid: "other", Jwk: set.Keys[0].Jwk})
	require.ErrorIs(t, err, types.ErrInvalidJWK)
	_, err = types.ParseTrackedKey(types.TrackedKey{Kid: "x", Jwk: "{"})
	require.ErrorIs(t, err, types.ErrInvalidJWK)
}
