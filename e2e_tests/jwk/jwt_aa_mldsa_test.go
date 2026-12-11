package e2e_jwk

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/burnt-labs/xion/e2e_tests/testlib"

	signingv1beta1 "cosmossdk.io/api/cosmos/tx/signing/v1beta1"
	"cosmossdk.io/math"

	"github.com/cloudflare/circl/sign/mldsa/mldsa65"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	"github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/tx/signing"
	authsigning "github.com/cosmos/cosmos-sdk/x/auth/signing"
	txsigning "github.com/cosmos/cosmos-sdk/x/tx/signing"
	ibctest "github.com/cosmos/interchaintest/v11"
	"github.com/cosmos/interchaintest/v11/chain/cosmos"
	"github.com/cosmos/interchaintest/v11/testutil"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/anypb"

	aatypes "github.com/burnt-labs/xion/x/abstractaccount/types"
)

// jwtSigner signs a JWT for the given claims and returns the compact token.
type jwtSigner func(t *testing.T, claims map[string]interface{}) string

func b64URLJSON(t *testing.T, v interface{}) string {
	t.Helper()
	bz, err := json.Marshal(v)
	require.NoError(t, err)
	return base64.RawURLEncoding.EncodeToString(bz)
}

// mldsaJWTSigner signs JWTs with ML-DSA-65 (pure, empty context), the way the
// JWT re-signer does with its KMS key.
func mldsaJWTSigner(sk *mldsa65.PrivateKey, kid string) jwtSigner {
	return func(t *testing.T, claims map[string]interface{}) string {
		t.Helper()
		header := map[string]interface{}{"alg": "ML-DSA-65", "typ": "JWT"}
		if kid != "" {
			header["kid"] = kid
		}
		signingInput := b64URLJSON(t, header) + "." + b64URLJSON(t, claims)
		sig := make([]byte, mldsa65.SignatureSize)
		require.NoError(t, mldsa65.SignTo(sk, []byte(signingInput), nil, false, sig))
		return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)
	}
}

// rs256JWTSigner signs JWTs with RS256 and no kid, as the re-signer does today.
func rs256JWTSigner(sk *rsa.PrivateKey) jwtSigner {
	return func(t *testing.T, claims map[string]interface{}) string {
		t.Helper()
		signingInput := b64URLJSON(t, map[string]interface{}{"alg": "RS256", "typ": "JWT"}) + "." + b64URLJSON(t, claims)
		digest := sha256.Sum256([]byte(signingInput))
		sig, err := rsa.SignPKCS1v15(rand.Reader, sk, crypto.SHA256, digest[:])
		require.NoError(t, err)
		return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)
	}
}

func jwtClaims(aud, sub, txHash string) map[string]interface{} {
	now := time.Now()
	return map[string]interface{}{
		"iss":              aud,
		"sub":              sub,
		"aud":              []string{aud},
		"exp":              now.Add(5 * time.Minute).Unix(),
		"nbf":              now.Add(-5 * time.Second).Unix(),
		"iat":              now.Add(-5 * time.Second).Unix(),
		"transaction_hash": txHash,
	}
}

// jwtSendResult is what a JWT-signed bank send produced on chain.
type jwtSendResult struct {
	txHash  string
	code    float64
	rawLog  string
	gasUsed string
	txBytes int
	jwtLen  int
}

// sendWithJWT builds a MsgSend from the JWT abstract account, signs it with a
// JWT from signer and broadcasts it.
func sendWithJWT(t *testing.T, ctx context.Context, xion *cosmos.CosmosChain, contract, to, aud, sub string, amount int64, signer jwtSigner) jwtSendResult {
	t.Helper()

	accountResponse, err := testlib.ExecQuery(t, ctx, xion.GetNode(), "auth", "account", contract)
	require.NoError(t, err)
	acData := accountResponse["account"].(map[string]interface{})["value"]
	accountJSON, err := json.Marshal(acData)
	require.NoError(t, err)
	var account aatypes.AbstractAccount
	require.NoError(t, xion.Config().EncodingConfig.Codec.UnmarshalJSON(accountJSON, &account))

	sendMsg := fmt.Sprintf(`{
	 "body": {
	   "messages": [{
	     "@type": "/cosmos.bank.v1beta1.MsgSend",
	     "from_address": "%s",
	     "to_address": "%s",
	     "amount": [{"denom": "%s", "amount": "%d"}]
	   }],
	   "memo": "", "timeout_height": "0", "extension_options": [], "non_critical_extension_options": []
	 },
	 "auth_info": {
	   "signer_infos": [],
	   "fee": {"amount": [], "gas_limit": "1000000", "payer": "", "granter": ""},
	   "tip": null
	 },
	 "signatures": []
	}`, contract, to, xion.Config().Denom, amount)

	tx, err := xion.Config().EncodingConfig.TxConfig.TxJSONDecoder()([]byte(sendMsg))
	require.NoError(t, err)

	pubKey := account.GetPubKey()
	anyPk, err := codectypes.NewAnyWithValue(pubKey)
	require.NoError(t, err)
	signerData := txsigning.SignerData{
		Address:       account.GetAddress().String(),
		ChainID:       xion.Config().ChainID,
		AccountNumber: account.GetAccountNumber(),
		Sequence:      account.GetSequence(),
		PubKey:        &anypb.Any{TypeUrl: anyPk.TypeUrl, Value: anyPk.Value},
	}

	txBuilder, err := xion.Config().EncodingConfig.TxConfig.WrapTxBuilder(tx)
	require.NoError(t, err)
	require.NoError(t, txBuilder.SetSignatures(signing.SignatureV2{
		PubKey:   pubKey,
		Data:     &signing.SingleSignatureData{SignMode: signing.SignMode_SIGN_MODE_DIRECT},
		Sequence: account.GetSequence(),
	}))

	adaptableTx, ok := txBuilder.GetTx().(authsigning.V2AdaptableTx)
	require.True(t, ok)
	signBytes, err := xion.Config().EncodingConfig.TxConfig.SignModeHandler().GetSignBytes(
		ctx, signingv1beta1.SignMode(signing.SignMode_SIGN_MODE_DIRECT), signerData, adaptableTx.GetSigningTxData())
	require.NoError(t, err)

	// The JWT's transaction_hash is the sha256 of the sign bytes.
	signBytesHash := sha256.Sum256(signBytes)
	token := signer(t, jwtClaims(aud, sub, base64.StdEncoding.EncodeToString(signBytesHash[:])))

	// Authenticator index 0, then the token.
	require.NoError(t, txBuilder.SetSignatures(signing.SignatureV2{
		PubKey:   pubKey,
		Data:     &signing.SingleSignatureData{SignMode: signing.SignMode_SIGN_MODE_DIRECT, Signature: append([]byte{0}, []byte(token)...)},
		Sequence: account.GetSequence(),
	}))

	txBz, err := xion.Config().EncodingConfig.TxConfig.TxEncoder()(txBuilder.GetTx())
	require.NoError(t, err)
	jsonTx, err := xion.Config().EncodingConfig.TxConfig.TxJSONEncoder()(txBuilder.GetTx())
	require.NoError(t, err)

	result := jwtSendResult{txBytes: len(txBz), jwtLen: len(token)}
	txHash, broadcastErr := testlib.ExecBroadcastWithFlags(t, ctx, xion.GetNode(), jsonTx, "--output", "json")
	result.txHash = txHash
	if broadcastErr != nil {
		// Rejected in CheckTx: nothing was committed.
		result.code = -1
		result.rawLog = broadcastErr.Error()
		return result
	}

	txDetails, err := testlib.ExecQuery(t, ctx, xion.GetNode(), "tx", txHash)
	require.NoError(t, err)
	result.code, _ = txDetails["code"].(float64)
	result.rawLog, _ = txDetails["raw_log"].(string)
	result.gasUsed, _ = txDetails["gas_used"].(string)
	return result
}

// TestJWKJWTAAMLDSA runs a JWT abstract account through an RS256 → ML-DSA-65
// audience key rotation: an {RSA, AKP} key set first, then AKP only.
func TestJWKJWTAAMLDSA(t *testing.T) {
	ctx := t.Context()
	if testing.Short() {
		t.Skip("skipping in short mode")
	}
	t.Parallel()

	spec := testlib.XionLocalChainSpec(t, 3, 1)
	xion := testlib.BuildXionChainWithSpec(t, spec)

	config := types.GetConfig()
	config.SetBech32PrefixForAccount("xion", "xionpub")

	fundAmount := math.NewInt(10_000_000)
	users := ibctest.GetAndFundTestUsers(t, ctx, "default", fundAmount, xion)
	xionUser := users[0]
	require.NoError(t, testutil.WaitForBlocks(ctx, 8, xion))

	// RSA key: the same test key TestJWKJWTAA uses, without a kid (as live).
	rsaPEM, err := os.ReadFile(testlib.IntegrationTestPath("testdata", "keys", "jwtRS256.key"))
	require.NoError(t, err)
	rsaKey, err := jwt.ParseRSAPrivateKeyFromPEM(rsaPEM)
	require.NoError(t, err)
	rsaJWK := map[string]interface{}{
		"kty": "RSA",
		"alg": "RS256",
		"n":   base64.RawURLEncoding.EncodeToString(rsaKey.N.Bytes()),
		"e":   "AQAB",
	}

	// ML-DSA-65 key from a fixed seed.
	mldsaPub, mldsaKey := mldsa65.NewKeyFromSeed(&[32]byte{0x72, 0x35})
	const mldsaKid = "mldsa65-1"
	akpJWK := map[string]interface{}{
		"kty": "AKP",
		"alg": "ML-DSA-65",
		"kid": mldsaKid,
		"pub": base64.RawURLEncoding.EncodeToString(mldsaPub.Bytes()),
	}

	overlapKey, err := json.Marshal(map[string]interface{}{"keys": []interface{}{rsaJWK, akpJWK}})
	require.NoError(t, err)
	akpOnlyKey, err := json.Marshal(akpJWK)
	require.NoError(t, err)
	t.Logf("overlap key set: %d bytes; AKP key: %d bytes", len(overlapKey), len(akpOnlyKey))

	signRS256 := rs256JWTSigner(rsaKey)
	signMLDSA := mldsaJWTSigner(mldsaKey, mldsaKid)

	aud := "integration-test-mldsa"
	_, err = testlib.ExecTx(t, ctx, xion.GetNode(), xionUser.KeyName(),
		"jwk", "create-audience-claim", aud, "--chain-id", xion.Config().ChainID)
	require.NoError(t, err)
	_, err = testlib.ExecTx(t, ctx, xion.GetNode(), xionUser.KeyName(),
		"jwk", "create-audience", aud, string(overlapKey), "--chain-id", xion.Config().ChainID)
	require.NoError(t, err)

	audienceQuery, err := testlib.ExecQuery(t, ctx, xion.GetNode(), "jwk", "show-audience", aud)
	require.NoError(t, err)
	require.JSONEq(t, string(overlapKey), audienceQuery["audience"].(map[string]any)["key"].(string))

	// Register the JWT abstract account with an ML-DSA token.
	codeIDStr, err := xion.StoreContract(ctx, xionUser.FormattedAddress(),
		testlib.IntegrationTestPath("testdata", "contracts", "account_updatable-aarch64.wasm"))
	require.NoError(t, err)

	sub := "integration-test-user"
	salt := "0"
	predictedAddr, err := testlib.QueryAbstractAccountAddress(t, ctx, xion.GetNode(), xionUser.FormattedAddress(), salt)
	require.NoError(t, err)

	registerToken := signMLDSA(t, jwtClaims(aud, sub, base64.StdEncoding.EncodeToString([]byte(predictedAddr.String()))))
	instantiateMsg, err := json.Marshal(map[string]interface{}{
		"authenticator": map[string]interface{}{
			"Jwt": map[string]interface{}{"sub": sub, "aud": aud, "id": 0, "token": []byte(registerToken)},
		},
	})
	require.NoError(t, err)

	_, err = testlib.ExecTx(t, ctx, xion.GetNode(), xionUser.KeyName(),
		"abstract-account", "register", codeIDStr, string(instantiateMsg),
		"--salt", salt, "--funds", "100000uxion", "--chain-id", xion.Config().ChainID)
	require.NoError(t, err, "registering a JWT account with an ML-DSA token")

	contractsResponse, err := testlib.ExecQuery(t, ctx, xion.GetNode(), "wasm", "contracts", codeIDStr)
	require.NoError(t, err)
	contract := contractsResponse["contracts"].([]interface{})[0].(string)
	require.Equal(t, predictedAddr.String(), contract)

	balance := func() int64 {
		require.NoError(t, testutil.WaitForBlocks(ctx, 1, xion))
		bal, err := xion.GetBalance(ctx, contract, xion.Config().Denom)
		require.NoError(t, err)
		return bal.Int64()
	}
	require.Equal(t, int64(100_000), balance())

	send := func(signer jwtSigner, amount int64) jwtSendResult {
		return sendWithJWT(t, ctx, xion, contract, xionUser.FormattedAddress(), aud, sub, amount, signer)
	}
	requireSuccess := func(label string, r jwtSendResult) {
		require.Equal(t, float64(0), r.code, "%s: tx %s failed: %s", label, r.txHash, r.rawLog)
		t.Logf("%s: tx %s ok, gas_used=%s tx_bytes=%d jwt_bytes=%d", label, r.txHash, r.gasUsed, r.txBytes, r.jwtLen)
	}

	// Overlap: both keys verify.
	mldsaOverlap := send(signMLDSA, 1000)
	requireSuccess("overlap ML-DSA-65", mldsaOverlap)
	require.Equal(t, int64(99_000), balance())

	rsaOverlap := send(signRS256, 1000)
	requireSuccess("overlap RS256", rsaOverlap)
	require.Equal(t, int64(98_000), balance())

	// Cutoff: the admin replaces the set with the AKP key alone.
	_, err = testlib.ExecTx(t, ctx, xion.GetNode(), xionUser.KeyName(),
		"jwk", "update-audience", aud, string(akpOnlyKey), "--chain-id", xion.Config().ChainID)
	require.NoError(t, err)
	audienceQuery, err = testlib.ExecQuery(t, ctx, xion.GetNode(), "jwk", "show-audience", aud)
	require.NoError(t, err)
	require.JSONEq(t, string(akpOnlyKey), audienceQuery["audience"].(map[string]any)["key"].(string))

	rsaAfter := send(signRS256, 1000)
	require.NotEqual(t, float64(0), rsaAfter.code, "RS256 token must be rejected after the cutoff (tx %s)", rsaAfter.txHash)
	t.Logf("after cutoff RS256: rejected as expected: %s", rsaAfter.rawLog)
	require.Equal(t, int64(98_000), balance())

	mldsaAfter := send(signMLDSA, 1000)
	requireSuccess("after cutoff ML-DSA-65", mldsaAfter)
	require.Equal(t, int64(97_000), balance())

	t.Logf("size/gas: RS256 tx_bytes=%d gas_used=%s; ML-DSA-65 tx_bytes=%d gas_used=%s",
		rsaOverlap.txBytes, rsaOverlap.gasUsed, mldsaOverlap.txBytes, mldsaOverlap.gasUsed)
}
