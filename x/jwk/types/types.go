package types

const (
	// Gas for JWT and JWS verification. Every verification path (ValidateJWT,
	// DecodeJWT and VerifyJWS, including the Stargate-whitelisted ValidateJWT
	// called by contracts) charges JWSVerifyBaseGas plus JWSVerifyPerByteGas
	// for each byte of the audience's stored key.

	// JWSVerifyBaseGas is the flat charge for one verification.
	JWSVerifyBaseGas uint64 = 50_000
	// JWSVerifyPerByteGas is charged per byte of the stored key.
	JWSVerifyPerByteGas uint64 = 10

	// MaxJWTSize is the largest compact JWT or JWS, in bytes, that x/jwk will
	// parse.
	MaxJWTSize = 16 * 1024
)
