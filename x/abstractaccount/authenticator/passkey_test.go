package authenticator

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"

	sdk "github.com/cosmos/cosmos-sdk/types"
	signingtypes "github.com/cosmos/cosmos-sdk/types/tx/signing"

	"github.com/burnt-labs/xion/internal/webauthntest"
	"github.com/burnt-labs/xion/x/abstractaccount/types"
	xiontypes "github.com/burnt-labs/xion/x/xion/types"
)

const testOrigin = "https://xion.test"

func TestPasskeyChallenge(t *testing.T) {
	// base64url(ascii(base64std(sha256("sign bytes")))), unpadded
	require.Equal(t, "NFpjT25jb0hsWHBkS0ZFeFpLZVJEd0hXWmU2eTJ4TEF1bkl4dGJQZU0vUT0", PasskeyChallenge([]byte("sign bytes")))
}

func passkeyMustHex(t *testing.T, s string) []byte {
	t.Helper()
	bz, err := hex.DecodeString(s)
	require.NoError(t, err)
	return bz
}

// passkeyJSON is a stored Passkey authenticator as the account contract keeps it.
func passkeyJSON(t *testing.T, url string, credential []byte) []byte {
	t.Helper()
	bz, err := json.Marshal(map[string]any{"Passkey": map[string]any{"url": url, "passkey": credential}})
	require.NoError(t, err)
	return bz
}

type passkeyFixture struct {
	authenticator *webauthntest.Authenticator
	stored        Authenticator
	in            Input
}

func newPasskeyFixture(t *testing.T) passkeyFixture {
	t.Helper()
	wa := webauthntest.NewES256(t, nil)
	stored, err := Parse(passkeyJSON(t, testOrigin, wa.Credential()))
	require.NoError(t, err)
	profile, ok := ProfileForChecksum(passkeyMustHex(t, "6fd7aa76aa9ed8e6f55d16093ee64611ccfb9743ac5a07b71ad4acb342af0ebf"))
	require.True(t, ok)
	signBytes := []byte("passkey sign bytes")
	return passkeyFixture{
		authenticator: wa,
		stored:        stored,
		in: Input{
			Ctx:       sdk.NewContext(nil, cmtproto.Header{Time: time.Unix(1_800_000_000, 0)}, false, nil),
			Account:   sdk.AccAddress("passkey-account-addr"),
			Profile:   profile,
			SignMode:  signingtypes.SignMode_SIGN_MODE_DIRECT,
			SignBytes: signBytes,
		},
	}
}

func (f passkeyFixture) verify(sig []byte) (Outcome, Reason) {
	return passkeyVerifier{}.Verify(f.in, f.stored, sig)
}

func TestPasskeyVerifierAcceptsAnAssertionOverTheSignBytes(t *testing.T) {
	f := newPasskeyFixture(t)
	outcome, reason := f.verify(f.authenticator.Assertion(PasskeyChallenge(f.in.SignBytes), testOrigin, nil))
	require.Equal(t, OutcomeAccept, outcome)
	require.Equal(t, ReasonOK, reason)
}

func TestPasskeyVerifierRejects(t *testing.T) {
	f := newPasskeyFixture(t)
	challenge := PasskeyChallenge(f.in.SignBytes)
	valid := f.authenticator.Assertion(challenge, testOrigin, nil)
	signHash := sha256.Sum256(f.in.SignBytes)

	otherRP := f
	otherRP.stored.URL = "https://other.test"

	for _, tc := range []struct {
		name string
		f    passkeyFixture
		sig  []byte
	}{
		{"challenge made from other sign bytes", f, f.authenticator.Assertion(PasskeyChallenge([]byte("other sign bytes")), testOrigin, nil)},
		{"challenge of the sign bytes hash encoded once", f, f.authenticator.Assertion(base64.RawURLEncoding.EncodeToString(signHash[:]), testOrigin, nil)},
		{"origin differs from the stored url", f, f.authenticator.Assertion(challenge, "https://other.test", nil)},
		{"stored url differs from the origin", otherRP, valid},
		{"corrupt signature", f, webauthntest.CorruptSignature(t, valid)},
		{"another key", f, webauthntest.NewES256(t, nil).Assertion(challenge, testOrigin, nil)},
		{"empty assertion", f, nil},
		{"assertion is not JSON", f, []byte("not an assertion")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			outcome, reason := tc.f.verify(tc.sig)
			require.Equal(t, OutcomeReject, outcome)
			require.Equal(t, ReasonPasskeyRejected, reason)
		})
	}
}

func withVerifyWebAuthnAssertion(t *testing.T, fn func(ctx sdk.Context, rp, account, challenge string, credential, assertion []byte) error) {
	t.Helper()
	prev := verifyWebAuthnAssertion
	verifyWebAuthnAssertion = fn
	t.Cleanup(func() { verifyWebAuthnAssertion = prev })
}

func TestPasskeyVerifierPassesTheStoredAuthenticatorAndSignBytes(t *testing.T) {
	f := newPasskeyFixture(t)
	type call struct {
		rp, account, challenge string
		credential, assertion  []byte
	}
	var calls []call
	withVerifyWebAuthnAssertion(t, func(_ sdk.Context, rp, account, challenge string, credential, assertion []byte) error {
		calls = append(calls, call{rp, account, challenge, credential, assertion})
		return nil
	})
	outcome, reason := f.verify([]byte("the assertion"))
	require.Equal(t, OutcomeAccept, outcome)
	require.Equal(t, ReasonOK, reason)
	require.Equal(t, []call{{
		rp:         testOrigin,
		account:    f.in.Account.String(),
		challenge:  PasskeyChallenge(f.in.SignBytes),
		credential: f.stored.Passkey,
		assertion:  []byte("the assertion"),
	}}, calls)
}

// Only a nil error from the shared WebAuthn check accepts.
func TestPasskeyVerifierRejectsAnyError(t *testing.T) {
	f := newPasskeyFixture(t)
	for _, err := range []error{
		errors.New("plain"),
		xiontypes.ErrNoValidWebAuth,
		xiontypes.ErrWebAuthDataTooLarge.Wrap("big"),
		types.ErrAuthenticatorState,
	} {
		withVerifyWebAuthnAssertion(t, func(sdk.Context, string, string, string, []byte, []byte) error { return err })
		outcome, reason := f.verify([]byte("assertion"))
		require.Equal(t, OutcomeReject, outcome, err.Error())
		require.Equal(t, ReasonPasskeyRejected, reason, err.Error())
	}
}

func TestPasskeyVerifierRejectsOnCodesWithoutPasskeys(t *testing.T) {
	f := newPasskeyFixture(t)
	profile, ok := ProfileForChecksum(passkeyMustHex(t, "fefa4d0c57f6ca47a5d89c6f077a176d26027db4eefa758a929dd4c4aaf17d1b"))
	require.True(t, ok)
	f.in.Profile = profile
	called := false
	withVerifyWebAuthnAssertion(t, func(sdk.Context, string, string, string, []byte, []byte) error {
		called = true
		return nil
	})
	outcome, reason := f.verify(f.authenticator.Assertion(PasskeyChallenge(f.in.SignBytes), testOrigin, nil))
	require.Equal(t, OutcomeReject, outcome)
	require.Equal(t, ReasonPasskeyRejected, reason)
	require.False(t, called)
}

func TestPasskeyVerifierGas(t *testing.T) {
	f := newPasskeyFixture(t)
	sig := make([]byte, 700)
	require.Equal(t, xiontypes.WebAuthnVerifyGas(700, f.stored.Passkey), passkeyVerifier{}.Gas(f.stored, sig))

	// The key type's surcharge is the query's.
	es512 := f.stored
	es512.Passkey = webauthntest.NewES512(t).Credential()
	want := xiontypes.WebAuthnVerifyBaseGas + uint64(700+len(es512.Passkey)) + xiontypes.WebAuthnES512SurchargeGas
	require.Equal(t, want, passkeyVerifier{}.Gas(es512, sig))
	require.Equal(t, want, xiontypes.WebAuthnVerifyGas(700, es512.Passkey))
}

func TestPasskeyThroughVerifyBeforeTx(t *testing.T) {
	f := newPasskeyFixture(t)
	reg := NewRegistry(Deps{})
	v, ok := reg.Lookup(types.AuthenticatorPasskey)
	require.True(t, ok)
	require.Equal(t, types.AuthenticatorPasskey, v.Kind())

	lookup := lookupOf(map[uint8]Authenticator{3: f.stored})
	assertion := f.authenticator.Assertion(PasskeyChallenge(f.in.SignBytes), testOrigin, nil)
	f.in.Cred = append([]byte{3}, assertion...)

	verdict := VerifyBeforeTx(f.in, lookup, reg)
	require.Equal(t, Verdict{
		Outcome:         OutcomeAccept,
		Reason:          ReasonOK,
		Kind:            types.AuthenticatorPasskey,
		AuthenticatorID: 3,
		Gas:             xiontypes.WebAuthnVerifyGas(len(assertion), f.stored.Passkey),
	}, verdict)

	f.in.SignMode = signingtypes.SignMode_SIGN_MODE_LEGACY_AMINO_JSON
	verdict = VerifyBeforeTx(f.in, lookup, reg)
	require.Equal(t, OutcomeReject, verdict.Outcome)
	require.Equal(t, ReasonHardeningSignMode, verdict.Reason)
}
