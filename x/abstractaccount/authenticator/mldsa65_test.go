package authenticator

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/cloudflare/circl/sign/mldsa/mldsa65"
	"github.com/stretchr/testify/require"

	sdkmldsa65 "github.com/cosmos/cosmos-sdk/crypto/keys/mldsa65"
	signingtypes "github.com/cosmos/cosmos-sdk/types/tx/signing"

	"github.com/burnt-labs/xion/internal/pqverify"
	"github.com/burnt-labs/xion/x/abstractaccount/types"
)

// mlDsa65Seed is a fixed key seed so the test key is the same on every run.
var mlDsa65Seed = [mldsa65.SeedSize]byte{
	0x00, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x09, 0x0a, 0x0b, 0x0c, 0x0d, 0x0e, 0x0f,
	0x10, 0x11, 0x12, 0x13, 0x14, 0x15, 0x16, 0x17, 0x18, 0x19, 0x1a, 0x1b, 0x1c, 0x1d, 0x1e, 0x1f,
}

// mlDsa65SignBytes stands in for a transaction's SIGN_MODE_DIRECT sign bytes.
var mlDsa65SignBytes = []byte("\n\x90\x01\n\x8d\x01\n\x1c/cosmos.bank.v1beta1.MsgSend\x12m\n+xion1account\x12\x0fxion-testnet-2\x18\x07")

type mlDsa65TestKey struct {
	pk []byte
	sk *mldsa65.PrivateKey
}

func newMlDsa65TestKey(tb testing.TB) mlDsa65TestKey {
	tb.Helper()
	pk, sk := mldsa65.NewKeyFromSeed(&mlDsa65Seed)
	bz, err := pk.MarshalBinary()
	require.NoError(tb, err)
	return mlDsa65TestKey{pk: bz, sk: sk}
}

// sign signs msg deterministically with the given context.
func (k mlDsa65TestKey) sign(tb testing.TB, msg, ctx []byte) []byte {
	tb.Helper()
	sig := make([]byte, mldsa65.SignatureSize)
	require.NoError(tb, mldsa65.SignTo(k.sk, msg, ctx, false, sig))
	return sig
}

// authenticator parses the stored value an account contract would hold for the key.
func (k mlDsa65TestKey) authenticator(tb testing.TB) Authenticator {
	tb.Helper()
	raw := []byte(`{"MlDsa65":{"pubkey":"` + base64.StdEncoding.EncodeToString(k.pk) + `"}}`)
	a, err := Parse(raw)
	require.NoError(tb, err)
	require.Equal(tb, types.AuthenticatorMlDsa65, a.Kind)
	require.Equal(tb, k.pk, a.PubKey)
	return a
}

func flipByte(b []byte, i int) []byte {
	out := append([]byte(nil), b...)
	out[i] ^= 0x01
	return out
}

// mlDsa65ACVPCases are the ML-DSA-65 external/pure sigVer vectors in the
// pinned NIST ACVP fixture that internal/pqverify tests against.
type mlDsa65ACVPCase struct {
	name              string
	pk, msg, sig, ctx []byte
	testPassed        bool
}

func loadMlDsa65ACVP(tb testing.TB) []mlDsa65ACVPCase {
	tb.Helper()
	bz, err := os.ReadFile(filepath.Join("..", "..", "..", "internal", "pqverify", "testdata", "pq_acvp_sigver.json"))
	require.NoError(tb, err)
	var f struct {
		Groups []struct {
			Algorithm string `json:"algorithm"`
			Tests     []struct {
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
	require.NoError(tb, json.Unmarshal(bz, &f))
	unhex := func(s string) []byte {
		b, err := hex.DecodeString(s)
		require.NoError(tb, err)
		return b
	}
	var out []mlDsa65ACVPCase
	for _, g := range f.Groups {
		if g.Algorithm != "ML_DSA_65" {
			continue
		}
		for _, tc := range g.Tests {
			out = append(out, mlDsa65ACVPCase{
				name:       "tc" + strconv.Itoa(tc.TcID) + "/" + tc.Reason,
				pk:         unhex(tc.Pk),
				msg:        unhex(tc.Message),
				sig:        unhex(tc.Signature),
				ctx:        unhex(tc.Context),
				testPassed: tc.TestPassed,
			})
		}
	}
	return out
}

func TestMlDsa65ACVPVectors(t *testing.T) {
	cases := loadMlDsa65ACVP(t)
	require.Len(t, cases, 15, "the fixture's ML-DSA-65 group has 15 cases")
	valid := 0
	for _, tc := range cases {
		got := verifyMLDSA65(tc.pk, tc.msg, tc.sig, tc.ctx)
		require.Equal(t, tc.testPassed, got, tc.name)
		want, err := pqverify.Verify(pqverify.MLDSA65, tc.pk, tc.msg, tc.sig, tc.ctx)
		require.NoError(t, err, tc.name)
		require.Equal(t, want, got, "%s: same result as pqverify", tc.name)
		if got {
			valid++
		}
	}
	require.Equal(t, 3, valid)
}

func TestMlDsa65VerifyHelperInputRules(t *testing.T) {
	k := newMlDsa65TestKey(t)
	ctx := make([]byte, pqverify.MaxContextSize)
	sig := k.sign(t, mlDsa65SignBytes, ctx)
	require.True(t, verifyMLDSA65(k.pk, mlDsa65SignBytes, sig, ctx), "a 255-byte context is allowed")
	require.False(t, verifyMLDSA65(k.pk, mlDsa65SignBytes, sig, append(ctx, 0)), "a 256-byte context is not")
	require.False(t, verifyMLDSA65(k.pk[:1951], mlDsa65SignBytes, sig, ctx))
	require.False(t, verifyMLDSA65(append(append([]byte(nil), k.pk...), 0), mlDsa65SignBytes, sig, ctx))
	require.False(t, verifyMLDSA65(k.pk, mlDsa65SignBytes, sig[:3308], ctx))
	require.False(t, verifyMLDSA65(nil, nil, nil, nil))
}

func TestMlDsa65VerifierAcceptsAValidSignature(t *testing.T) {
	k := newMlDsa65TestKey(t)
	a := k.authenticator(t)
	sig := k.sign(t, mlDsa65SignBytes, nil)

	outcome, reason := mlDsa65Verifier{}.Verify(Input{SignBytes: mlDsa65SignBytes}, a, sig)
	require.Equal(t, OutcomeAccept, outcome)
	require.Equal(t, ReasonOK, reason)
}

func TestMlDsa65VerifierRejects(t *testing.T) {
	k := newMlDsa65TestKey(t)
	a := k.authenticator(t)
	sig := k.sign(t, mlDsa65SignBytes, nil)

	for _, tc := range []struct {
		name   string
		pk     []byte
		msg    []byte
		sig    []byte
		reason Reason
	}{
		{"tampered message", k.pk, flipByte(mlDsa65SignBytes, 3), sig, ReasonMLDSARejected},
		{"tampered signature", k.pk, mlDsa65SignBytes, flipByte(sig, 100), ReasonMLDSARejected},
		{"tampered public key", flipByte(k.pk, 40), mlDsa65SignBytes, sig, ReasonMLDSARejected},
		{"1951-byte public key", k.pk[:1951], mlDsa65SignBytes, sig, ReasonBadPubKey},
		{"1953-byte public key", append(append([]byte(nil), k.pk...), 0), mlDsa65SignBytes, sig, ReasonBadPubKey},
		{"empty public key", nil, mlDsa65SignBytes, sig, ReasonBadPubKey},
		{"3308-byte signature", k.pk, mlDsa65SignBytes, sig[:3308], ReasonSignatureLength},
		{"3310-byte signature", k.pk, mlDsa65SignBytes, append(append([]byte(nil), sig...), 0), ReasonSignatureLength},
		{"64-byte signature", k.pk, mlDsa65SignBytes, sig[:64], ReasonSignatureLength},
		{"signature with context x", k.pk, mlDsa65SignBytes, k.sign(t, mlDsa65SignBytes, []byte("x")), ReasonMLDSARejected},
		{"signature over other bytes", k.pk, mlDsa65SignBytes, k.sign(t, []byte("other"), nil), ReasonMLDSARejected},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := a
			b.PubKey = tc.pk
			var outcome Outcome
			var reason Reason
			require.NotPanics(t, func() {
				outcome, reason = mlDsa65Verifier{}.Verify(Input{SignBytes: tc.msg}, b, tc.sig)
			})
			require.Equal(t, OutcomeReject, outcome)
			require.Equal(t, tc.reason, reason)
		})
	}
}

// TestMlDsa65MatchesNativeAccountKeys checks the authenticator against the
// chain's native mldsa65 account keys, in both directions, on the same bytes.
func TestMlDsa65MatchesNativeAccountKeys(t *testing.T) {
	k := newMlDsa65TestKey(t)
	native := &sdkmldsa65.PubKey{Key: k.pk}

	sig := k.sign(t, mlDsa65SignBytes, nil)
	require.True(t, native.VerifySignature(mlDsa65SignBytes, sig), "a native account accepts the authenticator's signature")
	require.False(t, native.VerifySignature(mlDsa65SignBytes, k.sign(t, mlDsa65SignBytes, []byte("x"))))
	require.False(t, native.VerifySignature(flipByte(mlDsa65SignBytes, 3), sig))

	priv, err := sdkmldsa65.GenPrivKeyFromSeed(mlDsa65Seed[:])
	require.NoError(t, err)
	nativeSig, err := priv.Sign(mlDsa65SignBytes)
	require.NoError(t, err)
	a := Authenticator{Kind: types.AuthenticatorMlDsa65, PubKey: priv.PubKey().Bytes()}
	outcome, reason := mlDsa65Verifier{}.Verify(Input{SignBytes: mlDsa65SignBytes}, a, nativeSig)
	require.Equal(t, OutcomeAccept, outcome, "the authenticator accepts a native account key's signature")
	require.Equal(t, ReasonOK, reason)
}

// TestMlDsa65LargeSignBytes covers sign bytes above the VerifyPQSignature
// query's message limit: native accounts accept them, and so does the
// authenticator.
func TestMlDsa65LargeSignBytes(t *testing.T) {
	k := newMlDsa65TestKey(t)
	a := k.authenticator(t)
	msg := make([]byte, 64*1024)
	for i := range msg {
		msg[i] = byte(i)
	}
	sig := k.sign(t, msg, nil)

	require.True(t, (&sdkmldsa65.PubKey{Key: k.pk}).VerifySignature(msg, sig))
	outcome, reason := mlDsa65Verifier{}.Verify(Input{SignBytes: msg}, a, sig)
	require.Equal(t, OutcomeAccept, outcome)
	require.Equal(t, ReasonOK, reason)
	outcome, _ = mlDsa65Verifier{}.Verify(Input{SignBytes: flipByte(msg, len(msg)-1)}, a, sig)
	require.Equal(t, OutcomeReject, outcome)

	_, err := pqverify.Verify(pqverify.MLDSA65, k.pk, msg, sig, nil)
	require.ErrorIs(t, err, pqverify.ErrInputTooLarge, "the query limit does not apply to sign bytes")
}

func TestMlDsa65Gas(t *testing.T) {
	v := mlDsa65Verifier{}
	a := Authenticator{Kind: types.AuthenticatorMlDsa65}
	for _, n := range []int{0, 1, len(mlDsa65SignBytes), pqverify.MaxMessageSize} {
		want, err := pqverify.Gas(pqverify.MLDSA65, pqverify.MLDSA65PublicKeySize, pqverify.MLDSA65SignatureSize, n, 0)
		require.NoError(t, err)
		require.Equal(t, want, v.GasForSignBytes(a, nil, make([]byte, n)), "msg=%d", n)
	}
	zero, err := pqverify.Gas(pqverify.MLDSA65, pqverify.MLDSA65PublicKeySize, pqverify.MLDSA65SignatureSize, 0, 0)
	require.NoError(t, err)
	require.Equal(t, zero, v.Gas(a, nil))
	require.Equal(t, uint64(1_000+1_952+3_309), zero)

	over := pqverify.MaxMessageSize + 1
	require.Equal(t, zero+uint64(over), v.GasForSignBytes(a, nil, make([]byte, over)), "same per-byte rate above the query limit")
}

// TestMlDsa65ThroughVerifyBeforeTx runs the registered verifier behind the
// before_tx envelope.
func TestMlDsa65ThroughVerifyBeforeTx(t *testing.T) {
	reg := NewRegistry(Deps{})
	v, ok := reg.Lookup(types.AuthenticatorMlDsa65)
	require.True(t, ok, "the MlDsa65 verifier needs no Deps")
	require.Equal(t, types.AuthenticatorMlDsa65, v.Kind())

	k := newMlDsa65TestKey(t)
	const id = 3
	lookup := lookupOf(map[uint8]Authenticator{id: k.authenticator(t)})
	sig := k.sign(t, mlDsa65SignBytes, nil)
	credential := append([]byte{id}, sig...)
	wantGas, err := pqverify.Gas(pqverify.MLDSA65, pqverify.MLDSA65PublicKeySize, pqverify.MLDSA65SignatureSize, len(mlDsa65SignBytes), 0)
	require.NoError(t, err)

	in := Input{SignMode: signingtypes.SignMode_SIGN_MODE_DIRECT, SignBytes: mlDsa65SignBytes, Cred: credential}
	require.Equal(t, Verdict{
		Outcome: OutcomeAccept, Reason: ReasonOK, Kind: types.AuthenticatorMlDsa65, AuthenticatorID: id, Gas: wantGas,
	}, VerifyBeforeTx(in, lookup, reg))

	for _, tc := range []struct {
		name   string
		in     Input
		reason Reason
	}{
		{"tampered sign bytes", Input{SignMode: in.SignMode, SignBytes: flipByte(mlDsa65SignBytes, 0), Cred: credential}, ReasonMLDSARejected},
		{"short signature", Input{SignMode: in.SignMode, SignBytes: mlDsa65SignBytes, Cred: credential[:len(credential)-1]}, ReasonSignatureLength},
		{"64-byte signature", Input{SignMode: in.SignMode, SignBytes: mlDsa65SignBytes, Cred: credential[:65]}, ReasonSignatureLength},
		{"legacy amino sign mode", Input{SignMode: signingtypes.SignMode_SIGN_MODE_LEGACY_AMINO_JSON, SignBytes: mlDsa65SignBytes, Cred: credential}, ReasonHardeningSignMode},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := VerifyBeforeTx(tc.in, lookup, reg)
			require.Equal(t, OutcomeReject, got.Outcome)
			require.Equal(t, tc.reason, got.Reason)
			require.Equal(t, types.AuthenticatorMlDsa65, got.Kind)
			require.Equal(t, uint8(id), got.AuthenticatorID)
		})
	}
}
