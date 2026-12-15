package types

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"sort"

	"github.com/cloudflare/circl/sign/mldsa/mldsa65"
	"github.com/lestrrat-go/jwx/v2/jwk"

	errorsmod "cosmossdk.io/errors"
)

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

// CanonicalJWKS is a trusted issuer's key set in the one form every
// validator derives from the same keys, whatever member order, whitespace or
// extra members its JWKS server sent.
type CanonicalJWKS struct {
	// Keys are sorted by Kid; each Jwk is canonical JSON.
	Keys []TrackedKey
	// Bytes is the canonical set {"keys":[...]}.
	Bytes []byte
	// Hash is SHA-256 over Bytes.
	Hash [32]byte
}

// ParseTrackedJWKS reduces a fetched JWKS document to its canonical form.
//
// The document must be a JSON object with a "keys" array; other top-level
// members are ignored. A key whose "use" is present and not "sig" is skipped.
// Every other key must pass the same rules as an admin-written audience key
// (parseAudienceKeyMember): no HS*/none, kty/alg consistency, the RSA size
// cap, no private material, ML-DSA-65 AKP rules. A key without a kid gets its
// RFC 7638 SHA-256 thumbprint as kid. Any bad key, a duplicate kid, an empty
// result or more than maxKeys keys rejects the whole document.
func ParseTrackedJWKS(raw []byte, maxKeys uint32) (*CanonicalJWKS, error) {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		return nil, errorsmod.Wrapf(ErrInvalidJWK, "jwks is not a JSON object (%s)", err)
	}
	setRaw, ok := top["keys"]
	if !ok {
		return nil, errorsmod.Wrap(ErrInvalidJWK, `jwks has no "keys" member`)
	}
	var rawKeys []json.RawMessage
	if err := json.Unmarshal(setRaw, &rawKeys); err != nil {
		return nil, errorsmod.Wrapf(ErrInvalidJWK, `"keys" must be an array of JWKs (%s)`, err)
	}

	keys := make([]TrackedKey, 0, len(rawKeys))
	kids := make(map[string]struct{}, len(rawKeys))
	for i, rawKey := range rawKeys {
		var members map[string]json.RawMessage
		if err := json.Unmarshal(rawKey, &members); err != nil {
			return nil, errorsmod.Wrapf(ErrInvalidJWK, "key %d: invalid jwk format (%s)", i, err)
		}
		if rawUse, ok := members["use"]; ok {
			var use string
			if err := json.Unmarshal(rawUse, &use); err != nil || use != "sig" {
				continue
			}
		}
		key, err := parseAudienceKeyMember(rawKey, members)
		if err != nil {
			return nil, errorsmod.Wrapf(err, "key %d", i)
		}
		if key.Kid == "" {
			tp, err := KeyThumbprint(key)
			if err != nil {
				return nil, errorsmod.Wrapf(err, "key %d", i)
			}
			key.Kid = tp
		}
		if _, dup := kids[key.Kid]; dup {
			return nil, errorsmod.Wrapf(ErrInvalidJWK, "key %d: duplicate kid %q", i, key.Kid)
		}
		kids[key.Kid] = struct{}{}

		canonical, err := canonicalKeyJSON(key)
		if err != nil {
			return nil, errorsmod.Wrapf(err, "key %d", i)
		}
		if len(canonical) > MaxJWKKeySize {
			return nil, errorsmod.Wrapf(ErrInvalidJWK, "key %d: canonical size %d exceeds maximum %d bytes", i, len(canonical), MaxJWKKeySize)
		}
		keys = append(keys, TrackedKey{Kid: key.Kid, Jwk: string(canonical)})
	}

	if len(keys) == 0 {
		return nil, ErrEmptyJWKS
	}
	if maxKeys > MaxTrackedKeysHardCap {
		maxKeys = MaxTrackedKeysHardCap
	}
	if uint64(len(keys)) > uint64(maxKeys) {
		return nil, errorsmod.Wrapf(ErrInvalidJWK, "jwks has %d signing keys; the maximum is %d", len(keys), maxKeys)
	}

	sort.Slice(keys, func(i, j int) bool { return keys[i].Kid < keys[j].Kid })
	var buf bytes.Buffer
	buf.WriteString(`{"keys":[`)
	for i, key := range keys {
		if i > 0 {
			buf.WriteByte(',')
		}
		buf.WriteString(key.Jwk)
	}
	buf.WriteString(`]}`)

	set := &CanonicalJWKS{Keys: keys, Bytes: buf.Bytes()}
	set.Hash = sha256.Sum256(set.Bytes)
	return set, nil
}

// ParseCanonicalJWKS parses a key set that arrived over consensus. It accepts
// only bytes that are already canonical: ParseTrackedJWKS must reproduce them
// exactly.
func ParseCanonicalJWKS(canonical []byte, maxKeys uint32) (*CanonicalJWKS, error) {
	set, err := ParseTrackedJWKS(canonical, maxKeys)
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(set.Bytes, canonical) {
		return nil, errorsmod.Wrap(ErrInvalidJWK, "jwks is not in canonical form")
	}
	return set, nil
}

// ParseTrackedKey parses one committed key for verification. The key's own
// kid member must equal the stored kid.
func ParseTrackedKey(tk TrackedKey) (AudienceVerifyKey, error) {
	var members map[string]json.RawMessage
	if err := json.Unmarshal([]byte(tk.Jwk), &members); err != nil {
		return AudienceVerifyKey{}, errorsmod.Wrapf(ErrInvalidJWK, "tracked key %q: invalid jwk format (%s)", tk.Kid, err)
	}
	key, err := parseAudienceKeyMember([]byte(tk.Jwk), members)
	if err != nil {
		return AudienceVerifyKey{}, errorsmod.Wrapf(err, "tracked key %q", tk.Kid)
	}
	if key.Kid != tk.Kid {
		return AudienceVerifyKey{}, errorsmod.Wrapf(ErrInvalidJWK, "tracked key %q carries kid %q", tk.Kid, key.Kid)
	}
	return key, nil
}

// KeyThumbprint returns the RFC 7638 SHA-256 JWK thumbprint (base64url) of a
// parsed key. It ignores kid and every non-required member, so the same
// public key has the same thumbprint however it was written. For AKP keys it
// equals akpThumbprint, whose required members include alg.
func KeyThumbprint(key AudienceVerifyKey) (string, error) {
	members, err := requiredKeyMembers(key)
	if err != nil {
		return "", err
	}
	bz, err := json.Marshal(members)
	if err != nil {
		return "", errorsmod.Wrapf(ErrInvalidJWK, "thumbprint (%s)", err)
	}
	sum := sha256.Sum256(bz)
	return base64.RawURLEncoding.EncodeToString(sum[:]), nil
}

// canonicalKeyJSON returns the canonical JSON of a key: the RFC 7638 required
// members plus alg and kid, in lexicographic order with no whitespace.
func canonicalKeyJSON(key AudienceVerifyKey) ([]byte, error) {
	members, err := requiredKeyMembers(key)
	if err != nil {
		return nil, err
	}
	members["alg"] = key.Alg.String()
	members["kid"] = key.Kid
	// encoding/json writes map keys in sorted order without whitespace.
	bz, err := json.Marshal(members)
	if err != nil {
		return nil, errorsmod.Wrapf(ErrInvalidJWK, "canonical jwk (%s)", err)
	}
	return bz, nil
}

// requiredKeyMembers returns the RFC 7638 required members of a public key,
// encoded from the key itself rather than copied from its source JSON: RSA
// integers in minimal big-endian form, EC coordinates padded to the curve
// size (RFC 7518 section 6.2.1.2).
func requiredKeyMembers(key AudienceVerifyKey) (map[string]string, error) {
	b64 := base64.RawURLEncoding.EncodeToString

	if pk, ok := key.Key.(*mldsa65.PublicKey); ok {
		return map[string]string{"alg": AlgMLDSA65.String(), "kty": KeyTypeAKP, "pub": b64(pk.Bytes())}, nil
	}
	jk, ok := key.Key.(jwk.Key)
	if !ok {
		return nil, errorsmod.Wrapf(ErrInvalidJWK, "unsupported key type %T", key.Key)
	}
	var raw interface{}
	if err := jk.Raw(&raw); err != nil {
		return nil, errorsmod.Wrapf(ErrInvalidJWK, "unable to extract raw key: %s", err)
	}
	switch pk := raw.(type) {
	case *rsa.PublicKey:
		return map[string]string{
			"kty": "RSA",
			"n":   b64(pk.N.Bytes()),
			"e":   b64(big.NewInt(int64(pk.E)).Bytes()),
		}, nil
	case *ecdsa.PublicKey:
		ek, ok := jk.(jwk.ECDSAPublicKey)
		if !ok {
			return nil, errorsmod.Wrap(ErrInvalidJWK, "EC key is not a public key")
		}
		size := (pk.Curve.Params().BitSize + 7) / 8
		if pk.X == nil || pk.Y == nil || pk.X.Sign() < 0 || pk.Y.Sign() < 0 || pk.X.BitLen() > size*8 || pk.Y.BitLen() > size*8 {
			return nil, errorsmod.Wrap(ErrInvalidJWK, "EC key coordinates exceed the curve size")
		}
		return map[string]string{
			"kty": "EC",
			"crv": ek.Crv().String(),
			"x":   b64(pk.X.FillBytes(make([]byte, size))),
			"y":   b64(pk.Y.FillBytes(make([]byte, size))),
		}, nil
	case ed25519.PublicKey:
		return map[string]string{"kty": "OKP", "crv": "Ed25519", "x": b64(pk)}, nil
	default:
		return nil, errorsmod.Wrapf(ErrInvalidJWK, "unsupported public key type %T", raw)
	}
}
