// Package authenticator verifies xion account contract credentials natively.
//
// It mirrors the account contract's before_tx handling: the credential
// envelope, the authenticator lookup, and each authenticator kind's
// verification. Behaviour that is compiled into a specific deployed code is
// selected through a Profile keyed by the code checksum.
package authenticator

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/burnt-labs/xion/x/abstractaccount/types"
)

// Authenticator is one decoded entry of an account contract's `authenticators` map.
type Authenticator struct {
	Kind     types.AuthenticatorKind
	Inner    json.RawMessage // the variant's inner object exactly as stored
	PubKey   []byte          // Secp256K1, Ed25519, Secp256R1, MlDsa65: base64-decoded "pubkey"
	Address  string          // EthWallet: "address" exactly as stored
	Aud, Sub string          // Jwt
	URL      string          // Passkey: "url"
	Passkey  []byte          // Passkey: base64-decoded "passkey" (go-webauthn Credential JSON)
}

// binaryEncoding decodes cosmwasm Binary fields: standard base64 with
// canonical padding and no trailing bits.
var binaryEncoding = base64.StdEncoding.Strict()

// Parse decodes a stored value. Base64 fields use base64.StdEncoding.Strict() (cosmwasm Binary).
// Unknown fields are ignored (serde default). ZKEmail values parse with Inner set and no typed fields.
func Parse(raw []byte) (Authenticator, error) {
	var outer map[string]json.RawMessage
	if err := json.Unmarshal(raw, &outer); err != nil {
		return Authenticator{}, fmt.Errorf("authenticator is not a JSON object: %w", err)
	}
	if len(outer) != 1 {
		return Authenticator{}, fmt.Errorf("authenticator must have exactly one variant tag, found %d", len(outer))
	}
	kind := types.ParseAuthenticatorKind(raw)
	if kind == types.AuthenticatorUnknown {
		return Authenticator{}, errors.New("unknown authenticator variant")
	}
	inner := outer[string(kind)]
	a := Authenticator{Kind: kind, Inner: append(json.RawMessage(nil), inner...)}

	if kind == types.AuthenticatorZKEmail {
		if isJSONNull(inner) {
			return Authenticator{}, errors.New("ZKEmail authenticator has no value")
		}
		return a, nil
	}

	// Field names are matched exactly (serde is case sensitive, encoding/json
	// is not), so the inner object is read as a map first.
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(inner, &fields); err != nil || fields == nil {
		return Authenticator{}, fmt.Errorf("%s authenticator value is not a JSON object", kind)
	}

	var err error
	switch kind {
	case types.AuthenticatorSecp256K1, types.AuthenticatorEd25519, types.AuthenticatorSecp256R1, types.AuthenticatorMlDsa65:
		a.PubKey, err = binaryField(fields, "pubkey")
	case types.AuthenticatorEthWallet:
		a.Address, err = stringField(fields, "address")
	case types.AuthenticatorJwt:
		if a.Aud, err = stringField(fields, "aud"); err == nil {
			a.Sub, err = stringField(fields, "sub")
		}
	case types.AuthenticatorPasskey:
		if a.URL, err = stringField(fields, "url"); err == nil {
			a.Passkey, err = binaryField(fields, "passkey")
		}
	}
	if err != nil {
		return Authenticator{}, fmt.Errorf("%s authenticator: %w", kind, err)
	}
	return a, nil
}

func isJSONNull(raw json.RawMessage) bool {
	return len(bytes.TrimSpace(raw)) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

func stringField(fields map[string]json.RawMessage, name string) (string, error) {
	raw, ok := fields[name]
	if !ok {
		return "", fmt.Errorf("missing field %q", name)
	}
	var s string
	if isJSONNull(raw) {
		return "", fmt.Errorf("field %q is null", name)
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return "", fmt.Errorf("field %q is not a string", name)
	}
	return s, nil
}

func binaryField(fields map[string]json.RawMessage, name string) ([]byte, error) {
	s, err := stringField(fields, name)
	if err != nil {
		return nil, err
	}
	bz, err := binaryEncoding.DecodeString(s)
	if err != nil {
		return nil, fmt.Errorf("field %q is not canonical base64", name)
	}
	return bz, nil
}
