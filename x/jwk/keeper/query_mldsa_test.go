package keeper_test

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/cloudflare/circl/sign/mldsa/mldsa65"
	"github.com/stretchr/testify/require"

	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	govtypes "github.com/cosmos/cosmos-sdk/x/gov/types"

	"github.com/burnt-labs/xion/x/jwk/keeper"
	"github.com/burnt-labs/xion/x/jwk/types"
)

func b64JSON(t *testing.T, v interface{}) string {
	t.Helper()
	bz, err := json.Marshal(v)
	require.NoError(t, err)
	return base64.RawURLEncoding.EncodeToString(bz)
}

// signMLDSA builds a compact JWS signed with ML-DSA-65 under the given context.
func signMLDSA(t *testing.T, sk *mldsa65.PrivateKey, header, claims map[string]interface{}, mldsaCtx []byte) string {
	t.Helper()
	signingInput := b64JSON(t, header) + "." + b64JSON(t, claims)
	sig := make([]byte, mldsa65.SignatureSize)
	require.NoError(t, mldsa65.SignTo(sk, []byte(signingInput), mldsaCtx, false, sig))
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)
}

// signRS256 builds a compact JWS signed with RSASSA-PKCS1-v1_5 SHA-256.
func signRS256(t *testing.T, sk *rsa.PrivateKey, header, claims map[string]interface{}) string {
	t.Helper()
	signingInput := b64JSON(t, header) + "." + b64JSON(t, claims)
	digest := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, sk, crypto.SHA256, digest[:])
	require.NoError(t, err)
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func rsaPublicJWK(t *testing.T, pub *rsa.PublicKey, kid string) map[string]interface{} {
	t.Helper()
	m := map[string]interface{}{
		"kty": "RSA",
		"alg": "RS256",
		"n":   base64.RawURLEncoding.EncodeToString(pub.N.Bytes()),
		"e":   "AQAB",
	}
	if kid != "" {
		m["kid"] = kid
	}
	return m
}

func akpPublicJWK(pk *mldsa65.PublicKey, kid string) map[string]interface{} {
	m := map[string]interface{}{
		"kty": "AKP",
		"alg": "ML-DSA-65",
		"pub": base64.RawURLEncoding.EncodeToString(pk.Bytes()),
	}
	if kid != "" {
		m["kid"] = kid
	}
	return m
}

func mustJSON(t *testing.T, v interface{}) string {
	t.Helper()
	bz, err := json.Marshal(v)
	require.NoError(t, err)
	return string(bz)
}

// verifyAll runs a token through DecodeJWT, ValidateJWT and VerifyJWS.
func verifyAll(t *testing.T, k keeper.Keeper, ctx sdk.Context, aud, sub, token string) (decoded map[string]string, decodeErr, validateErr, jwsErr error) {
	t.Helper()
	dec, decodeErr := k.DecodeJWT(ctx, &types.QueryDecodeJWTRequest{Aud: aud, Sub: sub, SigBytes: token})
	if decodeErr == nil {
		decoded = make(map[string]string, len(dec.Claims))
		for _, c := range dec.Claims {
			decoded[c.Key] = c.Value
		}
	}
	_, validateErr = k.ValidateJWT(ctx, &types.QueryValidateJWTRequest{Aud: aud, Sub: sub, SigBytes: token})
	_, jwsErr = k.VerifyJWS(ctx, &types.QueryVerifyJWSRequest{Aud: aud, SigBytes: token})
	return decoded, decodeErr, validateErr, jwsErr
}

func TestMLDSAJWTVerification(t *testing.T) {
	k, ctx := setupKeeper(t)
	require.NoError(t, k.SetParams(ctx, types.DefaultParams()))
	now := time.Unix(1_800_000_000, 0)
	ctx = ctx.WithBlockTime(now)
	admin := authtypes.NewModuleAddress(govtypes.ModuleName).String()

	pk, sk := mldsa65.NewKeyFromSeed(&[32]byte{1})
	rsaSK, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)

	thumbSum := sha256.Sum256([]byte(`{"alg":"ML-DSA-65","kty":"AKP","pub":"` + base64.RawURLEncoding.EncodeToString(pk.Bytes()) + `"}`))
	thumbprint := base64.RawURLEncoding.EncodeToString(thumbSum[:])

	const (
		akpAud    = "akp-aud"
		setAud    = "set-aud"
		legacyAud = "legacy-aud"
		sub       = "user-1"
	)
	akpKey := mustJSON(t, akpPublicJWK(pk, ""))
	setKey := mustJSON(t, map[string]interface{}{"keys": []interface{}{
		rsaPublicJWK(t, &rsaSK.PublicKey, ""),
		akpPublicJWK(pk, "mldsa-1"),
	}})
	legacyKey := mustJSON(t, rsaPublicJWK(t, &rsaSK.PublicKey, ""))
	for aud, key := range map[string]string{akpAud: akpKey, setAud: setKey, legacyAud: legacyKey} {
		require.NoError(t, types.ValidateAudienceKey(key), aud)
		k.SetAudience(ctx, types.Audience{Admin: admin, Aud: aud, Key: key})
	}

	claimsFor := func(aud string) map[string]interface{} {
		return map[string]interface{}{
			"aud":              aud,
			"sub":              sub,
			"iat":              now.Unix(),
			"nbf":              now.Unix(),
			"exp":              now.Add(5 * time.Minute).Unix(),
			"transaction_hash": "c2VuZCAxMDB1eGlvbg",
		}
	}
	mldsaHeader := map[string]interface{}{"alg": "ML-DSA-65", "typ": "JWT"}
	rsaHeader := map[string]interface{}{"alg": "RS256", "typ": "JWT"}
	with := func(m map[string]interface{}, kv ...interface{}) map[string]interface{} {
		out := make(map[string]interface{}, len(m)+len(kv)/2)
		for key, v := range m {
			out[key] = v
		}
		for i := 0; i < len(kv); i += 2 {
			out[kv[i].(string)] = kv[i+1]
		}
		return out
	}

	validAKP := signMLDSA(t, sk, mldsaHeader, claimsFor(akpAud), nil)

	t.Run("AKP: valid ML-DSA token", func(t *testing.T) {
		claims, dErr, vErr, jErr := verifyAll(t, k, ctx, akpAud, sub, validAKP)
		require.NoError(t, dErr)
		require.NoError(t, vErr)
		require.NoError(t, jErr)
		require.Equal(t, sub, claims["sub"])
		require.Equal(t, "c2VuZCAxMDB1eGlvbg", claims["transaction_hash"])
	})

	t.Run("AKP: token kid equal to the key thumbprint", func(t *testing.T) {
		token := signMLDSA(t, sk, with(mldsaHeader, "kid", thumbprint), claimsFor(akpAud), nil)
		_, dErr, vErr, jErr := verifyAll(t, k, ctx, akpAud, sub, token)
		require.NoError(t, dErr)
		require.NoError(t, vErr)
		require.NoError(t, jErr)
	})

	t.Run("AKP: VerifyJWS charges gas by stored key size", func(t *testing.T) {
		gasCtx := ctx.WithGasMeter(storetypes.NewInfiniteGasMeter())
		_, err := k.VerifyJWS(gasCtx, &types.QueryVerifyJWSRequest{Aud: akpAud, SigBytes: validAKP})
		require.NoError(t, err)
		// Store reads add to the meter, so the verification charge is a lower bound.
		require.GreaterOrEqual(t, gasCtx.GasMeter().GasConsumed(), types.JWSVerifyBaseGas+types.JWSVerifyPerByteGas*uint64(len(akpKey)))
	})

	parts := strings.Split(validAKP, ".")
	sigBytes, err := base64.RawURLEncoding.DecodeString(parts[2])
	require.NoError(t, err)
	flippedSig := append([]byte(nil), sigBytes...)
	flippedSig[100] ^= 0x01

	tampered := with(claimsFor(akpAud), "transaction_hash", "c2VuZCA5OTl1eGlvbg")
	expired := with(claimsFor(akpAud), "iat", now.Add(-2*time.Hour).Unix(), "nbf", now.Add(-2*time.Hour).Unix(), "exp", now.Add(-time.Hour).Unix())

	rejectAll := []struct {
		name    string
		aud     string
		sub     string
		token   string
		wantMsg string
	}{
		{"AKP: payload changed after signing", akpAud, sub, parts[0] + "." + b64JSON(t, tampered) + "." + parts[2], ""},
		{"AKP: one signature byte flipped", akpAud, sub, parts[0] + "." + parts[1] + "." + base64.RawURLEncoding.EncodeToString(flippedSig), ""},
		{"AKP: signature one byte short", akpAud, sub, parts[0] + "." + parts[1] + "." + base64.RawURLEncoding.EncodeToString(sigBytes[:len(sigBytes)-1]), ""},
		{"AKP: signed with a non-empty context", akpAud, sub, signMLDSA(t, sk, mldsaHeader, claimsFor(akpAud), []byte("x")), ""},
		{"AKP: header alg RS256", akpAud, sub, signMLDSA(t, sk, rsaHeader, claimsFor(akpAud), nil), "no matching audience key"},
		{"AKP: header alg ML-DSA-44", akpAud, sub, signMLDSA(t, sk, with(mldsaHeader, "alg", "ML-DSA-44"), claimsFor(akpAud), nil), "no matching audience key"},
		{"AKP: header kid differs from the key kid", akpAud, sub, signMLDSA(t, sk, with(mldsaHeader, "kid", "other"), claimsFor(akpAud), nil), "no matching audience key"},
		{"AKP: header has crit", akpAud, sub, signMLDSA(t, sk, with(mldsaHeader, "crit", []string{"exp"}, "exp", 1), claimsFor(akpAud), nil), "crit"},
		{"AKP: header has b64", akpAud, sub, signMLDSA(t, sk, with(mldsaHeader, "b64", false, "crit", []string{"b64"}), claimsFor(akpAud), nil), "not supported"},
		{"AKP: RS256 token from the RSA key", akpAud, sub, signRS256(t, rsaSK, rsaHeader, claimsFor(akpAud)), "no matching audience key"},
		{"AKP: two-part token", akpAud, sub, parts[0] + "." + parts[1], "three parts"},
		{"AKP: JWS JSON serialization", akpAud, sub, `{"payload":"` + parts[1] + `","protected":"` + parts[0] + `","signature":"` + parts[2] + `"}`, "JWS JSON serialization is not supported"},
		{"legacy RSA: ML-DSA token", legacyAud, sub, signMLDSA(t, sk, mldsaHeader, claimsFor(legacyAud), nil), ""},
	}
	for _, tc := range rejectAll {
		t.Run(tc.name, func(t *testing.T) {
			_, dErr, vErr, jErr := verifyAll(t, k, ctx, tc.aud, tc.sub, tc.token)
			for name, err := range map[string]error{"DecodeJWT": dErr, "ValidateJWT": vErr, "VerifyJWS": jErr} {
				require.Error(t, err, name)
				require.Contains(t, err.Error(), tc.wantMsg, name)
			}
		})
	}

	// Claim checks apply to DecodeJWT and ValidateJWT; VerifyJWS checks only the signature.
	claimCases := []struct {
		name  string
		sub   string
		token string
	}{
		{"AKP: expired token", sub, signMLDSA(t, sk, mldsaHeader, expired, nil)},
		{"AKP: wrong sub", "user-2", validAKP},
		{"AKP: wrong aud", sub, signMLDSA(t, sk, mldsaHeader, claimsFor(setAud), nil)},
	}
	for _, tc := range claimCases {
		t.Run(tc.name, func(t *testing.T) {
			_, dErr, vErr, jErr := verifyAll(t, k, ctx, akpAud, tc.sub, tc.token)
			require.Error(t, dErr)
			require.Error(t, vErr)
			require.NoError(t, jErr)
		})
	}

	acceptAll := []struct {
		name  string
		aud   string
		token string
	}{
		{"set: RS256 token without kid (current signer)", setAud, signRS256(t, rsaSK, rsaHeader, claimsFor(setAud))},
		{"set: ML-DSA token without kid", setAud, signMLDSA(t, sk, mldsaHeader, claimsFor(setAud), nil)},
		{"set: ML-DSA token with the key's kid", setAud, signMLDSA(t, sk, with(mldsaHeader, "kid", "mldsa-1"), claimsFor(setAud), nil)},
		{"legacy RSA: RS256 token", legacyAud, signRS256(t, rsaSK, rsaHeader, claimsFor(legacyAud))},
	}
	for _, tc := range acceptAll {
		t.Run(tc.name, func(t *testing.T) {
			claims, dErr, vErr, jErr := verifyAll(t, k, ctx, tc.aud, sub, tc.token)
			require.NoError(t, dErr)
			require.NoError(t, vErr)
			require.NoError(t, jErr)
			require.Equal(t, sub, claims["sub"])
		})
	}

	t.Run("set: ML-DSA token with the wrong kid", func(t *testing.T) {
		token := signMLDSA(t, sk, with(mldsaHeader, "kid", thumbprint), claimsFor(setAud), nil)
		_, dErr, vErr, jErr := verifyAll(t, k, ctx, setAud, sub, token)
		for _, err := range []error{dErr, vErr, jErr} {
			require.ErrorContains(t, err, "no matching audience key")
		}
	})

	t.Run("set: RS256 token signed by another RSA key", func(t *testing.T) {
		other, err := rsa.GenerateKey(rand.Reader, 2048)
		require.NoError(t, err)
		_, dErr, vErr, jErr := verifyAll(t, k, ctx, setAud, sub, signRS256(t, other, rsaHeader, claimsFor(setAud)))
		require.Error(t, dErr)
		require.Error(t, vErr)
		require.Error(t, jErr)
	})

	t.Run("set of two ML-DSA keys: kid is required to choose", func(t *testing.T) {
		pk2, sk2 := mldsa65.NewKeyFromSeed(&[32]byte{3})
		key := mustJSON(t, map[string]interface{}{"keys": []interface{}{akpPublicJWK(pk, "a"), akpPublicJWK(pk2, "b")}})
		require.NoError(t, types.ValidateAudienceKey(key))
		k.SetAudience(ctx, types.Audience{Admin: admin, Aud: "two-akp", Key: key})

		noKid := signMLDSA(t, sk2, mldsaHeader, claimsFor("two-akp"), nil)
		_, dErr, vErr, jErr := verifyAll(t, k, ctx, "two-akp", sub, noKid)
		for _, err := range []error{dErr, vErr, jErr} {
			require.ErrorContains(t, err, "ambiguous audience key")
		}

		withKid := signMLDSA(t, sk2, with(mldsaHeader, "kid", "b"), claimsFor("two-akp"), nil)
		_, dErr, vErr, jErr = verifyAll(t, k, ctx, "two-akp", sub, withKid)
		require.NoError(t, dErr)
		require.NoError(t, vErr)
		require.NoError(t, jErr)

		wrongKey := signMLDSA(t, sk2, with(mldsaHeader, "kid", "a"), claimsFor("two-akp"), nil)
		_, dErr, vErr, jErr = verifyAll(t, k, ctx, "two-akp", sub, wrongKey)
		require.Error(t, dErr)
		require.Error(t, vErr)
		require.Error(t, jErr)
	})

	t.Run("stored AKP key that fails validation", func(t *testing.T) {
		bad := mustJSON(t, with(akpPublicJWK(pk, ""), "priv", "AAAA"))
		k.SetAudience(ctx, types.Audience{Admin: admin, Aud: "bad-aud", Key: bad})
		_, dErr, vErr, jErr := verifyAll(t, k, ctx, "bad-aud", sub, signMLDSA(t, sk, mldsaHeader, claimsFor("bad-aud"), nil))
		for _, err := range []error{dErr, vErr, jErr} {
			require.ErrorContains(t, err, "stored key validation failed")
		}
	})
}

func TestParseAndVerifyJWTMLDSA(t *testing.T) {
	k, ctx := setupKeeper(t)
	require.NoError(t, k.SetParams(ctx, types.DefaultParams()))
	now := time.Unix(1_800_000_000, 0)
	ctx = ctx.WithBlockTime(now)
	admin := authtypes.NewModuleAddress(govtypes.ModuleName).String()

	pk, sk := mldsa65.NewKeyFromSeed(&[32]byte{2})
	k.SetAudience(ctx, types.Audience{Admin: admin, Aud: "aud", Key: mustJSON(t, akpPublicJWK(pk, "kid-1"))})

	claims := map[string]interface{}{"aud": "aud", "sub": "s", "iat": now.Unix(), "exp": now.Add(time.Minute).Unix()}
	token := signMLDSA(t, sk, map[string]interface{}{"alg": "ML-DSA-65", "typ": "JWT", "kid": "kid-1"}, claims, nil)

	tok, err := k.ParseAndVerifyJWT(ctx, "aud", "s", token)
	require.NoError(t, err)
	require.Equal(t, "s", tok.Subject())

	payload, err := k.VerifyJWSPayload(ctx, "aud", token)
	require.NoError(t, err)
	var got map[string]interface{}
	require.NoError(t, json.Unmarshal(payload, &got))
	require.Equal(t, "s", got["sub"])

	_, err = k.ParseAndVerifyJWT(ctx, "missing", "s", token)
	require.ErrorContains(t, err, "not found")
}
