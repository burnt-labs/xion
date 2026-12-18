package types

// WebAuthn verification gas. A verification parses the assertion and the
// stored credential and checks one signature with the credential's key
// (ES256, ES256K, EdDSA or RS256 up to MaxWebAuthnRSAKeyBits). The base covers
// the most expensive of those, priced against the SDK's 1,000 gas for a
// secp256k1 signature check (BenchmarkWebAuthnVerify against
// BenchmarkSDKSecp256k1Verify: an RS256 check with a 4,096-bit key takes about
// 4.2 times as long, rounded up to the next 500 gas). Each request byte pays
// for parsing, several times its measured cost. Lengths count up to
// MaxWebAuthDataSize, the most either input may carry.
const (
	WebAuthnVerifyBaseGas    uint64 = 4_500
	WebAuthnVerifyPerByteGas uint64 = 1
)

// WebAuthnVerifyGas is the charge for one verify query or native passkey verification.
func WebAuthnVerifyGas(dataLen, credentialLen int) uint64 {
	return WebAuthnVerifyBaseGas + WebAuthnVerifyPerByteGas*(cappedLen(dataLen)+cappedLen(credentialLen))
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
