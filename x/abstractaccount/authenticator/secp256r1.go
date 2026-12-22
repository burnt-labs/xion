package authenticator

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"errors"
	"math/big"

	"github.com/burnt-labs/xion/x/abstractaccount/types"
)

// GasSecp256R1 is the native gas of verifying a Secp256R1 credential: the
// SDK's secp256r1 price, which the benchmarked cost matches
// (BenchmarkVerifySecp256R1).
const GasSecp256R1 uint64 = 500

func init() {
	RegisterVerifier(types.AuthenticatorSecp256R1, func(Deps) (Verifier, bool) { return secp256r1Verifier{}, true })
}

// secp256r1Verifier mirrors the contract's Secp256R1 authenticator. The
// contract hands sha256(sign bytes) to a verifier that hashes its message
// again, so the ECDSA digest is sha256(sha256(sign bytes)). A high s is
// accepted.
type secp256r1Verifier struct{}

func (secp256r1Verifier) Kind() types.AuthenticatorKind { return types.AuthenticatorSecp256R1 }

func (secp256r1Verifier) Gas(Authenticator, []byte) uint64 { return GasSecp256R1 }

func (secp256r1Verifier) Verify(in Input, a Authenticator, sig []byte) (Outcome, Reason) {
	pub, err := parseP256PubKey(a.PubKey)
	if err != nil {
		return OutcomeReject, ReasonBadPubKey
	}
	if len(sig) != 64 {
		return OutcomeReject, ReasonSignatureLength
	}
	n := elliptic.P256().Params().N
	r := new(big.Int).SetBytes(sig[:32])
	s := new(big.Int).SetBytes(sig[32:])
	if r.Sign() == 0 || s.Sign() == 0 || r.Cmp(n) >= 0 || s.Cmp(n) >= 0 {
		return OutcomeReject, ReasonBadSignature
	}
	first := sha256.Sum256(in.SignBytes)
	digest := sha256.Sum256(first[:])
	if !ecdsa.Verify(pub, digest[:], r, s) {
		return OutcomeReject, ReasonBadSignature
	}
	return OutcomeAccept, ReasonOK
}

// P-256 SEC1 encoding tags.
const (
	p256TagCompressedEven = 0x02
	p256TagCompressedOdd  = 0x03
	p256TagUncompressed   = 0x04
	p256TagCompact        = 0x05
)

// parseP256PubKey accepts the SEC1 encodings the contract's p256 crate
// accepts: compressed (0x02, 0x03), uncompressed (0x04) and compact (0x05,
// x only, with y the smaller of the two roots). The identity is refused.
func parseP256PubKey(b []byte) (*ecdsa.PublicKey, error) {
	curve := elliptic.P256()
	var uncompressed []byte
	switch {
	case len(b) == 33 && (b[0] == p256TagCompressedEven || b[0] == p256TagCompressedOdd || b[0] == p256TagCompact):
		tagged := append([]byte{p256TagCompressedEven}, b[1:]...)
		if b[0] == p256TagCompressedOdd {
			tagged[0] = p256TagCompressedOdd
		}
		x, y := elliptic.UnmarshalCompressed(curve, tagged)
		if x == nil {
			return nil, errors.New("secp256r1 public key is not on the curve")
		}
		if b[0] == p256TagCompact {
			// the root with the smaller value
			p := curve.Params().P
			if negY := new(big.Int).Sub(p, y); negY.Cmp(y) < 0 {
				y = negY
			}
		}
		uncompressed = make([]byte, 65)
		uncompressed[0] = p256TagUncompressed
		x.FillBytes(uncompressed[1:33])
		y.FillBytes(uncompressed[33:])
	case len(b) == 65 && b[0] == p256TagUncompressed:
		uncompressed = b
	default:
		return nil, errors.New("unsupported secp256r1 public key encoding")
	}
	return ecdsa.ParseUncompressedPublicKey(curve, uncompressed)
}
