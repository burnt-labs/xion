package types

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"sort"

	"github.com/cloudflare/circl/sign/mldsa/mldsa65"
	"github.com/lestrrat-go/jwx/v2/jwa"
	"github.com/lestrrat-go/jwx/v2/jwk"

	errorsmod "cosmossdk.io/errors"
)

// MaxJWKSetKeys is the maximum number of keys an audience key set may hold.
// Two is enough to overlap an outgoing and an incoming signing key.
const MaxJWKSetKeys = 2

// AudienceVerifyKey is one verification key of an audience.
type AudienceVerifyKey struct {
	// Kid is the key id. It is empty only for a legacy single JWK or a
	// non-AKP set member that has no kid.
	Kid string
	// Alg is the signature algorithm, taken from the key, never from a token.
	Alg jwa.SignatureAlgorithm
	// Key is a jwk.Key (RSA/EC/OKP) or a *mldsa65.PublicKey (AKP).
	Key interface{}
}

// AudienceKeys is the parsed form of Audience.Key.
type AudienceKeys struct {
	// Legacy is true when the stored key is a single non-AKP JWK. Such keys
	// are verified exactly as before AKP keys and key sets existed.
	Legacy bool
	// Keys has one entry for a legacy or single AKP key, and
	// 1..MaxJWKSetKeys entries for a key set.
	Keys []AudienceVerifyKey
}

// akpAllowedMembers lists the members an AKP JWK may carry on chain.
var akpAllowedMembers = map[string]struct{}{
	"kty": {}, "alg": {}, "pub": {}, "kid": {}, "use": {}, "key_ops": {},
}

// IsLegacyAudienceKey reports whether raw takes the legacy single-JWK path:
// anything that is not a JSON object with a "keys" member (a key set) or with
// "kty":"AKP". Legacy keys are parsed and verified by the pre-existing code,
// unchanged.
func IsLegacyAudienceKey(raw string) bool {
	var members map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &members); err != nil {
		return true
	}
	if _, ok := members["keys"]; ok {
		return false
	}
	var kty string
	if err := json.Unmarshal(members["kty"], &kty); err == nil && kty == KeyTypeAKP {
		return false
	}
	return true
}

// ValidateAudienceKey checks the size of raw and then parses it with
// ParseAudienceKeys.
func ValidateAudienceKey(raw string) error {
	if len(raw) > MaxJWKKeySize {
		return errorsmod.Wrapf(ErrInvalidJWK, "key size %d exceeds maximum %d bytes", len(raw), MaxJWKKeySize)
	}
	_, err := ParseAudienceKeys(raw)
	return err
}

// ParseAudienceKeys parses an audience key: a single JWK (RSA, EC, OKP or
// AKP), or a JWK Set {"keys":[...]} of 1..MaxJWKSetKeys keys. Every error
// wraps ErrInvalidJWK.
func ParseAudienceKeys(raw string) (*AudienceKeys, error) {
	var members map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &members); err != nil {
		return nil, errorsmod.Wrapf(ErrInvalidJWK, "invalid jwk format (%s)", err)
	}

	setRaw, isSet := members["keys"]
	if !isSet {
		key, err := parseAudienceKeyMember([]byte(raw), members)
		if err != nil {
			return nil, err
		}
		if key.Alg != AlgMLDSA65 {
			return &AudienceKeys{Legacy: true, Keys: []AudienceVerifyKey{key}}, nil
		}
		if key.Kid == "" {
			key.Kid = akpThumbprint(key.Key.(*mldsa65.PublicKey))
		}
		return &AudienceKeys{Keys: []AudienceVerifyKey{key}}, nil
	}

	if len(members) != 1 {
		return nil, errorsmod.Wrap(ErrInvalidJWK, `a JWK Set must have only the "keys" member`)
	}
	var rawKeys []json.RawMessage
	if err := json.Unmarshal(setRaw, &rawKeys); err != nil {
		return nil, errorsmod.Wrapf(ErrInvalidJWK, `"keys" must be an array of JWKs (%s)`, err)
	}
	if len(rawKeys) == 0 {
		return nil, errorsmod.Wrap(ErrInvalidJWK, "a JWK Set must hold at least one key")
	}
	if len(rawKeys) > MaxJWKSetKeys {
		return nil, errorsmod.Wrapf(ErrInvalidJWK, "a JWK Set may hold at most %d keys, got %d", MaxJWKSetKeys, len(rawKeys))
	}

	keys := make([]AudienceVerifyKey, 0, len(rawKeys))
	kids := make(map[string]struct{}, len(rawKeys))
	for i, rawKey := range rawKeys {
		var memberFields map[string]json.RawMessage
		if err := json.Unmarshal(rawKey, &memberFields); err != nil {
			return nil, errorsmod.Wrapf(ErrInvalidJWK, "key %d: invalid jwk format (%s)", i, err)
		}
		key, err := parseAudienceKeyMember(rawKey, memberFields)
		if err != nil {
			return nil, errorsmod.Wrapf(err, "key %d", i)
		}
		if key.Alg == AlgMLDSA65 && key.Kid == "" {
			return nil, errorsmod.Wrapf(ErrInvalidJWK, "key %d: an AKP key in a JWK Set must have a kid", i)
		}
		if key.Kid != "" {
			if _, dup := kids[key.Kid]; dup {
				return nil, errorsmod.Wrapf(ErrInvalidJWK, "key %d: duplicate kid %q", i, key.Kid)
			}
			kids[key.Kid] = struct{}{}
		}
		for j, other := range keys {
			if other.Alg == key.Alg && (other.Kid == "" || key.Kid == "") {
				return nil, errorsmod.Wrapf(ErrInvalidJWK, "keys %d and %d share algorithm %s and are ambiguous without distinct kids", j, i, key.Alg)
			}
		}
		keys = append(keys, key)
	}
	return &AudienceKeys{Keys: keys}, nil
}

// parseAudienceKeyMember parses one JWK. members is raw decoded as a JSON object.
func parseAudienceKeyMember(raw []byte, members map[string]json.RawMessage) (AudienceVerifyKey, error) {
	var kty string
	if err := json.Unmarshal(members["kty"], &kty); err == nil && kty == KeyTypeAKP {
		return parseAKPKey(members)
	}
	return parseLegacyJWK(raw)
}

// parseLegacyJWK applies the rules MsgCreateAudience has always applied to a
// single RSA, EC or OKP JWK.
func parseLegacyJWK(raw []byte) (AudienceVerifyKey, error) {
	key, err := jwk.ParseKey(raw)
	if err != nil {
		return AudienceVerifyKey{}, errorsmod.Wrapf(ErrInvalidJWK, "invalid jwk format (%s)", err)
	}
	if err := ValidateJWKKeySize(key); err != nil {
		return AudienceVerifyKey{}, err
	}
	var sigAlg jwa.SignatureAlgorithm
	if err := sigAlg.Accept(key.Algorithm().String()); err != nil {
		return AudienceVerifyKey{}, errorsmod.Wrapf(ErrInvalidJWK, "invalid algorithm (%s)", err)
	}
	switch sigAlg {
	case jwa.HS256, jwa.HS384, jwa.HS512, jwa.NoSignature:
		return AudienceVerifyKey{}, errorsmod.Wrapf(ErrInvalidJWK, "invalid algorithm: %s", sigAlg.String())
	}
	if err := validateJWKKeyTypeAlgConsistency(key, sigAlg); err != nil {
		return AudienceVerifyKey{}, errorsmod.Wrapf(ErrInvalidJWK, "%s", err)
	}
	return AudienceVerifyKey{Kid: key.KeyID(), Alg: sigAlg, Key: key}, nil
}

// parseAKPKey parses an ML-DSA-65 public key in JOSE AKP form.
func parseAKPKey(members map[string]json.RawMessage) (AudienceVerifyKey, error) {
	if _, ok := members["priv"]; ok {
		return AudienceVerifyKey{}, errorsmod.Wrap(ErrInvalidJWK, "AKP private keys must not be stored on-chain; provide a public key")
	}
	names := make([]string, 0, len(members))
	for name := range members {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if _, ok := akpAllowedMembers[name]; !ok {
			return AudienceVerifyKey{}, errorsmod.Wrapf(ErrInvalidJWK, "AKP key member %q is not supported", name)
		}
	}

	var alg string
	if err := json.Unmarshal(members["alg"], &alg); err != nil || alg == "" {
		return AudienceVerifyKey{}, errorsmod.Wrap(ErrInvalidJWK, "AKP key must have a string alg")
	}
	if jwa.SignatureAlgorithm(alg) != AlgMLDSA65 {
		return AudienceVerifyKey{}, errorsmod.Wrapf(ErrInvalidJWK, "AKP key alg %q is not supported; only %s is", alg, AlgMLDSA65)
	}

	if rawUse, ok := members["use"]; ok {
		var use string
		if err := json.Unmarshal(rawUse, &use); err != nil || use != "sig" {
			return AudienceVerifyKey{}, errorsmod.Wrap(ErrInvalidJWK, `AKP key use must be "sig"`)
		}
	}
	if rawOps, ok := members["key_ops"]; ok {
		var ops []string
		if err := json.Unmarshal(rawOps, &ops); err != nil || len(ops) != 1 || ops[0] != "verify" {
			return AudienceVerifyKey{}, errorsmod.Wrap(ErrInvalidJWK, `AKP key key_ops must be ["verify"]`)
		}
	}

	var kid string
	if rawKid, ok := members["kid"]; ok {
		if err := json.Unmarshal(rawKid, &kid); err != nil || kid == "" {
			return AudienceVerifyKey{}, errorsmod.Wrap(ErrInvalidJWK, "AKP key kid must be a non-empty string")
		}
	}

	var pubStr string
	if err := json.Unmarshal(members["pub"], &pubStr); err != nil || pubStr == "" {
		return AudienceVerifyKey{}, errorsmod.Wrap(ErrInvalidJWK, "AKP key must have a string pub")
	}
	pubBytes, err := base64.RawURLEncoding.Strict().DecodeString(pubStr)
	if err != nil {
		return AudienceVerifyKey{}, errorsmod.Wrapf(ErrInvalidJWK, "AKP key pub must be unpadded base64url (%s)", err)
	}
	if len(pubBytes) != MLDSA65PublicKeySize {
		return AudienceVerifyKey{}, errorsmod.Wrapf(ErrInvalidJWK, "AKP key pub must be %d bytes, got %d", MLDSA65PublicKeySize, len(pubBytes))
	}
	pk := new(mldsa65.PublicKey)
	if err := pk.UnmarshalBinary(pubBytes); err != nil {
		return AudienceVerifyKey{}, errorsmod.Wrapf(ErrInvalidJWK, "AKP key pub is not an ML-DSA-65 public key (%s)", err)
	}
	// The encoding must round-trip, so one key has one on-chain form.
	if !bytes.Equal(pk.Bytes(), pubBytes) {
		return AudienceVerifyKey{}, errorsmod.Wrap(ErrInvalidJWK, "AKP key pub is not canonically encoded")
	}

	return AudienceVerifyKey{Kid: kid, Alg: AlgMLDSA65, Key: pk}, nil
}

// akpThumbprint is the JWK thumbprint of an ML-DSA-65 AKP key: base64url of
// SHA-256 over {"alg":...,"kty":"AKP","pub":...} with members in
// lexicographic order and no whitespace.
func akpThumbprint(pk *mldsa65.PublicKey) string {
	pub := base64.RawURLEncoding.EncodeToString(pk.Bytes())
	sum := sha256.Sum256([]byte(fmt.Sprintf(`{"alg":%q,"kty":%q,"pub":%q}`, AlgMLDSA65.String(), KeyTypeAKP, pub)))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}
