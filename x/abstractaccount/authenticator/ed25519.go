package authenticator

import (
	"crypto/ed25519"
	"crypto/sha256"

	"github.com/hdevalence/ed25519consensus"

	"github.com/burnt-labs/xion/x/abstractaccount/types"
)

// GasEd25519 is the native gas of verifying an Ed25519 credential: the SDK's
// ed25519 price, which is above the benchmarked cost (BenchmarkVerifyEd25519).
const GasEd25519 uint64 = 590

func init() {
	RegisterVerifier(types.AuthenticatorEd25519, func(Deps) (Verifier, bool) { return ed25519Verifier{}, true })
}

// ed25519Verifier mirrors the contract's Ed25519 authenticator: a signature
// over sha256(sign bytes), verified under the ZIP-215 rules the chain's wasm
// VM applies.
type ed25519Verifier struct{}

func (ed25519Verifier) Kind() types.AuthenticatorKind { return types.AuthenticatorEd25519 }

func (ed25519Verifier) Gas(Authenticator, []byte) uint64 { return GasEd25519 }

func (ed25519Verifier) Verify(in Input, a Authenticator, sig []byte) (Outcome, Reason) {
	if len(a.PubKey) != ed25519.PublicKeySize {
		return OutcomeReject, ReasonBadPubKey
	}
	if len(sig) != ed25519.SignatureSize {
		return OutcomeReject, ReasonSignatureLength
	}
	digest := sha256.Sum256(in.SignBytes)
	if !ed25519consensus.Verify(ed25519.PublicKey(a.PubKey), digest[:], sig) {
		return OutcomeReject, ReasonBadSignature
	}
	return OutcomeAccept, ReasonOK
}
