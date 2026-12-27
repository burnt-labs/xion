package pqverify_test

import (
	"fmt"
	"testing"

	"github.com/cloudflare/circl/sign/mldsa/mldsa87"
	"github.com/stretchr/testify/require"

	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"

	"github.com/burnt-labs/xion/internal/pqverify"
)

// BenchmarkVerify measures Verify (including public key decoding) per
// algorithm and message size, for valid and tampered signatures. Together with
// BenchmarkSecp256k1Anchor it reproduces the base gas rule in the package doc:
// max(ns/op) / secp256k1 ns/op x 1,000, rounded up to the next 500, floor 1,000.
func BenchmarkVerify(b *testing.B) {
	for _, newKey := range []func(testing.TB) keyPair{newMLDSA65, newSLHDSASHA2128s, newSLHDSASHAKE128s} {
		kp := newKey(b)
		for _, size := range []int{32, 1024, 16384} {
			msg := make([]byte, size)
			sig := kp.sign(msg, nil)
			bad := flip(sig, 100)
			for _, v := range []struct {
				name  string
				sig   []byte
				valid bool
			}{{"valid", sig, true}, {"tampered", bad, false}} {
				b.Run(fmt.Sprintf("%s/msg=%d/%s", kp.alg, size, v.name), func(b *testing.B) {
					for b.Loop() {
						got, err := pqverify.Verify(kp.alg, kp.pk, msg, v.sig, nil)
						if err != nil || got != v.valid {
							b.Fatalf("got %v, %v", got, err)
						}
					}
				})
			}
		}
	}
}

// BenchmarkMLDSA compares ML-DSA-87 with ML-DSA-65, key decoding included. The
// ratio sets the ML-DSA-87 gas in x/abstractaccount from x/auth's ML-DSA-65
// price.
func BenchmarkMLDSA(b *testing.B) {
	msg := make([]byte, 1024)
	kp := newMLDSA65(b)
	sig65 := kp.sign(msg, nil)
	b.Run("65", func(b *testing.B) {
		for b.Loop() {
			if ok, err := pqverify.Verify(kp.alg, kp.pk, msg, sig65, nil); err != nil || !ok {
				b.Fatal("ML-DSA-65 signature did not verify")
			}
		}
	})
	pub, priv, err := mldsa87.GenerateKey(nil)
	require.NoError(b, err)
	pk, sig87 := pub.Bytes(), make([]byte, mldsa87.SignatureSize)
	require.NoError(b, mldsa87.SignTo(priv, msg, nil, false, sig87))
	b.Run("87", func(b *testing.B) {
		for b.Loop() {
			if !pqverify.VerifyMLDSA87(pk, msg, sig87, nil) {
				b.Fatal("ML-DSA-87 signature did not verify")
			}
		}
	})
}

// BenchmarkSecp256k1Anchor measures the SDK's secp256k1 signature
// verification, which x/auth prices at 1,000 gas.
func BenchmarkSecp256k1Anchor(b *testing.B) {
	priv := secp256k1.GenPrivKey()
	msg := []byte("xion pq verify gas anchor")
	sig, err := priv.Sign(msg)
	require.NoError(b, err)
	pub := priv.PubKey()
	for b.Loop() {
		if !pub.VerifySignature(msg, sig) {
			b.Fatal("secp256k1 signature did not verify")
		}
	}
}
