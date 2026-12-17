package keeper

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"testing"

	"github.com/go-webauthn/webauthn/protocol/webauthncbor"
	"github.com/go-webauthn/webauthn/protocol/webauthncose"
	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/stretchr/testify/require"

	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	"github.com/cosmos/cosmos-sdk/testutil"

	"github.com/burnt-labs/xion/x/xion/types"
)

var keySizeCredentialID = []byte("key-size-credential")

func rsaCOSEKey(t *testing.T, bits int) []byte {
	t.Helper()
	modulus := make([]byte, bits/8)
	_, err := rand.Read(modulus)
	require.NoError(t, err)
	modulus[0] |= 0x80
	key, err := webauthncbor.Marshal(webauthncose.RSAPublicKeyData{
		PublicKeyData: webauthncose.PublicKeyData{
			KeyType:   int64(webauthncose.RSAKey),
			Algorithm: int64(webauthncose.AlgRS256),
		},
		Modulus:  modulus,
		Exponent: []byte{0x01, 0x00, 0x01},
	})
	require.NoError(t, err)
	return key
}

func b64url(b []byte) string {
	return base64.RawURLEncoding.EncodeToString(b)
}

// registrationBody builds a registration response carrying coseKey as the
// credential public key.
func registrationBody(t *testing.T, rpID string, coseKey []byte) []byte {
	t.Helper()
	rpIDHash := sha256.Sum256([]byte(rpID))
	authData := append([]byte{}, rpIDHash[:]...)
	authData = append(authData, 0x45) // user present, user verified, attested data
	authData = append(authData, 0, 0, 0, 0)
	authData = append(authData, make([]byte, 16)...) // AAGUID
	idLen := make([]byte, 2)
	binary.BigEndian.PutUint16(idLen, uint16(len(keySizeCredentialID)))
	authData = append(authData, idLen...)
	authData = append(authData, keySizeCredentialID...)
	authData = append(authData, coseKey...)

	attestationObject, err := webauthncbor.Marshal(map[string]any{
		"fmt":      "none",
		"attStmt":  map[string]any{},
		"authData": authData,
	})
	require.NoError(t, err)

	clientData, err := json.Marshal(map[string]string{
		"type":      "webauthn.create",
		"challenge": "Y2hhbGxlbmdl",
		"origin":    "https://" + rpID,
	})
	require.NoError(t, err)

	body, err := json.Marshal(map[string]any{
		"id":    b64url(keySizeCredentialID),
		"rawId": b64url(keySizeCredentialID),
		"type":  "public-key",
		"response": map[string]string{
			"clientDataJSON":    b64url(clientData),
			"attestationObject": b64url(attestationObject),
		},
	})
	require.NoError(t, err)
	return body
}

// assertionBody builds an assertion response for keySizeCredentialID.
func assertionBody(t *testing.T, rpID string) []byte {
	t.Helper()
	rpIDHash := sha256.Sum256([]byte(rpID))
	authData := append([]byte{}, rpIDHash[:]...)
	authData = append(authData, 0x05, 0, 0, 0, 1)

	clientData, err := json.Marshal(map[string]string{
		"type":      "webauthn.get",
		"challenge": "Y2hhbGxlbmdl",
		"origin":    "https://" + rpID,
	})
	require.NoError(t, err)

	body, err := json.Marshal(map[string]any{
		"id":    b64url(keySizeCredentialID),
		"rawId": b64url(keySizeCredentialID),
		"type":  "public-key",
		"response": map[string]string{
			"clientDataJSON":    b64url(clientData),
			"authenticatorData": b64url(authData),
			"signature":         b64url(make([]byte, 1024)),
			"userHandle":        b64url([]byte("test_addr")),
		},
	})
	require.NoError(t, err)
	return body
}

func TestWebAuthNVerifyRegister_RSAKeySize(t *testing.T) {
	key := storetypes.NewKVStoreKey(types.StoreKey)
	ctx := testutil.DefaultContextWithDB(t, key, storetypes.NewTransientStoreKey("transient_test")).Ctx
	k := Keeper{storeKey: key}

	register := func(coseKey []byte) error {
		_, err := k.WebAuthNVerifyRegister(ctx, &types.QueryWebAuthNVerifyRegisterRequest{
			Rp:        "https://example.com",
			Addr:      "test_addr",
			Challenge: "Y2hhbGxlbmdl",
			Data:      registrationBody(t, "example.com", coseKey),
		})
		return err
	}

	err := register(rsaCOSEKey(t, 8192))
	require.ErrorContains(t, err, "RSA key size 8192 bits exceeds maximum 4096 bits")

	err = register(rsaCOSEKey(t, types.MaxWebAuthnRSAKeyBits+8))
	require.ErrorContains(t, err, "exceeds maximum 4096 bits")

	// A 4096-bit key is accepted.
	require.NoError(t, register(rsaCOSEKey(t, types.MaxWebAuthnRSAKeyBits)))
}

func TestWebAuthNVerifyAuthenticate_RSAKeySize(t *testing.T) {
	key := storetypes.NewKVStoreKey(types.StoreKey)
	ctx := testutil.DefaultContextWithDB(t, key, storetypes.NewTransientStoreKey("transient_test")).Ctx
	k := Keeper{storeKey: key}

	authenticate := func(coseKey []byte) error {
		credential, err := json.Marshal(webauthn.Credential{ID: keySizeCredentialID, PublicKey: coseKey})
		require.NoError(t, err)
		_, err = k.WebAuthNVerifyAuthenticate(ctx, &types.QueryWebAuthNVerifyAuthenticateRequest{
			Rp:         "https://example.com",
			Addr:       "test_addr",
			Challenge:  "Y2hhbGxlbmdl",
			Credential: credential,
			Data:       assertionBody(t, "example.com"),
		})
		return err
	}

	err := authenticate(rsaCOSEKey(t, 8192))
	require.ErrorIs(t, err, types.ErrWebAuthDataTooLarge)
	require.ErrorContains(t, err, "RSA key size 8192 bits exceeds maximum 4096 bits")

	// A 4096-bit key passes the size check and fails on the signature.
	err = authenticate(rsaCOSEKey(t, types.MaxWebAuthnRSAKeyBits))
	require.Error(t, err)
	require.NotErrorIs(t, err, types.ErrWebAuthDataTooLarge)
}
