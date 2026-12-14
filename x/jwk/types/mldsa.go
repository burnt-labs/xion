package types

import (
	"errors"
	"fmt"

	"github.com/cloudflare/circl/sign/mldsa/mldsa65"
	"github.com/lestrrat-go/jwx/v2/jwa"
	"github.com/lestrrat-go/jwx/v2/jws"
)

const (
	// AlgMLDSA65 is the JOSE algorithm name for ML-DSA-65 (FIPS 204),
	// pure mode with an empty context string.
	AlgMLDSA65 = jwa.SignatureAlgorithm("ML-DSA-65")

	// KeyTypeAKP is the JOSE key type for algorithm key pairs (ML-DSA keys).
	KeyTypeAKP = "AKP"

	// MLDSA65PublicKeySize is the size in bytes of an encoded ML-DSA-65 public key.
	MLDSA65PublicKeySize = mldsa65.PublicKeySize // 1952

	// MLDSA65SignatureSize is the size in bytes of an ML-DSA-65 signature.
	MLDSA65SignatureSize = mldsa65.SignatureSize // 3309
)

// Registering the verifier makes jwx verify "ML-DSA-65" signatures, and also
// makes jwa.SignatureAlgorithm.Accept accept the name. Non-AKP keys that claim
// it are rejected by validateJWKKeyTypeAlgConsistency.
func init() {
	jws.RegisterVerifier(AlgMLDSA65, jws.VerifierFactoryFn(func() (jws.Verifier, error) {
		return mldsa65Verifier{}, nil
	}))
}

// mldsa65Verifier verifies pure ML-DSA-65 signatures with an empty context.
type mldsa65Verifier struct{}

func (mldsa65Verifier) Verify(payload, signature []byte, key interface{}) error {
	pk, ok := key.(*mldsa65.PublicKey)
	if !ok || pk == nil {
		return fmt.Errorf("ML-DSA-65 verification requires *mldsa65.PublicKey, got %T", key)
	}
	if len(signature) != MLDSA65SignatureSize {
		return fmt.Errorf("ML-DSA-65 signature must be %d bytes, got %d", MLDSA65SignatureSize, len(signature))
	}
	if !mldsa65.Verify(pk, payload, nil, signature) {
		return errors.New("ML-DSA-65 signature verification failed")
	}
	return nil
}
