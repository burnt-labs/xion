package keeper_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"testing"

	"github.com/stretchr/testify/require"

	"cosmossdk.io/collections"

	"github.com/burnt-labs/xion/x/dkim/keeper"
	"github.com/burnt-labs/xion/x/dkim/types"
)

// undecodableValue is not a valid protobuf encoding: a length-delimited field
// tag with no length byte following it.
var undecodableValue = []byte{0x0a}

// corruptParams overwrites the stored params with bytes the value codec cannot decode.
func (f *TestFixture) corruptParams() {
	f.ctx.KVStore(f.dkimKey).Set(types.ParamsKey.Bytes(), undecodableValue)
}

// corruptDkimPubKey writes undecodable bytes under the map key for domain/selector.
func (f *TestFixture) corruptDkimPubKey(t *testing.T, domain, selector string) {
	t.Helper()
	f.ctx.KVStore(f.dkimKey).Set(corruptDkimPubKeyRawKey(t, f, domain, selector), undecodableValue)
}

// corruptDkimPubKeyRawKey is the raw store key of the domain/selector record.
func corruptDkimPubKeyRawKey(t *testing.T, f *TestFixture, domain, selector string) []byte {
	t.Helper()
	pair := collections.Join(domain, selector)
	keyCodec := f.k.DkimPubKeys.KeyCodec()
	buf := make([]byte, keyCodec.Size(pair))
	n, err := keyCodec.Encode(buf, pair)
	require.NoError(t, err)
	return append(append([]byte{}, types.DkimPrefix.Bytes()...), buf[:n]...)
}

// genRSAKeyPair returns a PEM-encoded PKCS1 private key and the base64 DER
// of the matching public key, as stored in a DkimPubKey.
func genRSAKeyPair(t *testing.T) (privPEM []byte, pubKeyB64 string) {
	t.Helper()
	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	privPEM = pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(privateKey),
	})
	return privPEM, base64.StdEncoding.EncodeToString(x509.MarshalPKCS1PublicKey(&privateKey.PublicKey))
}

func genRSAPrivKeyPEM(t *testing.T) []byte {
	t.Helper()
	privPEM, _ := genRSAKeyPair(t)
	return privPEM
}

func TestGetParamsUndecodable(t *testing.T) {
	f := SetupTest(t)
	f.corruptParams()

	_, err := f.k.GetParams(f.ctx)
	require.Error(t, err)

	res, err := f.queryServer.Params(f.ctx, &types.QueryParamsRequest{})
	require.Error(t, err)
	require.Nil(t, res)

	_, err = f.queryServer.Authenticate(f.ctx, &types.QueryAuthenticateRequest{})
	require.Error(t, err)

	_, err = f.msgServer.AddDkimPubKeys(f.ctx, &types.MsgAddDkimPubKeys{
		Authority:   f.govModAddr,
		DkimPubkeys: []types.DkimPubKey{{Domain: "x.com", Selector: "s", PubKey: testPubKey}},
	})
	require.Error(t, err)

	// Revocation does not read params, so it still works.
	pemKey := genRSAPrivKeyPEM(t)
	_, err = f.msgServer.RevokeDkimPubKey(f.ctx, &types.MsgRevokeDkimPubKey{
		Signer:  f.govModAddr,
		Domain:  "x.com",
		PrivKey: pemKey,
	})
	require.NoError(t, err)

	require.Panics(t, func() {
		f.k.ExportGenesis(f.ctx)
	})
}

func TestAuthenticateWithoutParams(t *testing.T) {
	f := SetupTest(t)
	require.NoError(t, f.k.Params.Remove(f.ctx))

	res, err := f.queryServer.Authenticate(f.ctx, &types.QueryAuthenticateRequest{})
	require.ErrorIs(t, err, collections.ErrNotFound)
	require.Nil(t, res)
}

func TestUndecodableDkimPubKeyEntry(t *testing.T) {
	f := SetupTest(t)
	f.corruptDkimPubKey(t, "corrupt.com", "s1")

	res, err := f.queryServer.DkimPubKeys(f.ctx, &types.QueryDkimPubKeysRequest{Domain: "corrupt.com"})
	require.Error(t, err)
	require.Nil(t, res)

	// Revocation skips the undecodable record and still removes the match.
	pemKey, pubKey := genRSAKeyPair(t)
	_, err = keeper.SaveDkimPubKey(f.ctx, types.DkimPubKey{Domain: "corrupt.com", Selector: "s2", PubKey: pubKey}, &f.k)
	require.NoError(t, err)
	_, err = f.msgServer.RevokeDkimPubKey(f.ctx, &types.MsgRevokeDkimPubKey{
		Signer:  f.govModAddr,
		Domain:  "corrupt.com",
		PrivKey: pemKey,
	})
	require.NoError(t, err)
	has, err := f.k.DkimPubKeys.Has(f.ctx, collections.Join("corrupt.com", "s2"))
	require.NoError(t, err)
	require.False(t, has, "matching record must be removed")
	require.True(t, f.ctx.KVStore(f.dkimKey).Has(corruptDkimPubKeyRawKey(t, f, "corrupt.com", "s1")),
		"undecodable record is left in place")

	require.Panics(t, func() {
		f.k.ExportGenesis(f.ctx)
	})
}

// TestRevokeDkimPubKeySkipsUnreadableRecords checks that a stored record whose
// key cannot be decoded or parsed does not block revoking the domain: the
// matching record is removed, the unreadable ones are left, and the key is
// recorded as revoked.
func TestRevokeDkimPubKeySkipsUnreadableRecords(t *testing.T) {
	f := SetupTest(t)
	pemKey, pubKey := genRSAKeyPair(t)
	const domain = "bad.com"

	for _, rec := range []types.DkimPubKey{
		{Domain: domain, Selector: "not-base64", PubKey: "!!not-base64!!"},
		{Domain: domain, Selector: "not-der", PubKey: base64.StdEncoding.EncodeToString([]byte("garbage bytes"))},
		{Domain: domain, Selector: "good", PubKey: pubKey},
	} {
		_, err := keeper.SaveDkimPubKey(f.ctx, rec, &f.k)
		require.NoError(t, err)
	}

	_, err := f.msgServer.RevokeDkimPubKey(f.ctx, &types.MsgRevokeDkimPubKey{
		Signer:  f.govModAddr,
		Domain:  domain,
		PrivKey: pemKey,
	})
	require.NoError(t, err)

	has, err := f.k.DkimPubKeys.Has(f.ctx, collections.Join(domain, "good"))
	require.NoError(t, err)
	require.False(t, has, "matching record must be removed")
	for _, sel := range []string{"not-base64", "not-der"} {
		has, err := f.k.DkimPubKeys.Has(f.ctx, collections.Join(domain, sel))
		require.NoError(t, err)
		require.True(t, has, "unreadable record %s must be left in place", sel)
	}

	canonical, err := types.ParseUnrevokePubKey(pubKey)
	require.NoError(t, err)
	revoked, err := f.k.RevokedKeys.Has(f.ctx, canonical)
	require.NoError(t, err)
	require.True(t, revoked, "key must be recorded as revoked")
}

func TestRevokeDkimPubKeyPKCS8NonRSA(t *testing.T) {
	f := SetupTest(t)

	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	der, err := x509.MarshalPKCS8PrivateKey(ecKey)
	require.NoError(t, err)
	pemKey := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})

	_, err = f.msgServer.RevokeDkimPubKey(f.ctx, &types.MsgRevokeDkimPubKey{
		Signer:  f.govModAddr,
		Domain:  "example.com",
		PrivKey: pemKey,
	})
	require.ErrorIs(t, err, types.ErrParsingPrivKey)
	require.Contains(t, err.Error(), "not an RSA private key")
}

func TestAddDkimPubKeysPoseidonHashFailure(t *testing.T) {
	f := SetupTest(t)

	// A trailing newline is ignored by the base64 decoder, so the key passes
	// validation, but it breaks the PEM re-encoding used for the poseidon hash.
	_, err := f.msgServer.AddDkimPubKeys(f.ctx, &types.MsgAddDkimPubKeys{
		Authority:   f.govModAddr,
		DkimPubkeys: []types.DkimPubKey{{Domain: "example.com", Selector: "s1", PubKey: testPubKey + "\n"}},
	})
	require.ErrorIs(t, err, types.ErrInvalidPubKey)
	require.Contains(t, err.Error(), "failed to compute poseidon hash")
}

func TestUpdateParamsValidation(t *testing.T) {
	f := SetupTest(t)

	t.Run("zero max pubkey size falls back to default", func(t *testing.T) {
		p := types.DefaultParams()
		p.MaxPubkeySizeBytes = 0
		_, err := f.msgServer.UpdateParams(f.ctx, &types.MsgUpdateParams{Authority: f.govModAddr, Params: p})
		require.NoError(t, err)

		stored, err := f.k.GetParams(f.ctx)
		require.NoError(t, err)
		require.Equal(t, types.DefaultMaxPubKeySizeBytes, stored.MaxPubkeySizeBytes)
	})

	t.Run("invalid params are rejected", func(t *testing.T) {
		p := types.DefaultParams()
		p.VkeyIdentifier = 0
		_, err := f.msgServer.UpdateParams(f.ctx, &types.MsgUpdateParams{Authority: f.govModAddr, Params: p})
		require.ErrorIs(t, err, types.ErrInvalidParams)
	})
}

func TestSetParamsRejectsInvalid(t *testing.T) {
	f := SetupTest(t)

	p := types.DefaultParams()
	p.PublicInputIndices.MinLength = 0
	err := f.k.SetParams(f.ctx, p)
	require.ErrorIs(t, err, types.ErrInvalidParams)
}
