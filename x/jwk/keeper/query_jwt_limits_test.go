package keeper_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/cloudflare/circl/sign/mldsa/mldsa65"
	"github.com/lestrrat-go/jwx/v2/jwa"
	"github.com/lestrrat-go/jwx/v2/jwk"
	"github.com/lestrrat-go/jwx/v2/jwt"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	govtypes "github.com/cosmos/cosmos-sdk/x/gov/types"

	"github.com/burnt-labs/xion/x/jwk/keeper"
	"github.com/burnt-labs/xion/x/jwk/types"
)

const limitsSub = "user-1"

// limitsAudience stores a public key for aud and returns the matching signing
// key and algorithm. kind is "RS256", "ES256" or "HS256". The HS256 key is
// written straight to the store because audience messages reject symmetric
// keys.
func limitsAudience(t *testing.T, k keeper.Keeper, ctx sdk.Context, aud, kind string) (jwa.SignatureAlgorithm, jwk.Key) {
	t.Helper()

	var (
		alg     jwa.SignatureAlgorithm
		signKey jwk.Key
		pubKey  jwk.Key
		err     error
	)
	switch kind {
	case "RS256":
		alg = jwa.RS256
		sk, genErr := rsa.GenerateKey(rand.Reader, 2048)
		require.NoError(t, genErr)
		signKey, err = jwk.FromRaw(sk)
		require.NoError(t, err)
		pubKey, err = signKey.PublicKey()
		require.NoError(t, err)
	case "ES256":
		alg = jwa.ES256
		sk, genErr := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		require.NoError(t, genErr)
		signKey, err = jwk.FromRaw(sk)
		require.NoError(t, err)
		pubKey, err = signKey.PublicKey()
		require.NoError(t, err)
	case "HS256":
		alg = jwa.HS256
		signKey, err = jwk.FromRaw([]byte("0123456789abcdef0123456789abcdef"))
		require.NoError(t, err)
		pubKey = signKey
	default:
		t.Fatalf("unknown key kind %q", kind)
	}
	require.NoError(t, pubKey.Set(jwk.AlgorithmKey, alg))
	keyJSON, err := json.Marshal(pubKey)
	require.NoError(t, err)

	k.SetAudience(ctx, types.Audience{
		Admin: authtypes.NewModuleAddress(govtypes.ModuleName).String(),
		Aud:   aud,
		Key:   string(keyJSON),
	})
	return alg, signKey
}

// signLimitsToken signs a token for aud at the context's block time with an
// optional private claim "c".
func signLimitsToken(t *testing.T, ctx sdk.Context, aud string, alg jwa.SignatureAlgorithm, key jwk.Key, claim interface{}, withClaim bool) string {
	t.Helper()
	now := ctx.BlockTime()
	tok := jwt.New()
	require.NoError(t, tok.Set(jwt.AudienceKey, aud))
	require.NoError(t, tok.Set(jwt.SubjectKey, limitsSub))
	require.NoError(t, tok.Set(jwt.IssuedAtKey, now.Add(-time.Minute)))
	require.NoError(t, tok.Set(jwt.NotBeforeKey, now.Add(-time.Minute)))
	require.NoError(t, tok.Set(jwt.ExpirationKey, now.Add(5*time.Minute)))
	if withClaim {
		require.NoError(t, tok.Set("c", claim))
	}
	signed, err := jwt.Sign(tok, jwt.WithKey(alg, key))
	require.NoError(t, err)
	return string(signed)
}

func limitsContext(t *testing.T) (keeper.Keeper, sdk.Context) {
	t.Helper()
	k, ctx := setupKeeper(t)
	require.NoError(t, k.SetParams(ctx, types.DefaultParams()))
	return k, ctx.WithBlockTime(time.Unix(1_800_000_000, 0))
}

func TestJWTSizeLimit(t *testing.T) {
	k, ctx := limitsContext(t)
	const aud = "size-aud"
	limitsAudience(t, k, ctx, aud, "RS256")

	tooLong := strings.Repeat("a", types.MaxJWTSize+1)
	atLimit := strings.Repeat("a", types.MaxJWTSize)

	queries := map[string]func(token string) error{
		"ValidateJWT": func(token string) error {
			_, err := k.ValidateJWT(ctx, &types.QueryValidateJWTRequest{Aud: aud, Sub: limitsSub, SigBytes: token})
			return err
		},
		"DecodeJWT": func(token string) error {
			_, err := k.DecodeJWT(ctx, &types.QueryDecodeJWTRequest{Aud: aud, Sub: limitsSub, SigBytes: token})
			return err
		},
		"VerifyJWS": func(token string) error {
			_, err := k.VerifyJWS(ctx, &types.QueryVerifyJWSRequest{Aud: aud, SigBytes: token})
			return err
		},
	}
	for name, query := range queries {
		t.Run(name, func(t *testing.T) {
			err := query(tooLong)
			require.Error(t, err)
			require.Equal(t, codes.InvalidArgument, status.Code(err))
			require.Contains(t, err.Error(), "the maximum is 16384")

			err = query(atLimit)
			require.Error(t, err, "a token of random bytes must not verify")
			require.NotContains(t, err.Error(), "maximum")
		})
	}
}

func TestJWTVerificationGas(t *testing.T) {
	k, ctx := limitsContext(t)
	// Store reads are free here, so the measured gas is only the
	// verification charge.
	ctx = ctx.WithKVGasConfig(storetypes.GasConfig{}).WithGasMeter(storetypes.NewInfiniteGasMeter())

	const rsaAud = "gas-rsa-aud"
	alg, key := limitsAudience(t, k, ctx, rsaAud, "RS256")
	rsaToken := signLimitsToken(t, ctx, rsaAud, alg, key, nil, false)

	pk, sk := mldsa65.NewKeyFromSeed(&[32]byte{7})
	const mldsaAud = "gas-mldsa-aud"
	mldsaKey := mustJSON(t, akpPublicJWK(pk, ""))
	require.NoError(t, types.ValidateAudienceKey(mldsaKey))
	k.SetAudience(ctx, types.Audience{
		Admin: authtypes.NewModuleAddress(govtypes.ModuleName).String(),
		Aud:   mldsaAud,
		Key:   mldsaKey,
	})
	now := ctx.BlockTime()
	mldsaToken := signMLDSA(t, sk, map[string]interface{}{"alg": "ML-DSA-65", "typ": "JWT"}, map[string]interface{}{
		"aud": mldsaAud,
		"sub": limitsSub,
		"iat": now.Unix(),
		"nbf": now.Unix(),
		"exp": now.Add(5 * time.Minute).Unix(),
	}, nil)

	cases := []struct {
		aud   string
		token string
	}{
		{rsaAud, rsaToken},
		{mldsaAud, mldsaToken},
	}
	for _, tc := range cases {
		stored, found := k.GetAudience(ctx, tc.aud)
		require.True(t, found)
		want := uint64(1_000 + len(tc.token) + len(stored.Key))

		t.Run(tc.aud+"/ValidateJWT", func(t *testing.T) {
			before := ctx.GasMeter().GasConsumed()
			_, err := k.ValidateJWT(ctx, &types.QueryValidateJWTRequest{Aud: tc.aud, Sub: limitsSub, SigBytes: tc.token})
			require.NoError(t, err)
			require.Equal(t, want, ctx.GasMeter().GasConsumed()-before)
		})
		t.Run(tc.aud+"/DecodeJWT", func(t *testing.T) {
			before := ctx.GasMeter().GasConsumed()
			_, err := k.DecodeJWT(ctx, &types.QueryDecodeJWTRequest{Aud: tc.aud, Sub: limitsSub, SigBytes: tc.token})
			require.NoError(t, err)
			require.Equal(t, want, ctx.GasMeter().GasConsumed()-before)
		})
		t.Run(tc.aud+"/VerifyJWS", func(t *testing.T) {
			before := ctx.GasMeter().GasConsumed()
			_, err := k.VerifyJWS(ctx, &types.QueryVerifyJWSRequest{Aud: tc.aud, SigBytes: tc.token})
			require.NoError(t, err)
			require.Equal(t, want, ctx.GasMeter().GasConsumed()-before)
		})
	}

	t.Run("rejected oversized token still pays", func(t *testing.T) {
		stored, _ := k.GetAudience(ctx, rsaAud)
		before := ctx.GasMeter().GasConsumed()
		_, err := k.ValidateJWT(ctx, &types.QueryValidateJWTRequest{Aud: rsaAud, Sub: limitsSub, SigBytes: strings.Repeat("a", types.MaxJWTSize+1)})
		require.Error(t, err)
		// The token-byte term is counted up to MaxJWTSize.
		require.Equal(t, uint64(1_000+16_384+len(stored.Key)), ctx.GasMeter().GasConsumed()-before)
	})
}

func TestPrivateClaimValueTypes(t *testing.T) {
	claimCases := []struct {
		name  string
		value interface{}
		want  string
	}{
		{"integer", float64(123123), "123123"},
		{"fraction", 1.5, "1.5"},
		{"bool", true, "true"},
		{"null", nil, "null"},
		{"array", []interface{}{"a", 1}, `["a",1]`},
		{"object", map[string]interface{}{"nested": "object"}, `{"nested":"object"}`},
		{"string", "text", "text"},
	}

	for _, kind := range []string{"RS256", "ES256", "HS256"} {
		k, ctx := limitsContext(t)
		aud := "claims-" + strings.ToLower(kind)
		alg, key := limitsAudience(t, k, ctx, aud, kind)

		for _, cc := range claimCases {
			t.Run(kind+"/"+cc.name, func(t *testing.T) {
				token := signLimitsToken(t, ctx, aud, alg, key, cc.value, true)

				var validated *types.QueryValidateJWTResponse
				require.NotPanics(t, func() {
					var err error
					validated, err = k.ValidateJWT(ctx, &types.QueryValidateJWTRequest{Aud: aud, Sub: limitsSub, SigBytes: token})
					require.NoError(t, err)
				})
				got := map[string]string{}
				for _, c := range validated.PrivateClaims {
					got[c.Key] = c.Value
				}
				require.Equal(t, map[string]string{"c": cc.want}, got)

				var decoded *types.QueryDecodeJWTResponse
				require.NotPanics(t, func() {
					var err error
					decoded, err = k.DecodeJWT(ctx, &types.QueryDecodeJWTRequest{Aud: aud, Sub: limitsSub, SigBytes: token})
					require.NoError(t, err)
				})
				var decodedValue *string
				for _, c := range decoded.Claims {
					if c.Key == "c" {
						v := c.Value
						decodedValue = &v
					}
				}
				require.NotNil(t, decodedValue)
				require.Equal(t, cc.want, *decodedValue)
			})
		}
	}
}
