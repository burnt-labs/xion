package types_test

import (
	"crypto/rand"
	"net/url"
	"testing"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/protocol/webauthncbor"
	"github.com/go-webauthn/webauthn/protocol/webauthncose"
	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/stretchr/testify/require"

	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"

	sdktypes "github.com/cosmos/cosmos-sdk/types"

	"github.com/burnt-labs/xion/x/xion/types"
)

// coseRSAKey encodes an RS256 COSE key with a modulus of exactly bits bits.
func coseRSAKey(t *testing.T, bits int, leadingZeros int) []byte {
	t.Helper()
	modulus := make([]byte, (bits+7)/8)
	_, err := rand.Read(modulus)
	require.NoError(t, err)
	// Set the top bit so the modulus has exactly the requested bit length.
	topBit := uint((bits - 1) % 8)
	modulus[0] &= byte(1<<(topBit+1) - 1)
	modulus[0] |= byte(1 << topBit)
	modulus = append(make([]byte, leadingZeros), modulus...)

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

func TestValidateCredentialPublicKeySize(t *testing.T) {
	_, fixtureKey, _ := getWebAuthNKeys(t)

	ec2Key, err := webauthncbor.Marshal(webauthncose.EC2PublicKeyData{
		PublicKeyData: webauthncose.PublicKeyData{
			KeyType:   int64(webauthncose.EllipticKey),
			Algorithm: int64(webauthncose.AlgES256),
		},
		Curve:  int64(webauthncose.P256),
		XCoord: make([]byte, 32),
		YCoord: make([]byte, 32),
	})
	require.NoError(t, err)

	cases := []struct {
		name    string
		key     []byte
		wantErr bool
	}{
		{"fixture RSA key", fixtureKey, false},
		{"2048-bit RSA key", coseRSAKey(t, 2048, 0), false},
		{"4096-bit RSA key", coseRSAKey(t, types.MaxWebAuthnRSAKeyBits, 0), false},
		{"4096-bit RSA key with zero padding", coseRSAKey(t, types.MaxWebAuthnRSAKeyBits, 64), false},
		{"4097-bit RSA key", coseRSAKey(t, types.MaxWebAuthnRSAKeyBits+1, 0), true},
		{"8192-bit RSA key", coseRSAKey(t, 8192, 0), true},
		{"EC2 key", ec2Key, false},
		{"unparseable key left to the library", []byte("not cbor"), false},
		{"empty key left to the library", nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := types.ValidateCredentialPublicKeySize(tc.key)
			if tc.wantErr {
				require.ErrorIs(t, err, types.ErrWebAuthDataTooLarge)
				require.ErrorContains(t, err, "exceeds maximum 4096 bits")
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestVerifyRegistrationRejectsLargeRSAKey(t *testing.T) {
	ctx := sdktypes.NewContext(nil, cmtproto.Header{}, false, nil)
	rp, err := url.Parse("https://example.com")
	require.NoError(t, err)

	data := &protocol.ParsedCredentialCreationData{}
	data.Response.AttestationObject.AuthData.AttData.CredentialPublicKey = coseRSAKey(t, 8192, 0)

	cred, err := types.VerifyRegistration(ctx, rp, testContractAddr, testChallenge, data)
	require.Nil(t, cred)
	require.ErrorIs(t, err, types.ErrWebAuthDataTooLarge)
	require.ErrorContains(t, err, "RSA key size 8192 bits")

	// The same request with an in-range key gets past the size check and
	// fails later in verification.
	data = &protocol.ParsedCredentialCreationData{}
	data.Response.AttestationObject.AuthData.AttData.CredentialPublicKey = coseRSAKey(t, 4096, 0)
	_, err = types.VerifyRegistration(ctx, rp, testContractAddr, testChallenge, data)
	require.Error(t, err)
	require.NotErrorIs(t, err, types.ErrWebAuthDataTooLarge)
}

func TestVerifyAuthenticationRejectsLargeRSAKey(t *testing.T) {
	ctx := sdktypes.NewContext(nil, cmtproto.Header{}, false, nil)
	rp, err := url.Parse("https://example.com")
	require.NoError(t, err)
	assertion := &protocol.ParsedCredentialAssertionData{}

	cred := &webauthn.Credential{ID: credentialID, PublicKey: coseRSAKey(t, 8192, 0)}
	ok, err := types.VerifyAuthentication(ctx, rp, testContractAddr, testChallenge, cred, assertion)
	require.False(t, ok)
	require.ErrorIs(t, err, types.ErrWebAuthDataTooLarge)
	require.ErrorContains(t, err, "RSA key size 8192 bits")

	cred = &webauthn.Credential{ID: credentialID, PublicKey: coseRSAKey(t, 4096, 0)}
	ok, err = types.VerifyAuthentication(ctx, rp, testContractAddr, testChallenge, cred, assertion)
	require.False(t, ok)
	require.Error(t, err)
	require.NotErrorIs(t, err, types.ErrWebAuthDataTooLarge)
}
