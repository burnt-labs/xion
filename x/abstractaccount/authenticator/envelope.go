package authenticator

import (
	signingtypes "github.com/cosmos/cosmos-sdk/types/tx/signing"

	"github.com/burnt-labs/xion/x/abstractaccount/types"
)

// minCredentialLength is the shortest credential the account contract
// accepts: the authenticator id byte plus a 64-byte signature.
const minCredentialLength = 65

// Lookup returns the stored authenticator with the given id. found=false
// means the account has no such entry; an error means the entry exists but
// does not decode.
type Lookup func(id uint8) (Authenticator, bool, error)

// signatureLengths are the exact signature lengths the contract requires
// before verifying, per kind. Kinds not listed have no length rule.
var signatureLengths = map[types.AuthenticatorKind]int{
	types.AuthenticatorSecp256K1: 64,
	types.AuthenticatorEd25519:   64,
	types.AuthenticatorSecp256R1: 64,
	types.AuthenticatorEthWallet: 65,
}

func reject(reason Reason, kind types.AuthenticatorKind, id uint8) Verdict {
	return Verdict{Outcome: OutcomeReject, Reason: reason, Kind: kind, AuthenticatorID: id}
}

// VerifyBeforeTx mirrors the contract's before_tx envelope, dispatches to the kind's verifier,
// then applies native-only rules to an accept.
func VerifyBeforeTx(in Input, lookup Lookup, reg *Registry) Verdict {
	// 1. credential envelope
	if len(in.Cred) == 0 {
		return reject(ReasonEmptyCredential, types.AuthenticatorUnknown, 0)
	}
	if len(in.Cred) < minCredentialLength {
		return reject(ReasonShortCredential, types.AuthenticatorUnknown, 0)
	}

	// 2. authenticator lookup by the credential's first byte
	id := in.Cred[0]
	if lookup == nil {
		return reject(ReasonUnknownAuthenticatorID, types.AuthenticatorUnknown, id)
	}
	a, found, err := lookup(id)
	if err != nil {
		return reject(ReasonUnparseableAuthenticator, types.AuthenticatorUnknown, id)
	}
	if !found {
		return reject(ReasonUnknownAuthenticatorID, types.AuthenticatorUnknown, id)
	}
	sig := in.Cred[1:]

	// 3. the kind's signature length rule
	if want, ok := signatureLengths[a.Kind]; ok && len(sig) != want {
		return reject(ReasonSignatureLength, a.Kind, id)
	}

	// 4. dispatch
	v, ok := reg.Lookup(a.Kind)
	if !ok {
		return Verdict{Outcome: OutcomeUnsupported, Reason: ReasonUnsupportedKind, Kind: a.Kind, AuthenticatorID: id}
	}

	// 5. the kind's verification
	verdict := Verdict{Kind: a.Kind, AuthenticatorID: id, Gas: v.Gas(a, sig)}
	if g, ok := v.(SignBytesGasVerifier); ok {
		verdict.Gas = g.GasForSignBytes(a, sig, in.SignBytes)
	}
	outcome, reason := v.Verify(in, a, sig)
	switch outcome {
	case OutcomeAccept:
	case OutcomeUnsupported:
		verdict.Outcome, verdict.Reason = OutcomeUnsupported, reason
		if verdict.Reason == "" {
			verdict.Reason = ReasonUnsupportedKind
		}
		return verdict
	default:
		// Only an explicit accept accepts; anything else rejects.
		verdict.Outcome, verdict.Reason = OutcomeReject, reason
		if verdict.Reason == "" || verdict.Reason == ReasonOK {
			verdict.Reason = ReasonBadSignature
		}
		return verdict
	}

	// 6. native-only rules on an accept: native verification accepts only
	// SIGN_MODE_DIRECT sign bytes.
	if in.SignMode != signingtypes.SignMode_SIGN_MODE_DIRECT {
		verdict.Outcome, verdict.Reason = OutcomeReject, ReasonHardeningSignMode
		return verdict
	}
	verdict.Outcome, verdict.Reason = OutcomeAccept, ReasonOK
	return verdict
}
