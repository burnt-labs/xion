package keeper

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/lestrrat-go/jwx/v2/jwa"
	"github.com/lestrrat-go/jwx/v2/jwk"
	"github.com/lestrrat-go/jwx/v2/jws"
	"github.com/lestrrat-go/jwx/v2/jwt"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	sdkmath "cosmossdk.io/math"

	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/burnt-labs/xion/x/jwk/types"
)

// audienceVerifier holds the parsed key material of one audience.
type audienceVerifier struct {
	// legacy is set when the stored key is a single RSA/EC/OKP JWK. It is
	// verified exactly as before AKP keys and key sets were supported.
	legacy jwk.Key
	// keys is set for an AKP (ML-DSA-65) key or a JWK Set.
	keys *types.AudienceKeys
	// keySize is len(Audience.Key), used for gas accounting. It is 0 for an
	// issuer-bound audience, which is charged for the selected key instead.
	keySize int
	// bound is set for an audience bound to a trusted issuer. keys then holds
	// the issuer's active keys and its retiring keys still within their grace
	// period, and keySizes the canonical JSON size of each.
	bound    bool
	keySizes []int
	// iss, when set, is the issuer every token of a bound audience must carry.
	iss string
}

// loadAudienceVerifier looks up aud and parses its stored key.
func (k Keeper) loadAudienceVerifier(ctx sdk.Context, aud string) (*audienceVerifier, error) {
	audience, exists := k.GetAudience(ctx, aud)
	if !exists {
		return nil, status.Error(codes.NotFound, "not found")
	}

	if audience.IssuerId != "" {
		return k.loadBoundVerifier(ctx, audience.IssuerId)
	}

	if types.IsLegacyAudienceKey(audience.Key) {
		key, err := jwk.ParseKey([]byte(audience.Key))
		if err != nil {
			return nil, err
		}

		// Check the key size again: keys stored before size validation
		// existed may be larger than the limit.
		if err := types.ValidateJWKKeySize(key); err != nil {
			return nil, status.Error(codes.FailedPrecondition, fmt.Sprintf("stored key validation failed: %s", err))
		}
		return &audienceVerifier{legacy: key, keySize: len(audience.Key)}, nil
	}

	keys, err := types.ParseAudienceKeys(audience.Key)
	if err != nil {
		return nil, status.Error(codes.FailedPrecondition, fmt.Sprintf("stored key validation failed: %s", err))
	}
	return &audienceVerifier{keys: keys, keySize: len(audience.Key)}, nil
}

// loadBoundVerifier builds the verifier of an audience bound to a trusted
// issuer: the issuer's active keys plus its retiring keys whose grace period
// has not ended at block time. A removed issuer or an empty set fails closed.
func (k Keeper) loadBoundVerifier(ctx sdk.Context, issuerID string) (*audienceVerifier, error) {
	issuer, found := k.GetTrustedIssuer(ctx, issuerID)
	if !found {
		return nil, status.Error(codes.FailedPrecondition, "audience issuer is not trusted")
	}
	tracked, found := k.GetTrackedJWKS(ctx, issuerID)
	if !found || len(tracked.Keys) == 0 {
		return nil, status.Error(codes.FailedPrecondition, "issuer has no committed keys")
	}

	candidates := make([]types.TrackedKey, 0, len(tracked.Keys)+len(tracked.Retiring))
	candidates = append(candidates, tracked.Keys...)
	now := ctx.BlockTime()
	for _, r := range tracked.Retiring {
		if r.Until.After(now) {
			candidates = append(candidates, types.TrackedKey{Kid: r.Kid, Jwk: r.Jwk})
		}
	}

	v := &audienceVerifier{
		keys:     &types.AudienceKeys{Keys: make([]types.AudienceVerifyKey, 0, len(candidates))},
		bound:    true,
		keySizes: make([]int, 0, len(candidates)),
		iss:      issuer.Iss,
	}
	for _, c := range candidates {
		key, err := types.ParseTrackedKey(c)
		if err != nil {
			return nil, status.Error(codes.FailedPrecondition, fmt.Sprintf("tracked key validation failed: %s", err))
		}
		v.keys.Keys = append(v.keys.Keys, key)
		v.keySizes = append(v.keySizes, len(c.Jwk))
	}
	return v, nil
}

// selectKey returns the algorithm and key that compact must verify under.
//
// A legacy key is used as is, whatever the token header says. For an AKP key
// or a key set, the header's alg (and kid, when present) pick exactly one
// stored key; the signature is then checked under that key's own algorithm.
// The same rule applies to an issuer-bound audience's candidate keys: a
// header kid must match exactly one candidate with the header alg, and
// without a kid exactly one candidate may have that alg.
//
// For a bound audience it also charges the per-byte gas of the selected key.
func (v *audienceVerifier) selectKey(ctx sdk.Context, compact, descriptor string) (jwa.KeyAlgorithm, interface{}, error) {
	if v.legacy != nil {
		return v.legacy.Algorithm(), v.legacy, nil
	}

	parts := strings.Split(strings.TrimSpace(compact), ".")
	if len(parts) != 3 {
		return nil, nil, status.Error(codes.InvalidArgument, "token must be a compact JWS with three parts")
	}
	headerJSON, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, nil, status.Error(codes.InvalidArgument, "token header is not unpadded base64url")
	}
	var header map[string]json.RawMessage
	if err := json.Unmarshal(headerJSON, &header); err != nil {
		return nil, nil, status.Error(codes.InvalidArgument, "token header is not a JSON object")
	}
	for _, name := range []string{"crit", "b64"} {
		if _, ok := header[name]; ok {
			return nil, nil, status.Error(codes.InvalidArgument, fmt.Sprintf("token header member %q is not supported", name))
		}
	}
	var alg string
	if err := json.Unmarshal(header["alg"], &alg); err != nil || alg == "" {
		return nil, nil, status.Error(codes.InvalidArgument, "token header must have a string alg")
	}
	var kid string
	if rawKid, ok := header["kid"]; ok {
		if err := json.Unmarshal(rawKid, &kid); err != nil {
			return nil, nil, status.Error(codes.InvalidArgument, "token header kid must be a string")
		}
	}

	match := -1
	for i := range v.keys.Keys {
		candidate := &v.keys.Keys[i]
		if candidate.Alg.String() != alg || (kid != "" && candidate.Kid != kid) {
			continue
		}
		if match >= 0 {
			return nil, nil, status.Error(codes.InvalidArgument, "ambiguous audience key")
		}
		match = i
	}
	if match < 0 {
		return nil, nil, status.Error(codes.InvalidArgument, "no matching audience key")
	}
	if v.bound {
		ctx.GasMeter().ConsumeGas(types.JWTVerifyPerKeyByteGas*uint64(v.keySizes[match]), descriptor)
	}
	return v.keys.Keys[match].Alg, v.keys.Keys[match].Key, nil
}

// chargeVerifyGas charges the cost of one verification under v: a flat base
// plus per-byte charges on the token (counted up to types.MaxJWTSize) and on
// the stored key. It is charged before the token is checked, so rejected
// tokens pay it too.
func chargeVerifyGas(ctx sdk.Context, v *audienceVerifier, tokenLen int, descriptor string) {
	tokenLen = min(tokenLen, types.MaxJWTSize)
	ctx.GasMeter().ConsumeGas(
		types.JWTVerifyBaseGas+
			types.JWTVerifyPerTokenByteGas*uint64(tokenLen)+
			types.JWTVerifyPerKeyByteGas*uint64(v.keySize),
		descriptor,
	)
}

// ParseAndVerifyJWT verifies compact against the key(s) of audience aud and
// validates its claims (aud, sub, exp/nbf/iat at block time plus the module's
// time offset). It is the one JWT verification path of x/jwk: DecodeJWT and
// ValidateJWT call it, and other modules verifying JWT authenticators must too.
// It charges verification gas and rejects tokens over types.MaxJWTSize bytes.
func (k Keeper) ParseAndVerifyJWT(ctx sdk.Context, aud, sub, compact string) (jwt.Token, error) {
	verifier, err := k.loadAudienceVerifier(ctx, aud)
	if err != nil {
		return nil, err
	}

	const descriptor = "jwk/ParseAndVerifyJWT: JWT verification cost"
	chargeVerifyGas(ctx, verifier, len(compact), descriptor)

	// basic sanity check
	if len(compact) == 0 {
		return nil, status.Error(codes.InvalidArgument, "empty jwt")
	}
	if len(compact) > types.MaxJWTSize {
		return nil, status.Errorf(codes.InvalidArgument, "jwt is %d bytes; the maximum is %d", len(compact), types.MaxJWTSize)
	}

	// SECURITY: Do not remove or relax this check without a thorough security review.
	// Reject JWS JSON Serialization (both flattened and general forms).
	// Only compact JWTs (header.payload.signature) are accepted.
	//
	// Background: jwt.Parse() from lestrrat-go/jwx accepts both compact and
	// JWS JSON serialization formats.
	//
	// Defense in depth — two layers:
	//
	// 1. Explicit leading-byte check (primary): reject anything that looks like
	//    JSON after trimming whitespace. jwt.Parse() calls bytes.TrimSpace()
	//    internally, which uses unicode.IsSpace (includes \t \n \v \f \r,
	//    space, U+0085 NEL, U+00A0 NBSP). We use TrimLeftFunc with the same
	//    predicate to ensure exact parity.
	//
	// 2. jwt.Settings(jwt.WithCompactOnly(true)) (backstop): the global setting
	//    applies to all jwt.Parse() call sites (ValidateJWT and DecodeJWT).
	//    It uses atomic operations so concurrent calls are fine.
	jwt.Settings(jwt.WithCompactOnly(true))

	trimmed := strings.TrimLeftFunc(compact, unicode.IsSpace)
	if len(trimmed) == 0 {
		return nil, status.Error(codes.InvalidArgument, "empty jwt")
	}

	if trimmed[0] == '{' {
		return nil, status.Error(codes.InvalidArgument, "JWS JSON serialization is not supported; use compact JWT format")
	}

	// Select the key outside the panic guard below, so that an out-of-gas
	// panic from the bound-audience key charge reaches the caller unchanged.
	alg, key, err := verifier.selectKey(ctx, compact, descriptor)
	if err != nil {
		return nil, err
	}

	// parse + validate with panic safety (defensive: lib should not panic, but guard anyway)
	var token jwt.Token
	func() {
		defer func() {
			if r := recover(); r != nil {
				err = status.Error(codes.Internal, "panic during jwt parse")
			}
		}()

		clock := jwt.ClockFunc(func() time.Time {
			timeOffset := sdkmath.NewUint(k.GetTimeOffset(ctx)).BigInt().Int64()
			return ctx.BlockTime().Add(time.Duration(timeOffset))
		})

		opts := []jwt.ParseOption{
			jwt.WithKey(alg, key),
			jwt.WithAudience(aud),
			jwt.WithSubject(sub),
			jwt.WithClock(clock),
			jwt.WithValidate(true),
		}
		if verifier.iss != "" {
			opts = append(opts, jwt.WithIssuer(verifier.iss))
		}
		token, err = jwt.Parse([]byte(compact), opts...)
	}()

	if err != nil {
		return nil, err
	}
	return token, nil
}

// VerifyJWSPayload verifies the compact JWS against the key(s) of audience
// aud and returns its payload.
func (k Keeper) VerifyJWSPayload(ctx sdk.Context, aud, compact string) ([]byte, error) {
	verifier, err := k.loadAudienceVerifier(ctx, aud)
	if err != nil {
		return nil, err
	}

	const descriptor = "jwk/VerifyJWS: JWS verification cost"
	chargeVerifyGas(ctx, verifier, len(compact), descriptor)

	// basic sanity check
	if len(compact) == 0 {
		return nil, status.Error(codes.InvalidArgument, "empty jws")
	}
	if len(compact) > types.MaxJWTSize {
		return nil, status.Errorf(codes.InvalidArgument, "jws is %d bytes; the maximum is %d", len(compact), types.MaxJWTSize)
	}

	// SECURITY: Do not remove or relax this check without a thorough security review.
	// Reject JWS JSON Serialization (both flattened and general forms).
	// Only compact JWS (header.payload.signature) is accepted.
	//
	// See ParseAndVerifyJWT for full rationale. Same defence-in-depth applies here:
	//
	// 1. Explicit leading-byte check (primary): reject anything that looks like
	//    JSON after trimming whitespace. Uses TrimLeftFunc with unicode.IsSpace
	//    for parity with bytes.TrimSpace used internally by the jwx library.
	//
	// 2. jws.WithCompact() option (backstop): passed to jws.Verify() to force
	//    compact-only deserialization, rejecting JSON serialization at the
	//    library level.
	trimmed := strings.TrimLeftFunc(compact, unicode.IsSpace)
	if len(trimmed) == 0 {
		return nil, status.Error(codes.InvalidArgument, "empty jws")
	}

	if trimmed[0] == '{' {
		return nil, status.Error(codes.InvalidArgument, "JWS JSON serialization is not supported; use compact JWS format")
	}

	alg, key, err := verifier.selectKey(ctx, compact, descriptor)
	if err != nil {
		return nil, err
	}

	// verify with panic safety (defensive: lib should not panic, but guard anyway)
	var payload []byte
	func() {
		defer func() {
			if r := recover(); r != nil {
				err = status.Error(codes.Internal, "panic during jws verify")
			}
		}()

		payload, err = jws.Verify([]byte(compact), jws.WithKey(alg, key), jws.WithCompact())
	}()

	if err != nil {
		return nil, err
	}
	return payload, nil
}
