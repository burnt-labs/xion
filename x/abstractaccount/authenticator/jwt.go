package authenticator

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"strings"
	"unicode/utf8"

	"github.com/burnt-labs/xion/x/abstractaccount/types"
	jwktypes "github.com/burnt-labs/xion/x/jwk/types"
)

// JWT payload gas: the work this verifier adds on top of x/jwk, which charges
// its own verification gas on the context's meter. Measured against the SDK's
// secp256k1 check (1,000 gas) in jwt_bench_test.go: a 0.6 KiB login token
// costs 10-30 gas and the slowest 16 KiB payload shape about 380, so the
// schedule keeps a margin of several times at every size.
const (
	// JWTPayloadBaseGas covers splitting the token, decoding the payload and
	// comparing the transaction hash.
	JWTPayloadBaseGas uint64 = 100
	// JWTPayloadGasPerKiB is charged per started KiB of the token, counted up
	// to x/jwk's token size limit (longer tokens never reach the payload).
	JWTPayloadGasPerKiB uint64 = 50
)

// jwtTxHashClaim is the claim that carries the sign-bytes hash.
const jwtTxHashClaim = "transaction_hash"

func init() {
	RegisterVerifier(types.AuthenticatorJwt, func(d Deps) (Verifier, bool) {
		if d.JWK == nil {
			return nil, false
		}
		return jwtVerifier{jwk: d.JWK}, true
	})
}

// jwtVerifier verifies a Jwt authenticator: the credential is a compact JWT
// that x/jwk verifies for the stored audience and subject, and whose
// transaction_hash claim is the SHA-256 of the sign bytes.
type jwtVerifier struct {
	jwk JWKVerifier
}

func (jwtVerifier) Kind() types.AuthenticatorKind { return types.AuthenticatorJwt }

// Verify accepts only when x/jwk returns a token without an error and the
// payload carries the sign-bytes hash, read the way the account contract
// reads it.
func (v jwtVerifier) Verify(in Input, a Authenticator, sig []byte) (Outcome, Reason) {
	if !utf8.Valid(sig) {
		return OutcomeReject, ReasonJWTNotUTF8
	}
	compact := string(sig)

	token, err := v.jwk.ParseAndVerifyJWT(in.Ctx, a.Aud, a.Sub, compact)
	if err != nil || token == nil {
		return OutcomeReject, ReasonJWTRejected
	}
	// The contract asks x/jwk before it reads the answer, so x/jwk's work
	// and gas are the same on such a code.
	if in.Profile.JWTQueryBroken {
		return OutcomeReject, ReasonJWTRejected
	}

	txHash, ok := jwtTransactionHash(compact)
	if !ok {
		return OutcomeReject, ReasonJWTPayload
	}
	want := sha256.Sum256(in.SignBytes)
	if !bytes.Equal(txHash, want[:]) {
		return OutcomeReject, ReasonJWTTxHash
	}
	return OutcomeAccept, ReasonOK
}

// Gas is the payload work for a token of len(sig) bytes.
func (jwtVerifier) Gas(_ Authenticator, sig []byte) uint64 {
	n := min(len(sig), jwktypes.MaxJWTSize)
	kib := uint64((n + 1023) / 1024) //nolint:gosec // n is in [0, MaxJWTSize]
	return JWTPayloadBaseGas + JWTPayloadGasPerKiB*kib
}

// jwtTransactionHash returns the decoded transaction_hash claim of compact.
//
// The payload is the second '.'-separated segment, unpadded base64url
// without line breaks or non-canonical trailing bits. It is read as the
// account contract's claims type: a JSON object with exactly one
// transaction_hash member holding a string of standard base64.
func jwtTransactionHash(compact string) ([]byte, bool) {
	segments := strings.SplitN(compact, ".", 3)
	if len(segments) < 2 {
		return nil, false
	}
	encoded := segments[1]
	if hasLineBreak(encoded) {
		return nil, false
	}
	payload, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
	if err != nil {
		return nil, false
	}
	return decodeClaimsTxHash(payload)
}

// decodeBinaryClaim decodes a claim value as standard base64 with optional
// canonical padding and no trailing bits.
func decodeBinaryClaim(s string) ([]byte, bool) {
	if hasLineBreak(s) {
		return nil, false
	}
	data := strings.TrimRight(s, "=")
	switch pad, rem := len(s)-len(data), len(data)%4; {
	case pad == 0:
	case rem == 2 && pad <= 2:
	case rem == 3 && pad == 1:
	default:
		return nil, false
	}
	bz, err := base64.RawStdEncoding.Strict().DecodeString(data)
	if err != nil {
		return nil, false
	}
	return bz, true
}

// hasLineBreak reports whether s holds a CR or LF, which Go's base64
// decoders skip and the contract's decoders do not.
func hasLineBreak(s string) bool {
	return strings.IndexByte(s, '\n') >= 0 || strings.IndexByte(s, '\r') >= 0
}

// claimsMaxDepth is the number of nested arrays and objects the claims
// reader allows, the top-level object included, plus one.
const claimsMaxDepth = 128

// claimsReader reads a JWT payload with the same grammar and limits as the
// account contract's JSON reader (serde-json-wasm 1.0): whitespace is space,
// tab, CR and LF; nesting is limited; strings are UTF-8 with JSON escapes,
// where a high surrogate escape must be completed by a low surrogate escape
// within the same string; values the claims type does not name are skipped.
type claimsReader struct {
	data           []byte
	pos            int
	remainingDepth uint8
}

// decodeClaimsTxHash reads payload as the claims object and returns its
// transaction_hash value, decoded.
func decodeClaimsTxHash(payload []byte) ([]byte, bool) {
	r := claimsReader{data: payload, remainingDepth: claimsMaxDepth}
	txHash, ok := r.claims()
	if !ok {
		return nil, false
	}
	if _, more := r.peek(); more {
		return nil, false
	}
	return txHash, true
}

// peek skips whitespace and returns the next byte.
func (r *claimsReader) peek() (byte, bool) {
	for r.pos < len(r.data) {
		switch c := r.data[r.pos]; c {
		case ' ', '\n', '\t', '\r':
			r.pos++
		default:
			return c, true
		}
	}
	return 0, false
}

// enter opens an array or object at r.pos.
func (r *claimsReader) enter() bool {
	r.remainingDepth--
	if r.remainingDepth == 0 {
		return false
	}
	r.pos++
	return true
}

func (r *claimsReader) leave() { r.remainingDepth++ }

// claims reads the top-level object.
func (r *claimsReader) claims() ([]byte, bool) {
	if c, ok := r.peek(); !ok || c != '{' {
		return nil, false
	}
	if !r.enter() {
		return nil, false
	}
	var txHash []byte
	found := false
	first := true
	for {
		key, more, ok := r.nextKey(&first)
		if !ok {
			return nil, false
		}
		if !more {
			break
		}
		if !r.colon() {
			return nil, false
		}
		if string(key) != jwtTxHashClaim {
			if !r.skipValue() {
				return nil, false
			}
			continue
		}
		if found {
			return nil, false
		}
		found = true
		s, ok := r.stringValue()
		if !ok {
			return nil, false
		}
		if txHash, ok = decodeBinaryClaim(string(s)); !ok {
			return nil, false
		}
	}
	// nextKey stopped at the closing brace
	r.leave()
	r.pos++
	if !found {
		return nil, false
	}
	return txHash, true
}

// nextKey reads the next member name of an object, or reports the end of
// the object without consuming the closing brace.
func (r *claimsReader) nextKey(first *bool) (key []byte, more, ok bool) {
	c, ok := r.peek()
	if !ok {
		return nil, false, false
	}
	switch {
	case c == '}':
		return nil, false, true
	case c == ',' && !*first:
		r.pos++
		if c, ok = r.peek(); !ok {
			return nil, false, false
		}
	case *first:
		*first = false
	default:
		return nil, false, false
	}
	if c != '"' {
		return nil, false, false
	}
	key, ok = r.stringValue()
	return key, ok, ok
}

func (r *claimsReader) colon() bool {
	if c, ok := r.peek(); !ok || c != ':' {
		return false
	}
	r.pos++
	return true
}

// skipValue reads and discards one value.
func (r *claimsReader) skipValue() bool {
	c, ok := r.peek()
	if !ok {
		return false
	}
	switch c {
	case '"':
		_, ok := r.stringValue()
		return ok
	case '[':
		return r.skipArray()
	case '{':
		return r.skipObject()
	case ',', '}', ']':
		return false
	}
	// Any other value (number, literal) is consumed up to the next
	// delimiter without being checked.
	for r.pos < len(r.data) {
		switch r.data[r.pos] {
		case ',', '}', ']':
			return true
		}
		r.pos++
	}
	return false
}

func (r *claimsReader) skipArray() bool {
	if !r.enter() {
		return false
	}
	first := true
	for {
		c, ok := r.peek()
		if !ok {
			return false
		}
		switch {
		case c == ']':
			r.leave()
			r.pos++
			return true
		case c == ',':
			r.pos++
			if c, ok = r.peek(); !ok {
				return false
			}
		case first:
			first = false
		default:
			return false
		}
		if c == ']' || !r.skipValue() {
			return false
		}
	}
}

func (r *claimsReader) skipObject() bool {
	if !r.enter() {
		return false
	}
	first := true
	for {
		_, more, ok := r.nextKey(&first)
		if !ok {
			return false
		}
		if !more {
			r.leave()
			r.pos++
			return true
		}
		if !r.colon() || !r.skipValue() {
			return false
		}
	}
}

// stringValue reads a JSON string at r.pos (after optional whitespace) and
// returns its decoded bytes. A string without escapes is returned as a
// sub-slice of the payload.
func (r *claimsReader) stringValue() ([]byte, bool) {
	if c, ok := r.peek(); !ok || c != '"' {
		return nil, false
	}
	r.pos++
	start := r.pos
	for {
		i := bytes.IndexByte(r.data[r.pos:], '"')
		if i < 0 {
			return nil, false
		}
		end := r.pos + i
		// The quote is escaped when an odd run of backslashes precedes it.
		backslashes := 0
		for end-1-backslashes >= start && r.data[end-1-backslashes] == '\\' {
			backslashes++
		}
		r.pos = end + 1
		if backslashes%2 == 1 {
			continue
		}
		raw := r.data[start:end]
		if bytes.IndexByte(raw, '\\') >= 0 {
			return unescapeClaimString(raw)
		}
		if !utf8.Valid(raw) {
			return nil, false
		}
		return raw, true
	}
}

const (
	surrogateFirst    = 0xD800
	surrogateHighLast = 0xDBFF
	surrogateLowFirst = 0xDC00
	surrogateLast     = 0xDFFF
)

// unescapeClaimString decodes the body of a JSON string that contains at
// least one escape. A high surrogate escape stays pending until a low
// surrogate escape completes it; any unescaped byte or the end of the string
// while one is pending fails, as does a low surrogate without one.
func unescapeClaimString(raw []byte) ([]byte, bool) {
	out := make([]byte, 0, len(raw))
	inEscape, inUnicode := false, false
	var hex [4]byte
	hexLen := 0
	var high rune
	pending := false

	for _, b := range raw {
		if b <= 0x1F {
			return nil, false
		}
		switch {
		case inUnicode:
			if !isHexDigit(b) {
				return nil, false
			}
			hex[hexLen] = b
			hexLen++
			if hexLen < 4 {
				continue
			}
			cp := hexValue(hex)
			switch {
			case cp >= surrogateFirst && cp <= surrogateLast && pending:
				if cp < surrogateLowFirst {
					return nil, false
				}
				out = utf8.AppendRune(out, 0x10000+((high-surrogateFirst)<<10|(cp-surrogateLowFirst)))
				pending = false
			case cp >= surrogateFirst && cp <= surrogateLast:
				if cp > surrogateHighLast {
					return nil, false
				}
				high, pending = cp, true
			default:
				out = utf8.AppendRune(out, cp)
			}
			hexLen, inUnicode, inEscape = 0, false, false
		case inEscape:
			switch b {
			case '"', '/', '\\':
				out = append(out, b)
			case 'b':
				out = append(out, '\b')
			case 'f':
				out = append(out, '\f')
			case 'n':
				out = append(out, '\n')
			case 'r':
				out = append(out, '\r')
			case 't':
				out = append(out, '\t')
			case 'u':
				inUnicode = true
				continue
			default:
				return nil, false
			}
			inEscape = false
		case b == '\\':
			inEscape = true
		default:
			if pending {
				return nil, false
			}
			out = append(out, b)
		}
	}
	if inEscape || pending || !utf8.Valid(out) {
		return nil, false
	}
	return out, true
}

func isHexDigit(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F')
}

func hexValue(h [4]byte) rune {
	var v rune
	for _, b := range h {
		v <<= 4
		switch {
		case b >= '0' && b <= '9':
			v |= rune(b - '0')
		case b >= 'a' && b <= 'f':
			v |= rune(b-'a') + 10
		default:
			v |= rune(b-'A') + 10
		}
	}
	return v
}
