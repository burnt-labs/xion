package types

import (
	"encoding/base64"
	"net/url"
	"testing"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/stretchr/testify/require"

	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdktypes "github.com/cosmos/cosmos-sdk/types"
)

// minimalAssertion passes request validation and parsing, so verification
// reaches verifyAuthentication.
var minimalAssertion = func() string {
	b64 := base64.RawURLEncoding.EncodeToString
	clientData := b64([]byte(`{"type":"webauthn.get","challenge":"c","origin":"https://xion.test"}`))
	authData := b64(append(make([]byte, 32), 0x05, 0, 0, 0, 1))
	return `{"id":"AQID","rawId":"AQID","type":"public-key","response":{"clientDataJSON":"` + clientData +
		`","authenticatorData":"` + authData + `","signature":"AQID"}}`
}()

func withVerifyAuthentication(t *testing.T, fn func(sdktypes.Context, *url.URL, string, string, *webauthn.Credential, *protocol.ParsedCredentialAssertionData) (bool, error)) {
	t.Helper()
	prev := verifyAuthentication
	verifyAuthentication = fn
	t.Cleanup(func() { verifyAuthentication = prev })
}

func TestVerifyWebAuthnAssertionTurnsPanicsIntoErrors(t *testing.T) {
	withVerifyAuthentication(t, func(sdktypes.Context, *url.URL, string, string, *webauthn.Credential, *protocol.ParsedCredentialAssertionData) (bool, error) {
		panic("malformed key")
	})
	var err error
	require.NotPanics(t, func() {
		err = VerifyWebAuthnAssertion(sdktypes.Context{}, "https://xion.test", "xion1a", "c", []byte("{}"), []byte(minimalAssertion))
	})
	require.ErrorIs(t, err, ErrNoValidWebAuth)
	require.ErrorContains(t, err, "panic during WebAuthn verification: malformed key")
}

func TestVerifyWebAuthnAssertionLeavesGasPanics(t *testing.T) {
	outOfGas := storetypes.ErrorOutOfGas{Descriptor: "test"}
	withVerifyAuthentication(t, func(sdktypes.Context, *url.URL, string, string, *webauthn.Credential, *protocol.ParsedCredentialAssertionData) (bool, error) {
		panic(outOfGas)
	})
	require.PanicsWithValue(t, outOfGas, func() {
		_ = VerifyWebAuthnAssertion(sdktypes.Context{}, "https://xion.test", "xion1a", "c", []byte("{}"), []byte(minimalAssertion))
	})
}

// Only an explicit success verifies: an unverified result without an error
// is still a failure.
func TestVerifyWebAuthnAssertionNeedsAnExplicitSuccess(t *testing.T) {
	withVerifyAuthentication(t, func(sdktypes.Context, *url.URL, string, string, *webauthn.Credential, *protocol.ParsedCredentialAssertionData) (bool, error) {
		return false, nil
	})
	err := VerifyWebAuthnAssertion(sdktypes.Context{}, "https://xion.test", "xion1a", "c", []byte("{}"), []byte(minimalAssertion))
	require.ErrorIs(t, err, ErrNoValidWebAuth)

	withVerifyAuthentication(t, func(sdktypes.Context, *url.URL, string, string, *webauthn.Credential, *protocol.ParsedCredentialAssertionData) (bool, error) {
		return true, nil
	})
	require.NoError(t, VerifyWebAuthnAssertion(sdktypes.Context{}, "https://xion.test", "xion1a", "c", []byte("{}"), []byte(minimalAssertion)))
}
