package types

import (
	"encoding/json"

	"github.com/cosmos/cosmos-sdk/crypto/keys/mldsa65"
	"github.com/cosmos/cosmos-sdk/crypto/keys/multisig"
	cryptotypes "github.com/cosmos/cosmos-sdk/crypto/types"

	jwktypes "github.com/burnt-labs/xion/x/jwk/types"
)

// AuthenticatorKind is the tag of an authenticator stored by the xion account
// contract. The contract stores each authenticator as externally tagged JSON,
// e.g. {"Secp256K1":{"pubkey":"..."}}.
type AuthenticatorKind string

const (
	AuthenticatorSecp256K1 AuthenticatorKind = "Secp256K1"
	AuthenticatorEd25519   AuthenticatorKind = "Ed25519"
	AuthenticatorEthWallet AuthenticatorKind = "EthWallet"
	AuthenticatorJwt       AuthenticatorKind = "Jwt"
	AuthenticatorSecp256R1 AuthenticatorKind = "Secp256R1"
	AuthenticatorPasskey   AuthenticatorKind = "Passkey"
	AuthenticatorZKEmail   AuthenticatorKind = "ZKEmail"
	AuthenticatorMlDsa65   AuthenticatorKind = "MlDsa65"
	AuthenticatorUnknown   AuthenticatorKind = ""
)

var knownAuthenticatorKinds = map[AuthenticatorKind]struct{}{
	AuthenticatorSecp256K1: {},
	AuthenticatorEd25519:   {},
	AuthenticatorEthWallet: {},
	AuthenticatorJwt:       {},
	AuthenticatorSecp256R1: {},
	AuthenticatorPasskey:   {},
	AuthenticatorZKEmail:   {},
	AuthenticatorMlDsa65:   {},
}

// ParseAuthenticatorKind reads the single top-level tag of the contract's
// externally tagged JSON. Anything else (not an object, zero or several keys,
// an unknown tag) is AuthenticatorUnknown.
func ParseAuthenticatorKind(raw []byte) AuthenticatorKind {
	var members map[string]json.RawMessage
	if err := json.Unmarshal(raw, &members); err != nil || len(members) != 1 {
		return AuthenticatorUnknown
	}
	for tag := range members {
		kind := AuthenticatorKind(tag)
		if _, ok := knownAuthenticatorKinds[kind]; ok {
			return kind
		}
	}
	return AuthenticatorUnknown
}

// JwtAudience returns the "aud" of a {"Jwt":{"aud":..,"sub":..}} value.
func JwtAudience(raw []byte) (string, bool) {
	var value struct {
		Jwt *struct {
			Aud string `json:"aud"`
		} `json:"Jwt"`
	}
	if ParseAuthenticatorKind(raw) != AuthenticatorJwt {
		return "", false
	}
	if err := json.Unmarshal(raw, &value); err != nil || value.Jwt == nil || value.Jwt.Aud == "" {
		return "", false
	}
	return value.Jwt.Aud, true
}

// SignatureClass says whether a signature rests on a post-quantum scheme.
type SignatureClass int

const (
	// SignatureClassical is the zero value, so anything unclassified fails
	// closed.
	SignatureClassical SignatureClass = iota
	SignaturePostQuantum
)

// maxMultisigDepth bounds the recursion over nested multisig keys.
const maxMultisigDepth = 8

// ClassifyPubKey classifies an account public key. An ML-DSA-65 key is
// post-quantum, and so is a legacy multisig whose every member is (nested
// multisigs included). Anything else, including nil and unknown key types, is
// classical.
func ClassifyPubKey(pk cryptotypes.PubKey) SignatureClass {
	return classifyPubKey(pk, 0)
}

func classifyPubKey(pk cryptotypes.PubKey, depth int) SignatureClass {
	switch key := pk.(type) {
	case *mldsa65.PubKey:
		if key != nil && len(key.Key) == mldsa65PubKeySize {
			return SignaturePostQuantum
		}
	case *multisig.LegacyAminoPubKey:
		if key == nil || depth >= maxMultisigDepth {
			return SignatureClassical
		}
		members := key.GetPubKeys()
		if len(members) == 0 {
			return SignatureClassical
		}
		for _, member := range members {
			if classifyPubKey(member, depth+1) != SignaturePostQuantum {
				return SignatureClassical
			}
		}
		return SignaturePostQuantum
	}
	return SignatureClassical
}

// mldsa65PubKeySize is the size of a packed ML-DSA-65 public key.
const mldsa65PubKeySize = jwktypes.MLDSA65PublicKeySize

// AudienceKeyIsPostQuantum reports whether every verification key of an
// x/jwk audience key is ML-DSA-65. A legacy single JWK (RSA, EC, OKP), a key
// that does not parse, and a key set holding any non-ML-DSA-65 key are all
// classical.
func AudienceKeyIsPostQuantum(rawKey string) bool {
	if jwktypes.IsLegacyAudienceKey(rawKey) {
		return false
	}
	keys, err := jwktypes.ParseAudienceKeys(rawKey)
	if err != nil || keys.Legacy || len(keys.Keys) == 0 {
		return false
	}
	for _, key := range keys.Keys {
		if key.Alg != jwktypes.AlgMLDSA65 {
			return false
		}
	}
	return true
}
