package types_test

import (
	"encoding/base64"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"

	sdktypes "github.com/cosmos/cosmos-sdk/types"

	"github.com/burnt-labs/xion/internal/webauthntest"
	"github.com/burnt-labs/xion/x/xion/types"
)

const (
	assertRP      = "https://xion.test"
	assertAccount = "xion1assertionaccount"
)

func assertCtx() sdktypes.Context {
	return sdktypes.NewContext(nil, cmtproto.Header{Time: time.Unix(1_800_000_000, 0)}, false, nil)
}

func TestVerifyWebAuthnAssertionAcceptsEachKeyType(t *testing.T) {
	for name, a := range map[string]*webauthntest.Authenticator{
		"ES256": webauthntest.NewES256(t, nil),
		"RS256": webauthntest.NewRS256(t, 2048),
		"EdDSA": webauthntest.NewEdDSA(t),
	} {
		t.Run(name, func(t *testing.T) {
			challenge := base64.RawURLEncoding.EncodeToString([]byte("challenge " + name))
			err := types.VerifyWebAuthnAssertion(assertCtx(), assertRP, assertAccount, challenge, a.Credential(), a.Assertion(challenge, assertRP, nil))
			require.NoError(t, err)
		})
	}
}

func TestVerifyWebAuthnAssertionRejects(t *testing.T) {
	a := webauthntest.NewES256(t, nil)
	challenge := base64.RawURLEncoding.EncodeToString([]byte("expected challenge"))
	other := base64.RawURLEncoding.EncodeToString([]byte("other challenge"))
	valid := a.Assertion(challenge, assertRP, nil)
	credential := a.Credential()

	corrupt := webauthntest.CorruptSignature(t, valid)

	for _, tc := range []struct {
		name                  string
		rp, challenge         string
		credential, assertion []byte
		is                    error
	}{
		{name: "wrong challenge", rp: assertRP, challenge: other, credential: credential, assertion: valid},
		{name: "assertion for another origin", rp: assertRP, challenge: challenge, credential: credential, assertion: a.Assertion(challenge, "https://other.test", nil)},
		{name: "stored origin differs", rp: "https://other.test", challenge: challenge, credential: credential, assertion: valid},
		{name: "corrupt signature", rp: assertRP, challenge: challenge, credential: credential, assertion: corrupt},
		{name: "another key's credential", rp: assertRP, challenge: challenge, credential: webauthntest.NewES256(t, nil).Credential(), assertion: valid},
		{name: "credential JSON garbage", rp: assertRP, challenge: challenge, credential: []byte("{not json"), assertion: valid},
		{name: "assertion JSON garbage", rp: assertRP, challenge: challenge, credential: credential, assertion: []byte("not json"), is: types.ErrNoValidWebAuth},
		{name: "empty assertion", rp: assertRP, challenge: challenge, credential: credential, assertion: nil, is: types.ErrNoValidWebAuth},
		{name: "short authenticator data", rp: assertRP, challenge: challenge, credential: credential, assertion: []byte(`{"response":{"authenticatorData":"AAAA"}}`), is: types.ErrNoValidWebAuth},
		{name: "unparseable rp", rp: "://bad", challenge: challenge, credential: credential, assertion: valid},
		{name: "assertion over the size limit", rp: assertRP, challenge: challenge, credential: credential, assertion: make([]byte, types.MaxWebAuthDataSize+1), is: types.ErrWebAuthDataTooLarge},
		{name: "credential over the size limit", rp: assertRP, challenge: challenge, credential: make([]byte, types.MaxWebAuthDataSize+1), assertion: valid, is: types.ErrWebAuthDataTooLarge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := types.VerifyWebAuthnAssertion(assertCtx(), tc.rp, assertAccount, tc.challenge, tc.credential, tc.assertion)
			require.Error(t, err)
			if tc.is != nil {
				require.ErrorIs(t, err, tc.is)
			}
		})
	}
}

func TestValidateAuthenticatorData(t *testing.T) {
	header := make([]byte, 37)
	require.NoError(t, types.ValidateAuthenticatorData(header))
	require.ErrorContains(t, types.ValidateAuthenticatorData(header[:36]), "expected data greater than 37 bytes")

	withED := append([]byte{}, header...)
	withED[32] = 0x80
	require.ErrorContains(t, types.ValidateAuthenticatorData(withED), "extension data is missing")
	require.NoError(t, types.ValidateAuthenticatorData(append(withED, 0xA0)))
}
