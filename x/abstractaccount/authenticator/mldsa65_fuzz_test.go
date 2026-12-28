package authenticator

import (
	"testing"

	sdkmldsa65 "github.com/cosmos/cosmos-sdk/crypto/keys/mldsa65"
	signingtypes "github.com/cosmos/cosmos-sdk/types/tx/signing"

	"github.com/burnt-labs/xion/internal/pqverify"
	"github.com/burnt-labs/xion/x/abstractaccount/types"
)

// FuzzMlDsa65NoPanic feeds arbitrary keys, signatures and sign bytes to the
// MlDsa65 verifier. It must never panic, must reject every key or signature
// of the wrong length with the length reason, and must agree with native
// mldsa65 account keys and, within the query's limits, with pqverify.
func FuzzMlDsa65NoPanic(f *testing.F) {
	k := newMlDsa65TestKey(f)
	sig := k.sign(f, mlDsa65SignBytes, nil)
	f.Add(k.pk, sig, mlDsa65SignBytes)
	f.Add(k.pk, flipByte(sig, 7), mlDsa65SignBytes)
	f.Add(k.pk, sig, flipByte(mlDsa65SignBytes, 1))
	f.Add(k.pk[:1951], sig, mlDsa65SignBytes)
	f.Add(k.pk, sig[:3308], mlDsa65SignBytes)
	f.Add([]byte{}, []byte{}, []byte{})
	f.Add(make([]byte, 1952), make([]byte, 3309), []byte{0})

	v := mlDsa65Verifier{}
	f.Fuzz(func(t *testing.T, pk, sig, msg []byte) {
		a := Authenticator{Kind: types.AuthenticatorMlDsa65, PubKey: pk}
		outcome, reason := v.Verify(Input{SignMode: signingtypes.SignMode_SIGN_MODE_DIRECT, SignBytes: msg}, a, sig)

		switch {
		case len(pk) != pqverify.MLDSA65PublicKeySize:
			if outcome != OutcomeReject || reason != ReasonBadPubKey {
				t.Fatalf("key of %d bytes: got %v %q", len(pk), outcome, reason)
			}
			return
		case len(sig) != pqverify.MLDSA65SignatureSize:
			if outcome != OutcomeReject || reason != ReasonSignatureLength {
				t.Fatalf("signature of %d bytes: got %v %q", len(sig), outcome, reason)
			}
			return
		}

		accepted := outcome == OutcomeAccept
		if !accepted && (outcome != OutcomeReject || reason != ReasonMLDSARejected) {
			t.Fatalf("got %v %q", outcome, reason)
		}
		if native := (&sdkmldsa65.PubKey{Key: pk}).VerifySignature(msg, sig); native != accepted {
			t.Fatalf("native account key says %v, authenticator says %v", native, accepted)
		}
		if len(msg) <= pqverify.MaxMessageSize {
			want, err := pqverify.Verify(pqverify.MLDSA65, pk, msg, sig, nil)
			if err != nil || want != accepted {
				t.Fatalf("pqverify says %v (%v), authenticator says %v", want, err, accepted)
			}
		}
	})
}
