package abstractaccount_test

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"fmt"
	mrand "math/rand"
	"testing"
	"time"

	circlmldsa65 "github.com/cloudflare/circl/sign/mldsa/mldsa65"
	"github.com/lestrrat-go/jwx/v2/jwa"
	"github.com/lestrrat-go/jwx/v2/jwk"
	"github.com/lestrrat-go/jwx/v2/jws"
	"github.com/stretchr/testify/require"

	xionapp "github.com/burnt-labs/xion/app"
	"github.com/burnt-labs/xion/x/abstractaccount/types"
	jwkkeeper "github.com/burnt-labs/xion/x/jwk/keeper"
	jwktypes "github.com/burnt-labs/xion/x/jwk/types"
)

// signerKey is one key a JWT can be signed with.
type signerKey struct {
	name string
	alg  string
	pq   bool
	jwk  func(kid string) string
	sign func(kid, payload string) string
}

func classicalKey(t *testing.T, name string, alg jwa.SignatureAlgorithm, priv, pub any) signerKey {
	t.Helper()
	return signerKey{
		name: name, alg: alg.String(),
		jwk: func(kid string) string {
			k, err := jwk.FromRaw(pub)
			require.NoError(t, err)
			require.NoError(t, k.Set("alg", alg))
			if kid != "" {
				require.NoError(t, k.Set("kid", kid))
			}
			bz, err := json.Marshal(k)
			require.NoError(t, err)
			return string(bz)
		},
		sign: func(kid, payload string) string {
			h := jws.NewHeaders()
			if kid != "" {
				require.NoError(t, h.Set("kid", kid))
			}
			bz, err := jws.Sign([]byte(payload), jws.WithKey(alg, priv, jws.WithProtectedHeaders(h)))
			require.NoError(t, err)
			return string(bz)
		},
	}
}

func pqSignerKey(t *testing.T, name string, seed byte) signerKey {
	t.Helper()
	pk, sk := circlmldsa65.NewKeyFromSeed(&[32]byte{seed})
	b64 := base64.RawURLEncoding.EncodeToString
	member := func(kid string) string {
		if kid == "" {
			return ""
		}
		return fmt.Sprintf(`,"kid":%q`, kid)
	}
	return signerKey{
		name: name, alg: "ML-DSA-65", pq: true,
		jwk: func(kid string) string {
			return fmt.Sprintf(`{"kty":"AKP","alg":"ML-DSA-65","pub":"%s"%s}`, b64(pk.Bytes()), member(kid))
		},
		sign: func(kid, payload string) string {
			in := b64([]byte(fmt.Sprintf(`{"alg":"ML-DSA-65"%s}`, member(kid)))) + "." + b64([]byte(payload))
			sig := make([]byte, circlmldsa65.SignatureSize)
			require.NoError(t, circlmldsa65.SignTo(sk, []byte(in), nil, false, sig))
			return in + "." + b64(sig)
		},
	}
}

func signerKeys(t *testing.T) []signerKey {
	t.Helper()
	r, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	e, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	edPub, ed, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	return []signerKey{
		classicalKey(t, "rsa", jwa.RS256, r, r.Public()),
		classicalKey(t, "rsa-pss", jwa.PS256, r, r.Public()),
		classicalKey(t, "ec", jwa.ES256, e, e.Public()),
		classicalKey(t, "okp", jwa.EdDSA, ed, edPub),
		pqSignerKey(t, "pq1", 1),
		pqSignerKey(t, "pq2", 2),
		pqSignerKey(t, "pq3", 3),
	}
}

// TestClassificationAgreesWithVerification drives an audience and its issuer
// through random histories. At every step it signs a token with every key under
// every kid (and without one) and asks x/jwk which verify. The class must be
// post-quantum exactly when at least one ML-DSA-65 token verifies and no other
// token does.
func TestClassificationAgreesWithVerification(t *testing.T) {
	app := xionapp.Setup(t)
	k, aak := app.JwkKeeper, app.AbstractAccountKeeper
	srv := jwkkeeper.NewMsgServerImpl(k)
	gov, admin := k.GetAuthority(), xionapp.RandomAccAddress().String()
	keys := signerKeys(t)
	kids := []string{"a", "b", "c"}
	raw := []byte(`{"Jwt":{"aud":"aud","sub":"user"}}`)

	type token struct {
		pq      bool
		what    string
		compact string
	}
	tokens := map[string][]token{}
	for _, iss := range []string{"", "https://one", "https://two"} {
		payload := `{"aud":"aud","sub":"user"}`
		if iss != "" {
			payload = fmt.Sprintf(`{"aud":"aud","sub":"user","iss":%q}`, iss)
		}
		for _, key := range keys {
			for _, kid := range append([]string{""}, kids...) {
				tokens[iss] = append(tokens[iss], token{key.pq, key.name + "/" + kid, key.sign(kid, payload)})
			}
		}
	}

	seen := map[string]int{}
	for seed := range int64(30) {
		rng := mrand.New(mrand.NewSource(seed))
		ctx, _ := app.NewContext(false).WithBlockTime(time.Unix(1_700_000_000, 0)).CacheContext()
		randSet := func(n int, pqOnly bool) string {
			perm, doc := rng.Perm(len(kids)), ""
			for i := range n {
				key := keys[rng.Intn(len(keys))]
				if pqOnly {
					key = keys[4+rng.Intn(3)]
				}
				if i > 0 {
					doc += ","
				}
				doc += key.jwk(kids[perm[i]])
			}
			return `{"keys":[` + doc + `]}`
		}
		randKey := func() string {
			if rng.Intn(2) == 0 {
				kid := append([]string{""}, kids...)[rng.Intn(4)]
				return keys[rng.Intn(len(keys))].jwk(kid)
			}
			return randSet(1+rng.Intn(2), rng.Intn(2) == 0)
		}
		k.SetAudience(ctx, jwktypes.Audience{Aud: "aud", Key: randKey(), Admin: admin})

		for step := range 40 {
			op := ""
			switch n := rng.Intn(19); {
			case n < 2:
				op = "set issuer"
				_, err := srv.SetTrustedIssuer(ctx, &jwktypes.MsgSetTrustedIssuer{
					Authority: gov, Id: "iss", JwksUri: "https://x.example/jwks",
					Iss: []string{"", "https://one", "https://two"}[rng.Intn(3)],
				})
				require.NoError(t, err)
			case n < 3:
				op = "remove issuer"
				_, _ = srv.RemoveTrustedIssuer(ctx, &jwktypes.MsgRemoveTrustedIssuer{Authority: gov, Id: "iss"})
			case n < 8:
				op = "commit"
				set, err := jwktypes.ParseTrackedJWKS([]byte(randSet(1+rng.Intn(3), rng.Intn(2) == 0)), 10)
				require.NoError(t, err)
				_ = k.ApplyTrackedSetUpdate(ctx, "iss", set)
			case n < 12:
				op = "bind"
				if tr, ok := k.GetTrackedJWKS(ctx, "iss"); ok && len(tr.Keys) > 0 && rng.Intn(3) > 0 {
					// Make binding possible: store a key the issuer publishes.
					if aud, _ := k.GetAudience(ctx, "aud"); aud.IssuerId == "" {
						aud.Key = tr.Keys[rng.Intn(len(tr.Keys))].Jwk
						k.SetAudience(ctx, aud)
					}
				}
				_, err := srv.SetAudienceIssuer(ctx, &jwktypes.MsgSetAudienceIssuer{Authority: gov, Aud: "aud", IssuerId: "iss"})
				if err == nil {
					seen["bound"]++
				}
			case n < 13:
				op = "unbind"
				if _, err := srv.SetAudienceIssuer(ctx, &jwktypes.MsgSetAudienceIssuer{Authority: gov, Aud: "aud", Key: randKey()}); err == nil {
					seen["unbound"]++
				}
			case n < 14:
				op = "admin update"
				_, _ = srv.UpdateAudience(ctx, &jwktypes.MsgUpdateAudience{Admin: admin, NewAdmin: admin, Aud: "aud", Key: randKey()})
			case n < 18:
				op = "time"
				step := time.Duration(rng.Intn(5000)) * time.Second
				if tr, ok := k.GetTrackedJWKS(ctx, "iss"); ok && len(tr.Retiring) > 0 && rng.Intn(3) > 0 {
					// Land on a grace period's end, or one nanosecond either side.
					step = tr.Retiring[rng.Intn(len(tr.Retiring))].Until.Sub(ctx.BlockTime()) + time.Duration(rng.Intn(3)-1)
				}
				if step > 0 {
					ctx = ctx.WithBlockTime(ctx.BlockTime().Add(step))
				}
			default:
				op = "prune"
				k.PruneRetiring(ctx)
			}

			iss := ""
			aud, _ := k.GetAudience(ctx, "aud")
			if ti, ok := k.GetTrustedIssuer(ctx, "iss"); ok && aud.IssuerId != "" {
				iss = ti.Iss
			}
			var pq, classical []string
			for _, tok := range tokens[iss] {
				cp, _ := ctx.CacheContext()
				if _, err := k.ParseAndVerifyJWT(cp, "aud", "user", tok.compact); err != nil {
					continue
				}
				if tok.pq {
					pq = append(pq, tok.what)
				} else {
					classical = append(classical, tok.what)
				}
			}
			want := types.SignatureClassical
			if len(pq) > 0 && len(classical) == 0 {
				want = types.SignaturePostQuantum
			}
			got := aak.ClassifyAuthenticatorValue(ctx, raw)
			require.Equal(t, want, got, "seed %d step %d after %s: bound to %q, pq %v classical %v", seed, step, op, aud.IssuerId, pq, classical)
			tr, _ := k.GetTrackedJWKS(ctx, "iss")
			if aud.IssuerId != "" {
				for _, r := range tr.Retiring {
					seen[fmt.Sprintf("bound, retiring key expired=%t", !r.Until.After(ctx.BlockTime()))]++
				}
			}
			if aud.IssuerId != "" && got == types.SignaturePostQuantum {
				// No keys, or one that does not parse, makes the same issuer classical.
				empty, active, retiring := tr, tr, tr
				empty.Keys = nil
				active.Keys = append(tr.Keys[:len(tr.Keys):len(tr.Keys)], jwktypes.TrackedKey{Kid: "z", Jwk: "{"})
				retiring.Retiring = append(tr.Retiring[:len(tr.Retiring):len(tr.Retiring)], jwktypes.RetiringKey{Kid: "z", Jwk: "{", Until: ctx.BlockTime().Add(1)})
				for _, corrupt := range []jwktypes.TrackedJWKS{empty, active, retiring} {
					cp, _ := ctx.CacheContext()
					k.SetTrackedJWKS(cp, corrupt)
					require.Equal(t, types.SignatureClassical, aak.ClassifyAuthenticatorValue(cp, raw))
				}
			}
			// What the audience's stored key alone would have said.
			if (got == types.SignaturePostQuantum) != types.AudienceKeyIsPostQuantum(aud.Key) {
				seen["stored key says otherwise"]++
			}
			seen[fmt.Sprintf("bound=%t class=%d mixed=%t none=%t", aud.IssuerId != "", got, len(pq) > 0 && len(classical) > 0, len(pq)+len(classical) == 0)]++
		}
	}
	for what, n := range seen {
		t.Log(n, what)
	}
	for _, what := range []string{
		"stored key says otherwise", "bound", "unbound",
		"bound, retiring key expired=false", "bound, retiring key expired=true",
		"bound=true class=1 mixed=false none=false",
		"bound=true class=0 mixed=true none=false",
		"bound=true class=0 mixed=false none=true",
	} {
		require.NotZero(t, seen[what], what)
	}
}
