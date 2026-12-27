package keeper

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	"github.com/cosmos/cosmos-sdk/testutil"

	"github.com/burnt-labs/xion/internal/webauthntest"
	"github.com/burnt-labs/xion/x/xion/types"
)

// Tests exercise error paths via malformed inputs only.

// Tests exercise only basic error paths reachable via public API.
func TestWebAuthNQueries_ErrorPaths(t *testing.T) {
	key := storetypes.NewKVStoreKey(types.StoreKey)
	testCtx := testutil.DefaultContextWithDB(t, key, storetypes.NewTransientStoreKey("transient_test"))
	ctx := testCtx.Ctx
	// Minimal keeper with only store key (methods under test only access store via context if at all)
	k := Keeper{storeKey: key}
	_, err := k.WebAuthNVerifyRegister(ctx, &types.QueryWebAuthNVerifyRegisterRequest{Rp: "://bad", Addr: "a", Challenge: "c", Data: []byte("{}")})
	require.Error(t, err)
	_, err = k.WebAuthNVerifyAuthenticate(ctx, &types.QueryWebAuthNVerifyAuthenticateRequest{Rp: "://bad", Addr: "a", Challenge: "c", Data: []byte("{}")})
	require.Error(t, err)
	_, err = k.WebAuthNVerifyRegister(ctx, &types.QueryWebAuthNVerifyRegisterRequest{Rp: "https://ok", Addr: "a", Challenge: "c", Data: []byte(`{"some":1}`)})
	require.Error(t, err)
	_, err = k.WebAuthNVerifyAuthenticate(ctx, &types.QueryWebAuthNVerifyAuthenticateRequest{Rp: "https://ok", Addr: "a", Challenge: "c", Data: []byte(`{"some":1}`)})
	require.Error(t, err)
}

// Additional focused tests to cover validation helpers.
func TestWebAuthN_ValidationHelpers(t *testing.T) {
	if err := validateCredentialCreation(bytes.NewReader([]byte("not-json"))); err == nil {
		t.Fatal("expected error")
	}
	if err := types.ValidateCredentialRequest(bytes.NewReader([]byte("not-json"))); err == nil {
		t.Fatal("expected error")
	}
}

// TestValidateCredentialRequestBranches covers all branches of types.ValidateCredentialRequest
func TestValidateCredentialRequestBranches(t *testing.T) {
	// 1. Decode error (invalid JSON)
	if err := types.ValidateCredentialRequest(bytes.NewReader([]byte("not-json"))); err == nil {
		t.Fatal("expected decode error")
	}

	// 2. Missing authenticator data -> explicit error branch
	// correct JSON uses "response" per struct tag
	missingAuth := []byte(`{"response":{}}`)
	if err := types.ValidateCredentialRequest(bytes.NewReader(missingAuth)); err == nil {
		t.Fatal("expected missing auth data error")
	}

	// 3. Success path: provide minimally valid authenticator data (37 bytes) base64 encoded inside JSON
	authData := make([]byte, 37)
	for i := 0; i < 32; i++ {
		authData[i] = 1
	}
	// flags (no extensions) already zeroed; counter bytes zeroed
	encoded := base64.RawStdEncoding.EncodeToString(authData)
	good := []byte(`{"response":{"authenticatorData":"` + encoded + `"}}`)
	if err := types.ValidateCredentialRequest(bytes.NewReader(good)); err != nil {
		t.Fatalf("expected success, got %v", err)
	}
}

func TestWebAuthNVerifyRegister_SizeLimit(t *testing.T) {
	key := storetypes.NewKVStoreKey(types.StoreKey)
	testCtx := testutil.DefaultContextWithDB(t, key, storetypes.NewTransientStoreKey("transient_test"))
	ctx := testCtx.Ctx
	k := Keeper{storeKey: key}

	// Test data within limit should pass validation step (may fail later for other reasons)
	smallData := make([]byte, 1024) // 1KB - within limit
	req1 := &types.QueryWebAuthNVerifyRegisterRequest{
		Rp:        "https://example.com",
		Addr:      "test_addr",
		Challenge: "test_challenge",
		Data:      smallData,
	}
	_, err := k.WebAuthNVerifyRegister(ctx, req1)
	// Should not fail due to size limit (may fail for other validation reasons)
	if err != nil {
		require.NotContains(t, err.Error(), "data size")
		require.NotContains(t, err.Error(), "exceeds maximum")
	}

	// Test data at exact limit should pass validation step
	limitData := make([]byte, types.MaxWebAuthDataSize)
	req2 := &types.QueryWebAuthNVerifyRegisterRequest{
		Rp:        "https://example.com",
		Addr:      "test_addr",
		Challenge: "test_challenge",
		Data:      limitData,
	}
	_, err = k.WebAuthNVerifyRegister(ctx, req2)
	// Should not fail due to size limit
	if err != nil {
		require.NotContains(t, err.Error(), "data size")
		require.NotContains(t, err.Error(), "exceeds maximum")
	}

	// Test data exceeding limit should be rejected immediately
	oversizeData := make([]byte, types.MaxWebAuthDataSize+1)
	req3 := &types.QueryWebAuthNVerifyRegisterRequest{
		Rp:        "https://example.com",
		Addr:      "test_addr",
		Challenge: "test_challenge",
		Data:      oversizeData,
	}
	_, err = k.WebAuthNVerifyRegister(ctx, req3)
	require.Error(t, err)
	require.Contains(t, err.Error(), "data size")
	require.Contains(t, err.Error(), "exceeds maximum")

	t.Logf("Successfully rejected oversized data (%d bytes): %v", len(oversizeData), err)
}

func TestWebAuthNVerifyAuthenticate_SizeLimit(t *testing.T) {
	key := storetypes.NewKVStoreKey(types.StoreKey)
	testCtx := testutil.DefaultContextWithDB(t, key, storetypes.NewTransientStoreKey("transient_test"))
	ctx := testCtx.Ctx
	k := Keeper{storeKey: key}

	// Test data exceeding limit should be rejected immediately
	oversizeData := make([]byte, types.MaxWebAuthDataSize+1)
	req := &types.QueryWebAuthNVerifyAuthenticateRequest{
		Rp:         "https://example.com",
		Addr:       "test_addr",
		Challenge:  "test_challenge",
		Credential: []byte("{}"),
		Data:       oversizeData,
	}
	_, err := k.WebAuthNVerifyAuthenticate(ctx, req)
	require.Error(t, err)
	require.Contains(t, err.Error(), "data size")
	require.Contains(t, err.Error(), "exceeds maximum")

	t.Logf("Successfully rejected oversized auth data (%d bytes): %v", len(oversizeData), err)

	// Test credential exceeding limit should be rejected immediately
	oversizeCredential := make([]byte, types.MaxWebAuthDataSize+1)
	req2 := &types.QueryWebAuthNVerifyAuthenticateRequest{
		Rp:         "https://example.com",
		Addr:       "test_addr",
		Challenge:  "test_challenge",
		Credential: oversizeCredential,
		Data:       []byte("{}"),
	}
	_, err = k.WebAuthNVerifyAuthenticate(ctx, req2)
	require.Error(t, err)
	require.Contains(t, err.Error(), "credential size")
	require.Contains(t, err.Error(), "exceeds maximum")

	t.Logf("Successfully rejected oversized credential (%d bytes): %v", len(oversizeCredential), err)
}

func TestWebAuthNVerifyRegister_ErrorBranches(t *testing.T) {
	key := storetypes.NewKVStoreKey(types.StoreKey)
	testCtx := testutil.DefaultContextWithDB(t, key, storetypes.NewTransientStoreKey("transient_test"))
	ctx := testCtx.Ctx
	k := Keeper{storeKey: key}

	// Test invalid URL parsing
	_, err := k.WebAuthNVerifyRegister(ctx, &types.QueryWebAuthNVerifyRegisterRequest{
		Rp:        "://invalid-url",
		Addr:      "addr",
		Challenge: "challenge",
		Data:      []byte("{}"),
	})
	require.Error(t, err)

	// Test valid URL but invalid credential data
	_, err = k.WebAuthNVerifyRegister(ctx, &types.QueryWebAuthNVerifyRegisterRequest{
		Rp:        "https://example.com",
		Addr:      "addr",
		Challenge: "challenge",
		Data:      []byte("invalid json"),
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "Web auth is not valid")

	// Test valid JSON but invalid credential format
	_, err = k.WebAuthNVerifyRegister(ctx, &types.QueryWebAuthNVerifyRegisterRequest{
		Rp:        "https://example.com",
		Addr:      "addr",
		Challenge: "challenge",
		Data:      []byte(`{"invalid": "format"}`),
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "Web auth is not valid")
}

func TestWebAuthNVerifyAuthenticate_ErrorBranches(t *testing.T) {
	key := storetypes.NewKVStoreKey(types.StoreKey)
	testCtx := testutil.DefaultContextWithDB(t, key, storetypes.NewTransientStoreKey("transient_test"))
	ctx := testCtx.Ctx
	k := Keeper{storeKey: key}

	// Test invalid URL parsing
	_, err := k.WebAuthNVerifyAuthenticate(ctx, &types.QueryWebAuthNVerifyAuthenticateRequest{
		Rp:         "://invalid-url",
		Addr:       "addr",
		Challenge:  "challenge",
		Credential: []byte("{}"),
		Data:       []byte("{}"),
	})
	require.Error(t, err)

	// Test valid URL but invalid credential data
	_, err = k.WebAuthNVerifyAuthenticate(ctx, &types.QueryWebAuthNVerifyAuthenticateRequest{
		Rp:         "https://example.com",
		Addr:       "addr",
		Challenge:  "challenge",
		Credential: []byte("{}"),
		Data:       []byte("invalid json"),
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "Web auth is not valid")

	// Test invalid credential JSON unmarshaling
	_, err = k.WebAuthNVerifyAuthenticate(ctx, &types.QueryWebAuthNVerifyAuthenticateRequest{
		Rp:         "https://example.com",
		Addr:       "addr",
		Challenge:  "challenge",
		Credential: []byte("invalid json"),
		Data:       []byte(`{"response":{"authenticatorData":""}}`),
	})
	require.Error(t, err)

	// Test valid credential JSON but invalid format
	_, err = k.WebAuthNVerifyAuthenticate(ctx, &types.QueryWebAuthNVerifyAuthenticateRequest{
		Rp:         "https://example.com",
		Addr:       "addr",
		Challenge:  "challenge",
		Credential: []byte(`{"invalid": "credential"}`),
		Data:       []byte(`{"response":{"authenticatorData":""}}`),
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "Web auth is not valid")
}

func TestWebAuthNVerifyRegister_PanicRecovery(t *testing.T) {
	key := storetypes.NewKVStoreKey(types.StoreKey)
	testCtx := testutil.DefaultContextWithDB(t, key, storetypes.NewTransientStoreKey("transient_test"))
	ctx := testCtx.Ctx
	k := Keeper{storeKey: key}

	// Test panic recovery with malformed data that might cause panic
	malformedData := make([]byte, 100)
	for i := range malformedData {
		malformedData[i] = 0xFF // Fill with invalid data
	}

	req := &types.QueryWebAuthNVerifyRegisterRequest{
		Rp:        "https://example.com",
		Addr:      "test_addr",
		Challenge: "test_challenge",
		Data:      malformedData,
	}

	// Should not panic, should return error instead
	_, err := k.WebAuthNVerifyRegister(ctx, req)
	require.Error(t, err)
	require.Contains(t, err.Error(), "Web auth is not valid")
}

func TestWebAuthNVerifyAuthenticate_PanicRecovery(t *testing.T) {
	key := storetypes.NewKVStoreKey(types.StoreKey)
	testCtx := testutil.DefaultContextWithDB(t, key, storetypes.NewTransientStoreKey("transient_test"))
	ctx := testCtx.Ctx
	k := Keeper{storeKey: key}

	// Test panic recovery with malformed data
	malformedData := make([]byte, 100)
	for i := range malformedData {
		malformedData[i] = 0xFF // Fill with invalid data
	}

	req := &types.QueryWebAuthNVerifyAuthenticateRequest{
		Rp:         "https://example.com",
		Addr:       "test_addr",
		Challenge:  "test_challenge",
		Credential: []byte("{}"),
		Data:       malformedData,
	}

	// Should not panic, should return error instead
	_, err := k.WebAuthNVerifyAuthenticate(ctx, req)
	require.Error(t, err)
	require.Contains(t, err.Error(), "Web auth is not valid")
}

func TestWebAuthNVerifyRegister_SuccessPathAttempt(t *testing.T) {
	key := storetypes.NewKVStoreKey(types.StoreKey)
	testCtx := testutil.DefaultContextWithDB(t, key, storetypes.NewTransientStoreKey("transient_test"))
	ctx := testCtx.Ctx
	k := Keeper{storeKey: key}

	// Test with properly formatted (though still invalid) WebAuthn data
	// This will pass initial validation steps but fail on cryptographic verification
	webauthnData := `{
		"id": "test-id",
		"rawId": "dGVzdC1pZA",
		"response": {
			"attestationObject": "o2NmbXRkbm9uZWdhdHRTdG10oGhhdXRoRGF0YVikSZYN5YgOjGh0NBcPZHZgW4_krrmihjLHmVzzuoMdl2NBAAAAAgAAAAAAAAAAAAAAAAAAAAAADnRlc3QtaWQAAEExAgMmIAEhWCAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAIJWCEIhWAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAg",
			"clientDataJSON": "eyJ0eXBlIjoid2ViYXV0aG4uY3JlYXRlIiwiY2hhbGxlbmdlIjoidGVzdC1jaGFsbGVuZ2UiLCJvcmlnaW4iOiJodHRwczovL2V4YW1wbGUuY29tIiwiY3Jvc3NPcmlnaW4iOmZhbHNlfQ"
		},
		"type": "public-key"
	}`

	req := &types.QueryWebAuthNVerifyRegisterRequest{
		Rp:        "https://example.com",
		Addr:      "test_addr",
		Challenge: "test_challenge",
		Data:      []byte(webauthnData),
	}

	// This will go through more of the code path before failing on verification
	_, err := k.WebAuthNVerifyRegister(ctx, req)
	require.Error(t, err)
	// The error will be from the verification stage, not parsing
}

func TestWebAuthNVerifyRegister_ValidationPathCoverage(t *testing.T) {
	key := storetypes.NewKVStoreKey(types.StoreKey)
	testCtx := testutil.DefaultContextWithDB(t, key, storetypes.NewTransientStoreKey("transient_test"))
	ctx := testCtx.Ctx
	k := Keeper{storeKey: key}

	// Test validateCredentialCreation error path
	//nolint:gosec // G101: Test fixture data, not actual credentials
	invalidCredentialData := `{
		"id": "test-id",
		"rawId": "dGVzdC1pZA",
		"response": {
			"clientDataJSON": "invalid_base64_data_that_will_cause_unmarshal_error"
		},
		"type": "public-key"
	}`

	req := &types.QueryWebAuthNVerifyRegisterRequest{
		Rp:        "https://example.com",
		Addr:      "test_addr",
		Challenge: "test_challenge",
		Data:      []byte(invalidCredentialData),
	}

	_, err := k.WebAuthNVerifyRegister(ctx, req)
	require.Error(t, err)
	require.Contains(t, err.Error(), "Web auth is not valid")

	// Test ParseCredentialCreationResponseBody error path
	malformedResponseData := `{
		"id": "test-id",
		"rawId": "dGVzdC1pZA",
		"response": "not_a_proper_response_object",
		"type": "public-key"
	}`

	req2 := &types.QueryWebAuthNVerifyRegisterRequest{
		Rp:        "https://example.com",
		Addr:      "test_addr",
		Challenge: "test_challenge",
		Data:      []byte(malformedResponseData),
	}

	_, err = k.WebAuthNVerifyRegister(ctx, req2)
	require.Error(t, err)
	require.Contains(t, err.Error(), "Web auth is not valid")

	// Test JSON Marshal error path - this is harder to trigger directly
	// but we can test the success path until verification fails
	wellFormedButInvalidData := `{
		"id": "test-id",
		"rawId": "dGVzdC1pZA==",
		"response": {
			"attestationObject": "o2NmbXRkbm9uZWdhdHRTdG10oGhhdXRoRGF0YVkBJkmWDeWIDoxodDQXD2R2YFuP5K65ooYyx5lc87qDHZdjQQAAAAIAAAAAAAAAAAAAAAAAAAAAAA50ZXN0LWlkAAAAAAABAgMmIAEhWCAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAIlYIQiFYAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=",
			"clientDataJSON": "eyJ0eXBlIjoid2ViYXV0aG4uY3JlYXRlIiwiY2hhbGxlbmdlIjoidGVzdC1jaGFsbGVuZ2UiLCJvcmlnaW4iOiJodHRwczovL2V4YW1wbGUuY29tIn0="
		},
		"type": "public-key"
	}`

	req3 := &types.QueryWebAuthNVerifyRegisterRequest{
		Rp:        "https://example.com",
		Addr:      "test_addr",
		Challenge: "test_challenge",
		Data:      []byte(wellFormedButInvalidData),
	}

	// This should go deeper into the verification process
	_, err = k.WebAuthNVerifyRegister(ctx, req3)
	require.Error(t, err)
	// Will fail on actual verification but covers more code paths
}

func TestWebAuthNVerifyRegister_URLParsingError(t *testing.T) {
	key := storetypes.NewKVStoreKey(types.StoreKey)
	testCtx := testutil.DefaultContextWithDB(t, key, storetypes.NewTransientStoreKey("transient_test"))
	ctx := testCtx.Ctx
	k := Keeper{storeKey: key}

	// Test invalid URL that will cause url.Parse to fail
	invalidURLReq := &types.QueryWebAuthNVerifyRegisterRequest{
		Rp:        "://invalid-url-scheme", // Invalid URL
		Addr:      "test_addr",
		Challenge: "test_challenge",
		Data:      []byte("small_data"),
	}
	_, err := k.WebAuthNVerifyRegister(ctx, invalidURLReq)
	require.Error(t, err)
	// Should be a URL parsing error, not wrapped in ErrNoValidWebAuth
	require.NotContains(t, err.Error(), "Web auth is not valid")
}

func TestWebAuthNVerifyAuthenticate_SuccessPathAttempt(t *testing.T) {
	key := storetypes.NewKVStoreKey(types.StoreKey)
	testCtx := testutil.DefaultContextWithDB(t, key, storetypes.NewTransientStoreKey("transient_test"))
	ctx := testCtx.Ctx
	k := Keeper{storeKey: key}

	// Test with properly formatted authentication data
	authData := `{
		"id": "test-id",
		"rawId": "dGVzdC1pZA",
		"response": {
			"authenticatorData": "SZYN5YgOjGh0NBcPZHZgW4_krrmihjLHmVzzuoMdl2MBAAAACQ",
			"clientDataJSON": "eyJ0eXBlIjoid2ViYXV0aG4uZ2V0IiwiY2hhbGxlbmdlIjoidGVzdC1jaGFsbGVuZ2UiLCJvcmlnaW4iOiJodHRwczovL2V4YW1wbGUuY29tIiwiY3Jvc3NPcmlnaW4iOmZhbHNlfQ",
			"signature": "MEUCIQDTGGwJhvs_j_4j",
			"userHandle": ""
		},
		"type": "public-key"
	}`

	//nolint:gosec // G101: Test fixture data, not actual credentials
	credential := `{
		"id": "test-id",
		"publicKey": "pSJYIAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAIhWAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
		"attestationType": "none"
	}`

	req := &types.QueryWebAuthNVerifyAuthenticateRequest{
		Rp:         "https://example.com",
		Addr:       "test_addr",
		Challenge:  "test_challenge",
		Credential: []byte(credential),
		Data:       []byte(authData),
	}

	// This will go through more of the code path before failing on verification
	_, err := k.WebAuthNVerifyAuthenticate(ctx, req)
	require.Error(t, err)
	// The error will be from the verification stage, not parsing
}

func TestValidateAttestation_ErrorBranches(t *testing.T) {
	// Test data too short (less than 37 bytes)
	shortData := make([]byte, 36)
	err := types.ValidateAuthenticatorData(shortData)
	require.Error(t, err)
	require.Contains(t, err.Error(), "expected data greater than 37 bytes")

	// Test valid length data with no extensions
	validData := make([]byte, 37)
	// Set RPID hash (first 32 bytes)
	for i := 0; i < 32; i++ {
		validData[i] = byte(i % 256)
	}
	// Flags byte (no extensions flag set)
	validData[32] = 0x00
	// Counter (4 bytes)
	validData[33] = 0x00
	validData[34] = 0x00
	validData[35] = 0x00
	validData[36] = 0x01

	err = types.ValidateAuthenticatorData(validData)
	require.NoError(t, err)

	// Extensions flag set with extension data after the header: accepted.
	extensionsData := make([]byte, 40)
	copy(extensionsData, validData)
	extensionsData[32] = 0x80 // ED flag (bit 7)
	extensionsData[37] = 0xA0 // an empty CBOR map
	require.NoError(t, types.ValidateAuthenticatorData(extensionsData))

	// Extensions flag set but nothing after the header: rejected.
	missingExtensions := make([]byte, 37)
	copy(missingExtensions, validData)
	missingExtensions[32] = 0x80
	err = types.ValidateAuthenticatorData(missingExtensions)
	require.Error(t, err)
	require.Contains(t, err.Error(), "extension data is missing")
}

// The verify queries charge WebAuthnVerifyGas before verifying and otherwise
// answer exactly as the shared assertion check does.
func TestWebAuthNVerifyAuthenticate_ChargesVerifyGas(t *testing.T) {
	key := storetypes.NewKVStoreKey(types.StoreKey)
	ctx := testutil.DefaultContextWithDB(t, key, storetypes.NewTransientStoreKey("transient_test")).Ctx
	k := Keeper{storeKey: key}

	const rp = "https://xion.test"
	a := webauthntest.NewES256(t, nil)
	challenge := base64.RawURLEncoding.EncodeToString([]byte("challenge"))
	credential := a.Credential()
	valid := a.Assertion(challenge, rp, nil)

	for _, tc := range []struct {
		name string
		req  types.QueryWebAuthNVerifyAuthenticateRequest
		ok   bool
	}{
		{name: "valid", req: types.QueryWebAuthNVerifyAuthenticateRequest{Rp: rp, Addr: "xion1a", Challenge: challenge, Credential: credential, Data: valid}, ok: true},
		{name: "wrong challenge", req: types.QueryWebAuthNVerifyAuthenticateRequest{Rp: rp, Addr: "xion1a", Challenge: "other", Credential: credential, Data: valid}},
		{name: "garbage data", req: types.QueryWebAuthNVerifyAuthenticateRequest{Rp: rp, Addr: "xion1a", Challenge: challenge, Credential: credential, Data: []byte("not json")}},
		{name: "garbage credential", req: types.QueryWebAuthNVerifyAuthenticateRequest{Rp: rp, Addr: "xion1a", Challenge: challenge, Credential: []byte("not json"), Data: valid}},
		{name: "bad rp", req: types.QueryWebAuthNVerifyAuthenticateRequest{Rp: "://bad", Addr: "xion1a", Challenge: challenge, Credential: credential, Data: valid}},
		{name: "oversized data", req: types.QueryWebAuthNVerifyAuthenticateRequest{Rp: rp, Addr: "xion1a", Challenge: challenge, Credential: credential, Data: make([]byte, types.MaxWebAuthDataSize+1)}},
		{name: "oversized credential", req: types.QueryWebAuthNVerifyAuthenticateRequest{Rp: rp, Addr: "xion1a", Challenge: challenge, Credential: make([]byte, types.MaxWebAuthDataSize+1), Data: valid}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := ctx.WithGasMeter(storetypes.NewInfiniteGasMeter())
			resp, err := k.WebAuthNVerifyAuthenticate(ctx, &tc.req)
			require.Equal(t, types.WebAuthnVerifyGas(len(tc.req.Data), tc.req.Credential), ctx.GasMeter().GasConsumed())

			want := types.VerifyWebAuthnAssertion(ctx, tc.req.Rp, tc.req.Addr, tc.req.Challenge, tc.req.Credential, tc.req.Data)
			if tc.ok {
				require.NoError(t, err)
				require.NoError(t, want)
				require.NotNil(t, resp)
				return
			}
			require.Error(t, err)
			require.Nil(t, resp)
			require.Equal(t, fmt.Sprint(want), fmt.Sprint(err))
		})
	}
}

// The verify query charges a key type's surcharge, and charges it before the
// signature check.
func TestWebAuthNVerifyAuthenticate_ChargesTheKeyTypeSurcharge(t *testing.T) {
	key := storetypes.NewKVStoreKey(types.StoreKey)
	ctx := testutil.DefaultContextWithDB(t, key, storetypes.NewTransientStoreKey("transient_test")).Ctx
	k := Keeper{storeKey: key}

	const rp = "https://xion.test"
	challenge := base64.RawURLEncoding.EncodeToString([]byte("challenge"))
	for _, tc := range []struct {
		name      string
		a         *webauthntest.Authenticator
		surcharge uint64
	}{
		{"ES384", webauthntest.NewES384(t), types.WebAuthnES384SurchargeGas},
		{"ES512", webauthntest.NewES512(t), types.WebAuthnES512SurchargeGas},
		{"RS256-4096 with a large exponent", webauthntest.NewRS256WithExponent(t, types.MaxWebAuthnRSAKeyBits, 1<<31-1), types.WebAuthnRSAExponentSurchargeGas},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := &types.QueryWebAuthNVerifyAuthenticateRequest{
				Rp: rp, Addr: "xion1a", Challenge: challenge, Credential: tc.a.Credential(), Data: tc.a.Assertion(challenge, rp, nil),
			}
			want := types.WebAuthnVerifyBaseGas + uint64(len(req.Data)+len(req.Credential)) + tc.surcharge

			exact := ctx.WithGasMeter(storetypes.NewGasMeter(want))
			resp, err := k.WebAuthNVerifyAuthenticate(exact, req)
			require.NoError(t, err)
			require.NotNil(t, resp)
			require.Equal(t, want, exact.GasMeter().GasConsumed())

			require.PanicsWithValue(t, storetypes.ErrorOutOfGas{Descriptor: "webauthn verify authenticate"}, func() {
				_, _ = k.WebAuthNVerifyAuthenticate(ctx.WithGasMeter(storetypes.NewGasMeter(want-1)), req)
			})
		})
	}
}

func TestWebAuthNVerifyRegister_ChargesVerifyGas(t *testing.T) {
	key := storetypes.NewKVStoreKey(types.StoreKey)
	ctx := testutil.DefaultContextWithDB(t, key, storetypes.NewTransientStoreKey("transient_test")).Ctx
	k := Keeper{storeKey: key}

	for _, data := range [][]byte{nil, []byte("not json"), []byte(`{"some":1}`), make([]byte, types.MaxWebAuthDataSize+1)} {
		ctx := ctx.WithGasMeter(storetypes.NewInfiniteGasMeter())
		_, err := k.WebAuthNVerifyRegister(ctx, &types.QueryWebAuthNVerifyRegisterRequest{Rp: "https://xion.test", Addr: "xion1a", Challenge: "c", Data: data})
		require.Error(t, err)
		require.Equal(t, types.WebAuthnVerifyGas(len(data), nil), ctx.GasMeter().GasConsumed())
	}
}

// With less gas than the charge the query stops before verifying anything.
func TestWebAuthNVerifyQueries_OutOfGasBeforeVerifying(t *testing.T) {
	key := storetypes.NewKVStoreKey(types.StoreKey)
	ctx := testutil.DefaultContextWithDB(t, key, storetypes.NewTransientStoreKey("transient_test")).Ctx
	k := Keeper{storeKey: key}

	limited := ctx.WithGasMeter(storetypes.NewGasMeter(types.WebAuthnVerifyBaseGas - 1))
	require.PanicsWithValue(t, storetypes.ErrorOutOfGas{Descriptor: "webauthn verify authenticate"}, func() {
		_, _ = k.WebAuthNVerifyAuthenticate(limited, &types.QueryWebAuthNVerifyAuthenticateRequest{Rp: "https://xion.test"})
	})
	limited = ctx.WithGasMeter(storetypes.NewGasMeter(types.WebAuthnVerifyBaseGas - 1))
	require.PanicsWithValue(t, storetypes.ErrorOutOfGas{Descriptor: "webauthn verify register"}, func() {
		_, _ = k.WebAuthNVerifyRegister(limited, &types.QueryWebAuthNVerifyRegisterRequest{Rp: "https://xion.test"})
	})
}
