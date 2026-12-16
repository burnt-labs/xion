package authenticator_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/burnt-labs/xion/x/abstractaccount/authenticator"
	"github.com/burnt-labs/xion/x/abstractaccount/internal/parity"
)

// Fuzz modes: how the fuzz data changes a seed credential.
const (
	zkFuzzInsert     = iota // insert data[1:] at offset data[0] of the credential
	zkFuzzOverwrite         // overwrite the credential at offset data[0] with data[1:]
	zkFuzzDelete            // delete data[1] bytes at offset data[0]
	zkFuzzInput             // replace public input data[0] with the raw JSON data[1:]
	zkFuzzCoordinate        // replace proof coordinate data[0] with the raw JSON data[1:]
	zkFuzzProofField        // add the raw member data to the proof object
	zkFuzzTopField          // add the raw member data to the credential object
	zkFuzzTail              // append data to the credential
	zkFuzzSignBytes         // flip bit data[1] of sign byte data[0]
	zkFuzzID                // use authenticator id data[0]
	zkFuzzModes
)

// zkFuzzSeeds are (mode, data) inputs that reach the canonical-form rules and
// the deployed code's JSON reader.
var zkFuzzSeeds = []struct {
	mode uint8
	data string
}{
	{zkFuzzInsert, "\x01 "},
	{zkFuzzInsert, "\x09\t"},
	{zkFuzzInsert, "\x0a\\u0030"},
	{zkFuzzOverwrite, "\x20\x00"},
	{zkFuzzDelete, "\x30\x01"},
	{zkFuzzInput, "\x0c\"0012\""},
	{zkFuzzInput, "\x45\"0x1\""},
	{zkFuzzInput, "\x44\"+1\""},
	{zkFuzzInput, "\x0a\"\\u0031\""},
	{zkFuzzCoordinate, "\x02\"2\""},
	{zkFuzzCoordinate, "\x00\"0\""},
	{zkFuzzCoordinate, "\x08\"0\""},
	{zkFuzzProofField, `"note":[1,{"a":"\ud83d\ude00"}]`},
	{zkFuzzProofField, `"protocol":"groth16"`},
	{zkFuzzProofField, `"PI_A":["1"]`},
	{zkFuzzTopField, `"publicInputs":[]`},
	{zkFuzzTopField, `"note":"\ud800"`},
	{zkFuzzTail, " "},
	{zkFuzzTail, "\n"},
	{zkFuzzTail, "x"},
	{zkFuzzSignBytes, "\x0a\x00"},
	{zkFuzzID, "\x02"},
	{zkFuzzID, "\x05"},
}

// FuzzZKEmailDifferential compares native ZKEmail verification with the
// deployed testnet-1880 code on mutated credentials. It fails when native
// verification accepts what the code rejects, and when it rejects what the
// code accepts for any reason other than the canonical-form rule.
//
//	go test -run '^$' -fuzz '^FuzzZKEmailDifferential$' -fuzztime 10m ./x/abstractaccount/authenticator/
func FuzzZKEmailDifferential(f *testing.F) {
	var seeds []parity.Case
	for _, c := range zkEmailCases(f) {
		if strings.HasPrefix(c.ID, "testnet-1880:") && c.Expect == parity.ExpectAccept {
			seeds = append(seeds, c)
		}
	}
	if len(seeds) == 0 {
		f.Fatal("no accepted testnet-1880 ZKEmail case")
	}
	h := parity.New(f, seeds)
	reg := zkEmailRegistry(h)

	for i := range seeds {
		for _, s := range zkFuzzSeeds {
			f.Add(uint8(i), s.mode, []byte(s.data)) //nolint:gosec // seeds are few
		}
	}

	f.Fuzz(func(t *testing.T, seed, mode uint8, data []byte) {
		base := seeds[int(seed)%len(seeds)]
		c := mutateZKEmail(base, mode, data)

		accept, outOfGas, err := h.ContractVerdict(c)
		if outOfGas {
			t.Skip("contract out of gas")
		}
		v := zkEmailVerdict(t, h, reg, h.CaseContext(c), c)
		native := v.Outcome == authenticator.OutcomeAccept
		switch {
		case native && !accept:
			t.Fatalf("%s: native accepts, contract rejects (%v); credential %q", base.ID, err, c.CredBytes)
		case !native && accept && !v.Reason.IsHardening():
			t.Fatalf("%s: native rejects (%s), contract accepts; credential %q", base.ID, v.Reason, c.CredBytes)
		}
	})
}

// mutateZKEmail applies one fuzz input to a seed case. The account state is
// left unchanged.
func mutateZKEmail(c parity.Case, mode uint8, data []byte) parity.Case {
	out := c
	out.SignBytes = append([]byte{}, c.SignBytes...)
	id, cred := c.CredBytes[0], append([]byte{}, c.CredBytes[1:]...)
	at := func(n int) int {
		if len(data) == 0 {
			return 0
		}
		return int(data[0]) % (n + 1)
	}
	rest := func() []byte {
		if len(data) == 0 {
			return nil
		}
		return data[1:]
	}
	switch mode % zkFuzzModes {
	case zkFuzzInsert:
		i := at(len(cred))
		cred = append(cred[:i:i], append(append([]byte{}, rest()...), cred[i:]...)...)
	case zkFuzzOverwrite:
		i := at(len(cred))
		cred = append(cred[:i:i], append(append([]byte{}, rest()...), cred[min(i+len(rest()), len(cred)):]...)...)
	case zkFuzzDelete:
		i := at(len(cred))
		n := 1
		if len(data) > 1 {
			n = int(data[1])%8 + 1
		}
		cred = append(cred[:i:i], cred[min(i+n, len(cred)):]...)
	case zkFuzzInput, zkFuzzCoordinate:
		cred = replaceStringValue(cred, mode%zkFuzzModes == zkFuzzInput, at(1<<8), rest())
	case zkFuzzProofField:
		cred = bytes.Replace(cred, []byte(`{"pi_a"`), append(append([]byte(`{`), data...), []byte(`,"pi_a"`)...), 1)
	case zkFuzzTopField:
		cred = append(append([]byte(`{`), data...), append([]byte(`,`), cred[1:]...)...)
	case zkFuzzTail:
		cred = append(cred, data...)
	case zkFuzzSignBytes:
		if len(out.SignBytes) > 0 && len(data) > 0 {
			bit := byte(1)
			if len(data) > 1 {
				bit <<= data[1] % 8
			}
			out.SignBytes[int(data[0])%len(out.SignBytes)] ^= bit
		}
	default: // zkFuzzID
		if len(data) > 0 {
			id = data[0]%6 + 1
		}
	}
	out.CredBytes = append([]byte{id}, cred...)
	return out
}

// replaceStringValue replaces the n-th string in publicInputs (inputs) or the
// n-th coordinate of pi_a, pi_b, pi_c (otherwise) with raw.
func replaceStringValue(cred []byte, inputs bool, n int, raw []byte) []byte {
	var s struct {
		Proof        map[string]json.RawMessage `json:"proof"`
		PublicInputs []json.RawMessage          `json:"publicInputs"`
	}
	if err := json.Unmarshal(cred, &s); err != nil {
		return cred
	}
	var values []json.RawMessage
	if inputs {
		values = s.PublicInputs
	} else {
		for _, k := range []string{"pi_a", "pi_b", "pi_c"} {
			var flat []json.RawMessage
			if err := json.Unmarshal(s.Proof[k], &flat); err == nil {
				for _, v := range flat {
					var row []json.RawMessage
					if json.Unmarshal(v, &row) == nil {
						values = append(values, row...)
					} else {
						values = append(values, v)
					}
				}
			}
		}
	}
	if len(values) == 0 {
		return cred
	}
	old := values[n%len(values)]
	// replace the first occurrence after the field name, so a coordinate
	// equal to a public input is changed in the intended place
	field := []byte(`"publicInputs"`)
	if !inputs {
		field = []byte(`"proof"`)
	}
	start := bytes.Index(cred, field)
	if start < 0 {
		return cred
	}
	i := bytes.Index(cred[start:], old)
	if i < 0 {
		return cred
	}
	i += start
	return append(append(append([]byte{}, cred[:i]...), raw...), cred[i+len(old):]...)
}
