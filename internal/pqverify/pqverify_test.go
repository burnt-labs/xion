package pqverify_test

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/cloudflare/circl/sign/mldsa/mldsa65"
	"github.com/cloudflare/circl/sign/mldsa/mldsa87"
	"github.com/cloudflare/circl/sign/slhdsa"
	"github.com/stretchr/testify/require"

	sdkmldsa65 "github.com/cosmos/cosmos-sdk/crypto/keys/mldsa65"

	"github.com/burnt-labs/xion/internal/pqverify"
)

// acvpFixture is testdata/pq_acvp_sigver.json: the external/pure sigVer test
// groups for ML-DSA-65 (tgId 3), ML-DSA-87 (tgId 5), SLH-DSA-SHA2-128s (tgId 19) and
// SLH-DSA-SHAKE-128s (tgId 25) from
// usnistgov/ACVP-Server at the commit named in "source".
type acvpFixture struct {
	Source string `json:"source"`
	Groups []struct {
		Algorithm    string `json:"algorithm"`
		ParameterSet string `json:"parameterSet"`
		TgID         int    `json:"tgId"`
		Tests        []struct {
			TcID       int    `json:"tcId"`
			TestPassed bool   `json:"testPassed"`
			Reason     string `json:"reason"`
			Pk         string `json:"pk"`
			Message    string `json:"message"`
			Context    string `json:"context"`
			Signature  string `json:"signature"`
		} `json:"tests"`
	} `json:"groups"`
}

type vectorCase struct {
	name      string
	alg       pqverify.Algorithm
	pk        []byte
	msg       []byte
	sig       []byte
	ctx       []byte
	wantValid bool
}

func mustHex(tb testing.TB, s string) []byte {
	tb.Helper()
	b, err := hex.DecodeString(s)
	require.NoError(tb, err)
	return b
}

func loadVectors(tb testing.TB) []vectorCase {
	tb.Helper()
	bz, err := os.ReadFile(filepath.Join("testdata", "pq_acvp_sigver.json"))
	require.NoError(tb, err)
	var f acvpFixture
	require.NoError(tb, json.Unmarshal(bz, &f))

	algs := map[string]pqverify.Algorithm{
		"ML_DSA_65":          pqverify.MLDSA65,
		"SLH_DSA_SHA2_128S":  pqverify.SLHDSASHA2128s,
		"SLH_DSA_SHAKE_128S": pqverify.SLHDSASHAKE128s,
	}
	var out []vectorCase
	for _, g := range f.Groups {
		if g.Algorithm == "ML_DSA_87" {
			continue // not a query algorithm: TestNISTSigVerVectorsMLDSA87
		}
		alg, ok := algs[g.Algorithm]
		require.True(tb, ok, "unknown algorithm %q in fixture", g.Algorithm)
		for _, tc := range g.Tests {
			out = append(out, vectorCase{
				name:      g.ParameterSet + "/tc" + strconv.Itoa(tc.TcID) + "/" + tc.Reason,
				alg:       alg,
				pk:        mustHex(tb, tc.Pk),
				msg:       mustHex(tb, tc.Message),
				sig:       mustHex(tb, tc.Signature),
				ctx:       mustHex(tb, tc.Context),
				wantValid: tc.TestPassed,
			})
		}
	}
	return out
}

// TestNISTSigVerVectors runs the pinned NIST ACVP sigVer vectors through the
// public Verify API.
func TestNISTSigVerVectors(t *testing.T) {
	cases := loadVectors(t)
	valid := 0
	for _, tc := range cases {
		got, err := pqverify.Verify(tc.alg, tc.pk, tc.msg, tc.sig, tc.ctx)
		require.NoError(t, err, tc.name)
		require.Equal(t, tc.wantValid, got, tc.name)
		if tc.wantValid {
			valid++
		}
	}
	require.Len(t, cases, 43, "ML-DSA-65 tgId 3 has 15 cases, SLH-DSA-SHA2-128s tgId 19 and SLH-DSA-SHAKE-128s tgId 25 have 14 each")
	require.Equal(t, 7, valid, "3 valid ML-DSA-65 cases and 2 valid cases for each SLH-DSA parameter set")
	t.Logf("checked %d NIST ACVP sigVer cases (%d valid)", len(cases), valid)
}

// TestNISTSigVerVectorsMLDSA87 runs the pinned NIST ACVP ML-DSA-87 vectors
// through VerifyMLDSA87.
func TestNISTSigVerVectorsMLDSA87(t *testing.T) {
	bz, err := os.ReadFile(filepath.Join("testdata", "pq_acvp_sigver.json"))
	require.NoError(t, err)
	var f acvpFixture
	require.NoError(t, json.Unmarshal(bz, &f))
	cases, valid := 0, 0
	for _, g := range f.Groups {
		if g.Algorithm != "ML_DSA_87" {
			continue
		}
		for _, tc := range g.Tests {
			got := pqverify.VerifyMLDSA87(mustHex(t, tc.Pk), mustHex(t, tc.Message), mustHex(t, tc.Signature), mustHex(t, tc.Context))
			require.Equal(t, tc.TestPassed, got, "tc%d %s", tc.TcID, tc.Reason)
			cases++
			if got {
				valid++
			}
		}
	}
	require.Equal(t, 15, cases)
	require.Equal(t, 3, valid)
}

func TestVerifyMLDSA87RejectsOtherSizes(t *testing.T) {
	pub, priv, err := mldsa87.GenerateKey(nil)
	require.NoError(t, err)
	msg := []byte("message")
	sig := make([]byte, mldsa87.SignatureSize)
	require.NoError(t, mldsa87.SignTo(priv, msg, nil, false, sig))
	require.True(t, pqverify.VerifyMLDSA87(pub.Bytes(), msg, sig, nil))

	require.False(t, pqverify.VerifyMLDSA87(pub.Bytes()[:pqverify.MLDSA65PublicKeySize], msg, sig, nil))
	require.False(t, pqverify.VerifyMLDSA87(pub.Bytes(), msg, sig[:pqverify.MLDSA65SignatureSize], nil))
	require.False(t, pqverify.VerifyMLDSA87(pub.Bytes(), msg, append(bytes.Clone(sig), 0), nil))
	require.False(t, pqverify.VerifyMLDSA87(nil, msg, nil, nil))
	require.False(t, pqverify.VerifyMLDSA87(pub.Bytes(), msg, sig, []byte("context")))
	require.False(t, pqverify.VerifyMLDSA87(pub.Bytes(), msg, sig, make([]byte, pqverify.MaxContextSize+1)))
}

func TestSizesMatchFIPS(t *testing.T) {
	require.Equal(t, mldsa87.PublicKeySize, pqverify.MLDSA87PublicKeySize)
	require.Equal(t, mldsa87.SignatureSize, pqverify.MLDSA87SignatureSize)
	require.Equal(t, mldsa65.PublicKeySize, pqverify.MLDSA65PublicKeySize)
	require.Equal(t, mldsa65.SignatureSize, pqverify.MLDSA65SignatureSize)
	require.Equal(t, slhdsa.SHA2_128s.Scheme().PublicKeySize(), pqverify.SLHDSASHA2128sPublicKeySize)
	require.Equal(t, slhdsa.SHA2_128s.Scheme().SignatureSize(), pqverify.SLHDSASHA2128sSignatureSize)
	require.Equal(t, slhdsa.SHAKE_128s.Scheme().PublicKeySize(), pqverify.SLHDSASHAKE128sPublicKeySize)
	require.Equal(t, slhdsa.SHAKE_128s.Scheme().SignatureSize(), pqverify.SLHDSASHAKE128sSignatureSize)

	require.LessOrEqual(t, pqverify.MLDSA65PublicKeySize, pqverify.MaxPublicKeySize)
	require.LessOrEqual(t, pqverify.MLDSA65SignatureSize, pqverify.MaxSignatureSize)
	require.LessOrEqual(t, pqverify.SLHDSASHA2128sSignatureSize, pqverify.MaxSignatureSize)
	require.LessOrEqual(t, pqverify.SLHDSASHAKE128sSignatureSize, pqverify.MaxSignatureSize)
}

// TestSDKKeyParity fails if the query ever diverges from the chain's x/auth
// ML-DSA-65 keys.
func TestSDKKeyParity(t *testing.T) {
	priv, err := sdkmldsa65.GenPrivKey()
	require.NoError(t, err)
	msg := []byte("xion account sign bytes")
	sig, err := priv.Sign(msg)
	require.NoError(t, err)
	pk := priv.PubKey().Bytes()
	require.True(t, priv.PubKey().VerifySignature(msg, sig))

	got, err := pqverify.Verify(pqverify.MLDSA65, pk, msg, sig, nil)
	require.NoError(t, err)
	require.True(t, got)

	got, err = pqverify.Verify(pqverify.MLDSA65, pk, msg, sig, []byte("x"))
	require.NoError(t, err)
	require.False(t, got, "an SDK key signature has an empty context")
}

type keyPair struct {
	alg  pqverify.Algorithm
	pk   []byte
	sign func(msg, ctx []byte) []byte
}

func newMLDSA65(t testing.TB) keyPair {
	pk, sk, err := mldsa65.GenerateKey(nil)
	require.NoError(t, err)
	pkb, err := pk.MarshalBinary()
	require.NoError(t, err)
	return keyPair{
		alg: pqverify.MLDSA65,
		pk:  pkb,
		sign: func(msg, ctx []byte) []byte {
			sig := make([]byte, mldsa65.SignatureSize)
			require.NoError(t, mldsa65.SignTo(sk, msg, ctx, false, sig))
			return sig
		},
	}
}

func newSLHDSASHA2128s(t testing.TB) keyPair {
	return newSLHDSA(t, pqverify.SLHDSASHA2128s, slhdsa.SHA2_128s)
}

func newSLHDSASHAKE128s(t testing.TB) keyPair {
	return newSLHDSA(t, pqverify.SLHDSASHAKE128s, slhdsa.SHAKE_128s)
}

func newSLHDSA(t testing.TB, alg pqverify.Algorithm, id slhdsa.ID) keyPair {
	pk, sk, err := slhdsa.GenerateKey(nil, id)
	require.NoError(t, err)
	pkb, err := pk.MarshalBinary()
	require.NoError(t, err)
	return keyPair{
		alg: alg,
		pk:  pkb,
		sign: func(msg, ctx []byte) []byte {
			sig, err := slhdsa.SignDeterministic(&sk, slhdsa.NewMessage(msg), ctx)
			require.NoError(t, err)
			return sig
		},
	}
}

func flip(b []byte, i int) []byte {
	out := bytes.Clone(b)
	out[i] ^= 0x01
	return out
}

func TestRejectsWithoutError(t *testing.T) {
	msg := []byte("xion pq verify")
	ctx := []byte("xion")
	for _, kp := range []keyPair{newMLDSA65(t), newSLHDSASHA2128s(t), newSLHDSASHAKE128s(t)} {
		sig := kp.sign(msg, ctx)
		cases := []struct {
			name           string
			pk, m, sig, cx []byte
			want           bool
		}{
			{"valid", kp.pk, msg, sig, ctx, true},
			{"message byte flipped", kp.pk, flip(msg, 0), sig, ctx, false},
			{"signature byte flipped", kp.pk, msg, flip(sig, 100), ctx, false},
			{"signature trailing byte", kp.pk, msg, append(bytes.Clone(sig), 0), ctx, false},
			{"signature one byte short", kp.pk, msg, sig[:len(sig)-1], ctx, false},
			{"public key one byte short", kp.pk[:len(kp.pk)-1], msg, sig, ctx, false},
			{"public key one byte long", append(bytes.Clone(kp.pk), 0), msg, sig, ctx, false},
			{"empty public key", nil, msg, sig, ctx, false},
			{"empty signature", kp.pk, msg, nil, ctx, false},
			{"context differs", kp.pk, msg, sig, []byte("xiom"), false},
			{"context missing", kp.pk, msg, sig, nil, false},
		}
		for _, tc := range cases {
			t.Run(kp.alg.String()+"/"+tc.name, func(t *testing.T) {
				got, err := pqverify.Verify(kp.alg, tc.pk, tc.m, tc.sig, tc.cx)
				require.NoError(t, err)
				require.Equal(t, tc.want, got)
			})
		}
	}
}

// TestSLHDSAParameterSetsAreDistinct covers the two SLH-DSA parameter sets,
// whose keys and signatures have the same lengths: a signature valid under one
// must not verify under the other.
func TestSLHDSAParameterSetsAreDistinct(t *testing.T) {
	msg := []byte("xion pq verify")
	for _, tc := range []struct {
		kp    keyPair
		other pqverify.Algorithm
	}{
		{newSLHDSASHA2128s(t), pqverify.SLHDSASHAKE128s},
		{newSLHDSASHAKE128s(t), pqverify.SLHDSASHA2128s},
	} {
		sig := tc.kp.sign(msg, nil)
		got, err := pqverify.Verify(tc.kp.alg, tc.kp.pk, msg, sig, nil)
		require.NoError(t, err)
		require.True(t, got, tc.kp.alg.String())

		got, err = pqverify.Verify(tc.other, tc.kp.pk, msg, sig, nil)
		require.NoError(t, err)
		require.False(t, got, "%s signature verified as %s", tc.kp.alg, tc.other)
	}
}

func TestLimits(t *testing.T) {
	kp := newMLDSA65(t)
	msg := bytes.Repeat([]byte{0xA5}, pqverify.MaxMessageSize)
	sig := kp.sign(msg, nil)

	got, err := pqverify.Verify(pqverify.MLDSA65, kp.pk, msg, sig, nil)
	require.NoError(t, err)
	require.True(t, got, "a message of exactly MaxMessageSize is accepted")

	tooLarge := []struct {
		name           string
		pk, m, sig, cx []byte
	}{
		{"message", kp.pk, make([]byte, pqverify.MaxMessageSize+1), sig, nil},
		{"context", kp.pk, msg, sig, make([]byte, pqverify.MaxContextSize+1)},
		{"public key", make([]byte, pqverify.MaxPublicKeySize+1), msg, sig, nil},
		{"signature", kp.pk, msg, make([]byte, pqverify.MaxSignatureSize+1), nil},
	}
	for _, tc := range tooLarge {
		t.Run(tc.name, func(t *testing.T) {
			got, err := pqverify.Verify(pqverify.MLDSA65, tc.pk, tc.m, tc.sig, tc.cx)
			require.ErrorIs(t, err, pqverify.ErrInputTooLarge)
			require.False(t, got)
		})
	}
}

func TestUnsupportedAlgorithm(t *testing.T) {
	for _, alg := range []pqverify.Algorithm{pqverify.AlgorithmUnspecified, pqverify.Algorithm(99)} {
		got, err := pqverify.Verify(alg, nil, nil, nil, nil)
		require.ErrorIs(t, err, pqverify.ErrUnsupportedAlgorithm, alg.String())
		require.False(t, got)

		_, err = pqverify.Gas(alg, 0, 0, 0, 0)
		require.ErrorIs(t, err, pqverify.ErrUnsupportedAlgorithm, alg.String())
	}
}

func TestGas(t *testing.T) {
	cases := []struct {
		alg              pqverify.Algorithm
		pk, sig, msg, cx int
		want             uint64
	}{
		{pqverify.MLDSA65, 1952, 3309, 32, 0, 6293},
		{pqverify.MLDSA65, 1952, 3309, 1024, 0, 7285},
		{pqverify.MLDSA65, 1952, 3309, 16384, 255, 22900},
		{pqverify.SLHDSASHA2128s, 32, 7856, 32, 0, 10420},
		{pqverify.SLHDSASHA2128s, 32, 7856, 1024, 0, 11412},
		{pqverify.SLHDSASHA2128s, 32, 7856, 16384, 255, 27027},
		{pqverify.SLHDSASHAKE128s, 32, 7856, 32, 0, 14920},
		{pqverify.SLHDSASHAKE128s, 32, 7856, 1024, 0, 15912},
		{pqverify.SLHDSASHAKE128s, 32, 7856, 16384, 255, 31527},
		{pqverify.MLDSA65, 0, 0, 0, 0, 1000},
		{pqverify.SLHDSASHA2128s, 0, 0, 0, 0, 2500},
		{pqverify.SLHDSASHAKE128s, 0, 0, 0, 0, 7000},
	}
	for _, tc := range cases {
		got, err := pqverify.Gas(tc.alg, tc.pk, tc.sig, tc.msg, tc.cx)
		require.NoError(t, err)
		require.Equal(t, tc.want, got, "%s pk=%d sig=%d msg=%d ctx=%d", tc.alg, tc.pk, tc.sig, tc.msg, tc.cx)
	}

	_, err := pqverify.Gas(pqverify.MLDSA65, 1952, 3309, 16385, 0)
	require.ErrorIs(t, err, pqverify.ErrInputTooLarge)
	_, err = pqverify.Gas(pqverify.SLHDSASHA2128s, 32, 7856, 0, 256)
	require.ErrorIs(t, err, pqverify.ErrInputTooLarge)
	_, err = pqverify.Gas(pqverify.MLDSA65, -1, 0, 0, 0)
	require.Error(t, err, "a negative length is rejected, not wrapped into a huge uint64")
}

func FuzzVerify(f *testing.F) {
	for _, tc := range loadVectors(f) {
		f.Add(uint8(tc.alg), tc.pk, tc.msg, tc.sig, tc.ctx)
	}
	f.Add(uint8(0), []byte{}, []byte{}, []byte{}, []byte{})
	f.Add(uint8(1), []byte{}, []byte{}, []byte{}, []byte{})
	f.Add(uint8(2), []byte{}, []byte{}, []byte{}, []byte{})
	f.Add(uint8(3), []byte{}, []byte{}, []byte{}, []byte{})

	f.Fuzz(func(t *testing.T, alg uint8, pk, msg, sig, ctx []byte) {
		a := pqverify.Algorithm(alg % 5)
		got, err := pqverify.Verify(a, pk, msg, sig, ctx)
		if err != nil {
			if !errors.Is(err, pqverify.ErrUnsupportedAlgorithm) && !errors.Is(err, pqverify.ErrInputTooLarge) {
				t.Fatalf("unexpected error class: %v", err)
			}
			if got {
				t.Fatal("verified=true with an error")
			}
			return
		}
		if a == pqverify.MLDSA65 && len(pk) == mldsa65.PublicKeySize && len(sig) == mldsa65.SignatureSize && len(msg) <= pqverify.MaxMessageSize && len(ctx) <= pqverify.MaxContextSize {
			var key mldsa65.PublicKey
			if key.UnmarshalBinary(pk) != nil {
				if got {
					t.Fatal("verified=true for an undecodable key")
				}
				return
			}
			if want := mldsa65.Verify(&key, msg, ctx, sig); got != want {
				t.Fatalf("wrapper disagrees with circl: got %v want %v", got, want)
			}
		}
	})
}

func TestMLDSA87LongestContext(t *testing.T) {
	pub, priv, err := mldsa87.GenerateKey(nil)
	require.NoError(t, err)
	context, sig := make([]byte, 255), make([]byte, mldsa87.SignatureSize)
	require.NoError(t, mldsa87.SignTo(priv, []byte("m"), context, false, sig))
	require.True(t, pqverify.VerifyMLDSA87(pub.Bytes(), []byte("m"), sig, context))
}
