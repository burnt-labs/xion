package types

import (
	"encoding/json"
	"math/big"

	"github.com/go-webauthn/webauthn/protocol/webauthncose"
	"github.com/go-webauthn/webauthn/webauthn"
)

// WebAuthn verification gas. A verification parses the assertion and the
// stored credential and checks one signature with the credential's key. It is
// priced against the SDK's 1,000 gas for a secp256k1 signature check
// (BenchmarkWebAuthnVerify against BenchmarkSDKSecp256k1Verify), rounded up to
// the next 500 gas. The base covers ES256, ES256K, EdDSA and RSA up to
// MaxWebAuthnRSAKeyBits with an exponent up to maxBaseRSAExponent, the most
// expensive of those: about 4.2 times the secp256k1 check. The other accepted
// keys pay a surcharge on top of the base. Each request byte pays for parsing,
// several times its measured cost. Lengths count up to MaxWebAuthDataSize, the
// most either input may carry.
const (
	WebAuthnVerifyBaseGas    uint64 = 4_500
	WebAuthnVerifyPerByteGas uint64 = 1

	// WebAuthnES384SurchargeGas brings the price of a P-384 check, up to about
	// 6.3 times the secp256k1 check, to 6,500 gas.
	WebAuthnES384SurchargeGas uint64 = 2_000
	// WebAuthnES512SurchargeGas brings the price of a P-521 check, up to about
	// 22 times the secp256k1 check, to 22,500 gas.
	WebAuthnES512SurchargeGas uint64 = 18_000
	// WebAuthnRSAExponentSurchargeGas brings the price of an RSA check with an
	// exponent over maxBaseRSAExponent, up to about 8.9 times the secp256k1
	// check for the largest exponent and modulus, to 9,000 gas.
	WebAuthnRSAExponentSurchargeGas uint64 = 4_500

	// maxBaseRSAExponent is the largest RSA public exponent the base covers.
	maxBaseRSAExponent = 65_537
)

// WebAuthnVerifyGas is the charge for one verify query or native passkey
// verification of dataLen bytes against the stored credential JSON. A
// registration has no stored credential and passes nil.
func WebAuthnVerifyGas(dataLen int, credential []byte) uint64 {
	return WebAuthnVerifyBaseGas +
		WebAuthnVerifyPerByteGas*(cappedLen(dataLen)+cappedLen(len(credential))) +
		credentialKeySurcharge(credential)
}

// credentialKeySurcharge prices the credential's public key as verification
// reads it: the same JSON and COSE decoding, and the algorithm, not the curve
// field, selects the curve. A credential that verification refuses before the
// signature check (too large, or not decodable) has no surcharge.
func credentialKeySurcharge(credential []byte) uint64 {
	if len(credential) == 0 || len(credential) > MaxWebAuthDataSize {
		return 0
	}
	var cred webauthn.Credential
	if err := json.Unmarshal(credential, &cred); err != nil {
		return 0
	}
	parsed, err := webauthncose.ParsePublicKey(cred.PublicKey)
	if err != nil {
		return 0
	}
	switch key := parsed.(type) {
	case webauthncose.EC2PublicKeyData:
		switch webauthncose.COSEAlgorithmIdentifier(key.Algorithm) {
		case webauthncose.AlgES384:
			return WebAuthnES384SurchargeGas
		case webauthncose.AlgES512:
			return WebAuthnES512SurchargeGas
		}
	case webauthncose.RSAPublicKeyData:
		if new(big.Int).SetBytes(key.Exponent).Cmp(big.NewInt(maxBaseRSAExponent)) > 0 {
			return WebAuthnRSAExponentSurchargeGas
		}
	}
	return 0
}

func cappedLen(n int) uint64 {
	switch {
	case n <= 0:
		return 0
	case n > MaxWebAuthDataSize:
		return MaxWebAuthDataSize
	default:
		return uint64(n)
	}
}
