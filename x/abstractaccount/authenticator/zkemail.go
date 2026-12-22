package authenticator

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"

	"github.com/consensys/gnark-crypto/ecc/bn254/fp"
	"github.com/consensys/gnark-crypto/ecc/bn254/fr"

	"github.com/burnt-labs/xion/x/abstractaccount/types"
)

// GasZKEmail is the native gas of verifying a ZKEmail credential: parsing the
// credential, the DKIM key lookup and one Groth16 verification over the email
// circuit's public inputs (BenchmarkVerifyZKEmail: 3.59 ms against 141.8 us
// for the SDK's secp256k1 verify, which it prices at 1,000 gas).
const GasZKEmail uint64 = 25400

// Proof system and curve that ZKEmail credentials must name. They are the
// ones the chain verifies the email circuit's proofs with.
const (
	ZKEmailProtocol = "groth16"
	ZKEmailCurve    = "bn128"
)

func init() {
	RegisterVerifier(types.AuthenticatorZKEmail, func(d Deps) (Verifier, bool) {
		if d.ZKEmail == nil {
			return nil, false
		}
		return zkEmailVerifier{deps: d.ZKEmail}, true
	})
}

// zkEmailVerifier mirrors the ZKEmail authenticator of the deployed account
// code: the credential is a Groth16 proof of a DKIM-signed email reply, and
// x/dkim checks it against the sign bytes, the stored email salt and the
// stored email hosts.
type zkEmailVerifier struct {
	deps ZKEmailVerifier
}

func (zkEmailVerifier) Kind() types.AuthenticatorKind { return types.AuthenticatorZKEmail }

func (zkEmailVerifier) Gas(Authenticator, []byte) uint64 { return GasZKEmail }

// Verify rejects a stored value the code cannot load, then any credential
// that is not in canonical form, and hands the rest to the chain's ZKEmail
// verification.
func (v zkEmailVerifier) Verify(in Input, a Authenticator, sig []byte) (Outcome, Reason) {
	if !in.Profile.ZKEmail {
		return OutcomeReject, ReasonUnparseableAuthenticator
	}
	if _, err := ParseZKEmailAuthenticator(a); err != nil {
		return OutcomeReject, ReasonUnparseableAuthenticator
	}
	if _, err := ParseZKEmailCredential(sig); err != nil {
		return OutcomeReject, ReasonHardeningZKProof
	}
	outcome, reason := v.deps.VerifyZKEmail(in.Ctx, a, in.SignBytes, sig)
	if outcome != OutcomeAccept {
		return OutcomeReject, reason
	}
	return OutcomeAccept, ReasonOK
}

// ZKEmailAuthenticator is the value of a stored ZKEmail authenticator.
type ZKEmailAuthenticator struct {
	EmailSalt         string
	AllowedEmailHosts []string
}

// ParseZKEmailAuthenticator decodes the inner value of a stored ZKEmail
// authenticator. Both fields are required, field names match exactly and
// unknown fields are ignored, as the account code decodes it.
func ParseZKEmailAuthenticator(a Authenticator) (ZKEmailAuthenticator, error) {
	if a.Kind != types.AuthenticatorZKEmail {
		return ZKEmailAuthenticator{}, fmt.Errorf("%s is not a ZKEmail authenticator", a.Kind)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(a.Inner, &fields); err != nil || fields == nil {
		return ZKEmailAuthenticator{}, errors.New("ZKEmail authenticator value is not a JSON object")
	}
	salt, err := stringField(fields, "email_salt")
	if err != nil {
		return ZKEmailAuthenticator{}, fmt.Errorf("ZKEmail authenticator: %w", err)
	}
	rawHosts, ok := fields["allowed_email_hosts"]
	if !ok || isJSONNull(rawHosts) {
		return ZKEmailAuthenticator{}, errors.New(`ZKEmail authenticator: missing field "allowed_email_hosts"`)
	}
	var hosts []string
	if err := json.Unmarshal(rawHosts, &hosts); err != nil {
		return ZKEmailAuthenticator{}, errors.New(`ZKEmail authenticator: field "allowed_email_hosts" is not a list of strings`)
	}
	if hosts == nil {
		hosts = []string{}
	}
	return ZKEmailAuthenticator{EmailSalt: salt, AllowedEmailHosts: hosts}, nil
}

// ZKEmailCommand returns the string a ZKEmail proof commits to for the given
// sign bytes: their unpadded URL-safe base64 encoding. The account code hands
// this string to x/dkim, which compares it with the proof's public inputs.
func ZKEmailCommand(signBytes []byte) string {
	return base64.RawURLEncoding.EncodeToString(signBytes)
}

// ZKEmailCredential is a ZKEmail credential: a Groth16 proof in snarkjs
// layout (projective coordinates) and the proof's public inputs, all as
// decimal strings.
type ZKEmailCredential struct {
	PiA          [3]string
	PiB          [3][2]string
	PiC          [3]string
	Protocol     string
	Curve        string
	PublicInputs []string
}

// zkEmailProofJSON is the proof object as the account code serializes it for
// x/dkim, field for field.
type zkEmailProofJSON struct {
	PiA      [3]string    `json:"pi_a"`
	PiB      [3][2]string `json:"pi_b"`
	PiC      [3]string    `json:"pi_c"`
	Protocol string       `json:"protocol"`
	Curve    string       `json:"curve"`
}

// ProofJSON returns the proof object the account code passes to x/dkim: the
// credential's proof fields re-serialized, without any other field.
func (c ZKEmailCredential) ProofJSON() []byte {
	bz, err := json.Marshal(zkEmailProofJSON{PiA: c.PiA, PiB: c.PiB, PiC: c.PiC, Protocol: c.Protocol, Curve: c.Curve})
	if err != nil {
		// a struct of strings always marshals
		panic(err)
	}
	return bz
}

var (
	bn254BaseModulus   = fp.Modulus()
	bn254ScalarModulus = fr.Modulus()
)

// ParseZKEmailCredential decodes a ZKEmail credential and returns an error
// unless it is in canonical form:
//
//   - one JSON object `{"proof":{...},"publicInputs":[...]}` with nothing
//     before or after it; whitespace is allowed only between tokens;
//   - exactly the fields proof, publicInputs, and pi_a, pi_b, pi_c, protocol,
//     curve inside proof, each once;
//   - strings of printable ASCII without escapes;
//   - protocol "groth16" and curve "bn128";
//   - every coordinate and public input a decimal number without sign or
//     leading zeros, below the BN254 base field modulus (coordinates) or the
//     scalar field modulus (public inputs);
//   - projective coordinates normalized: pi_a and pi_c end in "1", pi_b in
//     ["1","0"].
func ParseZKEmailCredential(sig []byte) (ZKEmailCredential, error) {
	p := &strictJSON{buf: sig}
	if len(sig) == 0 || sig[0] != '{' || sig[len(sig)-1] != '}' {
		return ZKEmailCredential{}, errors.New("credential is not a single JSON object without surrounding bytes")
	}
	var (
		c                  ZKEmailCredential
		haveProof, haveIns bool
	)
	err := p.object(func(key string) error {
		switch key {
		case "proof":
			if haveProof {
				return errors.New(`duplicate field "proof"`)
			}
			haveProof = true
			return p.proof(&c)
		case "publicInputs":
			if haveIns {
				return errors.New(`duplicate field "publicInputs"`)
			}
			haveIns = true
			ins, err := p.stringArray(-1)
			if err != nil {
				return fmt.Errorf("publicInputs: %w", err)
			}
			c.PublicInputs = ins
			return nil
		default:
			return fmt.Errorf("unexpected field %q", key)
		}
	})
	if err != nil {
		return ZKEmailCredential{}, err
	}
	if p.pos != len(sig) {
		return ZKEmailCredential{}, errors.New("bytes after the credential")
	}
	if !haveProof || !haveIns {
		return ZKEmailCredential{}, errors.New("credential needs both proof and publicInputs")
	}
	if err := c.validate(); err != nil {
		return ZKEmailCredential{}, err
	}
	return c, nil
}

func (c ZKEmailCredential) validate() error {
	if c.Protocol != ZKEmailProtocol {
		return fmt.Errorf("protocol %q is not %q", c.Protocol, ZKEmailProtocol)
	}
	if c.Curve != ZKEmailCurve {
		return fmt.Errorf("curve %q is not %q", c.Curve, ZKEmailCurve)
	}
	coords := []string{c.PiA[0], c.PiA[1], c.PiC[0], c.PiC[1]}
	for _, pair := range c.PiB[:2] {
		coords = append(coords, pair[0], pair[1])
	}
	for _, s := range coords {
		if !canonicalDecimal(s, bn254BaseModulus) {
			return fmt.Errorf("coordinate %q is not a canonical base field element", s)
		}
	}
	if c.PiA[2] != "1" || c.PiC[2] != "1" || c.PiB[2] != [2]string{"1", "0"} {
		return errors.New("projective coordinates are not normalized")
	}
	if len(c.PublicInputs) == 0 {
		return errors.New("no public inputs")
	}
	for i, s := range c.PublicInputs {
		if !canonicalDecimal(s, bn254ScalarModulus) {
			return fmt.Errorf("public input %d is not a canonical scalar field element", i)
		}
	}
	return nil
}

// canonicalDecimal reports whether s is the shortest decimal form of a value
// below modulus.
func canonicalDecimal(s string, modulus *big.Int) bool {
	if s == "" || len(s) > 80 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	if len(s) > 1 && s[0] == '0' {
		return false
	}
	v, ok := new(big.Int).SetString(s, 10)
	return ok && v.Cmp(modulus) < 0
}

// strictJSON reads the restricted JSON of a canonical ZKEmail credential.
type strictJSON struct {
	buf []byte
	pos int
}

func (p *strictJSON) skipSpace() {
	for p.pos < len(p.buf) {
		switch p.buf[p.pos] {
		case ' ', '\t', '\n', '\r':
			p.pos++
		default:
			return
		}
	}
}

func (p *strictJSON) expect(b byte) error {
	p.skipSpace()
	if p.pos >= len(p.buf) || p.buf[p.pos] != b {
		return fmt.Errorf("expected %q at offset %d", b, p.pos)
	}
	p.pos++
	return nil
}

func (p *strictJSON) peek() byte {
	p.skipSpace()
	if p.pos >= len(p.buf) {
		return 0
	}
	return p.buf[p.pos]
}

// str reads a string of printable ASCII without escapes.
func (p *strictJSON) str() (string, error) {
	if err := p.expect('"'); err != nil {
		return "", err
	}
	start := p.pos
	for p.pos < len(p.buf) {
		b := p.buf[p.pos]
		switch {
		case b == '"':
			s := string(p.buf[start:p.pos])
			p.pos++
			return s, nil
		case b == '\\' || b < 0x20 || b > 0x7e:
			return "", fmt.Errorf("non-canonical string byte 0x%02x at offset %d", b, p.pos)
		}
		p.pos++
	}
	return "", errors.New("unterminated string")
}

// object reads an object, calling field for each key with the reader on its value.
func (p *strictJSON) object(field func(key string) error) error {
	if err := p.expect('{'); err != nil {
		return err
	}
	if p.peek() == '}' {
		p.pos++
		return nil
	}
	for {
		key, err := p.str()
		if err != nil {
			return err
		}
		if err := p.expect(':'); err != nil {
			return err
		}
		if err := field(key); err != nil {
			return err
		}
		switch p.peek() {
		case ',':
			p.pos++
		case '}':
			p.pos++
			return nil
		default:
			return fmt.Errorf("expected ',' or '}' at offset %d", p.pos)
		}
	}
}

// stringArray reads an array of strings; n >= 0 requires exactly n elements.
func (p *strictJSON) stringArray(n int) ([]string, error) {
	if err := p.expect('['); err != nil {
		return nil, err
	}
	var out []string
	if p.peek() == ']' {
		p.pos++
	} else {
		for {
			s, err := p.str()
			if err != nil {
				return nil, err
			}
			out = append(out, s)
			if c := p.peek(); c == ',' {
				p.pos++
				continue
			} else if c == ']' {
				p.pos++
				break
			}
			return nil, fmt.Errorf("expected ',' or ']' at offset %d", p.pos)
		}
	}
	if n >= 0 && len(out) != n {
		return nil, fmt.Errorf("expected %d elements, found %d", n, len(out))
	}
	return out, nil
}

func (p *strictJSON) proof(c *ZKEmailCredential) error {
	seen := map[string]bool{}
	err := p.object(func(key string) error {
		if seen[key] {
			return fmt.Errorf("duplicate field %q", key)
		}
		seen[key] = true
		switch key {
		case "pi_a", "pi_c":
			v, err := p.stringArray(3)
			if err != nil {
				return fmt.Errorf("%s: %w", key, err)
			}
			if key == "pi_a" {
				copy(c.PiA[:], v)
			} else {
				copy(c.PiC[:], v)
			}
		case "pi_b":
			if err := p.expect('['); err != nil {
				return err
			}
			for i := 0; i < 3; i++ {
				if i > 0 {
					if err := p.expect(','); err != nil {
						return err
					}
				}
				v, err := p.stringArray(2)
				if err != nil {
					return fmt.Errorf("pi_b[%d]: %w", i, err)
				}
				copy(c.PiB[i][:], v)
			}
			return p.expect(']')
		case "protocol":
			s, err := p.str()
			c.Protocol = s
			return err
		case "curve":
			s, err := p.str()
			c.Curve = s
			return err
		default:
			return fmt.Errorf("unexpected proof field %q", key)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("proof: %w", err)
	}
	if len(seen) != 5 {
		return errors.New("proof needs pi_a, pi_b, pi_c, protocol and curve")
	}
	return nil
}
