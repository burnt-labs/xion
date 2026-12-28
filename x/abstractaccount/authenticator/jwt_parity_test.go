package authenticator_test

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cloudflare/circl/sign/mldsa/mldsa65"
	"github.com/stretchr/testify/require"

	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/bech32"
	signingtypes "github.com/cosmos/cosmos-sdk/types/tx/signing"

	"github.com/burnt-labs/xion/x/abstractaccount/authenticator"
	"github.com/burnt-labs/xion/x/abstractaccount/internal/parity"
	"github.com/burnt-labs/xion/x/abstractaccount/types"
)

// accountCodes are the deployed account codes in the parity harness.
var accountCodes = []struct{ label, checksum, chainID string }{
	{"mainnet-1", "5e0f49f9686fad66c132031ec6a43ec63ad84a2b6c8a35c555542ac84fc03708", "xion-mainnet-1"},
	{"mainnet-5", "fefa4d0c57f6ca47a5d89c6f077a176d26027db4eefa758a929dd4c4aaf17d1b", "xion-mainnet-1"},
	{"mainnet-55", "6fd7aa76aa9ed8e6f55d16093ee64611ccfb9743ac5a07b71ad4acb342af0ebf", "xion-mainnet-1"},
	{"testnet-1", "fc06f022c95172f54ad05bc07214f50572cdf684459eadd4f58a765524567db8", "xion-testnet-2"},
	{"testnet-21", "d60581309eadf27a366f35eeffe364c40ce49f0bb4165a5ad03c1104983bf82f", "xion-testnet-2"},
	{"testnet-95", "2b762f3ac65381f39dff37e08f5a0ccd7ab0e6c72e33cf4636f2261136f329bc", "xion-testnet-2"},
	{"testnet-1880", "d27a379ff65eb47a9e538e3a3d46101de2a6c0b86ba3d0bf014c0403849414e6", "xion-testnet-2"},
}

// jwtBlockTime is the block time of the generated JWT cases.
var jwtBlockTime = time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)

// jwtIssuer signs compact JWTs for one x/jwk audience.
type jwtIssuer struct {
	name string // distinguishes accounts and case ids
	aud  string
	sub  string
	alg  string
	key  string // the x/jwk audience key
	sign func(signingInput []byte) []byte
}

func rs256Issuer(t testing.TB) jwtIssuer {
	t.Helper()
	sk, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	return jwtIssuer{
		name: "rs256",
		aud:  "jwt-parity-rs256",
		sub:  "jwt-parity-subject",
		alg:  "RS256",
		key: fmt.Sprintf(`{"kty":"RSA","alg":"RS256","use":"sig","n":"%s","e":"AQAB"}`,
			base64.RawURLEncoding.EncodeToString(sk.N.Bytes())),
		sign: func(in []byte) []byte {
			digest := sha256.Sum256(in)
			sig, err := rsa.SignPKCS1v15(nil, sk, crypto.SHA256, digest[:])
			if err != nil {
				panic(err)
			}
			return sig
		},
	}
}

// mldsaIssuer signs deterministically, so a fuzz input reproduces exactly.
func mldsaIssuer() jwtIssuer {
	pk, sk := mldsa65.NewKeyFromSeed(&[32]byte{0x5a})
	return jwtIssuer{
		name: "mldsa65",
		aud:  "jwt-parity-mldsa65",
		sub:  "jwt-parity-subject",
		alg:  "ML-DSA-65",
		key:  fmt.Sprintf(`{"kty":"AKP","alg":"ML-DSA-65","pub":"%s"}`, base64.RawURLEncoding.EncodeToString(pk.Bytes())),
		sign: func(in []byte) []byte {
			sig := make([]byte, mldsa65.SignatureSize)
			if err := mldsa65.SignTo(sk, in, nil, false, sig); err != nil {
				panic(err)
			}
			return sig
		},
	}
}

// header is the encoded protected header.
func (iss jwtIssuer) header() string {
	return base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"` + iss.alg + `","typ":"JWT"}`))
}

// tokenSegment signs header.segment, with segment used exactly as given.
func (iss jwtIssuer) tokenSegment(segment string) string {
	input := iss.header() + "." + segment
	return input + "." + base64.RawURLEncoding.EncodeToString(iss.sign([]byte(input)))
}

// token signs payload, encoded as unpadded base64url.
func (iss jwtIssuer) token(payload string) string {
	return iss.tokenSegment(base64.RawURLEncoding.EncodeToString([]byte(payload)))
}

// claims are the registered claims every valid token carries, without braces.
func (iss jwtIssuer) claims() string {
	iat := jwtBlockTime.Add(-time.Minute).Unix()
	return fmt.Sprintf(`"aud":%q,"sub":%q,"iat":%d,"nbf":%d,"exp":%d`,
		iss.aud, iss.sub, iat, iat, jwtBlockTime.Add(time.Hour).Unix())
}

func (iss jwtIssuer) authenticatorJSON() json.RawMessage {
	bz, err := json.Marshal(map[string]any{"Jwt": map[string]any{"aud": iss.aud, "sub": iss.sub}})
	if err != nil {
		panic(err)
	}
	return bz
}

// account is the harness account of the issuer on one code.
func (iss jwtIssuer) account(code string) string {
	sum := sha256.Sum256([]byte("jwt-parity/" + iss.name + "/" + code))
	addr, err := bech32.ConvertAndEncode("xion", sum[:])
	if err != nil {
		panic(err)
	}
	return addr
}

// txHashClaim is the standard base64 of sha256(signBytes).
func txHashClaim(signBytes []byte) string {
	sum := sha256.Sum256(signBytes)
	return base64.StdEncoding.EncodeToString(sum[:])
}

// jwtCase builds a case for the issuer's account on code with the given
// credential (without the id byte).
func (iss jwtIssuer) jwtCase(code int, variant string, signBytes []byte, token, expect string) parity.Case {
	c := accountCodes[code]
	return parity.Case{
		ID:             c.label + ":jwt-" + iss.name + ":" + variant,
		Network:        "synthetic",
		CodeChecksum:   c.checksum,
		Account:        iss.account(c.label),
		Authenticators: map[string]json.RawMessage{"0": iss.authenticatorJSON()},
		ChainID:        c.chainID,
		BlockTime:      jwtBlockTime,
		SignMode:       signingtypes.SignMode_SIGN_MODE_DIRECT.String(),
		SignBytes:      signBytes,
		CredBytes:      append([]byte{0}, token...),
		JWKAudiences:   map[string]string{iss.aud: iss.key},
		Expect:         expect,
		Kind:           string(types.AuthenticatorJwt),
		Source:         "synthetic:jwt-parity/" + variant,
	}
}

// nativeJwtVerdict is the native verdict for c on the harness state.
func nativeJwtVerdict(h *parity.Harness, reg *authenticator.Registry, ctx sdk.Context, c parity.Case) authenticator.Verdict {
	account, err := sdk.AccAddressFromBech32(c.Account)
	if err != nil {
		panic(err)
	}
	k := h.App.AbstractAccountKeeper
	_, checksum, ok := k.AccountCodeChecksum(ctx, account)
	if !ok {
		panic("no contract at " + c.Account)
	}
	profile, ok := authenticator.ProfileForChecksum(checksum)
	if !ok {
		panic("unknown code " + hex.EncodeToString(checksum))
	}
	in := authenticator.Input{
		Ctx:       ctx,
		Account:   account,
		Profile:   profile,
		SignMode:  signingtypes.SignMode(signingtypes.SignMode_value[c.SignMode]),
		SignBytes: c.SignBytes,
		Cred:      c.CredBytes,
	}
	return authenticator.VerifyBeforeTx(in, k.NativeLookup(ctx, account), reg)
}

// jwtNative returns the harness's native side with x/jwk from the harness app.
func jwtNative(h *parity.Harness) parity.NativeFunc {
	reg := authenticator.NewRegistry(authenticator.Deps{JWK: h.App.JwkKeeper})
	return func(ctx sdk.Context, c parity.Case) bool {
		return nativeJwtVerdict(h, reg, ctx, c).Outcome == authenticator.OutcomeAccept
	}
}

// TestJwtParity compares native JWT verification with the deployed account
// codes over the shared corpus.
func TestJwtParity(t *testing.T) {
	cases := parity.LoadCorpus(t, string(types.AuthenticatorJwt), "synthetic", "mainnet", "testnet")
	require.NotEmpty(t, cases)
	h := parity.New(t, cases)
	h.Run(t, cases, jwtNative(h))
}

// jwtPayloadVariant is one payload shape, with the verdict every code except
// mainnet-1 returns for it.
type jwtPayloadVariant struct {
	name   string
	expect string
	// token builds the credential from the issuer, the registered claims and
	// the encoded sign-bytes hash.
	token func(iss jwtIssuer, claims, hash string) string
}

func payload(name, expect string, build func(claims, hash string) string) jwtPayloadVariant {
	return jwtPayloadVariant{name, expect, func(iss jwtIssuer, claims, hash string) string {
		return iss.token(build(claims, hash))
	}}
}

func nested(open, closing string, n int) string {
	return strings.Repeat(open, n) + "1" + strings.Repeat(closing, n)
}

// escapeAll writes every character of s as a \u escape.
func escapeAll(s string) string {
	var b strings.Builder
	for _, r := range s {
		fmt.Fprintf(&b, `\u%04x`, r)
	}
	return b.String()
}

func jwtPayloadVariants() []jwtPayloadVariant {
	accept, reject := parity.ExpectAccept, parity.ExpectReject
	withHash := func(claims, hashJSON string) string {
		return `{` + claims + `,"transaction_hash":` + hashJSON + `}`
	}
	member := func(extra string) func(claims, hash string) string {
		return func(claims, hash string) string { return `{` + claims + extra + `,"transaction_hash":"` + hash + `"}` }
	}
	hashValue := func(f func(hash string) string) func(claims, hash string) string {
		return func(claims, hash string) string { return withHash(claims, f(hash)) }
	}
	return []jwtPayloadVariant{
		payload("valid", accept, member("")),
		payload("hash-first", accept, func(claims, hash string) string {
			return `{"transaction_hash":"` + hash + `",` + claims + `}`
		}),
		payload("whitespace", accept, func(claims, hash string) string {
			return "{ \n\t" + claims + " ,\r\n \"transaction_hash\" : \"" + hash + "\" \n}\t \r\n"
		}),
		payload("hash-unpadded", accept, hashValue(func(h string) string { return `"` + strings.TrimRight(h, "=") + `"` })),
		payload("hash-escaped", accept, hashValue(func(h string) string { return `"` + escapeAll(h) + `"` })),
		payload("key-escaped", accept, func(claims, hash string) string {
			return `{` + claims + `,"transaction\u005fhash":"` + hash + `"}`
		}),
		payload("number-members", accept, member(`,"f":1.5,"e":-1e5,"z":-0,"big":123456789012345678901234567890,"neg":-123456789012345678901234567890`)),
		payload("literal-members", accept, member(`,"n":null,"t":true,"f":false`)),
		payload("nested-members", accept, member(`,"o":{"a":[1,{"b":null},"c"],"transaction_hash":5},"a":[],"e":{}`)),
		payload("duplicate-other-member", accept, member(`,"x":1,"x":"2"`)),
		payload("empty-key", accept, member(`,"":1`)),
		payload("escaped-strings", accept, member(`,"s":"a\"b\\c\/d\b\f\n\r\t\u0000\u00e9","\u0041":"k"`)),
		payload("utf8-strings", accept, member(`,"s":"héllo ☃ `+"\u0085\x7f\uffff"+`"`)),
		payload("surrogate-pair", accept, member(`,"s":"\ud83d\ude00"`)),
		payload("surrogate-pair-interleaved", accept, member(`,"s":"\ud83d\u0041\n\ude00"`)),
		payload("depth-127", accept, member(`,"a":`+nested("[", "]", 126)+`,"o":`+nested(`{"k":`, "}", 126))),
		payload("depth-128-array", reject, member(`,"a":`+nested("[", "]", 127))),
		payload("depth-128-object", reject, member(`,"o":`+nested(`{"k":`, "}", 127))),
		payload("lone-high-surrogate", reject, member(`,"s":"\ud83d"`)),
		payload("lone-high-surrogate-then-char", reject, member(`,"s":"\ud83dA"`)),
		payload("lone-high-surrogate-then-escape", reject, member(`,"s":"\ud83d\n"`)),
		payload("lone-low-surrogate", reject, member(`,"s":"\ude00"`)),
		payload("two-high-surrogates", reject, member(`,"s":"\ud83d\ud83d"`)),
		payload("lone-surrogate-key", reject, member(`,"\ud83d":1`)),
		payload("invalid-utf8", reject, member(`,"s":"a`+"\xff"+`b"`)),
		payload("overlong-utf8", reject, member(`,"s":"`+"\xc0\xaf"+`"`)),
		payload("utf8-surrogate", reject, member(`,"s":"`+"\xed\xa0\x80"+`"`)),
		payload("trailing-characters", reject, func(claims, hash string) string { return withHash(claims, `"`+hash+`"`) + "x" }),
		payload("two-objects", reject, func(claims, hash string) string { return withHash(claims, `"`+hash+`"`) + "{}" }),
		payload("hash-missing", reject, func(claims, _ string) string { return `{` + claims + `}` }),
		payload("hash-nested-only", reject, func(claims, hash string) string {
			return `{` + claims + `,"o":{"transaction_hash":"` + hash + `"}}`
		}),
		payload("hash-key-case", reject, func(claims, hash string) string {
			return `{` + claims + `,"Transaction_hash":"` + hash + `"}`
		}),
		payload("hash-duplicate", reject, member(`,"transaction_hash":"AAAA"`)),
		payload("hash-duplicate-escaped", reject, func(claims, hash string) string {
			return `{` + claims + `,"transaction_hash":"` + hash + `","transaction\u005fhash":"` + hash + `"}`
		}),
		payload("hash-null", reject, hashValue(func(string) string { return `null` })),
		payload("hash-number", reject, hashValue(func(string) string { return `5` })),
		payload("hash-array", reject, hashValue(func(h string) string { return `["` + h + `"]` })),
		payload("hash-object", reject, hashValue(func(h string) string { return `{"a":"` + h + `"}` })),
		payload("hash-empty", reject, hashValue(func(string) string { return `""` })),
		payload("hash-newline", reject, hashValue(func(h string) string { return `"` + h[:20] + `\n` + h[20:] + `"` })),
		payload("hash-carriage-return", reject, hashValue(func(h string) string { return `"` + h[:20] + `\r` + h[20:] + `"` })),
		payload("hash-space", reject, hashValue(func(h string) string { return `"` + h[:20] + ` ` + h[20:] + `"` })),
		payload("hash-extra-padding", reject, hashValue(func(h string) string { return `"` + h + `="` })),
		payload("hash-url-alphabet", reject, hashValue(func(h string) string {
			return `"` + strings.NewReplacer("+", "-", "/", "_").Replace(h) + `"`
		})),
		payload("hash-noncanonical-bits", reject, hashValue(func(h string) string {
			const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
			return `"` + h[:42] + string(alphabet[strings.IndexByte(alphabet, h[42])|1]) + `="`
		})),
		payload("hash-wrong", reject, hashValue(func(string) string { return `"` + txHashClaim([]byte("other")) + `"` })),
		{"payload-padded", reject, func(iss jwtIssuer, claims, hash string) string {
			return iss.tokenSegment(encodedPayload(claims, hash, base64.URLEncoding, func(seg string) bool {
				return strings.HasSuffix(seg, "=")
			}))
		}},
		{"payload-std-alphabet", reject, func(iss jwtIssuer, claims, hash string) string {
			return iss.tokenSegment(encodedPayload(claims, hash, base64.RawStdEncoding, func(seg string) bool {
				return strings.ContainsAny(seg, "+/")
			}))
		}},
		{"payload-noncanonical-bits", reject, func(iss jwtIssuer, claims, hash string) string {
			const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
			seg := encodedPayload(claims, hash, base64.RawURLEncoding, func(seg string) bool { return len(seg)%4 != 0 })
			last := strings.IndexByte(alphabet, seg[len(seg)-1])
			return iss.tokenSegment(seg[:len(seg)-1] + string(alphabet[last|1]))
		}},
		{"payload-line-break", reject, func(iss jwtIssuer, claims, hash string) string {
			seg := base64.RawURLEncoding.EncodeToString([]byte(withHash(claims, `"`+hash+`"`)))
			return iss.tokenSegment(seg[:20] + "\n" + seg[20:])
		}},
		{"token-surrounding-space", accept, func(iss jwtIssuer, claims, hash string) string {
			return " " + iss.token(withHash(claims, `"`+hash+`"`)) + " "
		}},
		{"token-not-utf8", reject, func(iss jwtIssuer, claims, hash string) string {
			tok := iss.token(withHash(claims, `"`+hash+`"`))
			return tok[:10] + "\x80" + tok[10:]
		}},
		{"token-two-segments", reject, func(iss jwtIssuer, claims, hash string) string {
			tok := iss.token(withHash(claims, `"`+hash+`"`))
			return tok[:strings.LastIndexByte(tok, '.')]
		}},
		{"token-four-segments", reject, func(iss jwtIssuer, claims, hash string) string {
			return iss.token(withHash(claims, `"`+hash+`"`)) + ".x"
		}},
		{"token-json-serialization", reject, func(iss jwtIssuer, claims, hash string) string {
			tok := strings.Split(iss.token(withHash(claims, `"`+hash+`"`)), ".")
			return fmt.Sprintf(`{"payload":%q,"protected":%q,"signature":%q}`, tok[1], tok[0], tok[2])
		}},
		{"token-expired", reject, func(iss jwtIssuer, _, hash string) string {
			iat := jwtBlockTime.Add(-2 * time.Hour).Unix()
			return iss.token(fmt.Sprintf(`{"aud":%q,"sub":%q,"iat":%d,"exp":%d,"transaction_hash":"%s"}`,
				iss.aud, iss.sub, iat, jwtBlockTime.Add(-time.Hour).Unix(), hash))
		}},
		{"token-other-subject", reject, func(iss jwtIssuer, _, hash string) string {
			iat := jwtBlockTime.Add(-time.Minute).Unix()
			return iss.token(fmt.Sprintf(`{"aud":%q,"sub":"someone-else","iat":%d,"exp":%d,"transaction_hash":"%s"}`,
				iss.aud, iat, jwtBlockTime.Add(time.Hour).Unix(), hash))
		}},
	}
}

// encodedPayload encodes a valid payload with enc, growing a filler member
// until ok accepts the encoding.
func encodedPayload(claims, hash string, enc *base64.Encoding, ok func(seg string) bool) string {
	for filler := "~"; ; filler += "~" {
		seg := enc.EncodeToString([]byte(`{` + claims + `,"p":"` + filler + `","transaction_hash":"` + hash + `"}`))
		if ok(seg) {
			return seg
		}
	}
}

// jwtSignBytes returns sign bytes for a variant whose sha256 encodes with a
// '+' or '/' in the first 42 characters, so that alphabet variants differ.
func jwtSignBytes(variant string) []byte {
	for i := 0; ; i++ {
		sb := []byte(fmt.Sprintf("jwt parity sign bytes %s %d", variant, i))
		if strings.ContainsAny(txHashClaim(sb)[:42], "+/") {
			return sb
		}
	}
}

// jwtPayloadCases returns every variant for every code, for each issuer.
func jwtPayloadCases(issuers ...jwtIssuer) []parity.Case {
	var cases []parity.Case
	for _, iss := range issuers {
		for _, v := range jwtPayloadVariants() {
			sb := jwtSignBytes(v.name)
			tok := v.token(iss, iss.claims(), txHashClaim(sb))
			for i, code := range accountCodes {
				expect := v.expect
				if code.label == "mainnet-1" {
					expect = parity.ExpectReject
				}
				cases = append(cases, iss.jwtCase(i, v.name, sb, tok, expect))
			}
		}
	}
	return cases
}

// TestJwtParityPayloadGrammar runs payload shapes around the claims reader's
// rules through every deployed code and the native verifier.
func TestJwtParityPayloadGrammar(t *testing.T) {
	cases := jwtPayloadCases(rs256Issuer(t), mldsaIssuer())
	h := parity.New(t, cases)
	h.Run(t, cases, jwtNative(h))
}

// TestJwtMainnet1RejectsVerifiedTokens shows the behaviour behind
// Profile.JWTQueryBroken: code 1 rejects a token that x/jwk verifies and the
// other codes accept, because x/jwk's ValidateJWT response does not decode
// into code 1's response type.
func TestJwtMainnet1RejectsVerifiedTokens(t *testing.T) {
	iss := rs256Issuer(t)
	sb := jwtSignBytes("valid")
	tok := iss.token(`{` + iss.claims() + `,"transaction_hash":"` + txHashClaim(sb) + `"}`)
	code1 := iss.jwtCase(0, "valid", sb, tok, parity.ExpectReject)
	code5 := iss.jwtCase(1, "valid", sb, tok, parity.ExpectAccept)
	h := parity.New(t, []parity.Case{code1, code5})

	ctx := h.CaseContext(code1)
	_, err := h.App.JwkKeeper.ParseAndVerifyJWT(ctx, iss.aud, iss.sub, tok)
	require.NoError(t, err, "x/jwk verifies the token")

	accept, _, err := h.ContractVerdict(code1)
	require.False(t, accept)
	require.ErrorContains(t, err, "unknown field `private_claims`, expected `privateClaims`")
	accept, _, err = h.ContractVerdict(code5)
	require.NoError(t, err)
	require.True(t, accept)

	reg := authenticator.NewRegistry(authenticator.Deps{JWK: h.App.JwkKeeper})
	v := nativeJwtVerdict(h, reg, h.CaseContext(code1), code1)
	require.Equal(t, authenticator.OutcomeReject, v.Outcome)
	require.Equal(t, authenticator.ReasonJWTRejected, v.Reason)

	// Without the profile flag the native side would accept on code 1.
	account := sdk.MustAccAddressFromBech32(code1.Account)
	profile, ok := authenticator.ProfileForChecksum(mustHex(t, code1.CodeChecksum))
	require.True(t, ok)
	require.True(t, profile.JWTQueryBroken)
	profile.JWTQueryBroken = false
	ctx = h.CaseContext(code1)
	v = authenticator.VerifyBeforeTx(authenticator.Input{
		Ctx: ctx, Account: account, Profile: profile, SignMode: signingtypes.SignMode_SIGN_MODE_DIRECT,
		SignBytes: code1.SignBytes, Cred: code1.CredBytes,
	}, h.App.AbstractAccountKeeper.NativeLookup(ctx, account), reg)
	require.Equal(t, authenticator.OutcomeAccept, v.Outcome)
}

func mustHex(t testing.TB, s string) []byte {
	t.Helper()
	bz, err := hex.DecodeString(s)
	require.NoError(t, err)
	return bz
}
