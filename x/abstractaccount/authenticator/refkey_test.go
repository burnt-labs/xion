package authenticator_test

import (
	"crypto/ecdh"
	"crypto/elliptic"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"testing"

	"github.com/decred/dcrd/dcrec/secp256k1/v4"
	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/stretchr/testify/require"

	"github.com/burnt-labs/xion/x/abstractaccount/authenticator"
)

func mustRefKey(t *testing.T, raw string) [authenticator.RefKeySize]byte {
	t.Helper()
	a, err := authenticator.Parse([]byte(raw))
	require.NoError(t, err)
	return authenticator.RefKey(a)
}

func b64(bz []byte) string { return base64.StdEncoding.EncodeToString(bz) }

func TestRefKeyJwtVector(t *testing.T) {
	// printf 'xion.aa.authref.v1\0Jwt\0\0\0\0\005aud-1sub-1' | sha256sum
	const want = "49e52a75999990dc3748fef9e97a06836b1d14986962b5ec069110c859e9c749"
	ref := mustRefKey(t, `{"Jwt":{"aud":"aud-1","sub":"sub-1"}}`)
	require.Equal(t, want, hex.EncodeToString(ref[:]))
}

func TestRefKeyJwtKeepsAudAndSubApart(t *testing.T) {
	require.NotEqual(t,
		mustRefKey(t, `{"Jwt":{"aud":"a.b","sub":"c"}}`),
		mustRefKey(t, `{"Jwt":{"aud":"a","sub":"b.c"}}`))
	require.NotEqual(t,
		mustRefKey(t, `{"Jwt":{"aud":"a\u0000b","sub":"c"}}`),
		mustRefKey(t, `{"Jwt":{"aud":"a","sub":"b\u0000c"}}`))
	require.NotEqual(t,
		mustRefKey(t, `{"Jwt":{"aud":"ab","sub":"c"}}`),
		mustRefKey(t, `{"Jwt":{"aud":"a","sub":"bc"}}`))
}

func TestRefKeySecp256K1EncodingsAgree(t *testing.T) {
	priv, err := secp256k1.GeneratePrivateKey()
	require.NoError(t, err)
	compressed := priv.PubKey().SerializeCompressed()
	uncompressed := priv.PubKey().SerializeUncompressed()

	a := mustRefKey(t, fmt.Sprintf(`{"Secp256K1":{"pubkey":%q}}`, b64(compressed)))
	b := mustRefKey(t, fmt.Sprintf(`{"Secp256K1":{"pubkey":%q}}`, b64(uncompressed)))
	require.Equal(t, a, b)

	other, err := secp256k1.GeneratePrivateKey()
	require.NoError(t, err)
	require.NotEqual(t, a, mustRefKey(t, fmt.Sprintf(`{"Secp256K1":{"pubkey":%q}}`, b64(other.PubKey().SerializeCompressed()))))
}

// p256Encodings returns the compressed, uncompressed and compact (0x05)
// encodings of a fresh P-256 point whose y is the smaller root, and the
// compressed encoding of the other point with the same x.
func p256Encodings(t *testing.T) (compressed, uncompressed, compact, mirrored []byte) {
	t.Helper()
	priv, err := ecdh.P256().GenerateKey(nil)
	require.NoError(t, err)
	pub := priv.PublicKey().Bytes()
	require.Len(t, pub, 65)
	curve := elliptic.P256()
	x := new(big.Int).SetBytes(pub[1:33])
	y := new(big.Int).SetBytes(pub[33:])
	other := new(big.Int).Sub(curve.Params().P, y)
	if other.Cmp(y) < 0 {
		y, other = other, y
	}
	compressed = elliptic.MarshalCompressed(curve, x, y)
	uncompressed = make([]byte, 65)
	uncompressed[0] = 0x04
	x.FillBytes(uncompressed[1:33])
	y.FillBytes(uncompressed[33:])
	compact = append([]byte{0x05}, compressed[1:]...)
	return compressed, uncompressed, compact, elliptic.MarshalCompressed(curve, x, other)
}

// p256X1 is tag ‖ x for x = 1.
func p256X1(tag byte) []byte {
	out := make([]byte, 33)
	out[0], out[32] = tag, 1
	return out
}

func TestRefKeySecp256R1EncodingsAgree(t *testing.T) {
	compressed, uncompressed, compact, mirrored := p256Encodings(t)
	r1 := func(pub []byte) string { return fmt.Sprintf(`{"Secp256R1":{"pubkey":%q}}`, b64(pub)) }

	want := mustRefKey(t, r1(compressed))
	require.Equal(t, want, mustRefKey(t, r1(uncompressed)))
	require.Equal(t, want, mustRefKey(t, r1(compact)))
	for _, pub := range [][]byte{compressed, uncompressed, compact} {
		require.Equal(t, compressed, authenticator.CanonicalIdentifier(authenticator.Authenticator{Kind: "Secp256R1", PubKey: pub}))
	}

	// The compact form names the smaller root only, never the other point.
	require.NotEqual(t, want, mustRefKey(t, r1(mirrored)))
}

func TestRefKeyEthWalletIgnoresCaseAndPrefix(t *testing.T) {
	const mixed = "0xAbCdEf0123456789aBcDeF0123456789AbCdEf01"
	lower := mustRefKey(t, `{"EthWallet":{"address":"0xabcdef0123456789abcdef0123456789abcdef01"}}`)
	require.Equal(t, lower, mustRefKey(t, fmt.Sprintf(`{"EthWallet":{"address":%q}}`, mixed)))
	require.Equal(t, lower, mustRefKey(t, `{"EthWallet":{"address":"abcdef0123456789abcdef0123456789abcdef01"}}`))
	require.Equal(t, lower, mustRefKey(t, `{"EthWallet":{"address":"0XABCDEF0123456789ABCDEF0123456789ABCDEF01"}}`))

	want, err := hex.DecodeString("abcdef0123456789abcdef0123456789abcdef01")
	require.NoError(t, err)
	require.Equal(t, want, authenticator.CanonicalIdentifier(authenticator.Authenticator{Kind: "EthWallet", Address: mixed}))
}

func TestRefKeyFallsBackToTheStoredForm(t *testing.T) {
	for name, tc := range map[string]struct {
		a    authenticator.Authenticator
		want []byte
	}{
		"secp256k1 key of the wrong length": {authenticator.Authenticator{Kind: "Secp256K1", PubKey: []byte{1, 2, 3}}, []byte{1, 2, 3}},
		"secp256k1 point off the curve":     {authenticator.Authenticator{Kind: "Secp256K1", PubKey: append([]byte{0x02}, make([]byte, 32)...)}, append([]byte{0x02}, make([]byte, 32)...)},
		"secp256k1 hybrid encoding":         {authenticator.Authenticator{Kind: "Secp256K1", PubKey: append([]byte{0x06}, make([]byte, 64)...)}, append([]byte{0x06}, make([]byte, 64)...)},
		"secp256r1 point off the curve":     {authenticator.Authenticator{Kind: "Secp256R1", PubKey: append([]byte{0x04}, make([]byte, 64)...)}, append([]byte{0x04}, make([]byte, 64)...)},
		// x = 1 is not the x of any P-256 point (x = 0 is).
		"secp256r1 compressed off the curve": {
			authenticator.Authenticator{Kind: "Secp256R1", PubKey: p256X1(0x02)},
			p256X1(0x02),
		},
		"secp256r1 compact off the curve": {
			authenticator.Authenticator{Kind: "Secp256R1", PubKey: p256X1(0x05)},
			p256X1(0x05),
		},
		"eth address that is not hex":      {authenticator.Authenticator{Kind: "EthWallet", Address: "0xnothex"}, []byte("0xnothex")},
		"eth address of the wrong size":    {authenticator.Authenticator{Kind: "EthWallet", Address: "0xabcd"}, []byte("0xabcd")},
		"passkey that is not a credential": {authenticator.Authenticator{Kind: "Passkey", Passkey: []byte("not json")}, []byte("not json")},
		"passkey credential without an id": {authenticator.Authenticator{Kind: "Passkey", Passkey: []byte(`{"id":""}`)}, []byte(`{"id":""}`)},
		"zkemail inner value":              {authenticator.Authenticator{Kind: "ZKEmail", Inner: json.RawMessage(`{"email_salt":"x"}`)}, []byte(`{"email_salt":"x"}`)},
		"ed25519 key":                      {authenticator.Authenticator{Kind: "Ed25519", PubKey: []byte{9, 9}}, []byte{9, 9}},
		"mldsa65 key":                      {authenticator.Authenticator{Kind: "MlDsa65", PubKey: []byte{7}}, []byte{7}},
	} {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, tc.want, authenticator.CanonicalIdentifier(tc.a))
		})
	}
}

func TestRefKeySeparatesKinds(t *testing.T) {
	key := b64(make([]byte, 32))
	require.NotEqual(t,
		mustRefKey(t, fmt.Sprintf(`{"Ed25519":{"pubkey":%q}}`, key)),
		mustRefKey(t, fmt.Sprintf(`{"MlDsa65":{"pubkey":%q}}`, key)))
}

func passkeyJSON(t *testing.T, id []byte) string {
	t.Helper()
	credential, err := json.Marshal(webauthn.Credential{ID: id, PublicKey: []byte{1, 2, 3}})
	require.NoError(t, err)
	return fmt.Sprintf(`{"Passkey":{"url":"https://example.com","passkey":%q}}`, b64(credential))
}

func TestRefKeyPasskeyMatchesTheCredentialIDLookup(t *testing.T) {
	id := sha256.Sum256([]byte("credential"))
	stored := mustRefKey(t, passkeyJSON(t, id[:]))

	for _, encoded := range []string{
		base64.RawURLEncoding.EncodeToString(id[:]),
		base64.URLEncoding.EncodeToString(id[:]),
	} {
		lookup, err := authenticator.LookupRefKey([]byte(fmt.Sprintf(`{"Passkey":{"credential_id":%q}}`, encoded)))
		require.NoError(t, err)
		require.Equal(t, stored, lookup)
	}

	byStoredValue, err := authenticator.LookupRefKey([]byte(passkeyJSON(t, id[:])))
	require.NoError(t, err)
	require.Equal(t, stored, byStoredValue)

	// The URL is not part of the identifier.
	other := mustRefKey(t, `{"Passkey":{"url":"https://other.example","passkey":"`+b64(mustCredential(t, id[:]))+`"}}`)
	require.Equal(t, stored, other)
}

func mustCredential(t *testing.T, id []byte) []byte {
	t.Helper()
	bz, err := json.Marshal(webauthn.Credential{ID: id})
	require.NoError(t, err)
	return bz
}

func TestLookupRefKeyMatchesStoredValues(t *testing.T) {
	raw := `{"Jwt":{"aud":"aud-1","sub":"sub-1"}}`
	ref, err := authenticator.LookupRefKey([]byte(raw))
	require.NoError(t, err)
	require.Equal(t, mustRefKey(t, raw), ref)
}

func TestLookupRefKeyRejectsMalformedRequests(t *testing.T) {
	for name, raw := range map[string]string{
		"not json":                       `nope`,
		"empty object":                   `{}`,
		"unknown kind":                   `{"Foo":{}}`,
		"missing field":                  `{"Jwt":{"aud":"a"}}`,
		"credential id not a string":     `{"Passkey":{"credential_id":7}}`,
		"credential id not base64url":    `{"Passkey":{"credential_id":"a+b/"}}`,
		"empty credential id":            `{"Passkey":{"credential_id":""}}`,
		"credential id with extra field": `{"Passkey":{"credential_id":"AQID","url":"https://x"}}`,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := authenticator.LookupRefKey([]byte(raw))
			require.ErrorIs(t, err, authenticator.ErrLookup)
		})
	}
}
