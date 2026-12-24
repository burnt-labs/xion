package types_test

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"testing"

	circlmldsa65 "github.com/cloudflare/circl/sign/mldsa/mldsa65"
	"github.com/stretchr/testify/require"

	"github.com/cosmos/cosmos-sdk/crypto/keys/ed25519"
	"github.com/cosmos/cosmos-sdk/crypto/keys/mldsa65"
	"github.com/cosmos/cosmos-sdk/crypto/keys/multisig"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1eth"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256r1"
	cryptotypes "github.com/cosmos/cosmos-sdk/crypto/types"

	"github.com/burnt-labs/xion/x/abstractaccount/types"
)

func TestParseAuthenticatorKind(t *testing.T) {
	known := map[string]types.AuthenticatorKind{
		`{"Secp256K1":{"pubkey":"AA=="}}`:                         types.AuthenticatorSecp256K1,
		`{"Ed25519":{"pubkey":"AA=="}}`:                           types.AuthenticatorEd25519,
		`{"EthWallet":{"address":"0xe89b"}}`:                      types.AuthenticatorEthWallet,
		`{"Jwt":{"aud":"project-x","sub":"u"}}`:                   types.AuthenticatorJwt,
		`{"Secp256R1":{"pubkey":"AA=="}}`:                         types.AuthenticatorSecp256R1,
		`{"Passkey":{"url":"https://x","passkey":"AA=="}}`:        types.AuthenticatorPasskey,
		`{"ZKEmail":{"email_salt":"1","allowed_email_hosts":[]}}`: types.AuthenticatorZKEmail,
		`{"MlDsa65":{"pubkey":"AA=="}}`:                           types.AuthenticatorMlDsa65,
	}
	for raw, want := range known {
		require.Equal(t, want, types.ParseAuthenticatorKind([]byte(raw)), raw)
	}

	for _, raw := range []string{`{}`, `{"A":{},"B":{}}`, `[]`, `"Jwt"`, `{"Foo":{}}`, ``, `not json`, `{"Jwt":{},"MlDsa65":{}}`} {
		require.Equal(t, types.AuthenticatorUnknown, types.ParseAuthenticatorKind([]byte(raw)), raw)
	}
}

func TestJwtAudience(t *testing.T) {
	aud, ok := types.JwtAudience([]byte(`{"Jwt":{"aud":"project-x","sub":"u"}}`))
	require.True(t, ok)
	require.Equal(t, "project-x", aud)

	for _, raw := range []string{
		`{"Secp256K1":{"pubkey":"AA=="}}`,
		`{"Jwt":{"sub":"u"}}`,
		`{"Jwt":{"aud":"","sub":"u"}}`,
		`{"Jwt":null}`,
		`{"Jwt":{"aud":7}}`,
	} {
		_, ok := types.JwtAudience([]byte(raw))
		require.False(t, ok, raw)
	}
}

func mldsaPubKey(t *testing.T) cryptotypes.PubKey {
	t.Helper()
	sk, err := mldsa65.GenPrivKey()
	require.NoError(t, err)
	return sk.PubKey()
}

func TestClassifyPubKey(t *testing.T) {
	r1, err := secp256r1.GenPrivKey()
	require.NoError(t, err)
	k1 := secp256k1.GenPrivKey().PubKey()
	pq := mldsaPubKey(t)

	classical := map[string]cryptotypes.PubKey{
		"secp256k1":              k1,
		"secp256r1":              r1.PubKey(),
		"ed25519":                ed25519.GenPrivKey().PubKey(),
		"secp256k1eth":           secp256k1eth.GenPrivKey().PubKey(),
		"nil":                    nil,
		"abstract account":       &types.NilPubKey{},
		"mixed multisig":         multisig.NewLegacyAminoPubKey(2, []cryptotypes.PubKey{pq, k1}),
		"secp256k1 multisig":     multisig.NewLegacyAminoPubKey(2, []cryptotypes.PubKey{k1, secp256k1.GenPrivKey().PubKey()}),
		"ML-DSA with a bad size": &mldsa65.PubKey{Key: []byte{1, 2, 3}},
		"nested mixed multisig": multisig.NewLegacyAminoPubKey(1, []cryptotypes.PubKey{
			multisig.NewLegacyAminoPubKey(1, []cryptotypes.PubKey{pq, k1}),
		}),
	}
	for name, pk := range classical {
		require.Equal(t, types.SignatureClassical, types.ClassifyPubKey(pk), name)
	}

	postQuantum := map[string]cryptotypes.PubKey{
		"ML-DSA-65":       pq,
		"ML-DSA multisig": multisig.NewLegacyAminoPubKey(2, []cryptotypes.PubKey{pq, mldsaPubKey(t)}),
		"nested ML-DSA multisig": multisig.NewLegacyAminoPubKey(1, []cryptotypes.PubKey{
			multisig.NewLegacyAminoPubKey(1, []cryptotypes.PubKey{pq}),
		}),
	}
	for name, pk := range postQuantum {
		require.Equal(t, types.SignaturePostQuantum, types.ClassifyPubKey(pk), name)
	}
}

// rsaJWK is an RS256 public JWK, built the same way as the x/jwk fixtures.
func rsaJWK(t *testing.T, kid string) map[string]interface{} {
	t.Helper()
	sk, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	m := map[string]interface{}{
		"kty": "RSA",
		"alg": "RS256",
		"n":   base64.RawURLEncoding.EncodeToString(sk.N.Bytes()),
		"e":   "AQAB",
	}
	if kid != "" {
		m["kid"] = kid
	}
	return m
}

// akpJWK is an ML-DSA-65 AKP public JWK, built the same way as the x/jwk
// fixtures.
func akpJWK(seed byte, kid string) map[string]interface{} {
	pk, _ := circlmldsa65.NewKeyFromSeed(&[32]byte{seed})
	m := map[string]interface{}{
		"kty": "AKP",
		"alg": "ML-DSA-65",
		"pub": base64.RawURLEncoding.EncodeToString(pk.Bytes()),
	}
	if kid != "" {
		m["kid"] = kid
	}
	return m
}

func jsonString(t *testing.T, v interface{}) string {
	t.Helper()
	bz, err := json.Marshal(v)
	require.NoError(t, err)
	return string(bz)
}

// audienceKeyFixtures returns an RSA key, an AKP key, a mixed set and an
// AKP-only set, as stored in x/jwk.
func audienceKeyFixtures(t *testing.T) (rsaKey, akpKey, mixedSet, akpSet string) {
	t.Helper()
	rsaKey = jsonString(t, rsaJWK(t, ""))
	akpKey = jsonString(t, akpJWK(1, ""))
	mixedSet = jsonString(t, map[string]interface{}{"keys": []interface{}{rsaJWK(t, "r1"), akpJWK(2, "a1")}})
	akpSet = jsonString(t, map[string]interface{}{"keys": []interface{}{akpJWK(3, "a1"), akpJWK(4, "a2")}})
	return rsaKey, akpKey, mixedSet, akpSet
}

func TestAudienceKeyIsPostQuantum(t *testing.T) {
	rsaKey, akpKey, mixedSet, akpSet := audienceKeyFixtures(t)

	require.False(t, types.AudienceKeyIsPostQuantum(rsaKey), "legacy RSA key")
	require.True(t, types.AudienceKeyIsPostQuantum(akpKey), "single AKP key")
	require.False(t, types.AudienceKeyIsPostQuantum(mixedSet), "RSA + AKP set")
	require.True(t, types.AudienceKeyIsPostQuantum(akpSet), "AKP-only set")
	require.False(t, types.AudienceKeyIsPostQuantum("not json"))
	require.False(t, types.AudienceKeyIsPostQuantum(""))
	require.False(t, types.AudienceKeyIsPostQuantum(`{"keys":[]}`))
	require.False(t, types.AudienceKeyIsPostQuantum(`{"kty":"AKP","alg":"ML-DSA-65","pub":"AA"}`), "AKP key that does not parse")
}
