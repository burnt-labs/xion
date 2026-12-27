package abstractaccount_test

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"testing"
	"time"

	circlmldsa65 "github.com/cloudflare/circl/sign/mldsa/mldsa65"
	"github.com/stretchr/testify/require"

	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/tx/signing"
	authsigning "github.com/cosmos/cosmos-sdk/x/auth/signing"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"

	xionapp "github.com/burnt-labs/xion/app"
	"github.com/burnt-labs/xion/x/abstractaccount/types"
	jwkkeeper "github.com/burnt-labs/xion/x/jwk/keeper"
	jwktypes "github.com/burnt-labs/xion/x/jwk/types"
)

// boundFixture is a code 55 account whose authenticator 0 is a Jwt credential
// for audience "bound", bound by governance to trusted issuer "iss".
type boundFixture struct {
	shadowFixture
	rsaKey *rsa.PrivateKey
	pqKey  *circlmldsa65.PrivateKey
	rsaJWK string
	pqJWK  string
}

func newBoundFixture(t *testing.T) boundFixture {
	t.Helper()
	sk, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	pk, pqSk := circlmldsa65.NewKeyFromSeed(&[32]byte{0x11})
	b64 := base64.RawURLEncoding.EncodeToString
	return boundFixture{
		shadowFixture: newShadowFixture(t),
		rsaKey:        sk,
		pqKey:         pqSk,
		rsaJWK:        fmt.Sprintf(`{"kty":"RSA","alg":"RS256","kid":"r1","n":"%s","e":"AQAB"}`, b64(sk.N.Bytes())),
		pqJWK:         fmt.Sprintf(`{"kty":"AKP","alg":"ML-DSA-65","kid":"p1","pub":"%s"}`, b64(pk.Bytes())),
	}
}

func (f boundFixture) commit(t *testing.T, ctx sdk.Context, jwks ...string) {
	t.Helper()
	doc := `{"keys":[`
	for i, k := range jwks {
		if i > 0 {
			doc += ","
		}
		doc += k
	}
	set, err := jwktypes.ParseTrackedJWKS([]byte(doc+`]}`), jwktypes.DefaultMaxKeysPerIssuer)
	require.NoError(t, err)
	require.NoError(t, f.app.JwkKeeper.ApplyTrackedSetUpdate(ctx, "iss", set))
}

// bind stores audience "bound" with key and binds it through x/jwk's message
// server, with the issuer's tracked set holding tracked.
func (f boundFixture) bind(t *testing.T, key string, tracked ...string) {
	t.Helper()
	srv := jwkkeeper.NewMsgServerImpl(f.app.JwkKeeper)
	gov := f.app.JwkKeeper.GetAuthority()
	require.NoError(t, jwktypes.ValidateAudienceKey(key))
	f.app.JwkKeeper.SetAudience(f.ctx, jwktypes.Audience{Aud: "bound", Key: key, Admin: xionapp.RandomAccAddress().String()})
	_, err := srv.SetTrustedIssuer(f.ctx, &jwktypes.MsgSetTrustedIssuer{Authority: gov, Id: "iss", JwksUri: "https://jwks.example/jwks"})
	require.NoError(t, err)
	f.commit(t, f.ctx, tracked...)
	_, err = srv.SetAudienceIssuer(f.ctx, &jwktypes.MsgSetAudienceIssuer{Authority: gov, Aud: "bound", IssuerId: "iss"})
	require.NoError(t, err)
	f.setAuthenticator(0, `{"Jwt":{"aud":"bound","sub":"user"}}`)
}

// jwtTx is a bank send from the account authorized by a token signed with alg.
func (f boundFixture) jwtTx(t *testing.T, alg string) sdk.Tx {
	t.Helper()
	b64 := base64.RawURLEncoding.EncodeToString
	builder := f.app.TxConfig().NewTxBuilder()
	require.NoError(t, builder.SetMsgs(banktypes.NewMsgSend(f.acc.GetAddress(), f.recipient, sdk.NewCoins(sdk.NewInt64Coin("stake", 1)))))
	builder.SetGasLimit(1_000_000)
	mode := signing.SignMode_SIGN_MODE_DIRECT
	sig := signing.SignatureV2{PubKey: f.acc.GetPubKey(), Data: &signing.SingleSignatureData{SignMode: mode}, Sequence: f.acc.GetSequence()}
	require.NoError(t, builder.SetSignatures(sig))
	signBytes, err := authsigning.GetSignBytesAdapter(f.ctx, f.app.TxConfig().SignModeHandler(), mode, authsigning.SignerData{
		Address: f.acc.GetAddress().String(), ChainID: shadowChainID, AccountNumber: f.acc.GetAccountNumber(),
		Sequence: f.acc.GetSequence(), PubKey: f.acc.GetPubKey(),
	}, builder.GetTx())
	require.NoError(t, err)

	hash := sha256.Sum256(signBytes)
	now := f.ctx.BlockTime()
	kid := map[string]string{"RS256": "r1", "ML-DSA-65": "p1"}[alg]
	input := b64([]byte(fmt.Sprintf(`{"alg":%q,"typ":"JWT","kid":%q}`, alg, kid))) + "." +
		b64([]byte(fmt.Sprintf(`{"aud":"bound","sub":"user","iat":%d,"nbf":%d,"exp":%d,"transaction_hash":%q}`,
			now.Add(-time.Minute).Unix(), now.Add(-time.Minute).Unix(), now.Add(time.Hour).Unix(), base64.StdEncoding.EncodeToString(hash[:]))))
	var raw []byte
	if alg == "RS256" {
		digest := sha256.Sum256([]byte(input))
		raw, err = rsa.SignPKCS1v15(nil, f.rsaKey, crypto.SHA256, digest[:])
		require.NoError(t, err)
	} else {
		raw = make([]byte, circlmldsa65.SignatureSize)
		require.NoError(t, circlmldsa65.SignTo(f.pqKey, []byte(input), nil, false, raw))
	}
	sig.Data = &signing.SingleSignatureData{SignMode: mode, Signature: append([]byte{0}, input+"."+b64(raw)...)}
	require.NoError(t, builder.SetSignatures(sig))
	return builder.GetTx()
}

// An issuer-bound audience verifies with the issuer's tracked keys, so the
// classical policy looks at those and not at the key stored on the audience.
func TestClassicalPolicyOfABoundAudience(t *testing.T) {
	t.Run("RS256 token is accepted before the freeze", func(t *testing.T) {
		f := newBoundFixture(t)
		f.bind(t, f.pqJWK, f.pqJWK, f.rsaJWK)
		called, err := runBeforeTx(f.app, f.ctx, f.jwtTx(t, "RS256"), false)
		require.NoError(t, err)
		require.True(t, called)
	})
	t.Run("stored ML-DSA-65, issuer also publishes RSA", func(t *testing.T) {
		f := newBoundFixture(t)
		f.bind(t, f.pqJWK, f.pqJWK, f.rsaJWK)
		setPolicy(t, f.app, f.ctx, modeFrozen, modeFrozen)
		called, err := runBeforeTx(f.app, f.ctx, f.jwtTx(t, "RS256"), false)
		require.ErrorIs(t, err, types.ErrClassicalSignatureRejected)
		require.False(t, called)
	})
	t.Run("stored ML-DSA-65, issuer adds RSA after binding", func(t *testing.T) {
		f := newBoundFixture(t)
		f.bind(t, f.pqJWK, f.pqJWK)
		setPolicy(t, f.app, f.ctx, modeFrozen, modeFrozen)
		f.commit(t, f.ctx, f.pqJWK, f.rsaJWK)
		called, err := runBeforeTx(f.app, f.ctx, f.jwtTx(t, "RS256"), false)
		require.ErrorIs(t, err, types.ErrClassicalSignatureRejected)
		require.False(t, called)
	})
	t.Run("retiring RSA key still counts until its grace period ends", func(t *testing.T) {
		f := newBoundFixture(t)
		f.bind(t, f.pqJWK, f.pqJWK, f.rsaJWK)
		setPolicy(t, f.app, f.ctx, modeFrozen, modeFrozen)
		f.commit(t, f.ctx, f.pqJWK)
		called, err := runBeforeTx(f.app, f.ctx, f.jwtTx(t, "RS256"), false)
		require.ErrorIs(t, err, types.ErrClassicalSignatureRejected)
		require.False(t, called)

		f.ctx = f.ctx.WithBlockTime(f.ctx.BlockTime().Add(2 * time.Hour))
		called, err = runBeforeTx(f.app, f.ctx, f.jwtTx(t, "ML-DSA-65"), false)
		require.NoError(t, err)
		require.True(t, called)
	})
	t.Run("stored RSA, issuer moved to ML-DSA-65 only", func(t *testing.T) {
		f := newBoundFixture(t)
		f.bind(t, f.rsaJWK, f.rsaJWK)
		f.commit(t, f.ctx, f.pqJWK)
		f.ctx = f.ctx.WithBlockTime(f.ctx.BlockTime().Add(2 * time.Hour))
		setPolicy(t, f.app, f.ctx, modeFrozen, modeFrozen)
		called, err := runBeforeTx(f.app, f.ctx, f.jwtTx(t, "ML-DSA-65"), false)
		require.NoError(t, err)
		require.True(t, called)
	})
	t.Run("removed issuer is classical", func(t *testing.T) {
		f := newBoundFixture(t)
		f.bind(t, f.pqJWK, f.pqJWK)
		setPolicy(t, f.app, f.ctx, modeFrozen, modeFrozen)
		f.app.JwkKeeper.RemoveTrustedIssuer(f.ctx, "iss")
		_, err := runBeforeTx(f.app, f.ctx, f.jwtTx(t, "ML-DSA-65"), false)
		require.ErrorIs(t, err, types.ErrClassicalSignatureRejected)
	})
}

// Without a committed key there is nothing to verify with, so nothing is
// post-quantum.
func TestIssuerWithoutKeysIsNotPostQuantum(t *testing.T) {
	app, ctx := classicalCtx(t)
	k := app.JwkKeeper
	require.False(t, k.IssuerKeysArePostQuantum(ctx, "iss"), "unknown issuer")
	k.SetTrustedIssuer(ctx, jwktypes.TrustedIssuer{Id: "iss", JwksUri: "https://jwks.example/jwks"})
	require.False(t, k.IssuerKeysArePostQuantum(ctx, "iss"), "no set yet")
	k.SetTrackedJWKS(ctx, jwktypes.TrackedJWKS{IssuerId: "iss"})
	require.False(t, k.IssuerKeysArePostQuantum(ctx, "iss"), "empty set")
}
