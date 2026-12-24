package authenticator

import (
	"github.com/cloudflare/circl/sign/mldsa/mldsa65"

	"github.com/burnt-labs/xion/internal/pqverify"
	"github.com/burnt-labs/xion/x/abstractaccount/types"
)

// MlDsa65 authenticator encoding:
//
//   - stored value: {"MlDsa65":{"pubkey":"<standard base64 of the 1,952-byte public key>"}}
//   - credential: the authenticator id byte followed by exactly 3,309 signature bytes
//   - message: the raw SIGN_MODE_DIRECT sign bytes, signed with pure ML-DSA-65
//     (FIPS 204) and an empty context, byte for byte what native mldsa65
//     accounts sign
func init() {
	RegisterVerifier(types.AuthenticatorMlDsa65, func(Deps) (Verifier, bool) {
		return mlDsa65Verifier{}, true
	})
}

// mlDsa65Verifier verifies MlDsa65 authenticators. It needs no Deps.
type mlDsa65Verifier struct{}

var _ SignBytesGasVerifier = mlDsa65Verifier{}

// Kind implements Verifier.
func (mlDsa65Verifier) Kind() types.AuthenticatorKind { return types.AuthenticatorMlDsa65 }

// Verify implements Verifier. Key and signature lengths are checked before
// anything is parsed.
func (mlDsa65Verifier) Verify(in Input, a Authenticator, sig []byte) (Outcome, Reason) {
	if len(a.PubKey) != pqverify.MLDSA65PublicKeySize {
		return OutcomeReject, ReasonBadPubKey
	}
	if len(sig) != pqverify.MLDSA65SignatureSize {
		return OutcomeReject, ReasonSignatureLength
	}
	if !verifyMLDSA65(a.PubKey, in.SignBytes, sig, nil) {
		return OutcomeReject, ReasonMLDSARejected
	}
	return OutcomeAccept, ReasonOK
}

// Gas implements Verifier: the schedule for empty sign bytes. VerifyBeforeTx
// records GasForSignBytes, which adds the sign bytes.
func (mlDsa65Verifier) Gas(Authenticator, []byte) uint64 { return mlDsa65Gas(0) }

// GasForSignBytes implements SignBytesGasVerifier.
func (mlDsa65Verifier) GasForSignBytes(_ Authenticator, _, signBytes []byte) uint64 {
	return mlDsa65Gas(len(signBytes))
}

// mlDsa65Gas is pqverify's ML-DSA-65 schedule (base plus one unit per byte of
// public key, signature and message) for a full-size key and signature. It
// equals pqverify.Gas(pqverify.MLDSA65, 1952, 3309, msgLen, 0) wherever that
// accepts msgLen; sign bytes are bounded by the transaction size, not by the
// query's message limit, so larger messages keep the same per-byte rate.
func mlDsa65Gas(msgLen int) uint64 {
	return pqverify.MLDSA65BaseGas +
		pqverify.PerByteGas*(uint64(pqverify.MLDSA65PublicKeySize)+uint64(pqverify.MLDSA65SignatureSize)+uint64(msgLen))
}

// verifyMLDSA65 reports whether sig is a valid pure ML-DSA-65 signature of msg
// under pk with context ctx. It applies pqverify's rules for ML-DSA-65 (exact
// key and signature lengths checked before parsing, context of at most 255
// bytes, no pre-hash variant) and never panics. Unlike the VerifyPQSignature
// query it puts no limit on the message, which here is a transaction's sign
// bytes.
func verifyMLDSA65(pk, msg, sig, ctx []byte) bool {
	if len(sig) != pqverify.MLDSA65SignatureSize || len(ctx) > pqverify.MaxContextSize {
		return false
	}
	var key mldsa65.PublicKey
	// UnmarshalBinary rejects any key that is not exactly 1,952 bytes before
	// decoding it.
	if err := key.UnmarshalBinary(pk); err != nil {
		return false
	}
	return mldsa65.Verify(&key, msg, ctx, sig)
}
