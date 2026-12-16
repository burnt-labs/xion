package authenticator

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/decred/dcrd/dcrec/secp256k1/v4"
	"github.com/go-webauthn/webauthn/webauthn"

	"github.com/burnt-labs/xion/x/abstractaccount/types"
)

// refKeyDomain separates authenticator reference keys from every other digest.
const refKeyDomain = "xion.aa.authref.v1"

// RefKeySize is the length of a RefKey.
const RefKeySize = sha256.Size

// RefKey identifies an authenticator independently of how an account stored
// it: sha256(domain ‖ 0x00 ‖ kind ‖ 0x00 ‖ canonical identifier). Two stored
// values that authenticate the same key or identity have the same RefKey.
func RefKey(a Authenticator) [RefKeySize]byte {
	return refKey(a.Kind, CanonicalIdentifier(a))
}

func refKey(kind types.AuthenticatorKind, canonical []byte) [RefKeySize]byte {
	h := sha256.New()
	h.Write([]byte(refKeyDomain))
	h.Write([]byte{0x00})
	h.Write([]byte(kind))
	h.Write([]byte{0x00})
	h.Write(canonical)
	var out [RefKeySize]byte
	copy(out[:], h.Sum(nil))
	return out
}

// CanonicalIdentifier returns the bytes an authenticator is indexed under.
// Encodings of one key that the account contract treats as the same key map
// to the same bytes; anything that does not parse is identified by its stored
// form.
func CanonicalIdentifier(a Authenticator) []byte {
	switch a.Kind {
	case types.AuthenticatorSecp256K1:
		return compressSecp256k1(a.PubKey)
	case types.AuthenticatorSecp256R1:
		return compressP256(a.PubKey)
	case types.AuthenticatorEthWallet:
		return refKeyEthAddress(a.Address)
	case types.AuthenticatorJwt:
		// be32(len(aud)) ‖ aud ‖ sub: the length prefix fixes where aud
		// ends whatever bytes aud and sub contain.
		out := make([]byte, 0, 4+len(a.Aud)+len(a.Sub))
		out = binary.BigEndian.AppendUint32(out, uint32(len(a.Aud))) //nolint:gosec // a JSON string field of a stored value, far below 4 GiB
		out = append(out, a.Aud...)
		return append(out, a.Sub...)
	case types.AuthenticatorPasskey:
		if id, ok := passkeyCredentialID(a.Passkey); ok {
			return id
		}
		return bytes.Clone(a.Passkey)
	case types.AuthenticatorZKEmail:
		return bytes.Clone(a.Inner)
	default:
		// Ed25519, MlDsa65: the stored key bytes.
		return bytes.Clone(a.PubKey)
	}
}

// compressSecp256k1 returns the 33-byte compressed SEC1 form of a 33-byte
// compressed or 65-byte uncompressed key, or the stored bytes otherwise.
func compressSecp256k1(pub []byte) []byte {
	if (len(pub) == secp256k1.PubKeyBytesLenUncompressed && pub[0] == secp256k1.PubKeyFormatUncompressed) ||
		len(pub) == secp256k1.PubKeyBytesLenCompressed {
		if key, err := secp256k1.ParsePubKey(pub); err == nil {
			return key.SerializeCompressed()
		}
	}
	return bytes.Clone(pub)
}

// compressP256 returns the 33-byte compressed SEC1 form of a valid P-256
// point given compressed or uncompressed, or the stored bytes otherwise.
func compressP256(pub []byte) []byte {
	const coordinateSize = 32
	switch len(pub) {
	case 1 + coordinateSize:
		if x, _ := elliptic.UnmarshalCompressed(elliptic.P256(), pub); x != nil {
			return bytes.Clone(pub)
		}
	case 1 + 2*coordinateSize:
		if _, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), pub); err == nil {
			out := make([]byte, 0, 1+coordinateSize)
			out = append(out, 0x02|pub[len(pub)-1]&1)
			return append(out, pub[1:1+coordinateSize]...)
		}
	}
	return bytes.Clone(pub)
}

// refKeyEthAddress returns the 20 address bytes of a hex address with an
// optional 0x prefix in any case, or the stored string's bytes otherwise.
func refKeyEthAddress(address string) []byte {
	const addressSize = 20
	bz, err := hex.DecodeString(strings.TrimPrefix(strings.ToLower(address), "0x"))
	if err != nil || len(bz) != addressSize {
		return []byte(address)
	}
	return bz
}

// passkeyCredentialID reads the credential ID out of a stored go-webauthn
// Credential JSON.
func passkeyCredentialID(credential []byte) ([]byte, bool) {
	var c webauthn.Credential
	if err := json.Unmarshal(credential, &c); err != nil || len(c.ID) == 0 {
		return nil, false
	}
	return c.ID, true
}

// ErrLookup reports an authenticator lookup request that cannot be resolved
// to a RefKey.
var ErrLookup = errors.New("invalid authenticator lookup")

// LookupRefKey resolves a lookup request to a RefKey. The request is either an
// authenticator exactly as the account contract stores it, or the lookup form
// {"Passkey":{"credential_id":"<base64url>"}}.
func LookupRefKey(raw []byte) ([RefKeySize]byte, error) {
	if id, ok, err := passkeyLookupID(raw); ok {
		if err != nil {
			return [RefKeySize]byte{}, err
		}
		return refKey(types.AuthenticatorPasskey, id), nil
	}
	a, err := Parse(raw)
	if err != nil {
		return [RefKeySize]byte{}, fmt.Errorf("%w: %s", ErrLookup, err)
	}
	return RefKey(a), nil
}

// passkeyLookupID recognises the passkey lookup form. ok reports whether raw
// is that form; err reports a malformed credential ID in it.
func passkeyLookupID(raw []byte) (id []byte, ok bool, err error) {
	var outer map[string]json.RawMessage
	if json.Unmarshal(raw, &outer) != nil || len(outer) != 1 {
		return nil, false, nil
	}
	inner, found := outer[string(types.AuthenticatorPasskey)]
	if !found {
		return nil, false, nil
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(inner, &fields) != nil {
		return nil, false, nil
	}
	encoded, found := fields["credential_id"]
	if !found {
		return nil, false, nil
	}
	if len(fields) != 1 {
		return nil, true, fmt.Errorf("%w: the passkey lookup form has only credential_id", ErrLookup)
	}
	var s string
	if err := json.Unmarshal(encoded, &s); err != nil {
		return nil, true, fmt.Errorf("%w: credential_id is not a string", ErrLookup)
	}
	id, err = base64.RawURLEncoding.Strict().DecodeString(strings.TrimRight(s, "="))
	if err != nil || len(id) == 0 {
		return nil, true, fmt.Errorf("%w: credential_id is not base64url", ErrLookup)
	}
	return id, true, nil
}
