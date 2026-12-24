package pqverify_test

import (
	"fmt"
	"testing"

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
