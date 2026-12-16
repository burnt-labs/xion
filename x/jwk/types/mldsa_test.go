package types_test

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"testing"

	"github.com/cloudflare/circl/sign/mldsa/mldsa65"
	"github.com/lestrrat-go/jwx/v2/jws"
	"github.com/stretchr/testify/require"

	"github.com/burnt-labs/xion/x/jwk/types"
)

func TestMLDSA65Constants(t *testing.T) {
	// FIPS 204 ML-DSA-65 sizes; both are part of the on-chain key and token format.
	require.Equal(t, 1952, types.MLDSA65PublicKeySize)
	require.Equal(t, 3309, types.MLDSA65SignatureSize)
	require.Equal(t, "ML-DSA-65", types.AlgMLDSA65.String())
}

func TestMLDSA65Verifier(t *testing.T) {
	pk, sk := mldsa65.NewKeyFromSeed(&[32]byte{9})
	otherPK, _ := mldsa65.NewKeyFromSeed(&[32]byte{10})

	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"ML-DSA-65"}`))
	payload := base64.RawURLEncoding.EncodeToString([]byte(`{"sub":"s"}`))
	signingInput := header + "." + payload
	sign := func(ctx []byte) []byte {
		sig := make([]byte, mldsa65.SignatureSize)
		require.NoError(t, mldsa65.SignTo(sk, []byte(signingInput), ctx, false, sig))
		return sig
	}
	compact := func(sig []byte) []byte {
		return []byte(signingInput + "." + base64.RawURLEncoding.EncodeToString(sig))
	}
	verify := func(token []byte, key interface{}) error {
		_, err := jws.Verify(token, jws.WithKey(types.AlgMLDSA65, key), jws.WithCompact())
		return err
	}

	valid := sign(nil)

	t.Run("valid signature", func(t *testing.T) {
		got, err := jws.Verify(compact(valid), jws.WithKey(types.AlgMLDSA65, pk), jws.WithCompact())
		require.NoError(t, err)
		require.JSONEq(t, `{"sub":"s"}`, string(got))
	})

	t.Run("other public key", func(t *testing.T) {
		require.Error(t, verify(compact(valid), otherPK))
	})

	t.Run("flipped signature byte", func(t *testing.T) {
		bad := append([]byte(nil), valid...)
		bad[0] ^= 0x80
		require.Error(t, verify(compact(bad), pk))
	})

	t.Run("non-empty context", func(t *testing.T) {
		require.Error(t, verify(compact(sign([]byte("x"))), pk))
	})

	t.Run("signature of the wrong length", func(t *testing.T) {
		err := verify(compact(valid[:len(valid)-1]), pk)
		require.Error(t, err)
		require.True(t, jws.IsVerificationError(err))
	})

	t.Run("key of the wrong type", func(t *testing.T) {
		rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
		require.NoError(t, err)
		require.Error(t, verify(compact(valid), &rsaKey.PublicKey))
		var nilKey *mldsa65.PublicKey
		require.Error(t, verify(compact(valid), nilKey))
	})
}
