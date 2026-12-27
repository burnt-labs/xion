package authenticator

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	sdk "github.com/cosmos/cosmos-sdk/types"
	signingtypes "github.com/cosmos/cosmos-sdk/types/tx/signing"

	"github.com/burnt-labs/xion/x/abstractaccount/types"
)

// sampleZKEmailCredential is a credential in canonical form. Its values are
// field elements but not a proof of anything.
const sampleZKEmailCredential = `{"proof":{"pi_a":["11","12","1"],"pi_b":[["21","22"],["23","24"],["1","0"]],"pi_c":["31","32","1"],"protocol":"groth16","curve":"bn128"},"publicInputs":["0","1","2"]}`

func TestParseZKEmailCredential(t *testing.T) {
	c, err := ParseZKEmailCredential([]byte(sampleZKEmailCredential))
	require.NoError(t, err)
	require.Equal(t, ZKEmailCredential{
		PiA:          [3]string{"11", "12", "1"},
		PiB:          [3][2]string{{"21", "22"}, {"23", "24"}, {"1", "0"}},
		PiC:          [3]string{"31", "32", "1"},
		Protocol:     "groth16",
		Curve:        "bn128",
		PublicInputs: []string{"0", "1", "2"},
	}, c)
	require.JSONEq(t,
		`{"pi_a":["11","12","1"],"pi_b":[["21","22"],["23","24"],["1","0"]],"pi_c":["31","32","1"],"protocol":"groth16","curve":"bn128"}`,
		string(c.ProofJSON()))
	require.Equal(t,
		`{"pi_a":["11","12","1"],"pi_b":[["21","22"],["23","24"],["1","0"]],"pi_c":["31","32","1"],"protocol":"groth16","curve":"bn128"}`,
		string(c.ProofJSON()), "the proof is re-serialized compactly in field order")

	// key order and whitespace between tokens do not matter
	for name, s := range map[string]string{
		"sorted keys":  `{"proof":{"curve":"bn128","pi_a":["11","12","1"],"pi_b":[["21","22"],["23","24"],["1","0"]],"pi_c":["31","32","1"],"protocol":"groth16"},"publicInputs":["0","1","2"]}`,
		"inputs first": `{"publicInputs":["0","1","2"],"proof":{"pi_a":["11","12","1"],"pi_b":[["21","22"],["23","24"],["1","0"]],"pi_c":["31","32","1"],"protocol":"groth16","curve":"bn128"}}`,
		"whitespace":   "{ \"proof\" :\r\n\t{\"pi_a\":[ \"11\" , \"12\",\"1\" ],\"pi_b\":[[\"21\",\"22\"],[\"23\",\"24\"],[\"1\",\"0\"] ],\"pi_c\":[\"31\",\"32\",\"1\"],\"protocol\":\"groth16\",\"curve\":\"bn128\"} ,\n\"publicInputs\":[\"0\",\"1\",\"2\"]\n}",
	} {
		got, err := ParseZKEmailCredential([]byte(s))
		require.NoError(t, err, name)
		require.Equal(t, c, got, name)
	}
}

func TestParseZKEmailCredentialRejectsNonCanonicalForms(t *testing.T) {
	s := sampleZKEmailCredential
	r := func(old, repl string) string {
		require.Contains(t, s, old)
		return strings.Replace(s, old, repl, 1)
	}
	p := bn254BaseModulus.String()
	q := bn254ScalarModulus.String()
	for name, in := range map[string]string{
		"empty":                      ``,
		"not an object":              `[]`,
		"empty object":               `{}`,
		"leading space":              " " + s,
		"trailing newline":           s + "\n",
		"trailing bytes":             s + "x",
		"second object":              s + `{}`,
		"truncated":                  s[:len(s)-1],
		"unterminated string":        `{"proof`,
		"missing publicInputs":       `{"proof":{"pi_a":["11","12","1"],"pi_b":[["21","22"],["23","24"],["1","0"]],"pi_c":["31","32","1"],"protocol":"groth16","curve":"bn128"}}`,
		"missing proof":              `{"publicInputs":["0"]}`,
		"duplicate proof":            r(`,"publicInputs"`, `,"proof":{},"publicInputs"`),
		"duplicate publicInputs":     r(`}`+`,"publicInputs":["0","1","2"]}`, `}`+`,"publicInputs":["0"],"publicInputs":["0","1","2"]}`),
		"extra top field":            r(`{"proof"`, `{"note":"x","proof"`),
		"extra proof field":          r(`"pi_a"`, `"note":"x","pi_a"`),
		"duplicate proof field":      r(`"pi_a"`, `"protocol":"groth16","pi_a"`),
		"missing curve":              r(`,"curve":"bn128"`, ``),
		"missing protocol":           r(`,"protocol":"groth16"`, ``),
		"other protocol":             r(`"groth16"`, `"plonk"`),
		"other curve":                r(`"bn128"`, `"bls12381"`),
		"escaped string":             r(`"groth16"`, `"gr\u006fth16"`),
		"non-ascii string":           r(`"groth16"`, "\"groth16\xc3\xa9\""),
		"control byte in string":     r(`"groth16"`, "\"groth\x0116\""),
		"number instead of string":   r(`"11"`, `11`),
		"null instead of string":     r(`"11"`, `null`),
		"short pi_a":                 r(`["11","12","1"]`, `["11","12"]`),
		"long pi_a":                  r(`["11","12","1"]`, `["11","12","1","1"]`),
		"short pi_b":                 r(`,["1","0"]]`, `]`),
		"long pi_b row":              r(`["21","22"]`, `["21","22","1"]`),
		"pi_b not nested":            r(`[["21","22"],["23","24"],["1","0"]]`, `["21","22"]`),
		"pi_b missing comma":         r(`["21","22"],["23","24"]`, `["21","22"]["23","24"]`),
		"pi_b unterminated":          r(`["1","0"]]`, `["1","0"],`),
		"pi_a z not one":             r(`"12","1"]`, `"12","2"]`),
		"pi_c z not one":             r(`"32","1"]`, `"32","2"]`),
		"pi_b z not one-zero":        r(`["1","0"]]`, `["1","1"]]`),
		"coordinate leading zero":    r(`"11"`, `"011"`),
		"coordinate sign":            r(`"11"`, `"+11"`),
		"coordinate hex":             r(`"11"`, `"0x11"`),
		"coordinate empty":           r(`"11"`, `""`),
		"coordinate negative":        r(`"11"`, `"-11"`),
		"coordinate at modulus":      r(`"11"`, `"`+p+`"`),
		"coordinate too long":        r(`"11"`, `"`+strings.Repeat("9", 81)+`"`),
		"input leading zero":         r(`"publicInputs":["0"`, `"publicInputs":["00"`),
		"input sign":                 r(`"publicInputs":["0"`, `"publicInputs":["+0"`),
		"input hex":                  r(`"publicInputs":["0"`, `"publicInputs":["0x0"`),
		"input at scalar modulus":    r(`"publicInputs":["0"`, `"publicInputs":["`+q+`"`),
		"no inputs":                  r(`["0","1","2"]`, `[]`),
		"inputs not an array":        r(`["0","1","2"]`, `"0"`),
		"inputs missing comma":       r(`["0","1","2"]`, `["0" "1"]`),
		"object missing colon":       r(`"proof":`, `"proof"`),
		"object missing comma":       r(`},"publicInputs"`, `} "publicInputs"`),
		"proof not an object":        `{"proof":[],"publicInputs":["0"]}`,
		"empty proof":                `{"proof":{},"publicInputs":["0"]}`,
		"non-string key":             `{1:2}`,
		"unterminated array":         r(`["0","1","2"]}`, `["0","1","2"`) + `}`,
		"pi_a not an array":          r(`"pi_a":["11","12","1"]`, `"pi_a":"11"`),
		"protocol not a string":      r(`"protocol":"groth16"`, `"protocol":1`),
		"curve not a string":         r(`"curve":"bn128"`, `"curve":1`),
		"pi_b row not an array":      r(`["21","22"],`, `"21",`),
		"pi_b first element missing": r(`"pi_b":[["21","22"]`, `"pi_b":[`),
	} {
		_, err := ParseZKEmailCredential([]byte(in))
		require.Error(t, err, name)
	}
}

func TestParseZKEmailAuthenticator(t *testing.T) {
	parse := func(raw string) (ZKEmailAuthenticator, error) {
		a, err := Parse([]byte(raw))
		require.NoError(t, err, raw)
		return ParseZKEmailAuthenticator(a)
	}
	got, err := parse(`{"ZKEmail":{"email_salt":"12","allowed_email_hosts":["a@b.c","d@e.f"],"extra":1}}`)
	require.NoError(t, err)
	require.Equal(t, ZKEmailAuthenticator{EmailSalt: "12", AllowedEmailHosts: []string{"a@b.c", "d@e.f"}}, got)

	got, err = parse(`{"ZKEmail":{"email_salt":"12","allowed_email_hosts":[]}}`)
	require.NoError(t, err)
	require.Equal(t, []string{}, got.AllowedEmailHosts)

	for _, raw := range []string{
		`{"ZKEmail":{"email_salt":"12"}}`,
		`{"ZKEmail":{"email_salt":"12","allowed_email_hosts":null}}`,
		`{"ZKEmail":{"email_salt":"12","allowed_email_hosts":"a@b.c"}}`,
		`{"ZKEmail":{"email_salt":"12","allowed_email_hosts":[1]}}`,
		`{"ZKEmail":{"allowed_email_hosts":[]}}`,
		`{"ZKEmail":{"email_salt":12,"allowed_email_hosts":[]}}`,
		`{"ZKEmail":{"Email_salt":"12","allowed_email_hosts":[]}}`,
		`{"ZKEmail":[]}`,
	} {
		_, err := parse(raw)
		require.Error(t, err, raw)
	}

	_, err = ParseZKEmailAuthenticator(Authenticator{Kind: types.AuthenticatorSecp256K1})
	require.Error(t, err)
}

func TestZKEmailCommand(t *testing.T) {
	// 0xfb 0xff encode to "+/" in standard base64; four bytes need padding
	sb := []byte{0xfb, 0xff, 0xbf, 0x01}
	require.Equal(t, "-_-_AQ", ZKEmailCommand(sb))
	require.Equal(t, base64.RawURLEncoding.EncodeToString(sb), ZKEmailCommand(sb))
	require.Equal(t, "", ZKEmailCommand(nil))
}

// fakeZKEmailDeps records its calls and returns a configured outcome.
type fakeZKEmailDeps struct {
	outcome Outcome
	reason  Reason
	calls   int
}

func (f *fakeZKEmailDeps) VerifyZKEmail(_ sdk.Context, _ Authenticator, _, _ []byte) (Outcome, Reason) {
	f.calls++
	return f.outcome, f.reason
}

func TestZKEmailVerifier(t *testing.T) {
	stored, err := Parse([]byte(`{"ZKEmail":{"email_salt":"12","allowed_email_hosts":["a@b.c"]}}`))
	require.NoError(t, err)
	noHosts, err := Parse([]byte(`{"ZKEmail":{"email_salt":"12"}}`))
	require.NoError(t, err)
	zkProfile := Profile{Name: "testnet-1880", ZKEmail: true}
	sig := []byte(sampleZKEmailCredential)

	cases := []struct {
		name        string
		profile     Profile
		a           Authenticator
		sig         []byte
		deps        fakeZKEmailDeps
		wantOutcome Outcome
		wantReason  Reason
		wantCalls   int
	}{
		{"code without ZKEmail", Profile{Name: "mainnet-55"}, stored, sig, fakeZKEmailDeps{outcome: OutcomeAccept}, OutcomeReject, ReasonUnparseableAuthenticator, 0},
		{"stored value without hosts", zkProfile, noHosts, sig, fakeZKEmailDeps{outcome: OutcomeAccept}, OutcomeReject, ReasonUnparseableAuthenticator, 0},
		{"non-canonical credential", zkProfile, stored, append(append([]byte{}, sig...), '\n'), fakeZKEmailDeps{outcome: OutcomeAccept}, OutcomeReject, ReasonHardeningZKProof, 0},
		{"chain rejects", zkProfile, stored, sig, fakeZKEmailDeps{outcome: OutcomeReject, reason: ReasonZKEmailRejected}, OutcomeReject, ReasonZKEmailRejected, 1},
		{"chain unsupported is a reject", zkProfile, stored, sig, fakeZKEmailDeps{outcome: OutcomeUnsupported, reason: ReasonUnsupportedKind}, OutcomeReject, ReasonUnsupportedKind, 1},
		{"chain accepts", zkProfile, stored, sig, fakeZKEmailDeps{outcome: OutcomeAccept, reason: ReasonOK}, OutcomeAccept, ReasonOK, 1},
	}
	for _, tc := range cases {
		deps := tc.deps
		reg := NewRegistry(Deps{ZKEmail: &deps})
		v, ok := reg.Lookup(types.AuthenticatorZKEmail)
		require.True(t, ok)
		require.Equal(t, types.AuthenticatorZKEmail, v.Kind())
		require.Equal(t, GasZKEmail, v.Gas(tc.a, tc.sig))
		outcome, reason := v.Verify(Input{Profile: tc.profile}, tc.a, tc.sig)
		require.Equal(t, tc.wantOutcome, outcome, tc.name)
		require.Equal(t, tc.wantReason, reason, tc.name)
		require.Equal(t, tc.wantCalls, deps.calls, tc.name)
	}
}

func TestZKEmailVerifierNeedsDeps(t *testing.T) {
	_, ok := NewRegistry(Deps{}).Lookup(types.AuthenticatorZKEmail)
	require.False(t, ok)
}

func TestZKEmailEnvelope(t *testing.T) {
	stored, err := Parse([]byte(`{"ZKEmail":{"email_salt":"12","allowed_email_hosts":["a@b.c"]}}`))
	require.NoError(t, err)
	lookup := func(id uint8) (Authenticator, bool, error) { return stored, id == 1, nil }
	deps := &fakeZKEmailDeps{outcome: OutcomeAccept, reason: ReasonOK}
	reg := NewRegistry(Deps{ZKEmail: deps})
	in := Input{
		Profile:  Profile{Name: "testnet-1880", ZKEmail: true},
		SignMode: signingtypes.SignMode_SIGN_MODE_DIRECT,
		Cred:     append([]byte{1}, sampleZKEmailCredential...),
	}
	v := VerifyBeforeTx(in, lookup, reg)
	require.Equal(t, Verdict{Outcome: OutcomeAccept, Reason: ReasonOK, Kind: types.AuthenticatorZKEmail, AuthenticatorID: 1, Gas: GasZKEmail}, v)

	in.SignMode = signingtypes.SignMode_SIGN_MODE_LEGACY_AMINO_JSON
	v = VerifyBeforeTx(in, lookup, reg)
	require.Equal(t, ReasonHardeningSignMode, v.Reason)
}
