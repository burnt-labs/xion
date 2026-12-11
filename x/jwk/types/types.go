package types

const (
	// Gas for JWT and JWS verification. Every verification path (ValidateJWT,
	// DecodeJWT and VerifyJWS, including the Stargate-whitelisted ValidateJWT
	// called by contracts) charges JWTVerifyBaseGas plus 1 gas per byte of the
	// token (counted up to MaxJWTSize) and 1 gas per byte of the audience's
	// stored key. A full RS256 or ML-DSA-65 verification takes less CPU than
	// the secp256k1 signature check the SDK prices at 1,000 gas.

	// JWTVerifyBaseGas is the flat charge for one verification, matching the
	// SDK's secp256k1 verify cost.
	JWTVerifyBaseGas uint64 = 1_000
	// JWTVerifyPerTokenByteGas is charged per byte of the compact token.
	JWTVerifyPerTokenByteGas uint64 = 1
	// JWTVerifyPerKeyByteGas is charged per byte of the stored audience key.
	JWTVerifyPerKeyByteGas uint64 = 1

	// MaxJWTSize is the largest compact JWT or JWS, in bytes, that x/jwk will
	// parse.
	MaxJWTSize = 16 * 1024
)
