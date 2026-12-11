package types

const (
	// TrustedIssuerKeyPrefix is the store prefix for TrustedIssuer records.
	TrustedIssuerKeyPrefix = "TrustedIssuer/value/"
	// TrackedJWKSKeyPrefix is the store prefix for TrackedJWKS records.
	TrackedJWKSKeyPrefix = "TrackedJWKS/value/"
	// ValidatorObservationKeyPrefix is the store prefix for ValidatorObservation records.
	ValidatorObservationKeyPrefix = "ValidatorObservation/value/"
)

// TrustedIssuerKey returns the key of a TrustedIssuer under TrustedIssuerKeyPrefix.
func TrustedIssuerKey(id string) []byte {
	return issuerIDKey(id)
}

// TrackedJWKSKey returns the key of a TrackedJWKS under TrackedJWKSKeyPrefix.
func TrackedJWKSKey(id string) []byte {
	return issuerIDKey(id)
}

// ValidatorObservationIssuerPrefix returns the prefix, under
// ValidatorObservationKeyPrefix, of every observation for an issuer.
func ValidatorObservationIssuerPrefix(id string) []byte {
	return issuerIDKey(id)
}

// ValidatorObservationKey returns the key of one validator's observation for an
// issuer under ValidatorObservationKeyPrefix.
func ValidatorObservationKey(id string, consAddr []byte) []byte {
	return append(issuerIDKey(id), consAddr...)
}

// issuerIDKey is id + "/". Issuer ids never contain "/", so an issuer's key is
// never a prefix of another issuer's key.
func issuerIDKey(id string) []byte {
	key := make([]byte, 0, len(id)+1)
	key = append(key, id...)
	return append(key, '/')
}
