package authenticator_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/burnt-labs/xion/x/abstractaccount/authenticator"
	"github.com/burnt-labs/xion/x/abstractaccount/types"
)

// BenchmarkJwtPayloadReferenceSecp256k1 is the SDK's secp256k1 signature
// check, which the SDK prices at 1,000 gas: the reference the payload gas is
// set against.
func BenchmarkJwtPayloadReferenceSecp256k1(b *testing.B) {
	verify := secp256k1Reference(b)
	for b.Loop() {
		verify()
	}
}

// secp256k1Reference returns one SDK secp256k1 signature check.
func secp256k1Reference(b *testing.B) func() {
	b.Helper()
	sk := secp256k1.GenPrivKeyFromSecret([]byte("jwt payload gas reference"))
	msg := []byte(strings.Repeat("s", 300))
	sig, err := sk.Sign(msg)
	if err != nil {
		b.Fatal(err)
	}
	pk := sk.PubKey()
	return func() {
		if !pk.VerifySignature(msg, sig) {
			b.Fatal("signature does not verify")
		}
	}
}

// secp256k1Equivalent is 1,000 gas times the median ratio of f's time to the
// reference's, timed in alternating rounds so machine load affects both
// alike.
func secp256k1Equivalent(f, ref func()) float64 {
	const rounds, perRound = 31, 50
	timeOf := func(g func()) time.Duration {
		start := time.Now()
		for range perRound {
			g()
		}
		return time.Since(start)
	}
	ratios := make([]float64, rounds)
	for i := range ratios {
		ratios[i] = float64(timeOf(f)) / float64(timeOf(ref))
	}
	slices.Sort(ratios)
	return 1000 * ratios[rounds/2]
}

// BenchmarkVerifyJwtPayload times the Jwt verifier's own work (UTF-8 check,
// payload decoding and reading, hash comparison) with x/jwk answering at
// once, for token sizes from a typical RS256 login token to the x/jwk limit.
func BenchmarkVerifyJwtPayload(b *testing.B) {
	v, ok := authenticator.NewRegistry(authenticator.Deps{JWK: acceptingJWK()}).Lookup(types.AuthenticatorJwt)
	if !ok {
		b.Fatal("no Jwt verifier")
	}
	sb := []byte(strings.Repeat("b", 300))
	hash := txHashClaim(sb)
	in := authenticator.Input{Ctx: sdk.Context{}, SignBytes: sb}

	member := func(name string, value string) string { return `,"` + name + `":` + value }
	shapes := []struct {
		name  string
		extra func(n int) string // members adding about n payload bytes
	}{
		{"plain", func(n int) string { return member("p", `"`+strings.Repeat("a", n)+`"`) }},
		{"escaped", func(n int) string { return member("p", `"`+strings.Repeat(`\u00e9`, n/6)+`"`) }},
		{"short-escapes", func(n int) string { return member("p", `"`+strings.Repeat(`\t`, n/2)+`"`) }},
		{"containers", func(n int) string { return member("p", "["+strings.Repeat("[],", n/3)+"0]") }},
		{"members", func(n int) string { return member("p", "{"+strings.Repeat(`"":0,`, n/5)+`"":0}`) }},
		{"nested", func(n int) string {
			return member("p", strings.Repeat(`[1,{"k":`, 50)+"0"+strings.Repeat("}]", 50)) + member("q", `"`+strings.Repeat("a", max(n-800, 0))+`"`)
		}},
		{"numbers", func(n int) string { return member("p", "["+strings.Repeat("-1.5e3,", n/7)+"0]") }},
	}
	// payload sizes chosen so the tokens are about 0.6, 4.7 and 16 KiB
	for _, size := range []int{300, 3300, 11800} {
		for _, s := range shapes {
			payload := `{"aud":"a","sub":"s","iat":1,"exp":2` + s.extra(size) + `,"transaction_hash":"` + hash + `"}`
			token := []byte(unsignedToken(payload))
			b.Run(fmt.Sprintf("%s/%dB", s.name, len(token)), func(b *testing.B) {
				verify := func() {
					if outcome, reason := v.Verify(in, jwtAuthenticator, token); outcome != authenticator.OutcomeAccept {
						b.Fatal(reason)
					}
				}
				for b.Loop() {
					verify()
				}
				b.ReportMetric(float64(v.Gas(jwtAuthenticator, token)), "gas")
				b.ReportMetric(secp256k1Equivalent(verify, secp256k1Reference(b)), "secp256k1-gas")
			})
		}
	}
}
