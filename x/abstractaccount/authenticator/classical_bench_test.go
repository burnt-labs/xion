package authenticator

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"testing"

	"github.com/decred/dcrd/dcrec/secp256k1/v4"
	secpecdsa "github.com/decred/dcrd/dcrec/secp256k1/v4/ecdsa"

	sdksecp256k1 "github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
)

// The native gas schedules of the classical kinds come from these
// benchmarks: gas = ceil(1,000 x t_kind / t_ref), rounded up to the next
// multiple of 100, and never below the SDK's own price for the same curve,
// where t_ref is BenchmarkSDKSecp256k1Verify (the SDK charges 1,000 gas for
// it). Run with:
//
//	go test -run '^$' -bench 'Verify' -count 3 ./x/abstractaccount/authenticator/

// benchSignBytes stands in for the SIGN_MODE_DIRECT sign bytes of a typical
// single-message transaction.
var benchSignBytes = func() []byte {
	b := make([]byte, 512)
	for i := range b {
		b[i] = byte(i * 7)
	}
	return b
}()

func benchVerify(b *testing.B, v Verifier, a Authenticator, sig []byte) {
	b.Helper()
	in := Input{SignBytes: benchSignBytes}
	if outcome, reason := v.Verify(in, a, sig); outcome != OutcomeAccept {
		b.Fatalf("benchmark input does not verify: %s", reason)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		v.Verify(in, a, sig)
	}
}

func benchSecp256k1Key(b *testing.B) *secp256k1.PrivateKey {
	b.Helper()
	key, err := secp256k1.GeneratePrivateKey()
	if err != nil {
		b.Fatal(err)
	}
	return key
}

func compactRS(sig *secpecdsa.Signature) []byte {
	r, s := sig.R(), sig.S()
	rb, sb := r.Bytes(), s.Bytes()
	return append(rb[:], sb[:]...)
}

func BenchmarkVerifySecp256K1(b *testing.B) {
	key := benchSecp256k1Key(b)
	digest := sha256.Sum256(benchSignBytes)
	sig := compactRS(secpecdsa.Sign(key, digest[:]))
	benchVerify(b, secp256k1Verifier{}, Authenticator{PubKey: key.PubKey().SerializeCompressed()}, sig)
}

// BenchmarkVerifySecp256K1ADR036 is the Secp256K1 worst case: the direct
// check fails and the ADR-036 document is built and checked.
func BenchmarkVerifySecp256K1ADR036(b *testing.B) {
	key := benchSecp256k1Key(b)
	pub := key.PubKey().SerializeCompressed()
	doc, err := adr036Document(benchSignBytes, pub)
	if err != nil {
		b.Fatal(err)
	}
	digest := sha256.Sum256(doc)
	sig := compactRS(secpecdsa.Sign(key, digest[:]))
	benchVerify(b, secp256k1Verifier{}, Authenticator{PubKey: pub}, sig)
}

func BenchmarkVerifyEd25519(b *testing.B) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		b.Fatal(err)
	}
	digest := sha256.Sum256(benchSignBytes)
	benchVerify(b, ed25519Verifier{}, Authenticator{PubKey: pub}, ed25519.Sign(priv, digest[:]))
}

func BenchmarkVerifySecp256R1(b *testing.B) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		b.Fatal(err)
	}
	pub, err := key.PublicKey.Bytes()
	if err != nil {
		b.Fatal(err)
	}
	once := sha256.Sum256(benchSignBytes)
	twice := sha256.Sum256(once[:])
	r, s, err := ecdsa.Sign(rand.Reader, key, twice[:])
	if err != nil {
		b.Fatal(err)
	}
	sig := append(r.FillBytes(make([]byte, 32)), s.FillBytes(make([]byte, 32))...)
	benchVerify(b, secp256r1Verifier{}, Authenticator{PubKey: pub}, sig)
}

func BenchmarkVerifyEthWallet(b *testing.B) {
	key := benchSecp256k1Key(b)
	c := secpecdsa.SignCompact(key, ethMessageHash(benchSignBytes), false)
	sig := append(append([]byte(nil), c[1:]...), c[0])
	address := "0x" + hex.EncodeToString(ethAddressOf(key.PubKey()))
	benchVerify(b, ethWalletVerifier{}, Authenticator{Address: address}, sig)
}

// BenchmarkSDKSecp256k1Verify is the reference: the SDK's secp256k1
// signature check, priced at 1,000 gas by x/auth.
func BenchmarkSDKSecp256k1Verify(b *testing.B) {
	priv := sdksecp256k1.GenPrivKey()
	sig, err := priv.Sign(benchSignBytes)
	if err != nil {
		b.Fatal(err)
	}
	pub := priv.PubKey()
	if !pub.VerifySignature(benchSignBytes, sig) {
		b.Fatal("reference signature does not verify")
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		pub.VerifySignature(benchSignBytes, sig)
	}
}
