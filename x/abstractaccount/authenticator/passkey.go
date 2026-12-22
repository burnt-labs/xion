package authenticator

import (
	"crypto/sha256"
	"encoding/base64"

	"github.com/burnt-labs/xion/x/abstractaccount/types"
	xiontypes "github.com/burnt-labs/xion/x/xion/types"
)

// verifyWebAuthnAssertion is the chain's WebAuthn assertion check; tests
// replace it.
var verifyWebAuthnAssertion = xiontypes.VerifyWebAuthnAssertion

func init() {
	RegisterVerifier(types.AuthenticatorPasskey, func(Deps) (Verifier, bool) {
		return passkeyVerifier{}, true
	})
}

// passkeyVerifier verifies a WebAuthn assertion over the transaction's sign
// bytes against the stored credential, with the relying party taken from the
// stored authenticator.
type passkeyVerifier struct{}

func (passkeyVerifier) Kind() types.AuthenticatorKind { return types.AuthenticatorPasskey }

// PasskeyChallenge is the WebAuthn challenge an assertion over signBytes
// carries: the base64url (unpadded) encoding of the ASCII of the standard
// base64 of sha256(signBytes), as the account contract builds it.
func PasskeyChallenge(signBytes []byte) string {
	digest := sha256.Sum256(signBytes)
	return base64.RawURLEncoding.EncodeToString([]byte(base64.StdEncoding.EncodeToString(digest[:])))
}

func (passkeyVerifier) Verify(in Input, a Authenticator, sig []byte) (Outcome, Reason) {
	if in.Profile.PasskeyDisabled {
		return OutcomeReject, ReasonPasskeyRejected
	}
	// Only an explicit success from the chain's check accepts.
	if err := verifyWebAuthnAssertion(in.Ctx, a.URL, in.Account.String(), PasskeyChallenge(in.SignBytes), a.Passkey, sig); err != nil {
		return OutcomeReject, ReasonPasskeyRejected
	}
	return OutcomeAccept, ReasonOK
}

// Gas is the verify query's charge for the same request.
func (passkeyVerifier) Gas(a Authenticator, sig []byte) uint64 {
	return xiontypes.WebAuthnVerifyGas(len(sig), len(a.Passkey))
}
