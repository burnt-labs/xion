package authenticator

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	signingtypes "github.com/cosmos/cosmos-sdk/types/tx/signing"

	"github.com/burnt-labs/xion/x/abstractaccount/types"
)

// fakeVerifier records its calls and returns a configured result.
type fakeVerifier struct {
	kind    types.AuthenticatorKind
	outcome Outcome
	reason  Reason
	gas     uint64
	calls   int
	lastSig []byte
}

func (f *fakeVerifier) Kind() types.AuthenticatorKind { return f.kind }

func (f *fakeVerifier) Verify(_ Input, _ Authenticator, sig []byte) (Outcome, Reason) {
	f.calls++
	f.lastSig = append([]byte(nil), sig...)
	return f.outcome, f.reason
}

func (f *fakeVerifier) Gas(Authenticator, []byte) uint64 { return f.gas }

// fakeRegistry holds an accepting fake verifier for every kind but ZKEmail.
func fakeRegistry() (*Registry, map[types.AuthenticatorKind]*fakeVerifier) {
	fakes := map[types.AuthenticatorKind]*fakeVerifier{}
	r := &Registry{verifiers: map[types.AuthenticatorKind]Verifier{}}
	for _, kind := range []types.AuthenticatorKind{
		types.AuthenticatorSecp256K1, types.AuthenticatorEd25519, types.AuthenticatorSecp256R1,
		types.AuthenticatorEthWallet, types.AuthenticatorJwt, types.AuthenticatorPasskey, types.AuthenticatorMlDsa65,
	} {
		f := &fakeVerifier{kind: kind, outcome: OutcomeAccept, reason: ReasonOK, gas: 1000}
		fakes[kind] = f
		r.verifiers[kind] = f
	}
	return r, fakes
}

// lookupOf serves fixed authenticators by id.
func lookupOf(entries map[uint8]Authenticator) Lookup {
	return func(id uint8) (Authenticator, bool, error) {
		a, ok := entries[id]
		return a, ok, nil
	}
}

func cred(id uint8, sigLen int) []byte {
	c := make([]byte, 1+sigLen)
	c[0] = id
	for i := 1; i < len(c); i++ {
		c[i] = byte(i)
	}
	return c
}

func directInput(c []byte) Input {
	return Input{SignMode: signingtypes.SignMode_SIGN_MODE_DIRECT, SignBytes: []byte("sign bytes"), Cred: c}
}

func TestVerifyBeforeTxEnvelope(t *testing.T) {
	entries := map[uint8]Authenticator{
		0: {Kind: types.AuthenticatorSecp256K1},
		1: {Kind: types.AuthenticatorEthWallet},
		2: {Kind: types.AuthenticatorJwt},
		3: {Kind: types.AuthenticatorZKEmail},
		4: {Kind: types.AuthenticatorEd25519},
		5: {Kind: types.AuthenticatorSecp256R1},
		6: {Kind: types.AuthenticatorPasskey},
	}
	lookupErr := func(uint8) (Authenticator, bool, error) { return Authenticator{}, true, errors.New("bad value") }

	cases := []struct {
		name     string
		in       Input
		lookup   Lookup
		want     Verdict
		verifier types.AuthenticatorKind // the fake that must have been called, if any
	}{
		{
			name: "nil credential",
			in:   directInput(nil),
			want: Verdict{Outcome: OutcomeReject, Reason: ReasonEmptyCredential, Kind: types.AuthenticatorUnknown},
		},
		{
			name: "64-byte credential",
			in:   directInput(make([]byte, 64)),
			want: Verdict{Outcome: OutcomeReject, Reason: ReasonShortCredential, Kind: types.AuthenticatorUnknown},
		},
		{
			name: "missing authenticator id",
			in:   directInput(cred(9, 64)),
			want: Verdict{Outcome: OutcomeReject, Reason: ReasonUnknownAuthenticatorID, Kind: types.AuthenticatorUnknown, AuthenticatorID: 9},
		},
		{
			name:   "lookup error",
			in:     directInput(cred(7, 64)),
			lookup: lookupErr,
			want:   Verdict{Outcome: OutcomeReject, Reason: ReasonUnparseableAuthenticator, Kind: types.AuthenticatorUnknown, AuthenticatorID: 7},
		},
		{
			name: "secp256k1 with a 65-byte signature",
			in:   directInput(cred(0, 65)),
			want: Verdict{Outcome: OutcomeReject, Reason: ReasonSignatureLength, Kind: types.AuthenticatorSecp256K1, AuthenticatorID: 0},
		},
		{
			name: "ed25519 with a 65-byte signature",
			in:   directInput(cred(4, 65)),
			want: Verdict{Outcome: OutcomeReject, Reason: ReasonSignatureLength, Kind: types.AuthenticatorEd25519, AuthenticatorID: 4},
		},
		{
			name: "secp256r1 with a 65-byte signature",
			in:   directInput(cred(5, 65)),
			want: Verdict{Outcome: OutcomeReject, Reason: ReasonSignatureLength, Kind: types.AuthenticatorSecp256R1, AuthenticatorID: 5},
		},
		{
			name: "eth wallet with a 64-byte signature",
			in:   directInput(cred(1, 64)),
			want: Verdict{Outcome: OutcomeReject, Reason: ReasonSignatureLength, Kind: types.AuthenticatorEthWallet, AuthenticatorID: 1},
		},
		{
			name:     "jwt with a 64-byte signature reaches the verifier",
			in:       directInput(cred(2, 64)),
			want:     Verdict{Outcome: OutcomeAccept, Reason: ReasonOK, Kind: types.AuthenticatorJwt, AuthenticatorID: 2, Gas: 1000},
			verifier: types.AuthenticatorJwt,
		},
		{
			name:     "passkey of any length reaches the verifier",
			in:       directInput(cred(6, 300)),
			want:     Verdict{Outcome: OutcomeAccept, Reason: ReasonOK, Kind: types.AuthenticatorPasskey, AuthenticatorID: 6, Gas: 1000},
			verifier: types.AuthenticatorPasskey,
		},
		{
			name:     "accepted secp256k1 under SIGN_MODE_DIRECT",
			in:       directInput(cred(0, 64)),
			want:     Verdict{Outcome: OutcomeAccept, Reason: ReasonOK, Kind: types.AuthenticatorSecp256K1, AuthenticatorID: 0, Gas: 1000},
			verifier: types.AuthenticatorSecp256K1,
		},
		{
			name:     "accepted eth wallet under SIGN_MODE_DIRECT",
			in:       directInput(cred(1, 65)),
			want:     Verdict{Outcome: OutcomeAccept, Reason: ReasonOK, Kind: types.AuthenticatorEthWallet, AuthenticatorID: 1, Gas: 1000},
			verifier: types.AuthenticatorEthWallet,
		},
		{
			name: "accepted under SIGN_MODE_LEGACY_AMINO_JSON",
			in: Input{
				SignMode: signingtypes.SignMode_SIGN_MODE_LEGACY_AMINO_JSON,
				Cred:     cred(0, 64),
			},
			want:     Verdict{Outcome: OutcomeReject, Reason: ReasonHardeningSignMode, Kind: types.AuthenticatorSecp256K1, AuthenticatorID: 0, Gas: 1000},
			verifier: types.AuthenticatorSecp256K1,
		},
		{
			name: "accepted under SIGN_MODE_DIRECT_AUX",
			in: Input{
				SignMode: signingtypes.SignMode_SIGN_MODE_DIRECT_AUX,
				Cred:     cred(2, 64),
			},
			want:     Verdict{Outcome: OutcomeReject, Reason: ReasonHardeningSignMode, Kind: types.AuthenticatorJwt, AuthenticatorID: 2, Gas: 1000},
			verifier: types.AuthenticatorJwt,
		},
		{
			name: "kind with no registered verifier",
			in:   directInput(cred(3, 64)),
			want: Verdict{Outcome: OutcomeUnsupported, Reason: ReasonUnsupportedKind, Kind: types.AuthenticatorZKEmail, AuthenticatorID: 3},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reg, fakes := fakeRegistry()
			lookup := tc.lookup
			if lookup == nil {
				lookup = lookupOf(entries)
			}
			got := VerifyBeforeTx(tc.in, lookup, reg)
			require.Equal(t, tc.want, got)
			for kind, f := range fakes {
				if kind == tc.verifier {
					require.Equal(t, 1, f.calls, kind)
					require.Equal(t, tc.in.Cred[1:], f.lastSig, "the verifier gets the credential without its id byte")
				} else {
					require.Zero(t, f.calls, kind)
				}
			}
		})
	}
}

func TestVerifyBeforeTxVerifierResults(t *testing.T) {
	entries := map[uint8]Authenticator{0: {Kind: types.AuthenticatorSecp256K1}}
	cases := []struct {
		name    string
		outcome Outcome
		reason  Reason
		want    Verdict
	}{
		{
			name:    "a rejection keeps the verifier's reason and gas",
			outcome: OutcomeReject,
			reason:  ReasonBadPubKey,
			want:    Verdict{Outcome: OutcomeReject, Reason: ReasonBadPubKey, Kind: types.AuthenticatorSecp256K1, Gas: 1000},
		},
		{
			name:    "a rejection without a reason is a bad signature",
			outcome: OutcomeReject,
			want:    Verdict{Outcome: OutcomeReject, Reason: ReasonBadSignature, Kind: types.AuthenticatorSecp256K1, Gas: 1000},
		},
		{
			name:    "a rejection labelled ok is a bad signature",
			outcome: OutcomeReject,
			reason:  ReasonOK,
			want:    Verdict{Outcome: OutcomeReject, Reason: ReasonBadSignature, Kind: types.AuthenticatorSecp256K1, Gas: 1000},
		},
		{
			name:    "an unset outcome rejects",
			outcome: 0,
			reason:  ReasonOK,
			want:    Verdict{Outcome: OutcomeReject, Reason: ReasonBadSignature, Kind: types.AuthenticatorSecp256K1, Gas: 1000},
		},
		{
			name:    "an accept with any reason is ok",
			outcome: OutcomeAccept,
			reason:  ReasonBadSignature,
			want:    Verdict{Outcome: OutcomeAccept, Reason: ReasonOK, Kind: types.AuthenticatorSecp256K1, Gas: 1000},
		},
		{
			name:    "the verifier can decline to compare",
			outcome: OutcomeUnsupported,
			reason:  ReasonUnknownCode,
			want:    Verdict{Outcome: OutcomeUnsupported, Reason: ReasonUnknownCode, Kind: types.AuthenticatorSecp256K1, Gas: 1000},
		},
		{
			name:    "declining without a reason is an unsupported kind",
			outcome: OutcomeUnsupported,
			want:    Verdict{Outcome: OutcomeUnsupported, Reason: ReasonUnsupportedKind, Kind: types.AuthenticatorSecp256K1, Gas: 1000},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reg, fakes := fakeRegistry()
			fakes[types.AuthenticatorSecp256K1].outcome = tc.outcome
			fakes[types.AuthenticatorSecp256K1].reason = tc.reason
			require.Equal(t, tc.want, VerifyBeforeTx(directInput(cred(0, 64)), lookupOf(entries), reg))
		})
	}
}

func TestVerifyBeforeTxWithoutLookupOrRegistry(t *testing.T) {
	got := VerifyBeforeTx(directInput(cred(0, 64)), nil, nil)
	require.Equal(t, Verdict{Outcome: OutcomeReject, Reason: ReasonUnknownAuthenticatorID, AuthenticatorID: 0}, got)

	entries := map[uint8]Authenticator{0: {Kind: types.AuthenticatorSecp256K1}}
	got = VerifyBeforeTx(directInput(cred(0, 64)), lookupOf(entries), nil)
	require.Equal(t, Verdict{Outcome: OutcomeUnsupported, Reason: ReasonUnsupportedKind, Kind: types.AuthenticatorSecp256K1}, got)
}

func TestReasonIsHardening(t *testing.T) {
	require.True(t, ReasonHardeningSignMode.IsHardening())
	require.True(t, ReasonHardeningZKProof.IsHardening())
	for _, r := range []Reason{
		ReasonOK, ReasonEmptyCredential, ReasonShortCredential, ReasonUnknownAuthenticatorID,
		ReasonUnparseableAuthenticator, ReasonSignatureLength, ReasonBadPubKey, ReasonBadSignature,
		ReasonEthAddress, ReasonEthRecovery, ReasonJWTNotUTF8, ReasonJWTRejected, ReasonJWTPayload,
		ReasonJWTTxHash, ReasonPasskeyRejected, ReasonZKEmailRejected, ReasonMLDSARejected,
		ReasonUnsupportedKind, ReasonUnknownCode,
	} {
		require.False(t, r.IsHardening(), r)
	}
}

// signBytesGasVerifier is a fakeVerifier whose schedule grows with the sign bytes.
type signBytesGasVerifier struct {
	*fakeVerifier
	lastSignBytes []byte
}

func (f *signBytesGasVerifier) GasForSignBytes(_ Authenticator, sig, signBytes []byte) uint64 {
	f.lastSignBytes = append([]byte(nil), signBytes...)
	return f.gas + uint64(len(sig)) + uint64(len(signBytes))
}

func TestVerifyBeforeTxRecordsSignBytesGas(t *testing.T) {
	f := &signBytesGasVerifier{fakeVerifier: &fakeVerifier{kind: types.AuthenticatorMlDsa65, outcome: OutcomeReject, reason: ReasonMLDSARejected, gas: 1000}}
	reg := &Registry{verifiers: map[types.AuthenticatorKind]Verifier{types.AuthenticatorMlDsa65: f}}
	lookup := lookupOf(map[uint8]Authenticator{7: {Kind: types.AuthenticatorMlDsa65}})
	in := directInput(cred(7, 100))

	got := VerifyBeforeTx(in, lookup, reg)
	require.Equal(t, Verdict{
		Outcome: OutcomeReject, Reason: ReasonMLDSARejected, Kind: types.AuthenticatorMlDsa65, AuthenticatorID: 7,
		Gas: 1000 + 100 + uint64(len(in.SignBytes)),
	}, got)
	require.Equal(t, in.SignBytes, f.lastSignBytes)
}
