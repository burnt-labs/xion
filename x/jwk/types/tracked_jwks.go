package types

const (
	// MaxTrustedIssuers caps the number of trusted issuers.
	MaxTrustedIssuers = 16
	// MaxTrackedKeysHardCap is the highest allowed max_keys_per_issuer.
	MaxTrackedKeysHardCap = 10
	// MaxVoteExtensionBytes caps a validator's JWKS vote extension.
	MaxVoteExtensionBytes = 64 * 1024
	// MaxTrustedIssuerURI caps the length of a trusted issuer's jwks_uri and iss.
	MaxTrustedIssuerURI = 512
)
