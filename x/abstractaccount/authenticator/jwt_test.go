package authenticator_test

import (
	"encoding/base64"
	"errors"
	"testing"
	"time"

	"github.com/lestrrat-go/jwx/v2/jwt"
	"github.com/stretchr/testify/require"

	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	signingtypes "github.com/cosmos/cosmos-sdk/types/tx/signing"

	xionapp "github.com/burnt-labs/xion/app"
	"github.com/burnt-labs/xion/x/abstractaccount/authenticator"
	"github.com/burnt-labs/xion/x/abstractaccount/types"
	jwktypes "github.com/burnt-labs/xion/x/jwk/types"
)

// fakeJWK answers ParseAndVerifyJWT with a configured result and records the
// arguments.
type fakeJWK struct {
	token jwt.Token
	err   error
	calls int
	aud   string
	sub   string
	jwt   string
}

func (f *fakeJWK) ParseAndVerifyJWT(_ sdk.Context, aud, sub, compact string) (jwt.Token, error) {
	f.calls++
	f.aud, f.sub, f.jwt = aud, sub, compact
	return f.token, f.err
}

func acceptingJWK() *fakeJWK { return &fakeJWK{token: jwt.New()} }

var jwtAuthenticator = authenticator.Authenticator{Kind: types.AuthenticatorJwt, Aud: "aud", Sub: "sub"}

// profileNamed returns the profile of one of the deployed codes.
func profileNamed(t testing.TB, name string) authenticator.Profile {
	t.Helper()
	for _, c := range accountCodes {
		if c.label == name {
			p, ok := authenticator.ProfileForChecksum(mustHex(t, c.checksum))
			require.True(t, ok)
			return p
		}
	}
	t.Fatalf("no code %s", name)
	return authenticator.Profile{}
}

// verifyJwt runs the envelope and the Jwt verifier for token under profile.
func verifyJwt(t testing.TB, jwk authenticator.JWKVerifier, ctx sdk.Context, profile authenticator.Profile, a authenticator.Authenticator, signBytes []byte, token string) authenticator.Verdict {
	t.Helper()
	reg := authenticator.NewRegistry(authenticator.Deps{JWK: jwk})
	lookup := func(id uint8) (authenticator.Authenticator, bool, error) { return a, id == 3, nil }
	return authenticator.VerifyBeforeTx(authenticator.Input{
		Ctx:       ctx,
		Profile:   profile,
		SignMode:  signingtypes.SignMode_SIGN_MODE_DIRECT,
		SignBytes: signBytes,
		Cred:      append([]byte{3}, token...),
	}, lookup, reg)
}

// unsignedToken is header.payload.signature with a placeholder signature;
// the fake x/jwk does not check it.
func unsignedToken(payload string) string {
	return tokenWithSegment(base64.RawURLEncoding.EncodeToString([]byte(payload)))
}

// placeholderSignature keeps short test tokens above the credential minimum.
const placeholderSignature = "c2lnbmF0dXJlIGJ5dGVzIGZvciB0aGUgdGVzdCB0b2tlbiwgbG9uZyBlbm91Z2g"

// tokenWithSegment is a token whose payload segment is seg, as given.
func tokenWithSegment(seg string) string {
	return "eyJhbGciOiJSUzI1NiJ9." + seg + "." + placeholderSignature
}

func TestJwtVerifierRegistration(t *testing.T) {
	_, ok := authenticator.NewRegistry(authenticator.Deps{}).Lookup(types.AuthenticatorJwt)
	require.False(t, ok, "no Jwt verifier without x/jwk")

	v, ok := authenticator.NewRegistry(authenticator.Deps{JWK: acceptingJWK()}).Lookup(types.AuthenticatorJwt)
	require.True(t, ok)
	require.Equal(t, types.AuthenticatorJwt, v.Kind())
}

func TestJwtVerifierProfiles(t *testing.T) {
	for _, c := range accountCodes {
		p := profileNamed(t, c.label)
		require.Equal(t, c.label == "mainnet-1", p.JWTQueryBroken, c.label)
	}
}

func TestJwtVerifierWithFakeJWK(t *testing.T) {
	sb := []byte("sign bytes")
	hash := txHashClaim(sb)
	valid := unsignedToken(`{"sub":"sub","transaction_hash":"` + hash + `"}`)
	profile := profileNamed(t, "mainnet-5")

	t.Run("accepts", func(t *testing.T) {
		jwk := acceptingJWK()
		v := verifyJwt(t, jwk, sdk.Context{}, profile, jwtAuthenticator, sb, valid)
		require.Equal(t, authenticator.OutcomeAccept, v.Outcome)
		require.Equal(t, authenticator.ReasonOK, v.Reason)
		require.Equal(t, types.AuthenticatorJwt, v.Kind)
		require.Equal(t, uint8(3), v.AuthenticatorID)
		require.Equal(t, 1, jwk.calls)
		require.Equal(t, "aud", jwk.aud)
		require.Equal(t, "sub", jwk.sub)
		require.Equal(t, valid, jwk.jwt)
	})

	t.Run("rejects an x/jwk error", func(t *testing.T) {
		jwk := &fakeJWK{token: jwt.New(), err: errors.New("bad token")}
		v := verifyJwt(t, jwk, sdk.Context{}, profile, jwtAuthenticator, sb, valid)
		require.Equal(t, authenticator.OutcomeReject, v.Outcome)
		require.Equal(t, authenticator.ReasonJWTRejected, v.Reason)
	})

	t.Run("rejects a missing token without an error", func(t *testing.T) {
		v := verifyJwt(t, &fakeJWK{}, sdk.Context{}, profile, jwtAuthenticator, sb, valid)
		require.Equal(t, authenticator.OutcomeReject, v.Outcome)
		require.Equal(t, authenticator.ReasonJWTRejected, v.Reason)
	})

	t.Run("rejects a credential that is not UTF-8 before x/jwk", func(t *testing.T) {
		jwk := acceptingJWK()
		bad := valid[:10] + "\x80" + valid[10:]
		var v authenticator.Verdict
		require.NotPanics(t, func() { v = verifyJwt(t, jwk, sdk.Context{}, profile, jwtAuthenticator, sb, bad) })
		require.Equal(t, authenticator.ReasonJWTNotUTF8, v.Reason)
		require.Zero(t, jwk.calls)
	})

	t.Run("rejects every token on a code whose x/jwk response does not decode", func(t *testing.T) {
		jwk := acceptingJWK()
		v := verifyJwt(t, jwk, sdk.Context{}, profileNamed(t, "mainnet-1"), jwtAuthenticator, sb, valid)
		require.Equal(t, authenticator.OutcomeReject, v.Outcome)
		require.Equal(t, authenticator.ReasonJWTRejected, v.Reason)
		require.Equal(t, 1, jwk.calls, "x/jwk is still asked, as the contract asks it")
	})

	t.Run("records payload gas", func(t *testing.T) {
		v := verifyJwt(t, acceptingJWK(), sdk.Context{}, profile, jwtAuthenticator, sb, valid)
		require.Equal(t, authenticator.JWTPayloadBaseGas+authenticator.JWTPayloadGasPerKiB, v.Gas)
	})
}

// TestJwtVerifierPayload covers the payload rules with an accepting x/jwk:
// each case states the reason native verification returns.
func TestJwtVerifierPayload(t *testing.T) {
	sb := []byte("sign bytes")
	hash := txHashClaim(sb)
	ok, payloadErr, txHashErr := authenticator.ReasonOK, authenticator.ReasonJWTPayload, authenticator.ReasonJWTTxHash
	claims := unsignedToken
	cases := []struct {
		name  string
		token string
		want  authenticator.Reason
	}{
		{"valid", claims(`{"transaction_hash":"` + hash + `"}`), ok},
		{"unpadded hash", claims(`{"transaction_hash":"` + hash[:43] + `"}`), ok},
		{"surrounding whitespace", claims(" \t\r\n{ \"transaction_hash\" : \"" + hash + "\" }\n"), ok},
		{"other members skipped", claims(`{"a":[1,[],{},{"b":[true,false,null,"s",-1.5e3]}],"c":{},"transaction_hash":"` + hash + `"}`), ok},
		{"escaped key and value", claims(`{"transaction\u005fhash":"` + escapeAll(hash) + `"}`), ok},
		{"interleaved surrogate pair", claims(`{"s":"\ud83d\u0041\t\ude00","transaction_hash":"` + hash + `"}`), ok},
		{"array leading comma", claims(`{"a":[,1],"transaction_hash":"` + hash + `"}`), ok},
		{"array missing comma", claims(`{"a":[,1 2],"transaction_hash":"` + hash + `"}`), ok},
		{"one segment", "eyJhbGciOiJSUzI1NiJ9" + placeholderSignature, payloadErr},
		{"two segments", "eyJhbGciOiJSUzI1NiJ9." + base64.RawURLEncoding.EncodeToString([]byte(`{"transaction_hash":"`+hash+`"}`)), ok},
		{"payload padded", tokenWithSegment(base64.URLEncoding.EncodeToString([]byte(`{"transaction_hash":"` + hash + `"}`))), payloadErr},
		{"payload line break", tokenWithSegment("eyJ0cmFuc2Fj\ndGlvbl9oYXNoIjoiIn0"), payloadErr},
		{"payload not base64", tokenWithSegment("!!!!"), payloadErr},
		{"payload not an object", claims(`["` + hash + `"]`), payloadErr},
		{"payload empty", tokenWithSegment(""), payloadErr},
		{"payload unterminated", claims(`{"transaction_hash":"` + hash + `"`), payloadErr},
		{"payload trailing characters", claims(`{"transaction_hash":"` + hash + `"}x`), payloadErr},
		{"missing hash", claims(`{"a":1}`), payloadErr},
		{"duplicate hash", claims(`{"transaction_hash":"` + hash + `","transaction_hash":"` + hash + `"}`), payloadErr},
		{"hash not a string", claims(`{"transaction_hash":["` + hash + `"]}`), payloadErr},
		{"hash unterminated string", claims(`{"transaction_hash":"` + hash), payloadErr},
		{"hash missing colon", claims(`{"transaction_hash" "` + hash + `"}`), payloadErr},
		{"hash line break", claims(`{"transaction_hash":"` + hash[:8] + `\n` + hash[8:] + `"}`), payloadErr},
		{"hash extra padding", claims(`{"transaction_hash":"` + hash + `="}`), payloadErr},
		{"hash padding only", claims(`{"transaction_hash":"===="}`), payloadErr},
		{"hash url alphabet", claims(`{"transaction_hash":"-_` + hash[2:] + `"}`), payloadErr},
		{"short value one padding byte", claims(`{"transaction_hash":"AA="}`), txHashErr},
		{"short value two padding bytes", claims(`{"transaction_hash":"AA=="}`), txHashErr},
		{"short value three padding bytes", claims(`{"transaction_hash":"AA==="}`), payloadErr},
		{"short value padding after full group", claims(`{"transaction_hash":"AAAA="}`), payloadErr},
		{"short value two data padding two", claims(`{"transaction_hash":"AAA=="}`), payloadErr},
		{"wrong hash", claims(`{"transaction_hash":"` + txHashClaim([]byte("other")) + `"}`), txHashErr},
		{"object trailing comma", claims(`{"transaction_hash":"` + hash + `",}`), payloadErr},
		{"object leading comma", claims(`{,"transaction_hash":"` + hash + `"}`), payloadErr},
		{"object missing comma", claims(`{"a":1 "transaction_hash":"` + hash + `"}`), payloadErr},
		{"object key not a string", claims(`{a:1,"transaction_hash":"` + hash + `"}`), payloadErr},
		{"object unterminated", claims(`{"transaction_hash":"` + hash + `",`), payloadErr},
		{"nested object trailing comma", claims(`{"o":{"a":1,},"transaction_hash":"` + hash + `"}`), payloadErr},
		{"nested object missing colon", claims(`{"o":{"a" 1},"transaction_hash":"` + hash + `"}`), payloadErr},
		{"nested object unterminated", claims(`{"o":{"a":1`), payloadErr},
		{"array trailing comma", claims(`{"a":[1,],"transaction_hash":"` + hash + `"}`), payloadErr},
		{"array unterminated", claims(`{"a":[1`), payloadErr},
		{"array after comma unterminated", claims(`{"a":[1,`), payloadErr},
		{"array element missing", claims(`{"a":[1,,2],"transaction_hash":"` + hash + `"}`), payloadErr},
		{"array second element without comma", claims(`{"a":["x" "y"],"transaction_hash":"` + hash + `"}`), payloadErr},
		{"value missing", claims(`{"a":,"transaction_hash":"` + hash + `"}`), payloadErr},
		{"value unterminated", claims(`{"a":1`), payloadErr},
		{"value eof", claims(`{"a":`), payloadErr},
		{"skipped string not UTF-8", claims(`{"a":"` + "\xff" + `","transaction_hash":"` + hash + `"}`), payloadErr},
		{"escaped string not UTF-8", claims(`{"a":"\n` + "\xff" + `","transaction_hash":"` + hash + `"}`), payloadErr},
		{"control character in escaped string", claims(`{"a":"\n` + "\x01" + `","transaction_hash":"` + hash + `"}`), payloadErr},
		{"unknown escape", claims(`{"a":"\x","transaction_hash":"` + hash + `"}`), payloadErr},
		{"short unicode escape", claims(`{"a":"\u12g4","transaction_hash":"` + hash + `"}`), payloadErr},
		{"escape at end", claims(`{"a":"\`), payloadErr},
		{"lone high surrogate", claims(`{"a":"\ud800","transaction_hash":"` + hash + `"}`), payloadErr},
		{"lone low surrogate", claims(`{"a":"\udc00","transaction_hash":"` + hash + `"}`), payloadErr},
		{"two high surrogates", claims(`{"a":"\ud800\udbff","transaction_hash":"` + hash + `"}`), payloadErr},
		{"high surrogate then character", claims(`{"a":"\ud800x","transaction_hash":"` + hash + `"}`), payloadErr},
		{"upper-case hex surrogate pair", claims(`{"a":"\uD83D\uDE00","transaction_hash":"` + hash + `"}`), ok},
		{"depth 127", claims(`{"a":` + nested("[", "]", 126) + `,"transaction_hash":"` + hash + `"}`), ok},
		{"depth 128", claims(`{"a":` + nested("[", "]", 127) + `,"transaction_hash":"` + hash + `"}`), payloadErr},
		{"object depth 128", claims(`{"a":` + nested(`{"k":`, "}", 127) + `,"transaction_hash":"` + hash + `"}`), payloadErr},
	}
	profile := profileNamed(t, "mainnet-55")
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v := verifyJwt(t, acceptingJWK(), sdk.Context{}, profile, jwtAuthenticator, sb, tc.token)
			require.Equal(t, tc.want, v.Reason)
		})
	}
}

func TestJwtVerifierGas(t *testing.T) {
	v, ok := authenticator.NewRegistry(authenticator.Deps{JWK: acceptingJWK()}).Lookup(types.AuthenticatorJwt)
	require.True(t, ok)
	base, perKiB := authenticator.JWTPayloadBaseGas, authenticator.JWTPayloadGasPerKiB
	for _, tc := range []struct {
		size int
		want uint64
	}{
		{0, base},
		{1, base + perKiB},
		{1024, base + perKiB},
		{1025, base + 2*perKiB},
		{jwktypes.MaxJWTSize, base + 16*perKiB},
		{4 * jwktypes.MaxJWTSize, base + 16*perKiB},
	} {
		require.Equal(t, tc.want, v.Gas(jwtAuthenticator, make([]byte, tc.size)), tc.size)
	}
}

// TestJwtVerifierWithJwkKeeper verifies real tokens through the chain's
// x/jwk keeper, for an RS256 and an ML-DSA-65 audience.
func TestJwtVerifierWithJwkKeeper(t *testing.T) {
	app := xionapp.Setup(t)
	ctx := app.NewContext(false).WithBlockTime(jwtBlockTime)
	issuers := []jwtIssuer{rs256Issuer(t), mldsaIssuer()}
	for _, iss := range issuers {
		app.JwkKeeper.SetAudience(ctx, jwktypes.Audience{Aud: iss.aud, Key: iss.key, Admin: "admin"})
	}
	profile := profileNamed(t, "mainnet-5")
	sb := []byte("sign bytes for the real keeper")

	for _, iss := range issuers {
		a := authenticator.Authenticator{Kind: types.AuthenticatorJwt, Aud: iss.aud, Sub: iss.sub}
		valid := iss.token(`{` + iss.claims() + `,"transaction_hash":"` + txHashClaim(sb) + `"}`)
		run := func(a authenticator.Authenticator, ctx sdk.Context, token string) (authenticator.Verdict, uint64) {
			ctx = ctx.WithGasMeter(storetypes.NewGasMeter(10_000_000))
			v := verifyJwt(t, app.JwkKeeper, ctx, profile, a, sb, token)
			return v, ctx.GasMeter().GasConsumed()
		}

		t.Run(iss.name+" accepts", func(t *testing.T) {
			v, gas := run(a, ctx, valid)
			require.Equal(t, authenticator.OutcomeAccept, v.Outcome, v.Reason)
			require.GreaterOrEqual(t, gas, jwktypes.JWTVerifyBaseGas+uint64(len(valid)), "x/jwk charges its verification gas")
		})
		t.Run(iss.name+" rejects another subject", func(t *testing.T) {
			other := a
			other.Sub = "someone-else"
			v, _ := run(other, ctx, valid)
			require.Equal(t, authenticator.ReasonJWTRejected, v.Reason)
		})
		t.Run(iss.name+" rejects an expired token", func(t *testing.T) {
			v, _ := run(a, ctx.WithBlockTime(jwtBlockTime.Add(2*time.Hour)), valid)
			require.Equal(t, authenticator.ReasonJWTRejected, v.Reason)
		})
		t.Run(iss.name+" rejects other sign bytes", func(t *testing.T) {
			tok := iss.token(`{` + iss.claims() + `,"transaction_hash":"` + txHashClaim([]byte("other")) + `"}`)
			v, _ := run(a, ctx, tok)
			require.Equal(t, authenticator.ReasonJWTTxHash, v.Reason)
		})
	}
}
