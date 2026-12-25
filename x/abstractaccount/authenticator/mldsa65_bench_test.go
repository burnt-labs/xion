package authenticator

import (
	"fmt"
	"testing"

	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
)

// BenchmarkMlDsa65Verify measures the MlDsa65 verifier (key decoding
// included) for valid and tampered signatures over sign bytes of typical and
// large sizes. With BenchmarkMlDsa65Secp256k1Reference it checks the
// schedule's base against the SDK's secp256k1 verification, priced at 1,000
// gas.
func BenchmarkMlDsa65Verify(b *testing.B) {
	k := newMlDsa65TestKey(b)
	a := k.authenticator(b)
	v := mlDsa65Verifier{}
	for _, size := range []int{256, 1024, 16384, 65536} {
		msg := make([]byte, size)
		sig := k.sign(b, msg, nil)
		for _, tc := range []struct {
			name string
			sig  []byte
			want Outcome
		}{{"valid", sig, OutcomeAccept}, {"tampered", flipByte(sig, 100), OutcomeReject}} {
			b.Run(fmt.Sprintf("msg=%d/%s", size, tc.name), func(b *testing.B) {
				in := Input{SignBytes: msg}
				for b.Loop() {
					if got, reason := v.Verify(in, a, tc.sig); got != tc.want {
						b.Fatalf("got %v %q", got, reason)
					}
				}
			})
		}
	}
}

// BenchmarkMlDsa65Secp256k1Reference measures the SDK's secp256k1 signature
// verification, which x/auth prices at 1,000 gas.
func BenchmarkMlDsa65Secp256k1Reference(b *testing.B) {
	priv := secp256k1.GenPrivKey()
	msg := make([]byte, 256)
	sig, err := priv.Sign(msg)
	if err != nil {
		b.Fatal(err)
	}
	pub := priv.PubKey()
	for b.Loop() {
		if !pub.VerifySignature(msg, sig) {
			b.Fatal("secp256k1 signature did not verify")
		}
	}
}
