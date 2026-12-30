package keeper_test

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"strings"
	"testing"
	"time"

	"github.com/cloudflare/circl/sign/mldsa/mldsa65"
	"github.com/stretchr/testify/require"

	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"

	"github.com/burnt-labs/xion/x/jwk/keeper"
	"github.com/burnt-labs/xion/x/jwk/types"
)

// trackedT is the block time of the first key-set update in these tests.
var trackedT = time.Unix(1_800_000_000, 0).UTC()

type trackedEnv struct {
	k    keeper.Keeper
	ctx  sdk.Context
	srv  types.MsgServer
	auth string
	keys map[string]*rsa.PrivateKey
}

// newTrackedEnv returns a keeper at block time trackedT with trusted issuer
// "test" (no key set yet) and RSA signing keys named by kid.
func newTrackedEnv(t *testing.T, kids ...string) *trackedEnv {
	t.Helper()
	k, ctx := setupKeeper(t)
	ctx = ctx.WithBlockTime(trackedT).WithBlockHeight(10)
	env := &trackedEnv{k: k, ctx: ctx, srv: keeper.NewMsgServerImpl(k), auth: k.GetAuthority(), keys: map[string]*rsa.PrivateKey{}}
	for _, kid := range kids {
		sk, err := rsa.GenerateKey(rand.Reader, 2048)
		require.NoError(t, err)
		env.keys[kid] = sk
	}
	_, err := env.srv.SetTrustedIssuer(ctx, &types.MsgSetTrustedIssuer{Authority: env.auth, Id: "test", JwksUri: "https://jwks.example/jwks"})
	require.NoError(t, err)
	return env
}

// set builds the canonical key set holding the named keys, each with its
// name as kid.
func (e *trackedEnv) set(t *testing.T, kids ...string) *types.CanonicalJWKS {
	t.Helper()
	members := make([]string, 0, len(kids))
	for _, kid := range kids {
		members = append(members, mustJSON(t, rsaPublicJWK(t, &e.keys[kid].PublicKey, kid)))
	}
	set, err := types.ParseTrackedJWKS([]byte(`{"keys":[`+strings.Join(members, ",")+`]}`), types.MaxTrackedKeysHardCap)
	require.NoError(t, err)
	return set
}

// jwkAs returns the named key's public JWK under kid and alg.
func (e *trackedEnv) jwkAs(t *testing.T, name, kid, alg string) string {
	t.Helper()
	m := rsaPublicJWK(t, &e.keys[name].PublicKey, kid)
	m["alg"] = alg
	return mustJSON(t, m)
}

// applyJWKs commits the canonical set of the given JWKs at block time at.
func (e *trackedEnv) applyJWKs(t *testing.T, at time.Time, jwks ...string) {
	t.Helper()
	set, err := types.ParseTrackedJWKS([]byte(`{"keys":[`+strings.Join(jwks, ",")+`]}`), types.MaxTrackedKeysHardCap)
	require.NoError(t, err)
	require.NoError(t, e.k.ApplyTrackedSetUpdate(e.ctx.WithBlockTime(at), "test", set))
}

// storedSet returns an audience key set holding the named keys, each with
// its name as kid.
func (e *trackedEnv) storedSet(t *testing.T, kids ...string) string {
	t.Helper()
	members := make([]string, 0, len(kids))
	for _, kid := range kids {
		members = append(members, e.jwkAs(t, kid, kid, "RS256"))
	}
	return `{"keys":[` + strings.Join(members, ",") + `]}`
}

func (e *trackedEnv) apply(t *testing.T, at time.Time, kids ...string) {
	t.Helper()
	require.NoError(t, e.k.ApplyTrackedSetUpdate(e.ctx.WithBlockTime(at), "test", e.set(t, kids...)))
}

// createAudience stores audience "aud" with key A as its key, under kid when
// kid is non-empty.
func (e *trackedEnv) createAudience(t *testing.T, kid string) types.Audience {
	t.Helper()
	return e.setAudienceKey(t, mustJSON(t, rsaPublicJWK(t, &e.keys["A"].PublicKey, kid)))
}

// setAudienceKey stores audience "aud", unbound, with key as its key.
func (e *trackedEnv) setAudienceKey(t *testing.T, key string) types.Audience {
	t.Helper()
	admin := authtypes.NewModuleAddress("admin").String()
	a := types.Audience{Aud: "aud", Admin: admin, Key: key}
	e.k.SetAudience(e.ctx, a)
	return a
}

// bind binds audience "aud" to issuer "test".
func (e *trackedEnv) bind(t *testing.T) {
	t.Helper()
	_, err := e.srv.SetAudienceIssuer(e.ctx, &types.MsgSetAudienceIssuer{Authority: e.auth, Aud: "aud", IssuerId: "test"})
	require.NoError(t, err)
}

// token signs an RS256 JWT for aud/sub with the named key. kid is put in the
// header when non-empty.
func (e *trackedEnv) token(t *testing.T, signer, kid string, extra map[string]interface{}) string {
	t.Helper()
	header := map[string]interface{}{"alg": "RS256", "typ": "JWT"}
	if kid != "" {
		header["kid"] = kid
	}
	claims := map[string]interface{}{
		"aud": "aud",
		"sub": "sub",
		"iat": trackedT.Add(-time.Minute).Unix(),
		"exp": trackedT.Add(3 * time.Hour).Unix(),
	}
	for name, v := range extra {
		claims[name] = v
	}
	return signRS256(t, e.keys[signer], header, claims)
}

func (e *trackedEnv) verifyAt(at time.Time, token string) error {
	_, err := e.k.ParseAndVerifyJWT(e.ctx.WithBlockTime(at), "aud", "sub", token)
	return err
}

func audHash(aud string) []byte {
	sum := sha256.Sum256([]byte(aud))
	return sum[:]
}

func retiringKids(tr types.TrackedJWKS) []string {
	out := make([]string, 0, len(tr.Retiring))
	for _, r := range tr.Retiring {
		out = append(out, r.Kid)
	}
	return out
}

func activeKids(tr types.TrackedJWKS) []string {
	out := make([]string, 0, len(tr.Keys))
	for _, key := range tr.Keys {
		out = append(out, key.Kid)
	}
	return out
}

func TestApplyTrackedSetUpdateRetires(t *testing.T) {
	env := newTrackedEnv(t, "A", "B", "C", "D")
	grace := time.Duration(types.DefaultParams().JwksKeyGracePeriodSeconds) * time.Second

	env.apply(t, trackedT.Add(-time.Hour), "A", "B")
	env.apply(t, trackedT, "B", "C")
	tr, found := env.k.GetTrackedJWKS(env.ctx, "test")
	require.True(t, found)
	require.Equal(t, []string{"B", "C"}, activeKids(tr))
	require.Equal(t, []string{"A"}, retiringKids(tr))
	require.Equal(t, trackedT.Add(grace), tr.Retiring[0].Until)
	require.Equal(t, env.set(t, "A", "B").Keys[0].Jwk, tr.Retiring[0].Jwk)
	require.Equal(t, env.set(t, "B", "C").Hash[:], tr.SetHash)
	require.Equal(t, trackedT, tr.UpdatedTime)
	require.Equal(t, int64(10), tr.UpdatedHeight)

	// A comes back: it leaves retiring and B retires.
	env.apply(t, trackedT.Add(time.Minute), "A", "C")
	tr, _ = env.k.GetTrackedJWKS(env.ctx, "test")
	require.Equal(t, []string{"A", "C"}, activeKids(tr))
	require.Equal(t, []string{"B"}, retiringKids(tr))
	require.Equal(t, trackedT.Add(time.Minute).Add(grace), tr.Retiring[0].Until)

	// With max_keys_per_issuer = 1, retiring holds at most 2 keys and drops
	// the earliest expiry first.
	params := env.k.GetParams(env.ctx)
	params.MaxKeysPerIssuer = 1
	require.NoError(t, env.k.SetParams(env.ctx, params))
	env.apply(t, trackedT.Add(2*time.Minute), "D") // retires A and C: {B, A, C} -> drop B
	tr, _ = env.k.GetTrackedJWKS(env.ctx, "test")
	require.Equal(t, []string{"D"}, activeKids(tr))
	require.Equal(t, []string{"A", "C"}, retiringKids(tr))
}

func TestApplyTrackedSetUpdateErrors(t *testing.T) {
	env := newTrackedEnv(t, "A")
	require.Error(t, env.k.ApplyTrackedSetUpdate(env.ctx, "missing", env.set(t, "A")))
	require.Error(t, env.k.ApplyTrackedSetUpdate(env.ctx, "test", nil))
	_, found := env.k.GetTrackedJWKS(env.ctx, "test")
	require.False(t, found)
}

func TestPruneRetiring(t *testing.T) {
	env := newTrackedEnv(t, "A", "B", "C")
	grace := time.Duration(types.DefaultParams().JwksKeyGracePeriodSeconds) * time.Second
	env.apply(t, trackedT, "A", "B")
	env.apply(t, trackedT, "C")

	env.k.PruneRetiring(env.ctx.WithBlockTime(trackedT.Add(grace - time.Second)))
	tr, _ := env.k.GetTrackedJWKS(env.ctx, "test")
	require.Equal(t, []string{"A", "B"}, retiringKids(tr))

	env.k.PruneRetiring(env.ctx.WithBlockTime(trackedT.Add(grace)))
	tr, _ = env.k.GetTrackedJWKS(env.ctx, "test")
	require.Empty(t, tr.Retiring)
	require.Equal(t, []string{"C"}, activeKids(tr))
}

func TestBoundAudienceVerify(t *testing.T) {
	env := newTrackedEnv(t, "A", "B", "C", "Z")
	env.apply(t, trackedT.Add(-time.Hour), "A", "B")
	// A two-key set: tokens without a kid are already ambiguous for it, so
	// binding to the two RS256 keys A and B takes nothing away.
	env.setAudienceKey(t, env.storedSet(t, "A", "B"))
	env.bind(t)
	env.apply(t, trackedT, "B", "C")

	require.NoError(t, env.verifyAt(trackedT, env.token(t, "B", "B", nil)))
	_, err := env.k.VerifyJWSPayload(env.ctx, "aud", env.token(t, "B", "B", nil))
	require.NoError(t, err)

	tokenA := env.token(t, "A", "A", nil)
	require.NoError(t, env.verifyAt(trackedT.Add(3599*time.Second), tokenA))
	require.ErrorContains(t, env.verifyAt(trackedT.Add(3600*time.Second), tokenA), "no matching audience key")

	// No kid: B and C are both RS256.
	require.ErrorContains(t, env.verifyAt(trackedT, env.token(t, "B", "", nil)), "ambiguous audience key")
	// Unknown kid, and a known kid with another key's signature.
	require.ErrorContains(t, env.verifyAt(trackedT, env.token(t, "Z", "Z", nil)), "no matching audience key")
	require.Error(t, env.verifyAt(trackedT, env.token(t, "Z", "B", nil)))

	// iss is enforced only when the issuer sets one. Upserting keeps the keys.
	_, err = env.srv.SetTrustedIssuer(env.ctx, &types.MsgSetTrustedIssuer{Authority: env.auth, Id: "test", JwksUri: "https://jwks.example/jwks", Iss: "https://iss.example"})
	require.NoError(t, err)
	require.Error(t, env.verifyAt(trackedT, env.token(t, "B", "B", map[string]interface{}{"iss": "https://other.example"})))
	require.Error(t, env.verifyAt(trackedT, env.token(t, "B", "B", nil)))
	require.NoError(t, env.verifyAt(trackedT, env.token(t, "B", "B", map[string]interface{}{"iss": "https://iss.example"})))

	// Removing the issuer fails closed; re-adding it without keys too.
	_, err = env.srv.RemoveTrustedIssuer(env.ctx, &types.MsgRemoveTrustedIssuer{Authority: env.auth, Id: "test"})
	require.NoError(t, err)
	require.ErrorContains(t, env.verifyAt(trackedT, env.token(t, "B", "B", nil)), "audience issuer is not trusted")
	_, err = env.k.VerifyJWSPayload(env.ctx, "aud", env.token(t, "B", "B", nil))
	require.ErrorContains(t, err, "audience issuer is not trusted")
	_, err = env.srv.SetTrustedIssuer(env.ctx, &types.MsgSetTrustedIssuer{Authority: env.auth, Id: "test", JwksUri: "https://jwks.example/jwks"})
	require.NoError(t, err)
	require.ErrorContains(t, env.verifyAt(trackedT, env.token(t, "B", "B", nil)), "issuer has no committed keys")
}

func TestBoundAudienceVerifyNoKidSingleCandidate(t *testing.T) {
	env := newTrackedEnv(t, "A")
	env.apply(t, trackedT, "A")
	env.createAudience(t, "")
	env.bind(t)
	require.NoError(t, env.verifyAt(trackedT, env.token(t, "A", "", nil)))
}

func TestUpdateAudienceBoundKeyRejected(t *testing.T) {
	env := newTrackedEnv(t, "A", "B")
	env.apply(t, trackedT, "A")
	a := env.createAudience(t, "")
	env.k.SetAudienceClaim(env.ctx, audHash("aud"), sdk.MustAccAddressFromBech32(a.Admin))
	env.bind(t)

	newKey := mustJSON(t, rsaPublicJWK(t, &env.keys["B"].PublicKey, ""))
	_, err := env.srv.UpdateAudience(env.ctx, &types.MsgUpdateAudience{Admin: a.Admin, NewAdmin: a.Admin, Aud: "aud", Key: newKey})
	require.ErrorIs(t, err, sdkerrors.ErrUnauthorized)
	require.ErrorContains(t, err, "comes from its tracked key set")

	newAdmin := authtypes.NewModuleAddress("admin2").String()
	res, err := env.srv.UpdateAudience(env.ctx, &types.MsgUpdateAudience{Admin: a.Admin, NewAdmin: newAdmin, Aud: "aud", Key: a.Key})
	require.NoError(t, err)
	require.Equal(t, "test", res.Audience.IssuerId)
	stored, _ := env.k.GetAudience(env.ctx, "aud")
	require.Equal(t, "test", stored.IssuerId)
	require.Equal(t, newAdmin, stored.Admin)
	require.Equal(t, a.Key, stored.Key)
}

func TestSetAudienceIssuer(t *testing.T) {
	env := newTrackedEnv(t, "A", "B", "C")
	random := authtypes.NewModuleAddress("random").String()
	a := env.setAudienceKey(t, env.storedSet(t, "A", "C"))

	_, err := env.srv.SetAudienceIssuer(env.ctx, &types.MsgSetAudienceIssuer{Authority: random, Aud: "aud", IssuerId: "test"})
	require.ErrorIs(t, err, types.ErrInvalidAuthority)

	_, err = env.srv.SetAudienceIssuer(env.ctx, &types.MsgSetAudienceIssuer{Authority: env.auth, Aud: "aud", IssuerId: "missing"})
	require.ErrorContains(t, err, "trusted issuer missing not found")

	// No committed set yet.
	_, err = env.srv.SetAudienceIssuer(env.ctx, &types.MsgSetAudienceIssuer{Authority: env.auth, Aud: "aud", IssuerId: "test"})
	require.ErrorContains(t, err, "has no committed keys")

	// Neither stored key (A, C) is in the tracked set {B}.
	env.apply(t, trackedT, "B")
	_, err = env.srv.SetAudienceIssuer(env.ctx, &types.MsgSetAudienceIssuer{Authority: env.auth, Aud: "aud", IssuerId: "test"})
	require.ErrorContains(t, err, "current audience key is not in the issuer's tracked set")

	// A key in the bind request is refused.
	env.apply(t, trackedT, "A", "B")
	_, err = env.srv.SetAudienceIssuer(env.ctx, &types.MsgSetAudienceIssuer{Authority: env.auth, Aud: "aud", IssuerId: "test", Key: a.Key})
	require.ErrorContains(t, err, "key must be empty when binding")

	env.bind(t)
	stored, _ := env.k.GetAudience(env.ctx, "aud")
	require.Equal(t, "test", stored.IssuerId)
	require.Equal(t, a.Key, stored.Key)

	// Unbinding needs a valid key.
	_, err = env.srv.SetAudienceIssuer(env.ctx, &types.MsgSetAudienceIssuer{Authority: env.auth, Aud: "aud"})
	require.ErrorContains(t, err, "key is required when unbinding")
	_, err = env.srv.SetAudienceIssuer(env.ctx, &types.MsgSetAudienceIssuer{Authority: env.auth, Aud: "aud", Key: `{"kty":"oct","alg":"HS256","k":"c2VjcmV0"}`})
	require.ErrorIs(t, err, types.ErrInvalidJWK)

	keyB := mustJSON(t, rsaPublicJWK(t, &env.keys["B"].PublicKey, ""))
	_, err = env.srv.SetAudienceIssuer(env.ctx, &types.MsgSetAudienceIssuer{Authority: env.auth, Aud: "aud", Key: keyB})
	require.NoError(t, err)
	stored, _ = env.k.GetAudience(env.ctx, "aud")
	require.Empty(t, stored.IssuerId)
	require.Equal(t, keyB, stored.Key)

	// Unbound again: the stored key verifies, the tracked set does not.
	require.NoError(t, env.verifyAt(trackedT, env.token(t, "B", "", nil)))
	require.Error(t, env.verifyAt(trackedT, env.token(t, "A", "A", nil)))

	// Unbinding an audience that is not bound is refused.
	_, err = env.srv.SetAudienceIssuer(env.ctx, &types.MsgSetAudienceIssuer{Authority: env.auth, Aud: "aud", Key: keyB})
	require.ErrorContains(t, err, "is not bound")
}

// TestSetAudienceIssuerKeySelection checks that binding is refused when a
// stored key the issuer still publishes would stop being selected for the
// tokens it verifies today.
func TestSetAudienceIssuerKeySelection(t *testing.T) {
	bindErr := func(env *trackedEnv, ctx sdk.Context) error {
		_, err := env.srv.SetAudienceIssuer(ctx, &types.MsgSetAudienceIssuer{Authority: env.auth, Aud: "aud", IssuerId: "test"})
		return err
	}
	grace := time.Duration(types.DefaultParams().JwksKeyGracePeriodSeconds) * time.Second

	env := newTrackedEnv(t, "A", "B", "C")
	env.apply(t, trackedT, "A", "B")

	// A legacy single JWK verifies tokens without a kid today, with or
	// without a stored kid; bound, they would be ambiguous between the
	// issuer's two RS256 keys.
	for _, kid := range []string{"", "A"} {
		env.createAudience(t, kid)
		require.NoError(t, env.verifyAt(trackedT, env.token(t, "A", "", nil)))
		require.ErrorContains(t, bindErr(env, env.ctx), "those tokens would be ambiguous")
	}

	// A under another kid than the issuer's.
	env.createAudience(t, "old")
	require.ErrorContains(t, bindErr(env, env.ctx), `the issuer publishes it as "A"`)

	// A with another algorithm than the issuer's.
	env.setAudienceKey(t, env.jwkAs(t, "A", "A", "RS512"))
	require.ErrorContains(t, bindErr(env, env.ctx), "the issuer publishes it as RS256")

	// A key set {A, C}: tokens without a kid are ambiguous for it already,
	// A is published under the same kid and C is not in the set, so binding
	// goes through and A's tokens keep verifying.
	env.setAudienceKey(t, env.storedSet(t, "A", "C"))
	tokenA := env.token(t, "A", "A", nil)
	require.NoError(t, env.verifyAt(trackedT, tokenA))
	require.NoError(t, bindErr(env, env.ctx))
	require.NoError(t, env.verifyAt(trackedT, tokenA))

	// The issuer publishes A twice, as RS256 "A" and RS512 "Z". Either alias
	// may match: the RS256 one makes the stored {A, C} compatible.
	env = newTrackedEnv(t, "A", "C")
	env.applyJWKs(t, trackedT, env.jwkAs(t, "A", "A", "RS256"), env.jwkAs(t, "A", "Z", "RS512"))
	env.setAudienceKey(t, env.storedSet(t, "A", "C"))
	require.NoError(t, bindErr(env, env.ctx))

	// A retiring key within its grace period is a candidate too: with B
	// retiring, kid-less A tokens stay ambiguous until B's grace ends.
	env = newTrackedEnv(t, "A", "B")
	env.apply(t, trackedT.Add(-time.Hour), "A", "B")
	env.apply(t, trackedT, "A")
	env.createAudience(t, "")
	require.ErrorContains(t, bindErr(env, env.ctx), "the issuer has 2 RS256 keys")
	require.NoError(t, bindErr(env, env.ctx.WithBlockTime(trackedT.Add(grace))))
	require.NoError(t, env.verifyAt(trackedT.Add(grace), env.token(t, "A", "", nil)))
}

// TestBoundAudienceSameKidRotation checks that key material replaced under a
// kid the issuer kept still verifies through the grace period.
func TestBoundAudienceSameKidRotation(t *testing.T) {
	env := newTrackedEnv(t, "A", "B")
	grace := time.Duration(types.DefaultParams().JwksKeyGracePeriodSeconds) * time.Second
	jwkA, jwkB := env.jwkAs(t, "A", "signing", "RS256"), env.jwkAs(t, "B", "signing", "RS256")

	env.applyJWKs(t, trackedT.Add(-time.Hour), jwkA)
	env.createAudience(t, "signing")
	env.bind(t)
	env.applyJWKs(t, trackedT, jwkB)

	tr, _ := env.k.GetTrackedJWKS(env.ctx, "test")
	require.Equal(t, []string{"signing"}, activeKids(tr))
	require.Equal(t, []string{"signing"}, retiringKids(tr))
	canonicalA, err := types.ParseTrackedJWKS([]byte(`{"keys":[`+jwkA+`]}`), 1)
	require.NoError(t, err)
	require.Equal(t, canonicalA.Keys[0].Jwk, tr.Retiring[0].Jwk)

	tokenA, tokenB := env.token(t, "A", "signing", nil), env.token(t, "B", "signing", nil)
	require.NoError(t, env.verifyAt(trackedT, tokenB))
	require.NoError(t, env.verifyAt(trackedT.Add(grace-time.Second), tokenA))
	_, err = env.k.VerifyJWSPayload(env.ctx, "aud", tokenA)
	require.NoError(t, err)
	require.Error(t, env.verifyAt(trackedT.Add(grace), tokenA))
	// Tokens without a kid stay ambiguous while both are candidates.
	require.ErrorContains(t, env.verifyAt(trackedT, env.token(t, "B", "", nil)), "ambiguous audience key")

	// A comes back under the same kid: its retiring entry goes, B retires.
	env.applyJWKs(t, trackedT.Add(time.Minute), jwkA)
	tr, _ = env.k.GetTrackedJWKS(env.ctx, "test")
	require.Len(t, tr.Retiring, 1)
	require.NotEqual(t, canonicalA.Keys[0].Jwk, tr.Retiring[0].Jwk)
	require.Equal(t, trackedT.Add(time.Minute).Add(grace), tr.Retiring[0].Until)
}

func TestBoundVerifyGas(t *testing.T) {
	env := newTrackedEnv(t, "A")
	env.apply(t, trackedT, "A")
	env.createAudience(t, "")
	env.bind(t)
	tr, _ := env.k.GetTrackedJWKS(env.ctx, "test")
	selected := len(tr.Keys[0].Jwk)

	ctx := env.ctx.WithKVGasConfig(storetypes.GasConfig{}).WithGasMeter(storetypes.NewInfiniteGasMeter())

	token := env.token(t, "A", "A", nil)
	before := ctx.GasMeter().GasConsumed()
	_, err := env.k.ParseAndVerifyJWT(ctx, "aud", "sub", token)
	require.NoError(t, err)
	want := types.JWTVerifyBaseGas + types.JWTVerifyPerTokenByteGas*uint64(len(token)) + types.JWTVerifyPerKeyByteGas*uint64(selected)
	require.Equal(t, want, ctx.GasMeter().GasConsumed()-before)

	// Rejected before key selection: base and token bytes only.
	oversized := strings.Repeat("a", types.MaxJWTSize+1)
	before = ctx.GasMeter().GasConsumed()
	_, err = env.k.ParseAndVerifyJWT(ctx, "aud", "sub", oversized)
	require.Error(t, err)
	require.Equal(t, types.JWTVerifyBaseGas+types.JWTVerifyPerTokenByteGas*uint64(types.MaxJWTSize), ctx.GasMeter().GasConsumed()-before)

	before = ctx.GasMeter().GasConsumed()
	_, err = env.k.VerifyJWSPayload(ctx, "aud", token)
	require.NoError(t, err)
	require.Equal(t, want, ctx.GasMeter().GasConsumed()-before)
}

// Every key that can verify a token of the issuer's audiences counts, a
// retiring one until its grace period ends.
func TestIssuerKeysArePostQuantum(t *testing.T) {
	e := newTrackedEnv(t, "A")
	pq := func(at time.Time) bool { return e.k.IssuerKeysArePostQuantum(e.ctx.WithBlockTime(at), "test") }
	pk, _, err := mldsa65.GenerateKey(rand.Reader)
	require.NoError(t, err)
	mldsa, rs256 := mustJSON(t, akpPublicJWK(pk, "P")), e.jwkAs(t, "A", "A", "RS256")

	require.False(t, e.k.IssuerKeysArePostQuantum(e.ctx, "unknown"))
	require.False(t, pq(trackedT), "no key set yet")

	e.applyJWKs(t, trackedT, rs256)
	require.False(t, pq(trackedT), "RS256 only")
	e.applyJWKs(t, trackedT, rs256, mldsa)
	require.False(t, pq(trackedT), "both")

	e.applyJWKs(t, trackedT, mldsa)
	tracked, found := e.k.GetTrackedJWKS(e.ctx, "test")
	require.True(t, found)
	require.Equal(t, []string{"A"}, retiringKids(tracked))
	until := tracked.Retiring[0].Until
	require.False(t, pq(until.Add(-time.Nanosecond)), "RS256 key retiring")
	require.True(t, pq(until), "ML-DSA-65 only")

	tracked.Keys[0].Jwk = "{"
	e.k.SetTrackedJWKS(e.ctx, tracked)
	require.False(t, pq(until), "a key that does not parse")
}
