package keeper_test

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"testing"

	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"
	circlmldsa65 "github.com/cloudflare/circl/sign/mldsa/mldsa65"
	"github.com/stretchr/testify/require"

	"github.com/cosmos/cosmos-sdk/store/v2/prefix"
	sdk "github.com/cosmos/cosmos-sdk/types"

	xionapp "github.com/burnt-labs/xion/app"
	"github.com/burnt-labs/xion/x/abstractaccount/keeper"
	"github.com/burnt-labs/xion/x/abstractaccount/types"
	jwktypes "github.com/burnt-labs/xion/x/jwk/types"
)

// setContractAuthenticator writes raw account-contract state, as the xion
// account contract stores authenticator id.
func setContractAuthenticator(app *xionapp.WasmApp, ctx sdk.Context, account sdk.AccAddress, id uint8, raw string) {
	store := prefix.NewStore(ctx.KVStore(app.GetKey(wasmtypes.StoreKey)), wasmtypes.GetContractStorePrefix(account))
	store.Set(keeper.ContractAuthenticatorKey(id), []byte(raw))
}

func mustMarshalJSON(t *testing.T, v interface{}) string {
	t.Helper()
	bz, err := json.Marshal(v)
	require.NoError(t, err)
	return string(bz)
}

// rsaJWK is an RS256 public JWK, built like the x/jwk fixtures.
func rsaJWK(t *testing.T, kid string) map[string]interface{} {
	t.Helper()
	sk, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	m := map[string]interface{}{
		"kty": "RSA",
		"alg": "RS256",
		"n":   base64.RawURLEncoding.EncodeToString(sk.N.Bytes()),
		"e":   "AQAB",
	}
	if kid != "" {
		m["kid"] = kid
	}
	return m
}

// akpJWK is an ML-DSA-65 AKP public JWK, built like the x/jwk fixtures.
func akpJWK(seed byte, kid string) map[string]interface{} {
	pk, _ := circlmldsa65.NewKeyFromSeed(&[32]byte{seed})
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

func TestContractAuthenticatorKey(t *testing.T) {
	want := append([]byte{0x00, 0x0e}, append([]byte("authenticators"), 0x01)...)
	require.Equal(t, want, keeper.ContractAuthenticatorKey(1))
	require.Equal(t, byte(0xff), keeper.ContractAuthenticatorKey(255)[16])
}

func TestContractAuthenticator(t *testing.T) {
	app := xionapp.Setup(t)
	ctx := app.NewContext(false)
	k := app.AbstractAccountKeeper
	account := xionapp.RandomAccAddress()

	kind, raw, found := k.ContractAuthenticator(ctx, account, 0)
	require.False(t, found, "an address with no contract has no authenticator")
	require.Equal(t, types.AuthenticatorUnknown, kind)
	require.Nil(t, raw)
	require.Equal(t, types.SignatureClassical, k.ClassifyAuthenticator(ctx, account, 0))

	setContractAuthenticator(app, ctx, account, 0, `{"Secp256K1":{"pubkey":"AA=="}}`)
	setContractAuthenticator(app, ctx, account, 1, `{"MlDsa65":{"pubkey":"AA=="}}`)
	setContractAuthenticator(app, ctx, account, 2, `{"Foo":{}}`)

	kind, raw, found = k.ContractAuthenticator(ctx, account, 0)
	require.True(t, found)
	require.Equal(t, types.AuthenticatorSecp256K1, kind)
	require.Equal(t, `{"Secp256K1":{"pubkey":"AA=="}}`, string(raw))

	require.Equal(t, types.SignatureClassical, k.ClassifyAuthenticator(ctx, account, 0))
	require.Equal(t, types.SignaturePostQuantum, k.ClassifyAuthenticator(ctx, account, 1))
	require.Equal(t, types.SignatureClassical, k.ClassifyAuthenticator(ctx, account, 2), "unknown kind fails closed")
	require.Equal(t, types.SignatureClassical, k.ClassifyAuthenticator(ctx, account, 3), "missing id fails closed")
}

func TestClassifyAuthenticatorValue(t *testing.T) {
	app := xionapp.Setup(t)
	ctx := app.NewContext(false)
	k := app.AbstractAccountKeeper
	admin := xionapp.RandomAccAddress().String()

	keySet := func(keys ...interface{}) string { return mustMarshalJSON(t, map[string]interface{}{"keys": keys}) }
	audiences := map[string]string{
		"rsa-aud":     mustMarshalJSON(t, rsaJWK(t, "")),
		"akp-aud":     mustMarshalJSON(t, akpJWK(1, "")),
		"mixed-aud":   keySet(rsaJWK(t, "r"), akpJWK(2, "a")),
		"akp-set-aud": keySet(akpJWK(3, "a1"), akpJWK(4, "a2")),
	}
	for aud, key := range audiences {
		require.NoError(t, jwktypes.ValidateAudienceKey(key), aud)
		app.JwkKeeper.SetAudience(ctx, jwktypes.Audience{Aud: aud, Key: key, Admin: admin})
	}

	cases := []struct {
		raw  string
		want types.SignatureClass
	}{
		{`{"Jwt":{"aud":"rsa-aud","sub":"u"}}`, types.SignatureClassical},
		{`{"Jwt":{"aud":"akp-aud","sub":"u"}}`, types.SignaturePostQuantum},
		{`{"Jwt":{"aud":"mixed-aud","sub":"u"}}`, types.SignatureClassical},
		{`{"Jwt":{"aud":"akp-set-aud","sub":"u"}}`, types.SignaturePostQuantum},
		{`{"Jwt":{"aud":"missing-aud","sub":"u"}}`, types.SignatureClassical},
		{`{"Jwt":{"sub":"u"}}`, types.SignatureClassical},
		{`{"MlDsa65":{"pubkey":"AA=="}}`, types.SignaturePostQuantum},
		{`{"Secp256K1":{"pubkey":"AA=="}}`, types.SignatureClassical},
		{`{"Ed25519":{"pubkey":"AA=="}}`, types.SignatureClassical},
		{`{"EthWallet":{"address":"0x00"}}`, types.SignatureClassical},
		{`{"Secp256R1":{"pubkey":"AA=="}}`, types.SignatureClassical},
		{`{"Passkey":{"url":"https://x","passkey":"AA=="}}`, types.SignatureClassical},
		{`{"ZKEmail":{"email_salt":"1"}}`, types.SignatureClassical},
		{`not json`, types.SignatureClassical},
	}
	for _, tc := range cases {
		require.Equal(t, tc.want, k.ClassifyAuthenticatorValue(ctx, []byte(tc.raw)), tc.raw)
	}
}
