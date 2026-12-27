package authenticator

import (
	"crypto/sha256"
	"encoding/base64"
	"errors"

	"github.com/decred/dcrd/dcrec/secp256k1/v4"
	secpecdsa "github.com/decred/dcrd/dcrec/secp256k1/v4/ecdsa"
	"golang.org/x/crypto/ripemd160" //nolint:staticcheck,gosec // the account contract derives the ADR-036 signer with RIPEMD-160

	"github.com/cosmos/cosmos-sdk/types/bech32"

	"github.com/burnt-labs/xion/x/abstractaccount/types"
)

// adr036SignerPrefix is the bech32 prefix the account contract uses for the
// ADR-036 signer address. It is a constant in the contract, not the chain's
// configured prefix.
const adr036SignerPrefix = "xion"

// GasSecp256K1 is the native gas of verifying a Secp256K1 credential. It
// covers the worst case: the direct check fails and the ADR-036 document is
// built and checked (BenchmarkVerifySecp256K1ADR036).
const GasSecp256K1 uint64 = 2000

func init() {
	RegisterVerifier(types.AuthenticatorSecp256K1, func(Deps) (Verifier, bool) { return secp256k1Verifier{}, true })
}

// secp256k1Verifier mirrors the contract's Secp256K1 authenticator: an ECDSA
// signature over sha256(sign bytes) or, when that does not verify, over the
// sha256 of the ADR-036 sign-arbitrary document that wraps the sign bytes.
type secp256k1Verifier struct{}

func (secp256k1Verifier) Kind() types.AuthenticatorKind { return types.AuthenticatorSecp256K1 }

func (secp256k1Verifier) Gas(Authenticator, []byte) uint64 { return GasSecp256K1 }

func (secp256k1Verifier) Verify(in Input, a Authenticator, sig []byte) (Outcome, Reason) {
	pub, err := parseSecp256k1PubKey(a.PubKey)
	if err != nil {
		return OutcomeReject, ReasonBadPubKey
	}
	signature, err := parseSecp256k1Signature(sig)
	if err != nil {
		return OutcomeReject, ReasonBadSignature
	}

	direct := sha256.Sum256(in.SignBytes)
	if signature.Verify(direct[:], pub) {
		return OutcomeAccept, ReasonOK
	}
	doc, err := adr036Document(in.SignBytes, a.PubKey)
	if err != nil {
		return OutcomeReject, ReasonBadPubKey
	}
	wrapped := sha256.Sum256(doc)
	if signature.Verify(wrapped[:], pub) {
		return OutcomeAccept, ReasonOK
	}
	return OutcomeReject, ReasonBadSignature
}

// parseSecp256k1PubKey accepts exactly the SEC1 encodings the chain's wasm VM
// accepts: 33-byte compressed (0x02, 0x03) and 65-byte uncompressed (0x04)
// points on the curve. Hybrid encodings (0x06, 0x07) are refused.
func parseSecp256k1PubKey(b []byte) (*secp256k1.PublicKey, error) {
	switch {
	case len(b) == secp256k1.PubKeyBytesLenCompressed && (b[0] == secp256k1.PubKeyFormatCompressedEven || b[0] == secp256k1.PubKeyFormatCompressedOdd):
	case len(b) == secp256k1.PubKeyBytesLenUncompressed && b[0] == secp256k1.PubKeyFormatUncompressed:
	default:
		return nil, errors.New("unsupported secp256k1 public key encoding")
	}
	return secp256k1.ParsePubKey(b)
}

// parseSecp256k1Signature reads a 64-byte r || s signature. r and s must be in
// [1, n-1]; a high s is normalized to n - s, as the wasm VM does.
func parseSecp256k1Signature(sig []byte) (*secpecdsa.Signature, error) {
	if len(sig) != 64 {
		return nil, errors.New("secp256k1 signature must be 64 bytes")
	}
	var r, s secp256k1.ModNScalar
	if overflow := r.SetByteSlice(sig[:32]); overflow || r.IsZero() {
		return nil, errors.New("secp256k1 signature r out of range")
	}
	if overflow := s.SetByteSlice(sig[32:]); overflow || s.IsZero() {
		return nil, errors.New("secp256k1 signature s out of range")
	}
	if s.IsOverHalfOrder() {
		s.Negate()
	}
	return secpecdsa.NewSignature(&r, &s), nil
}

// adr036Document is the ADR-036 sign-arbitrary document the contract builds
// around the sign bytes, byte for byte. The signer is the bech32 address of
// ripemd160(sha256(stored public key bytes)).
func adr036Document(signBytes, pubKey []byte) ([]byte, error) {
	sum := sha256.Sum256(pubKey)
	h := ripemd160.New() //nolint:gosec // see import
	h.Write(sum[:])
	signer, err := bech32.ConvertAndEncode(adr036SignerPrefix, h.Sum(nil))
	if err != nil {
		return nil, err
	}
	data := base64.StdEncoding.EncodeToString(signBytes)
	doc := make([]byte, 0, 230+len(data)+len(signer))
	doc = append(doc, `{"account_number":"0","chain_id":"","fee":{"amount":[],"gas":"0"},"memo":"","msgs":[{"type":"sign/MsgSignData","value":{"data":"`...)
	doc = append(doc, data...)
	doc = append(doc, `","signer":"`...)
	doc = append(doc, signer...)
	doc = append(doc, `"}}],"sequence":"0"}`...)
	return doc, nil
}
