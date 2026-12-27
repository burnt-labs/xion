package types_test

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/cosmos/cosmos-sdk/codec"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	govtypes "github.com/cosmos/cosmos-sdk/x/gov/types"

	"github.com/burnt-labs/xion/x/dkim/types"
)

func pkcs1PEM(t *testing.T, key *rsa.PrivateKey) []byte {
	t.Helper()
	return pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
}

func pkcs8PEM(t *testing.T, key *rsa.PrivateKey) []byte {
	t.Helper()
	der, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
}

func revokeMsg(privKey []byte) *types.MsgRevokeDkimPubKey {
	return types.NewMsgRevokeDkimPubKey(authtypes.NewModuleAddress(govtypes.ModuleName), "example.com", privKey)
}

func TestMsgRevokeDkimPubKeyValidateBasicInputLimits(t *testing.T) {
	key4096, err := rsa.GenerateKey(rand.Reader, types.MaxRSAKeyBits)
	require.NoError(t, err)

	t.Run("4096-bit key passes in PKCS1 and PKCS8", func(t *testing.T) {
		require.NoError(t, revokeMsg(pkcs1PEM(t, key4096)).ValidateBasic())
		require.NoError(t, revokeMsg(pkcs8PEM(t, key4096)).ValidateBasic())
	})

	t.Run("key over 4096 bits is rejected", func(t *testing.T) {
		big, err := rsa.GenerateKey(rand.Reader, types.MaxRSAKeyBits+64)
		require.NoError(t, err)
		for _, privKey := range [][]byte{pkcs1PEM(t, big), pkcs8PEM(t, big)} {
			require.LessOrEqual(t, len(privKey), types.MaxRevokePrivKeyBytes)
			err := revokeMsg(privKey).ValidateBasic()
			require.ErrorIs(t, err, types.ErrParsingPrivKey)
			require.Contains(t, err.Error(), "exceeds max 4096 bits")
		}
	})

	t.Run("priv_key at 8 KiB passes", func(t *testing.T) {
		privKey := pkcs8PEM(t, key4096)
		padded := append(privKey, bytes.Repeat([]byte("\n"), types.MaxRevokePrivKeyBytes-len(privKey))...)
		require.Len(t, padded, types.MaxRevokePrivKeyBytes)
		require.NoError(t, revokeMsg(padded).ValidateBasic())
	})

	t.Run("priv_key over 8 KiB is rejected before PEM decoding", func(t *testing.T) {
		// A valid key followed by padding: the size check fires even though
		// pem.Decode would accept the input.
		privKey := pkcs8PEM(t, key4096)
		padded := append(privKey, bytes.Repeat([]byte("\n"), types.MaxRevokePrivKeyBytes+1-len(privKey))...)
		err := revokeMsg(padded).ValidateBasic()
		require.ErrorIs(t, err, types.ErrParsingPrivKey)
		require.Contains(t, err.Error(), "max 8192")

		err = revokeMsg(bytes.Repeat([]byte{'A'}, 1<<20)).ValidateBasic()
		require.ErrorIs(t, err, types.ErrParsingPrivKey)
		require.Contains(t, err.Error(), "max 8192")
	})
}

func TestParseRevocationPrivateKey(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)

	for name, privKey := range map[string][]byte{"pkcs1": pkcs1PEM(t, key), "pkcs8": pkcs8PEM(t, key)} {
		t.Run(name, func(t *testing.T) {
			parsed, err := types.ParseRevocationPrivateKey(privKey)
			require.NoError(t, err)
			require.True(t, key.PublicKey.Equal(&parsed.PublicKey))
		})
	}

	_, err = types.ParseRevocationPrivateKey([]byte("not a pem key"))
	require.ErrorIs(t, err, types.ErrParsingPrivKey)
}

func TestMsgUnrevokeDkimPubKey(t *testing.T) {
	authority := authtypes.NewModuleAddress(govtypes.ModuleName)
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	pkcs1 := base64.StdEncoding.EncodeToString(x509.MarshalPKCS1PublicKey(&key.PublicKey))
	pkixDER, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	require.NoError(t, err)
	pkix := base64.StdEncoding.EncodeToString(pkixDER)

	t.Run("constructor, route, type and signers", func(t *testing.T) {
		msg := types.NewMsgUnrevokeDkimPubKey(authority, pkcs1)
		require.Equal(t, authority.String(), msg.Authority)
		require.Equal(t, pkcs1, msg.PubKey)
		require.Equal(t, types.ModuleName, msg.Route())
		require.Equal(t, "unrevoke_dkim_public_key", msg.Type())
		require.Equal(t, []sdk.AccAddress{authority}, msg.GetSigners())
	})

	t.Run("valid key passes in PKCS1 and PKIX form", func(t *testing.T) {
		require.NoError(t, types.NewMsgUnrevokeDkimPubKey(authority, pkcs1).ValidateBasic())
		require.NoError(t, types.NewMsgUnrevokeDkimPubKey(authority, pkix).ValidateBasic())
	})

	t.Run("both encodings map to the revocation registry key", func(t *testing.T) {
		want, err := types.CanonicalizeRSAPublicKey(&key.PublicKey)
		require.NoError(t, err)
		for _, enc := range []string{pkcs1, pkix} {
			got, err := types.ParseUnrevokePubKey(enc)
			require.NoError(t, err)
			require.Equal(t, want, got)
		}
	})

	t.Run("invalid authority is rejected", func(t *testing.T) {
		msg := &types.MsgUnrevokeDkimPubKey{Authority: "not-an-address", PubKey: pkcs1}
		require.ErrorContains(t, msg.ValidateBasic(), "invalid authority address")
	})

	t.Run("malformed key is rejected", func(t *testing.T) {
		for _, pubKey := range []string{"", "!!not-base64!!", base64.StdEncoding.EncodeToString([]byte("garbage"))} {
			err := types.NewMsgUnrevokeDkimPubKey(authority, pubKey).ValidateBasic()
			require.ErrorIs(t, err, types.ErrInvalidPubKey)
		}
	})

	t.Run("key over the size limit is rejected", func(t *testing.T) {
		oversized := base64.StdEncoding.EncodeToString(make([]byte, types.ValidateBasicMaxPubKeySizeBytes+1))
		err := types.NewMsgUnrevokeDkimPubKey(authority, oversized).ValidateBasic()
		require.ErrorIs(t, err, types.ErrInvalidPubKey)
		require.Contains(t, err.Error(), "exceeds max")
	})
}

func TestMsgUnrevokeDkimPubKeyCodec(t *testing.T) {
	msg := types.NewMsgUnrevokeDkimPubKey(authtypes.NewModuleAddress(govtypes.ModuleName), "cHVia2V5")

	t.Run("amino", func(t *testing.T) {
		cdc := codec.NewLegacyAmino()
		types.RegisterLegacyAminoCodec(cdc)
		bz, err := cdc.MarshalJSON(msg)
		require.NoError(t, err)
		require.Contains(t, string(bz), `"type":"dkim/MsgUnrevokeDkimPubKey"`)
		var decoded types.MsgUnrevokeDkimPubKey
		require.NoError(t, cdc.UnmarshalJSON(bz, &decoded))
		require.Equal(t, *msg, decoded)
	})

	t.Run("interface registry", func(t *testing.T) {
		registry := codectypes.NewInterfaceRegistry()
		types.RegisterInterfaces(registry)
		anyMsg, err := codectypes.NewAnyWithValue(msg)
		require.NoError(t, err)
		var sdkMsg sdk.Msg
		require.NoError(t, registry.UnpackAny(anyMsg, &sdkMsg))
		require.Equal(t, msg, sdkMsg)
	})
}
