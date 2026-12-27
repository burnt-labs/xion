package authenticator

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/burnt-labs/xion/x/abstractaccount/types"
)

func TestParse(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want Authenticator
	}{
		{
			name: "secp256k1",
			raw:  `{"Secp256K1":{"pubkey":"AQID"}}`,
			want: Authenticator{Kind: types.AuthenticatorSecp256K1, Inner: json.RawMessage(`{"pubkey":"AQID"}`), PubKey: []byte{1, 2, 3}},
		},
		{
			name: "ed25519",
			raw:  `{"Ed25519":{"pubkey":"AQID"}}`,
			want: Authenticator{Kind: types.AuthenticatorEd25519, Inner: json.RawMessage(`{"pubkey":"AQID"}`), PubKey: []byte{1, 2, 3}},
		},
		{
			name: "secp256r1",
			raw:  `{"Secp256R1":{"pubkey":"AQID"}}`,
			want: Authenticator{Kind: types.AuthenticatorSecp256R1, Inner: json.RawMessage(`{"pubkey":"AQID"}`), PubKey: []byte{1, 2, 3}},
		},
		{
			name: "eth wallet keeps the address exactly as stored",
			raw:  `{"EthWallet":{"address":"0xAbC"}}`,
			want: Authenticator{Kind: types.AuthenticatorEthWallet, Inner: json.RawMessage(`{"address":"0xAbC"}`), Address: "0xAbC"},
		},
		{
			name: "jwt",
			raw:  `{"Jwt":{"aud":"a","sub":"s"}}`,
			want: Authenticator{Kind: types.AuthenticatorJwt, Inner: json.RawMessage(`{"aud":"a","sub":"s"}`), Aud: "a", Sub: "s"},
		},
		{
			name: "passkey",
			raw:  `{"Passkey":{"url":"https://x","passkey":"e30="}}`,
			want: Authenticator{Kind: types.AuthenticatorPasskey, Inner: json.RawMessage(`{"url":"https://x","passkey":"e30="}`), URL: "https://x", Passkey: []byte("{}")},
		},
		{
			name: "ml-dsa-65",
			raw:  `{"MlDsa65":{"pubkey":"AQID"}}`,
			want: Authenticator{Kind: types.AuthenticatorMlDsa65, Inner: json.RawMessage(`{"pubkey":"AQID"}`), PubKey: []byte{1, 2, 3}},
		},
		{
			name: "zkemail keeps only the inner value",
			raw:  `{"ZKEmail":{"email_salt":"x"}}`,
			want: Authenticator{Kind: types.AuthenticatorZKEmail, Inner: json.RawMessage(`{"email_salt":"x"}`)},
		},
		{
			name: "unknown fields are ignored",
			raw:  `{"Secp256K1":{"pubkey":"AQID","extra":1}}`,
			want: Authenticator{Kind: types.AuthenticatorSecp256K1, Inner: json.RawMessage(`{"pubkey":"AQID","extra":1}`), PubKey: []byte{1, 2, 3}},
		},
		{
			name: "empty strings are values",
			raw:  `{"Jwt":{"aud":"","sub":""}}`,
			want: Authenticator{Kind: types.AuthenticatorJwt, Inner: json.RawMessage(`{"aud":"","sub":""}`)},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Parse([]byte(tc.raw))
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestParseErrors(t *testing.T) {
	for name, raw := range map[string]string{ //nolint:gosec // G101: stored authenticator fixtures, not credentials
		"non-canonical base64 padding":   `{"Secp256K1":{"pubkey":"AQI"}}`,
		"base64 with trailing bits":      `{"Secp256K1":{"pubkey":"AQJ="}}`,
		"url-safe base64":                `{"Secp256K1":{"pubkey":"-_8="}}`,
		"empty object":                   `{}`,
		"array":                          `[]`,
		"unknown variant":                `{"Foo":{}}`,
		"two variants":                   `{"Secp256K1":{"pubkey":"AQID"},"Ed25519":{"pubkey":"AQID"}}`,
		"not json":                       `not json`,
		"inner value is a string":        `{"Secp256K1":"AQID"}`,
		"inner value is null":            `{"Secp256K1":null}`,
		"missing pubkey":                 `{"Secp256K1":{}}`,
		"null pubkey":                    `{"Ed25519":{"pubkey":null}}`,
		"pubkey is a number":             `{"Secp256R1":{"pubkey":1}}`,
		"field names are case sensitive": `{"Secp256K1":{"PubKey":"AQID"}}`,
		"missing address":                `{"EthWallet":{}}`,
		"missing jwt sub":                `{"Jwt":{"aud":"a"}}`,
		"missing jwt aud":                `{"Jwt":{"sub":"s"}}`,
		"missing passkey url":            `{"Passkey":{"passkey":"e30="}}`,
		"passkey is not base64":          `{"Passkey":{"url":"https://x","passkey":"{}"}}`,
		"ml-dsa-65 without pubkey":       `{"MlDsa65":{}}`,
		"zkemail without a value":        `{"ZKEmail":null}`,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Parse([]byte(raw))
			require.Error(t, err)
		})
	}
}

func TestParseCopiesInner(t *testing.T) {
	raw := []byte(`{"ZKEmail":{"email_salt":"x"}}`)
	a, err := Parse(raw)
	require.NoError(t, err)
	for i := range raw {
		raw[i] = ' '
	}
	require.JSONEq(t, `{"email_salt":"x"}`, string(a.Inner))
}
