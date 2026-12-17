package types_test

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/cloudflare/circl/sign/mldsa/mldsa65"
	"github.com/stretchr/testify/require"

	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	govtypes "github.com/cosmos/cosmos-sdk/x/gov/types"

	"github.com/burnt-labs/xion/x/jwk/types"
)

// mainnetRSAJWK is the audience key registered on xion-mainnet-1 for
// project-live-7e4a3221-79cd-4f34-ac1d-fedac4bde13e (RSA-4096, RS256, no kid).
const mainnetRSAJWK = `{"alg":"RS256","e":"AQAB","kty":"RSA","n":"ogx8IwOclQm15zGPhaGHsLaX76-q9cjzTbf9Ku_DyH9eOmw5wXmWkd17KN2dq7tZMPEZPBXPUsMn3PMsm30GKo6mv7a7OnuTgYYO83nliLG7JF3rmyKGl8-zCW2ASVFWll9ivU7NKOpILG0FoBChaNhlwlg-1dMZ5HauB5QUn6KMLruc5miaAZDdsEm-JzRadnby-urRWU3RQGu7U1RKHLkgBzvGRRRxVP-hrcT-covg5NqTAfZI0JBtMPWUdh0sxAiCQv1TRdAOmORVdd7AlMr20b7e6FJuhhtXyFNhvl1xuQ5WeqiWhA5OvXodZNpC9wXhKoAbHSgOPm1OupOAt71Q6FSt7SDYYyNUmXXukhokbiegXWdnMPJjme8Vj1-weGM-g3TCrhPZ4sK411nlhGLXEgaSvKnTC2n82hapwnwuiwQlS7P1e1RVhvVxixIt7z5MSNNONX1k8Q0G8JLHtIAD-Kp3EQ719vu3u2usQ-w-t80Uu-iewcBj_DNK6CD57xHp9Jij-3fNhM3Yz_lQOgv2auRaGKSpntoHLJ80BydHVefrS8mex14TlktOHxYaVKQAOOGnxfX5AWevuALlW3xh7_qxqlswwQNAZ0Zv-7az6-ySMIcyMQJF4U9TN4uORcekn4BQhipm7N6Ovv875w9FkTa4n_EBg3MCFzmlPGE"}`

func mldsaTestPub(t *testing.T) string {
	t.Helper()
	pk, _ := mldsa65.NewKeyFromSeed(&[32]byte{1})
	return base64.RawURLEncoding.EncodeToString(pk.Bytes())
}

// akpJWK builds an AKP JWK JSON object from the given members.
func akpJWK(t *testing.T, members map[string]interface{}) string {
	t.Helper()
	bz, err := json.Marshal(members)
	require.NoError(t, err)
	return string(bz)
}

func validAKP(t *testing.T) map[string]interface{} {
	t.Helper()
	return map[string]interface{}{
		"kty": "AKP",
		"alg": "ML-DSA-65",
		"pub": mldsaTestPub(t),
	}
}

func withMembers(base map[string]interface{}, extra map[string]interface{}) map[string]interface{} {
	out := make(map[string]interface{}, len(base)+len(extra))
	for k, v := range base {
		out[k] = v
	}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

func keySet(members ...string) string {
	return `{"keys":[` + strings.Join(members, ",") + `]}`
}

func rsaWithKid(t *testing.T, kid string) string {
	t.Helper()
	var m map[string]interface{}
	require.NoError(t, json.Unmarshal([]byte(mainnetRSAJWK), &m))
	m["kid"] = kid
	bz, err := json.Marshal(m)
	require.NoError(t, err)
	return string(bz)
}

func TestParseAudienceKeys(t *testing.T) {
	pub := mldsaTestPub(t)
	sum := sha256.Sum256([]byte(`{"alg":"ML-DSA-65","kty":"AKP","pub":"` + pub + `"}`))
	thumbprint := base64.RawURLEncoding.EncodeToString(sum[:])

	t.Run("mainnet RSA JWK is legacy", func(t *testing.T) {
		ks, err := types.ParseAudienceKeys(mainnetRSAJWK)
		require.NoError(t, err)
		require.True(t, ks.Legacy)
		require.Len(t, ks.Keys, 1)
		require.Equal(t, "RS256", ks.Keys[0].Alg.String())
		require.Empty(t, ks.Keys[0].Kid)
	})

	t.Run("AKP key, kid defaults to the thumbprint", func(t *testing.T) {
		ks, err := types.ParseAudienceKeys(akpJWK(t, validAKP(t)))
		require.NoError(t, err)
		require.False(t, ks.Legacy)
		require.Len(t, ks.Keys, 1)
		require.Equal(t, types.AlgMLDSA65, ks.Keys[0].Alg)
		require.Equal(t, thumbprint, ks.Keys[0].Kid)
		pk, ok := ks.Keys[0].Key.(*mldsa65.PublicKey)
		require.True(t, ok)
		require.Equal(t, pub, base64.RawURLEncoding.EncodeToString(pk.Bytes()))
	})

	t.Run("AKP key keeps an explicit kid, use and key_ops", func(t *testing.T) {
		ks, err := types.ParseAudienceKeys(akpJWK(t, withMembers(validAKP(t), map[string]interface{}{
			"kid": "mldsa-1", "use": "sig", "key_ops": []string{"verify"},
		})))
		require.NoError(t, err)
		require.Equal(t, "mldsa-1", ks.Keys[0].Kid)
	})

	t.Run("set of RSA and AKP", func(t *testing.T) {
		raw := keySet(rsaWithKid(t, "rs256-1"), akpJWK(t, withMembers(validAKP(t), map[string]interface{}{"kid": thumbprint})))
		ks, err := types.ParseAudienceKeys(raw)
		require.NoError(t, err)
		require.False(t, ks.Legacy)
		require.Len(t, ks.Keys, 2)
		require.Equal(t, "RS256", ks.Keys[0].Alg.String())
		require.Equal(t, "rs256-1", ks.Keys[0].Kid)
		require.Equal(t, types.AlgMLDSA65, ks.Keys[1].Alg)
		require.Equal(t, thumbprint, ks.Keys[1].Kid)
	})

	t.Run("set: RSA member without kid is allowed", func(t *testing.T) {
		raw := keySet(mainnetRSAJWK, akpJWK(t, withMembers(validAKP(t), map[string]interface{}{"kid": "a"})))
		ks, err := types.ParseAudienceKeys(raw)
		require.NoError(t, err)
		require.Len(t, ks.Keys, 2)
		require.Empty(t, ks.Keys[0].Kid)
	})

	errCases := []struct {
		name    string
		raw     func(t *testing.T) string
		wantMsg string
	}{
		{"AKP with priv", func(t *testing.T) string {
			return akpJWK(t, withMembers(validAKP(t), map[string]interface{}{"priv": "AAAA"}))
		}, "private keys must not be stored on-chain"},
		{"AKP pub of 1951 bytes", func(t *testing.T) string {
			pk, _ := mldsa65.NewKeyFromSeed(&[32]byte{1})
			short := base64.RawURLEncoding.EncodeToString(pk.Bytes()[:mldsa65.PublicKeySize-1])
			return akpJWK(t, withMembers(validAKP(t), map[string]interface{}{"pub": short}))
		}, "1952"},
		{"AKP alg ML-DSA-44", func(t *testing.T) string {
			return akpJWK(t, withMembers(validAKP(t), map[string]interface{}{"alg": "ML-DSA-44"}))
		}, "ML-DSA-44"},
		{"AKP without alg", func(t *testing.T) string {
			m := validAKP(t)
			delete(m, "alg")
			return akpJWK(t, m)
		}, "alg"},
		{"AKP pub with padding", func(t *testing.T) string {
			pk, _ := mldsa65.NewKeyFromSeed(&[32]byte{1})
			padded := base64.URLEncoding.EncodeToString(pk.Bytes())
			require.True(t, strings.HasSuffix(padded, "="))
			return akpJWK(t, withMembers(validAKP(t), map[string]interface{}{"pub": padded}))
		}, "pub"},
		{"AKP pub in standard base64", func(t *testing.T) string {
			pk, _ := mldsa65.NewKeyFromSeed(&[32]byte{1})
			std := base64.RawStdEncoding.EncodeToString(pk.Bytes())
			require.True(t, strings.ContainsAny(std, "+/"))
			return akpJWK(t, withMembers(validAKP(t), map[string]interface{}{"pub": std}))
		}, "pub"},
		{"AKP unknown member", func(t *testing.T) string {
			return akpJWK(t, withMembers(validAKP(t), map[string]interface{}{"x": "y"}))
		}, `"x"`},
		{"AKP use enc", func(t *testing.T) string {
			return akpJWK(t, withMembers(validAKP(t), map[string]interface{}{"use": "enc"}))
		}, "use"},
		{"AKP key_ops sign", func(t *testing.T) string {
			return akpJWK(t, withMembers(validAKP(t), map[string]interface{}{"key_ops": []string{"sign"}}))
		}, "key_ops"},
		{"AKP empty kid", func(t *testing.T) string {
			return akpJWK(t, withMembers(validAKP(t), map[string]interface{}{"kid": ""}))
		}, "kid"},
		{"set of 3", func(t *testing.T) string {
			return keySet(
				rsaWithKid(t, "a"),
				akpJWK(t, withMembers(validAKP(t), map[string]interface{}{"kid": "b"})),
				akpJWK(t, withMembers(validAKP(t), map[string]interface{}{"kid": "c"})),
			)
		}, "at most 2"},
		{"empty set", func(t *testing.T) string { return `{"keys":[]}` }, "at least one"},
		{"set duplicate kid", func(t *testing.T) string {
			return keySet(rsaWithKid(t, "dup"), akpJWK(t, withMembers(validAKP(t), map[string]interface{}{"kid": "dup"})))
		}, "duplicate kid"},
		{"set with HS256 member", func(t *testing.T) string {
			return keySet(`{"kty":"oct","k":"c2VjcmV0","alg":"HS256","kid":"h"}`, akpJWK(t, withMembers(validAKP(t), map[string]interface{}{"kid": "b"})))
		}, "invalid algorithm"},
		{"set with extra top-level member", func(t *testing.T) string {
			return `{"keys":[` + akpJWK(t, withMembers(validAKP(t), map[string]interface{}{"kid": "b"})) + `],"kty":"RSA"}`
		}, "keys"},
		{"set AKP member without kid", func(t *testing.T) string {
			return keySet(rsaWithKid(t, "a"), akpJWK(t, validAKP(t)))
		}, "kid"},
		{"set with two same-alg keys without kids", func(t *testing.T) string {
			return keySet(mainnetRSAJWK, mainnetRSAJWK)
		}, "ambiguous"},
		{"set with a nested set", func(t *testing.T) string {
			return keySet(keySet(rsaWithKid(t, "a")))
		}, "invalid jwk"},
		{"keys is not an array", func(t *testing.T) string { return `{"keys":{}}` }, "keys"},
		{"RSA key claiming ML-DSA-65", func(t *testing.T) string {
			return strings.Replace(mainnetRSAJWK, `"alg":"RS256"`, `"alg":"ML-DSA-65"`, 1)
		}, "requires kty=AKP"},
		{"not JSON", func(t *testing.T) string { return `nope` }, "invalid jwk"},
	}
	for _, tc := range errCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := types.ParseAudienceKeys(tc.raw(t))
			require.Error(t, err)
			require.ErrorIs(t, err, types.ErrInvalidJWK)
			require.Contains(t, err.Error(), tc.wantMsg)
		})
	}
}

func TestValidateAudienceKey(t *testing.T) {
	t.Run("AKP key within the size limit", func(t *testing.T) {
		require.NoError(t, types.ValidateAudienceKey(akpJWK(t, validAKP(t))))
	})

	t.Run("RSA + AKP set within the size limit", func(t *testing.T) {
		raw := keySet(rsaWithKid(t, "rs256-1"), akpJWK(t, withMembers(validAKP(t), map[string]interface{}{"kid": "mldsa-1"})))
		require.LessOrEqual(t, len(raw), types.MaxJWKKeySize)
		require.NoError(t, types.ValidateAudienceKey(raw))
	})

	t.Run("oversized key", func(t *testing.T) {
		err := types.ValidateAudienceKey(strings.Repeat("a", types.MaxJWKKeySize+1))
		require.ErrorIs(t, err, types.ErrInvalidJWK)
		require.Contains(t, err.Error(), "exceeds maximum")
	})
}

func TestMsgAudienceAcceptsAKPKeys(t *testing.T) {
	admin := authtypes.NewModuleAddress(govtypes.ModuleName).String()
	akp := akpJWK(t, validAKP(t))
	set := keySet(rsaWithKid(t, "rs256-1"), akpJWK(t, withMembers(validAKP(t), map[string]interface{}{"kid": "mldsa-1"})))

	for name, key := range map[string]string{"AKP": akp, "set": set} {
		t.Run(name, func(t *testing.T) {
			require.NoError(t, types.NewMsgCreateAudience(admin, "aud", key).ValidateBasic())
			require.NoError(t, types.NewMsgUpdateAudience(admin, admin, "aud", "", key).ValidateBasic())
			gs := types.GenesisState{
				Params:       types.DefaultParams(),
				AudienceList: []types.Audience{{Aud: "aud", Admin: admin, Key: key}},
			}
			require.NoError(t, gs.Validate())
		})
	}

	bad := akpJWK(t, withMembers(validAKP(t), map[string]interface{}{"priv": "AAAA"}))
	t.Run("invalid AKP key is rejected everywhere", func(t *testing.T) {
		require.ErrorIs(t, types.NewMsgCreateAudience(admin, "aud", bad).ValidateBasic(), types.ErrInvalidJWK)
		require.ErrorIs(t, types.NewMsgUpdateAudience(admin, admin, "aud", "", bad).ValidateBasic(), types.ErrInvalidJWK)
		gs := types.GenesisState{
			Params:       types.DefaultParams(),
			AudienceList: []types.Audience{{Aud: "bad-aud", Admin: admin, Key: bad}},
		}
		err := gs.Validate()
		require.ErrorIs(t, err, types.ErrInvalidJWK)
		require.Contains(t, err.Error(), "bad-aud")
	})

	t.Run("RSA key claiming ML-DSA-65 is rejected by the legacy path", func(t *testing.T) {
		raw := strings.Replace(mainnetRSAJWK, `"alg":"RS256"`, `"alg":"ML-DSA-65"`, 1)
		err := types.NewMsgCreateAudience(admin, "aud", raw).ValidateBasic()
		require.ErrorIs(t, err, types.ErrInvalidJWK)
		require.Contains(t, err.Error(), "requires kty=AKP")
	})
}
