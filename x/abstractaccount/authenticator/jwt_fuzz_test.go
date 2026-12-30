package authenticator_test

import (
	"bytes"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/burnt-labs/xion/x/abstractaccount/authenticator"
	"github.com/burnt-labs/xion/x/abstractaccount/internal/parity"
)

// Fuzz input templates: "$C" expands to the registered claims (without
// braces) and "$H" to the sign-bytes hash claim value.
const (
	jwtFuzzMembers   = iota // {$C,<data>,"transaction_hash":"$H"}
	jwtFuzzHashValue        // {$C,"transaction_hash":<data>}
	jwtFuzzTail             // {$C,"transaction_hash":"$H"<data>
	jwtFuzzPayload          // <data>
	jwtFuzzSegment          // the encoded payload segment with data spliced in
	jwtFuzzToken            // the signed token with data spliced in, not re-signed
	jwtFuzzModes
)

// jwtFuzzSeeds are (mode, data) inputs that reach the claims reader's rules.
var jwtFuzzSeeds = []struct {
	mode uint8
	data string
}{
	{jwtFuzzMembers, `"x":1`},
	{jwtFuzzMembers, `"x":[1,{"a":"\ud83d\ude00"}],"y":-1.5e3`},
	{jwtFuzzMembers, `"transaction_hash":"$H"`},
	{jwtFuzzMembers, `"s":"\ud83d"`},
	{jwtFuzzMembers, `"a":[[[[[[[[[[[[[[[[[[[[[[[[[[[[[[[[1]]]]]]]]]]]]]]]]]]]]]]]]]]]]]]]`},
	{jwtFuzzHashValue, `"$H"`},
	{jwtFuzzHashValue, `null`},
	{jwtFuzzHashValue, `"\u0041$H"`},
	{jwtFuzzTail, `}`},
	{jwtFuzzTail, `} `},
	{jwtFuzzTail, `}x`},
	{jwtFuzzTail, `,"x":{}}`},
	{jwtFuzzPayload, `{$C,"transaction_hash":"$H"}`},
	{jwtFuzzPayload, `{"transaction\u005fhash":"$H",$C}`},
	{jwtFuzzSegment, "\x05="},
	{jwtFuzzSegment, "\x10\n"},
	{jwtFuzzToken, "\x00 "},
	{jwtFuzzToken, "\x30\x80"},
	{jwtFuzzToken, "\xff."},
}

// FuzzJwtDifferential compares native JWT verification with every deployed
// account code on mutated payloads, payload encodings and tokens. Any
// difference in either direction fails.
func FuzzJwtDifferential(f *testing.F) {
	iss := mldsaIssuer()
	sb := jwtSignBytes("fuzz")
	hash := txHashClaim(sb)
	claims := iss.claims()
	valid := iss.token(`{` + claims + `,"transaction_hash":"` + hash + `"}`)

	seeds := make([]parity.Case, len(accountCodes))
	for i := range accountCodes {
		seeds[i] = iss.jwtCase(i, "fuzz", sb, valid, parity.ExpectAccept)
	}
	h := parity.New(f, seeds)
	reg := authenticator.NewRegistry(authenticator.Deps{JWK: h.App.JwkKeeper})

	for code := range accountCodes {
		for _, s := range jwtFuzzSeeds {
			f.Add(uint8(code), s.mode, []byte(s.data)) //nolint:gosec // code < len(accountCodes)
		}
	}
	// every payload of the grammar cases, as a template
	for _, v := range jwtPayloadVariants() {
		segments := strings.Split(v.token(iss, claims, hash), ".")
		if len(segments) < 2 {
			continue
		}
		payload, err := base64.RawURLEncoding.DecodeString(segments[1])
		if err != nil {
			continue
		}
		payload = bytes.ReplaceAll(bytes.ReplaceAll(payload, []byte(claims), []byte("$C")), []byte(hash), []byte("$H"))
		f.Add(uint8(1), uint8(jwtFuzzPayload), payload)
	}

	f.Fuzz(func(t *testing.T, code, mode uint8, data []byte) {
		seed := seeds[int(code)%len(seeds)]
		c := seed
		c.CredBytes = append([]byte{0}, fuzzToken(iss, valid, claims, hash, mode, data)...)

		accept, outOfGas, err := h.ContractVerdict(c)
		if outOfGas {
			t.Skip("contract out of gas")
		}
		v := nativeJwtVerdict(h, reg, h.CaseContext(c), c)
		if native := v.Outcome == authenticator.OutcomeAccept; native != accept {
			t.Fatalf("%s: native accept=%t (%s), contract accept=%t (%v); credential %q",
				seed.ID, native, v.Reason, accept, err, c.CredBytes[1:])
		}
	})
}

// fuzzToken builds the credential token for one fuzz input.
func fuzzToken(iss jwtIssuer, valid, claims, hash string, mode uint8, data []byte) string {
	expand := func(b []byte) string {
		return string(bytes.ReplaceAll(bytes.ReplaceAll(b, []byte("$C"), []byte(claims)), []byte("$H"), []byte(hash)))
	}
	splice := func(s string, data []byte) string {
		if len(data) == 0 {
			return s
		}
		at := int(data[0]) % (len(s) + 1)
		return s[:at] + string(data[1:]) + s[at:]
	}
	switch mode % jwtFuzzModes {
	case jwtFuzzMembers:
		return iss.token(expand([]byte(`{$C,` + string(data) + `,"transaction_hash":"$H"}`)))
	case jwtFuzzHashValue:
		return iss.token(expand([]byte(`{$C,"transaction_hash":` + string(data) + `}`)))
	case jwtFuzzTail:
		return iss.token(expand([]byte(`{$C,"transaction_hash":"$H"` + string(data))))
	case jwtFuzzPayload:
		return iss.token(expand(data))
	case jwtFuzzSegment:
		seg := base64.RawURLEncoding.EncodeToString([]byte(`{` + claims + `,"transaction_hash":"` + hash + `"}`))
		return iss.tokenSegment(splice(seg, data))
	default: // jwtFuzzToken
		return splice(valid, data)
	}
}
