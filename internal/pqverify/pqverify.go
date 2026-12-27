// Package pqverify verifies post-quantum signatures for on-chain queries.
//
// It supports ML-DSA-65 (FIPS 204), SLH-DSA-SHA2-128s and SLH-DSA-SHAKE-128s
// (FIPS 205) in pure mode only, with an optional context string of at most 255
// bytes. Pre-hash variants (HashML-DSA, HashSLH-DSA), external-mu and the
// internal interfaces are not exposed.
//
// It wraps github.com/cloudflare/circl, the same library and version that the
// chain's ML-DSA account and validator keys use (CometBFT crypto/mldsa65 and
// the SDK fork's crypto/keys/mldsa65). With an empty context, ML-DSA-65
// verification here is the same check those keys perform.
//
// VerifyMLDSA87 checks ML-DSA-87 (FIPS 204) signatures of transactions, for keys
// that accounts register in x/abstractaccount. It is a separate function: the
// contract-callable query does not offer ML-DSA-87.
//
// The package has no Cosmos SDK dependencies so that other modules can import
// it.
//
// Gas: callers charge Gas(...) before calling Verify, valid or not. The
// per-algorithm base follows one rule, anchored on the SDK's secp256k1
// signature verification price of 1,000 gas: base >= (worst-case measured
// verify time / measured secp256k1 verify time) x 1,000, rounded up to the
// next 500, with a floor of 1,000. On top of the base, every input byte
// (public key, signature, message and context) costs PerByteGas, so the charge
// grows with signature and message size. BenchmarkVerify and
// BenchmarkSecp256k1Anchor reproduce the measurements.
package pqverify

import (
	"errors"
	"fmt"

	"github.com/cloudflare/circl/sign/mldsa/mldsa65"
	"github.com/cloudflare/circl/sign/mldsa/mldsa87"
	"github.com/cloudflare/circl/sign/slhdsa"
)

// Algorithm identifies a supported signature scheme.
type Algorithm uint8

const (
	// AlgorithmUnspecified is not a valid algorithm.
	AlgorithmUnspecified Algorithm = 0
	// MLDSA65 is ML-DSA-65 (FIPS 204), pure mode.
	MLDSA65 Algorithm = 1
	// SLHDSASHA2128s is SLH-DSA-SHA2-128s (FIPS 205), pure mode.
	SLHDSASHA2128s Algorithm = 2
	// SLHDSASHAKE128s is SLH-DSA-SHAKE-128s (FIPS 205), pure mode.
	SLHDSASHAKE128s Algorithm = 3
)

// String returns the FIPS name of the algorithm.
func (a Algorithm) String() string {
	switch a {
	case MLDSA65:
		return "ML-DSA-65"
	case SLHDSASHA2128s:
		return "SLH-DSA-SHA2-128s"
	case SLHDSASHAKE128s:
		return "SLH-DSA-SHAKE-128s"
	default:
		return fmt.Sprintf("Algorithm(%d)", uint8(a))
	}
}

const (
	// MaxMessageSize is the largest message accepted, in bytes.
	MaxMessageSize = 16 * 1024
	// MaxContextSize is the largest context string accepted, in bytes (the
	// FIPS 204/205 limit).
	MaxContextSize = 255
	// MaxPublicKeySize is the largest public key accepted, in bytes. It sits
	// above every supported key size so that a wrong-length key reaches
	// Verify and returns false rather than a request error.
	MaxPublicKeySize = 2048
	// MaxSignatureSize is the largest signature accepted, in bytes. It sits
	// above every supported signature size for the same reason.
	MaxSignatureSize = 8192

	// PerByteGas is charged for every byte of public key, signature, message
	// and context.
	PerByteGas uint64 = 1
	// MLDSA65BaseGas is the fixed charge for one ML-DSA-65 verification.
	MLDSA65BaseGas uint64 = 1_000
	// SLHDSASHA2128sBaseGas is the fixed charge for one SLH-DSA-SHA2-128s
	// verification.
	SLHDSASHA2128sBaseGas uint64 = 2_500
	// SLHDSASHAKE128sBaseGas is the fixed charge for one SLH-DSA-SHAKE-128s
	// verification.
	SLHDSASHAKE128sBaseGas uint64 = 7_000

	// MLDSA65PublicKeySize is the encoded ML-DSA-65 public key size.
	MLDSA65PublicKeySize = 1952
	// MLDSA65SignatureSize is the encoded ML-DSA-65 signature size.
	MLDSA65SignatureSize = 3309
	// MLDSA87PublicKeySize is the encoded ML-DSA-87 public key size.
	MLDSA87PublicKeySize = 2592
	// MLDSA87SignatureSize is the encoded ML-DSA-87 signature size.
	MLDSA87SignatureSize = 4627
	// SLHDSASHA2128sPublicKeySize is the encoded SLH-DSA-SHA2-128s public key size.
	SLHDSASHA2128sPublicKeySize = 32
	// SLHDSASHA2128sSignatureSize is the encoded SLH-DSA-SHA2-128s signature size.
	SLHDSASHA2128sSignatureSize = 7856
	// SLHDSASHAKE128sPublicKeySize is the encoded SLH-DSA-SHAKE-128s public key size.
	SLHDSASHAKE128sPublicKeySize = 32
	// SLHDSASHAKE128sSignatureSize is the encoded SLH-DSA-SHAKE-128s signature size.
	SLHDSASHAKE128sSignatureSize = 7856
)

var (
	// ErrUnsupportedAlgorithm is returned for an unspecified or unknown algorithm.
	ErrUnsupportedAlgorithm = errors.New("pqverify: unsupported algorithm")
	// ErrInputTooLarge is returned when an input exceeds its size limit.
	ErrInputTooLarge = errors.New("pqverify: input exceeds size limit")
)

// CheckLimits returns ErrInputTooLarge, wrapped with the field name and sizes,
// if any length exceeds its limit.
func CheckLimits(publicKeyLen, signatureLen, messageLen, contextLen int) error {
	switch {
	case publicKeyLen > MaxPublicKeySize:
		return fmt.Errorf("%w: public key is %d bytes, maximum %d", ErrInputTooLarge, publicKeyLen, MaxPublicKeySize)
	case signatureLen > MaxSignatureSize:
		return fmt.Errorf("%w: signature is %d bytes, maximum %d", ErrInputTooLarge, signatureLen, MaxSignatureSize)
	case messageLen > MaxMessageSize:
		return fmt.Errorf("%w: message is %d bytes, maximum %d", ErrInputTooLarge, messageLen, MaxMessageSize)
	case contextLen > MaxContextSize:
		return fmt.Errorf("%w: context is %d bytes, maximum %d", ErrInputTooLarge, contextLen, MaxContextSize)
	}
	return nil
}

// baseGas returns the fixed charge for alg.
func baseGas(alg Algorithm) (uint64, bool) {
	switch alg {
	case MLDSA65:
		return MLDSA65BaseGas, true
	case SLHDSASHA2128s:
		return SLHDSASHA2128sBaseGas, true
	case SLHDSASHAKE128s:
		return SLHDSASHAKE128sBaseGas, true
	default:
		return 0, false
	}
}

// Gas returns the charge for verifying inputs of the given lengths with alg:
// the algorithm's base plus PerByteGas for every input byte. It returns
// ErrUnsupportedAlgorithm for an unknown algorithm, then ErrInputTooLarge if
// any length exceeds its limit, and an error for a negative length. Lengths
// are bounded by the limits, so the sum cannot overflow.
func Gas(alg Algorithm, publicKeyLen, signatureLen, messageLen, contextLen int) (uint64, error) {
	base, ok := baseGas(alg)
	if !ok {
		return 0, ErrUnsupportedAlgorithm
	}
	if err := CheckLimits(publicKeyLen, signatureLen, messageLen, contextLen); err != nil {
		return 0, err
	}
	if publicKeyLen < 0 || signatureLen < 0 || messageLen < 0 || contextLen < 0 {
		return 0, errors.New("pqverify: negative input length")
	}
	n := uint64(publicKeyLen) + uint64(signatureLen) + uint64(messageLen) + uint64(contextLen)
	return base + PerByteGas*n, nil
}

// Verify reports whether signature is a valid pure-mode signature of message
// under publicKey and context.
//
// It returns an error only for ErrUnsupportedAlgorithm or ErrInputTooLarge.
// Every cryptographic failure, including a public key or signature of the
// wrong length, returns (false, nil).
func Verify(alg Algorithm, publicKey, message, signature, context []byte) (bool, error) {
	if _, ok := baseGas(alg); !ok {
		return false, ErrUnsupportedAlgorithm
	}
	if err := CheckLimits(len(publicKey), len(signature), len(message), len(context)); err != nil {
		return false, err
	}
	switch alg {
	case MLDSA65:
		if len(publicKey) != MLDSA65PublicKeySize || len(signature) != MLDSA65SignatureSize {
			return false, nil
		}
		var pk mldsa65.PublicKey
		if err := pk.UnmarshalBinary(publicKey); err != nil {
			return false, nil
		}
		return mldsa65.Verify(&pk, message, context, signature), nil
	case SLHDSASHA2128s:
		if len(publicKey) != SLHDSASHA2128sPublicKeySize || len(signature) != SLHDSASHA2128sSignatureSize {
			return false, nil
		}
		return verifySLHDSA(slhdsa.SHA2_128s, publicKey, message, signature, context), nil
	case SLHDSASHAKE128s:
		if len(publicKey) != SLHDSASHAKE128sPublicKeySize || len(signature) != SLHDSASHAKE128sSignatureSize {
			return false, nil
		}
		return verifySLHDSA(slhdsa.SHAKE_128s, publicKey, message, signature, context), nil
	default:
		return false, ErrUnsupportedAlgorithm
	}
}

// verifySLHDSA verifies a pure-mode SLH-DSA signature for one parameter set.
// The caller checks the key and signature lengths first.
func verifySLHDSA(id slhdsa.ID, publicKey, message, signature, context []byte) bool {
	pk := slhdsa.PublicKey{ID: id}
	if err := pk.UnmarshalBinary(publicKey); err != nil {
		return false
	}
	return slhdsa.Verify(&pk, slhdsa.NewMessage(message), signature, context)
}

// VerifyMLDSA87 reports whether signature is a valid pure-mode ML-DSA-87
// signature of message under publicKey and context. The key, signature and
// context lengths are checked before anything is parsed. The message has no
// size limit here: callers pass a transaction's sign bytes, which the
// transaction size bounds.
func VerifyMLDSA87(publicKey, message, signature, context []byte) bool {
	if len(publicKey) != MLDSA87PublicKeySize || len(signature) != MLDSA87SignatureSize || len(context) > MaxContextSize {
		return false
	}
	var pk mldsa87.PublicKey
	if err := pk.UnmarshalBinary(publicKey); err != nil {
		return false
	}
	return mldsa87.Verify(&pk, message, context, signature)
}
