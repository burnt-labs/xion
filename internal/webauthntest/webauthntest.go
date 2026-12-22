// Package webauthntest is an in-memory WebAuthn authenticator for tests: it
// holds one credential key and produces the stored credential JSON and signed
// assertion requests the xion WebAuthn verification consumes.
package webauthntest

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/url"
	"testing"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/protocol/webauthncbor"
	"github.com/go-webauthn/webauthn/protocol/webauthncose"
	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/stretchr/testify/require"
)

// Authenticator holds one credential key.
type Authenticator struct {
	t    testing.TB
	id   []byte
	cose []byte
	sign func(msg []byte) []byte
}

// NewES256 returns an authenticator with a P-256 key. A non-empty seed
// derives the key, and makes its signatures, deterministically.
func NewES256(t testing.TB, seed []byte) *Authenticator {
	t.Helper()
	var key *ecdsa.PrivateKey
	if len(seed) == 0 {
		var err error
		key, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		require.NoError(t, err)
	} else {
		digest := sha256.Sum256(seed)
		d := new(big.Int).Mod(new(big.Int).SetBytes(digest[:]), elliptic.P256().Params().N)
		var err error
		key, err = ecdsa.ParseRawPrivateKey(elliptic.P256(), d.FillBytes(make([]byte, 32)))
		require.NoError(t, err)
	}
	pub, err := key.PublicKey.Bytes() // uncompressed SEC1: 0x04 || X || Y
	require.NoError(t, err)
	cose, err := webauthncbor.Marshal(webauthncose.EC2PublicKeyData{
		PublicKeyData: webauthncose.PublicKeyData{KeyType: int64(webauthncose.EllipticKey), Algorithm: int64(webauthncose.AlgES256)},
		Curve:         int64(webauthncose.P256),
		XCoord:        pub[1:33],
		YCoord:        pub[33:],
	})
	require.NoError(t, err)
	// a seeded key also signs deterministically (RFC 6979)
	random := rand.Reader
	if len(seed) > 0 {
		random = nil
	}
	return &Authenticator{t: t, id: []byte("es256-credential"), cose: cose, sign: func(msg []byte) []byte {
		digest := sha256.Sum256(msg)
		sig, err := key.Sign(random, digest[:], crypto.SHA256)
		require.NoError(t, err)
		return sig
	}}
}

// NewRS256 returns an authenticator with an RSA key of the given size.
func NewRS256(t testing.TB, bits int) *Authenticator {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, bits)
	require.NoError(t, err)
	cose, err := webauthncbor.Marshal(webauthncose.RSAPublicKeyData{
		PublicKeyData: webauthncose.PublicKeyData{KeyType: int64(webauthncose.RSAKey), Algorithm: int64(webauthncose.AlgRS256)},
		Modulus:       key.N.Bytes(),
		Exponent:      big.NewInt(int64(key.E)).Bytes(),
	})
	require.NoError(t, err)
	return &Authenticator{t: t, id: []byte("rs256-credential"), cose: cose, sign: func(msg []byte) []byte {
		digest := sha256.Sum256(msg)
		sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
		require.NoError(t, err)
		return sig
	}}
}

// NewEdDSA returns an authenticator with an Ed25519 key.
func NewEdDSA(t testing.TB) *Authenticator {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	cose, err := webauthncbor.Marshal(webauthncose.OKPPublicKeyData{
		PublicKeyData: webauthncose.PublicKeyData{KeyType: int64(webauthncose.OctetKey), Algorithm: int64(webauthncose.AlgEdDSA)},
		Curve:         int64(webauthncose.Ed25519),
		XCoord:        pub,
	})
	require.NoError(t, err)
	return &Authenticator{t: t, id: []byte("eddsa-credential"), cose: cose, sign: func(msg []byte) []byte {
		return ed25519.Sign(priv, msg)
	}}
}

// Credential is the stored go-webauthn Credential JSON for the key.
func (a *Authenticator) Credential() []byte {
	a.t.Helper()
	bz, err := json.Marshal(webauthn.Credential{
		ID:              a.id,
		PublicKey:       a.cose,
		AttestationType: "none",
		Transport:       []protocol.AuthenticatorTransport{protocol.Internal},
		Authenticator:   webauthn.Authenticator{AAGUID: make([]byte, 16)},
	})
	require.NoError(a.t, err)
	return bz
}

// Assertion signs a CredentialAssertionResponse whose client data carries
// challenge and origin, for the relying party ID that is origin's host.
// extra adds client data fields.
func (a *Authenticator) Assertion(challenge, origin string, extra map[string]any) []byte {
	a.t.Helper()
	clientData := map[string]any{"type": "webauthn.get", "challenge": challenge, "origin": origin}
	for k, v := range extra {
		clientData[k] = v
	}
	clientDataJSON, err := json.Marshal(clientData)
	require.NoError(a.t, err)
	u, err := url.Parse(origin)
	require.NoError(a.t, err)
	rpIDHash := sha256.Sum256([]byte(u.Host))
	authData := append(append([]byte{}, rpIDHash[:]...), 0x05, 0, 0, 0, 1) // UP | UV, counter 1
	clientDataHash := sha256.Sum256(clientDataJSON)
	sig := a.sign(append(append([]byte{}, authData...), clientDataHash[:]...))
	b64 := base64.RawURLEncoding.EncodeToString
	bz, err := json.Marshal(map[string]any{
		"id":    b64(a.id),
		"rawId": b64(a.id),
		"type":  "public-key",
		"response": map[string]any{
			"clientDataJSON":    b64(clientDataJSON),
			"authenticatorData": b64(authData),
			"signature":         b64(sig),
		},
	})
	require.NoError(a.t, err)
	return bz
}

// CorruptSignature returns assertion with the last byte of its signature
// flipped.
func CorruptSignature(t testing.TB, assertion []byte) []byte {
	t.Helper()
	var parsed map[string]any
	require.NoError(t, json.Unmarshal(assertion, &parsed))
	resp, ok := parsed["response"].(map[string]any)
	require.True(t, ok, "assertion has no response object")
	encoded, ok := resp["signature"].(string)
	require.True(t, ok, "assertion has no signature")
	sig, err := base64.RawURLEncoding.DecodeString(encoded)
	require.NoError(t, err)
	sig[len(sig)-1] ^= 0x01
	resp["signature"] = base64.RawURLEncoding.EncodeToString(sig)
	bz, err := json.Marshal(parsed)
	require.NoError(t, err)
	return bz
}
