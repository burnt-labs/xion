package authenticator

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"math/big"
	"strings"
	"testing"

	"github.com/decred/dcrd/dcrec/secp256k1/v4"
	"github.com/stretchr/testify/require"

	signingtypes "github.com/cosmos/cosmos-sdk/types/tx/signing"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"

	"github.com/burnt-labs/xion/x/abstractaccount/types"
)

// classicalFixtureMsg is the sign bytes of the fixed-key fixtures below.
var classicalFixtureMsg = []byte("xion classical verifier fixture")

func mustHex(t *testing.T, s string) []byte {
	t.Helper()
	bz, err := hex.DecodeString(s)
	require.NoError(t, err)
	return bz
}

func mustB64(t *testing.T, s string) []byte {
	t.Helper()
	bz, err := base64.StdEncoding.DecodeString(s)
	require.NoError(t, err)
	return bz
}

func flipByte(b []byte, i int) []byte {
	out := append([]byte(nil), b...)
	out[i] ^= 0x01
	return out
}

func classicalInput(signBytes []byte, strictEth bool) Input {
	return Input{
		Profile:   Profile{Name: "fixture", EthAddressStrict: strictEth},
		SignMode:  signingtypes.SignMode_SIGN_MODE_DIRECT,
		SignBytes: signBytes,
	}
}

type verdictCase struct {
	name      string
	signBytes []byte
	auth      Authenticator
	sig       []byte
	strictEth bool
	outcome   Outcome
	reason    Reason
}

func runVerdictCases(t *testing.T, v Verifier, cases []verdictCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			outcome, reason := v.Verify(classicalInput(tc.signBytes, tc.strictEth), tc.auth, tc.sig)
			require.Equal(t, tc.outcome, outcome)
			require.Equal(t, tc.reason, reason)
		})
	}
}

func TestClassicalSecp256K1Fixtures(t *testing.T) {
	pub := mustHex(t, "03b93b0f918871cac23fac5eceb4e8ec89a15df47e44b4e7177ccd6f849438a436")
	sig := mustHex(t, "22389cd6d74f3e24a087aaa054b1a333fc98e58879903213c4ea043b4c45905615eae185f281beb1fe5dcca047fd34cf29edb012b309e373619e1728a51032bb")
	parsed, err := secp256k1.ParsePubKey(pub)
	require.NoError(t, err)
	uncompressed := parsed.SerializeUncompressed()
	hybrid := append([]byte{0x06 | uncompressed[64]&1}, uncompressed[1:]...)

	// ADR-036 vector from burnt-labs/contracts contracts/account/src/auth/sign_arb.rs
	// (test_verify_sign_arb): pubkey, message "WooHoo" and signature.
	adrPub := mustB64(t, "AxVQixKMvKkMWMgEBn5E+QjXxFLLiOUNs3EG3vvsgaGs")
	adrSig := mustB64(t, "E5AKzlomNEYUjtYbdC8Boqlg2UIcHUL3tOq1e9CEcmlBMnONpPaAFQIZzJLIT6Jx87ViSTW58LJwGdFQqh0otA==")

	n := secp256k1.S256().N
	highS := func(sig []byte) []byte {
		s := new(big.Int).Sub(n, new(big.Int).SetBytes(sig[32:]))
		return append(append([]byte(nil), sig[:32]...), s.FillBytes(make([]byte, 32))...)
	}
	withR := func(r []byte) []byte { return append(append([]byte(nil), r...), sig[32:]...) }
	withS := func(s []byte) []byte { return append(append([]byte(nil), sig[:32]...), s...) }
	nBytes := n.FillBytes(make([]byte, 32))

	runVerdictCases(t, secp256k1Verifier{}, []verdictCase{
		{"valid", classicalFixtureMsg, Authenticator{PubKey: pub}, sig, false, OutcomeAccept, ReasonOK},
		{"valid uncompressed key", classicalFixtureMsg, Authenticator{PubKey: uncompressed}, sig, false, OutcomeAccept, ReasonOK},
		{"valid high s", classicalFixtureMsg, Authenticator{PubKey: pub}, highS(sig), false, OutcomeAccept, ReasonOK},
		{"adr036 vector", []byte("WooHoo"), Authenticator{PubKey: adrPub}, adrSig, false, OutcomeAccept, ReasonOK},
		{"adr036 vector other message", []byte("WooHoo!"), Authenticator{PubKey: adrPub}, adrSig, false, OutcomeReject, ReasonBadSignature},
		{"flipped sign bytes", flipByte(classicalFixtureMsg, 0), Authenticator{PubKey: pub}, sig, false, OutcomeReject, ReasonBadSignature},
		{"flipped signature", classicalFixtureMsg, Authenticator{PubKey: pub}, flipByte(sig, 5), false, OutcomeReject, ReasonBadSignature},
		{"hybrid key encoding", classicalFixtureMsg, Authenticator{PubKey: hybrid}, sig, false, OutcomeReject, ReasonBadPubKey},
		{"key without prefix", classicalFixtureMsg, Authenticator{PubKey: pub[1:]}, sig, false, OutcomeReject, ReasonBadPubKey},
		{"empty key", classicalFixtureMsg, Authenticator{}, sig, false, OutcomeReject, ReasonBadPubKey},
		{"r zero", classicalFixtureMsg, Authenticator{PubKey: pub}, withR(make([]byte, 32)), false, OutcomeReject, ReasonBadSignature},
		{"s zero", classicalFixtureMsg, Authenticator{PubKey: pub}, withS(make([]byte, 32)), false, OutcomeReject, ReasonBadSignature},
		{"r equals n", classicalFixtureMsg, Authenticator{PubKey: pub}, withR(nBytes), false, OutcomeReject, ReasonBadSignature},
		{"s equals n", classicalFixtureMsg, Authenticator{PubKey: pub}, withS(nBytes), false, OutcomeReject, ReasonBadSignature},
		{"short signature", classicalFixtureMsg, Authenticator{PubKey: pub}, sig[:63], false, OutcomeReject, ReasonBadSignature},
	})
}

func TestClassicalADR036Document(t *testing.T) {
	pub := mustB64(t, "AxVQixKMvKkMWMgEBn5E+QjXxFLLiOUNs3EG3vvsgaGs")
	doc, err := adr036Document([]byte("WooHoo"), pub)
	require.NoError(t, err)
	// signer and data from the same sign_arb.rs tests
	require.Equal(t,
		`{"account_number":"0","chain_id":"","fee":{"amount":[],"gas":"0"},"memo":"",`+
			`"msgs":[{"type":"sign/MsgSignData","value":{"data":"V29vSG9v","signer":"xion1ee3y7m9kjn8xgqwryxmskv6ttnkj39z9yaq2t2"}}],"sequence":"0"}`,
		string(doc))
}

func TestClassicalEd25519Fixtures(t *testing.T) {
	pub := mustHex(t, "d75a980182b10ab7d54bfed3c964073a0ee172f3daa62325af021a68f707511a")
	sig := mustHex(t, "1f305cbb244c745736034bf28e10d8d817bbfaf988dd2d2c7059fd10820d59f0e73e86f4dc5e484add79f903bbc945674a0a46d15987afb5d0e54b3c6544af0e")
	// ZIP-215 accepts a small-order key with a non-canonical R and s = 0 for
	// every message (github.com/hdevalence/ed25519consensus v0.2.0,
	// zip215_test.go).
	smallOrder := mustHex(t, "0100000000000000000000000000000000000000000000000000000000000000")
	zip215Sig := mustHex(t, "eeffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f0000000000000000000000000000000000000000000000000000000000000000")

	// s + l is the same scalar in a non-canonical encoding, which is refused
	l, _ := new(big.Int).SetString("7237005577332262213973186563042994240857116359379907606001950938285454250989", 10)
	sLE := reverse(sig[32:])
	sPlusL := new(big.Int).Add(new(big.Int).SetBytes(sLE), l).FillBytes(make([]byte, 32))
	nonCanonicalS := append(append([]byte(nil), sig[:32]...), reverse(sPlusL)...)

	runVerdictCases(t, ed25519Verifier{}, []verdictCase{
		{"valid", classicalFixtureMsg, Authenticator{PubKey: pub}, sig, false, OutcomeAccept, ReasonOK},
		{"zip215 small order key", []byte("any message"), Authenticator{PubKey: smallOrder}, zip215Sig, false, OutcomeAccept, ReasonOK},
		{"flipped sign bytes", flipByte(classicalFixtureMsg, 3), Authenticator{PubKey: pub}, sig, false, OutcomeReject, ReasonBadSignature},
		{"flipped signature", classicalFixtureMsg, Authenticator{PubKey: pub}, flipByte(sig, 40), false, OutcomeReject, ReasonBadSignature},
		{"non-canonical s", classicalFixtureMsg, Authenticator{PubKey: pub}, nonCanonicalS, false, OutcomeReject, ReasonBadSignature},
		{"short key", classicalFixtureMsg, Authenticator{PubKey: pub[:31]}, sig, false, OutcomeReject, ReasonBadPubKey},
		{"long key", classicalFixtureMsg, Authenticator{PubKey: append(append([]byte(nil), pub...), 0)}, sig, false, OutcomeReject, ReasonBadPubKey},
		{"short signature", classicalFixtureMsg, Authenticator{PubKey: pub}, sig[:63], false, OutcomeReject, ReasonSignatureLength},
	})
}

func reverse(b []byte) []byte {
	out := make([]byte, len(b))
	for i := range b {
		out[len(b)-1-i] = b[i]
	}
	return out
}

func TestClassicalSecp256R1Fixtures(t *testing.T) {
	pub := mustHex(t, "034e6dbeefb3ffbab80281596869352fd4e90353758c3955914be90f0849d16aed")
	sig := mustHex(t, "f5ab5039caea3059c2ea862cf950b07a7ea95a758e84b5193f3f6154757eefa5e36e6c100594b65454d6e8469a47e7dee173e37edb0d4964f8305372a0995535")
	key, err := parseP256PubKey(pub)
	require.NoError(t, err)
	uncompressed, err := key.Bytes()
	require.NoError(t, err)

	n := key.Curve.Params().N
	p := key.Curve.Params().P
	highS := append(append([]byte(nil), sig[:32]...), new(big.Int).Sub(n, new(big.Int).SetBytes(sig[32:])).FillBytes(make([]byte, 32))...)
	nBytes := n.FillBytes(make([]byte, 32))
	// compact encoding: x only, y taken as the smaller root; this key's y is
	// odd (0x03), so whether compact decoding yields it depends on y < p - y
	y := new(big.Int).SetBytes(uncompressed[33:])
	compact := append([]byte{p256TagCompact}, pub[1:]...)
	compactOutcome, compactReason := OutcomeAccept, ReasonOK
	if new(big.Int).Sub(p, y).Cmp(y) < 0 {
		compactOutcome, compactReason = OutcomeReject, ReasonBadSignature
	}

	runVerdictCases(t, secp256r1Verifier{}, []verdictCase{
		{"valid", classicalFixtureMsg, Authenticator{PubKey: pub}, sig, false, OutcomeAccept, ReasonOK},
		{"valid uncompressed key", classicalFixtureMsg, Authenticator{PubKey: uncompressed}, sig, false, OutcomeAccept, ReasonOK},
		{"valid high s", classicalFixtureMsg, Authenticator{PubKey: pub}, highS, false, OutcomeAccept, ReasonOK},
		{"compact key", classicalFixtureMsg, Authenticator{PubKey: compact}, sig, false, compactOutcome, compactReason},
		{"flipped sign bytes", flipByte(classicalFixtureMsg, 1), Authenticator{PubKey: pub}, sig, false, OutcomeReject, ReasonBadSignature},
		{"flipped signature", classicalFixtureMsg, Authenticator{PubKey: pub}, flipByte(sig, 50), false, OutcomeReject, ReasonBadSignature},
		{"wrong parity tag", classicalFixtureMsg, Authenticator{PubKey: append([]byte{0x02}, pub[1:]...)}, sig, false, OutcomeReject, ReasonBadSignature},
		{"hybrid tag", classicalFixtureMsg, Authenticator{PubKey: append([]byte{0x07}, uncompressed[1:]...)}, sig, false, OutcomeReject, ReasonBadPubKey},
		{"identity", classicalFixtureMsg, Authenticator{PubKey: []byte{0x00}}, sig, false, OutcomeReject, ReasonBadPubKey},
		{"x above field", classicalFixtureMsg, Authenticator{PubKey: append([]byte{0x02}, bytes32(0xff)...)}, sig, false, OutcomeReject, ReasonBadPubKey},
		{"off curve", classicalFixtureMsg, Authenticator{PubKey: flipByte(uncompressed, 64)}, sig, false, OutcomeReject, ReasonBadPubKey},
		{"r zero", classicalFixtureMsg, Authenticator{PubKey: pub}, append(make([]byte, 32), sig[32:]...), false, OutcomeReject, ReasonBadSignature},
		{"s equals n", classicalFixtureMsg, Authenticator{PubKey: pub}, append(append([]byte(nil), sig[:32]...), nBytes...), false, OutcomeReject, ReasonBadSignature},
		{"short signature", classicalFixtureMsg, Authenticator{PubKey: pub}, sig[:63], false, OutcomeReject, ReasonSignatureLength},
	})
}

func TestClassicalSecp256R1DoubleHash(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	pub, err := key.PublicKey.Bytes()
	require.NoError(t, err)
	sign := func(digest []byte) []byte {
		r, s, err := ecdsa.Sign(rand.Reader, key, digest)
		require.NoError(t, err)
		return append(r.FillBytes(make([]byte, 32)), s.FillBytes(make([]byte, 32))...)
	}
	once := sha256.Sum256(classicalFixtureMsg)
	twice := sha256.Sum256(once[:])
	runVerdictCases(t, secp256r1Verifier{}, []verdictCase{
		{"double sha256 digest", classicalFixtureMsg, Authenticator{PubKey: pub}, sign(twice[:]), false, OutcomeAccept, ReasonOK},
		{"single sha256 digest", classicalFixtureMsg, Authenticator{PubKey: pub}, sign(once[:]), false, OutcomeReject, ReasonBadSignature},
	})
}

func bytes32(b byte) []byte {
	out := make([]byte, 32)
	for i := range out {
		out[i] = b
	}
	return out
}

// ethersVector is the example from burnt-labs/contracts
// contracts/account/src/auth/eth_crypto.rs (verifying_ethereum_signature),
// taken from ethers-rs: "hello world" signed by 0x63F9725f…E9B1E6, v = 28.
func ethersVector(t *testing.T) []byte {
	t.Helper()
	r, _ := new(big.Int).SetString("49684349367057865656909429001867135922228948097036637749682965078859417767352", 10)
	s, _ := new(big.Int).SetString("26715700564957864553985478426289223220394026033170102795835907481710471636815", 10)
	sig := append(r.FillBytes(make([]byte, 32)), s.FillBytes(make([]byte, 32))...)
	return append(sig, 28)
}

func TestClassicalEthWalletFixtures(t *testing.T) {
	msg := []byte("hello world")
	sig := ethersVector(t)
	const addr = "0x63F9725f107358c9115BC9d86c72dD5823E9B1E6"
	lower := strings.ToLower(addr)
	withV := func(v byte) []byte { out := append([]byte(nil), sig...); out[64] = v; return out }
	n := secp256k1.S256().N
	highS := append(append([]byte(nil), sig[:32]...), new(big.Int).Sub(n, new(big.Int).SetBytes(sig[32:64])).FillBytes(make([]byte, 32))...)
	// a valid signature over the same message by a different key
	otherSig := mustHex(t, "0d5df3f9681b000a5b3a1d4252803318136714deba10c578f9b33718ad9c816e5520a6f19168136aa11e38d691d28a422bce4be3bf290fdb8efe45cdaefb202501")
	const otherAddr = "0x2c7536e3605d9c16a7a3d7b1898e529396a65c23"

	cases := []verdictCase{
		{"valid v28", msg, Authenticator{Address: addr}, sig, true, OutcomeAccept, ReasonOK},
		{"valid v1", msg, Authenticator{Address: addr}, withV(1), true, OutcomeAccept, ReasonOK},
		{"valid lowercase address", msg, Authenticator{Address: lower}, sig, true, OutcomeAccept, ReasonOK},
		{"valid non-strict", msg, Authenticator{Address: addr}, sig, false, OutcomeAccept, ReasonOK},
		{"other key signature", msg, Authenticator{Address: addr}, otherSig, true, OutcomeReject, ReasonEthRecovery},
		{"other key signature own address", msg, Authenticator{Address: otherAddr}, otherSig, true, OutcomeAccept, ReasonOK},
		{"wrong parity", msg, Authenticator{Address: addr}, withV(27), true, OutcomeReject, ReasonEthRecovery},
		{"high s flipped parity", msg, Authenticator{Address: addr}, append(highS, 27), true, OutcomeAccept, ReasonOK},
		{"high s same parity", msg, Authenticator{Address: addr}, append(highS, 28), true, OutcomeReject, ReasonEthRecovery},
		{"v 29", msg, Authenticator{Address: addr}, withV(29), true, OutcomeReject, ReasonBadSignature},
		{"v 2", msg, Authenticator{Address: addr}, withV(2), true, OutcomeReject, ReasonBadSignature},
		{"flipped message", flipByte(msg, 0), Authenticator{Address: addr}, sig, true, OutcomeReject, ReasonEthRecovery},
		{"r zero", msg, Authenticator{Address: addr}, append(make([]byte, 32), sig[32:]...), true, OutcomeReject, ReasonEthRecovery},
		{"strict 0X prefix", msg, Authenticator{Address: "0X" + lower[2:]}, sig, true, OutcomeReject, ReasonEthAddress},
		{"non-strict 0X prefix", msg, Authenticator{Address: "0X" + lower[2:]}, sig, false, OutcomeAccept, ReasonOK},
		{"strict any prefix", msg, Authenticator{Address: "zz" + lower[2:]}, sig, true, OutcomeReject, ReasonEthAddress},
		{"non-strict any prefix", msg, Authenticator{Address: "zz" + lower[2:]}, sig, false, OutcomeAccept, ReasonOK},
		{"strict no prefix", msg, Authenticator{Address: lower[2:]}, sig, true, OutcomeReject, ReasonEthAddress},
		{"non-strict no prefix", msg, Authenticator{Address: lower[2:]}, sig, false, OutcomeReject, ReasonEthRecovery},
		{"strict long", msg, Authenticator{Address: lower + "00"}, sig, true, OutcomeReject, ReasonEthAddress},
		{"non-strict long", msg, Authenticator{Address: lower + "00"}, sig, false, OutcomeReject, ReasonEthRecovery},
		{"one character", msg, Authenticator{Address: "0"}, sig, false, OutcomeReject, ReasonEthAddress},
		{"empty", msg, Authenticator{}, sig, false, OutcomeReject, ReasonEthAddress},
		{"odd hex", msg, Authenticator{Address: lower[:41]}, sig, false, OutcomeReject, ReasonEthAddress},
		{"short signature", msg, Authenticator{Address: addr}, sig[:64], true, OutcomeReject, ReasonSignatureLength},
	}
	runVerdictCases(t, ethWalletVerifier{}, cases)
}

func TestClassicalAddressRecovery(t *testing.T) {
	key := secp256k1.PrivKeyFromBytes(mustHex(t, "4c0883a69102937d6231471b5dbb6204fe5129617082792ae468d01a3f362318"))
	require.Equal(t, "2c7536e3605d9c16a7a3d7b1898e529396a65c23", hex.EncodeToString(ethAddressOf(key.PubKey())))
	// keccak256 of the EIP-191 "hello world" message
	require.Equal(t, "d9eba16ed0ecae432b71fe008c98cc872bb4cc214d3220a36f365326cf807d68", hex.EncodeToString(ethMessageHash([]byte("hello world"))))
}

func TestClassicalVerifiersRegistered(t *testing.T) {
	reg := NewRegistry(Deps{})
	for kind, gas := range map[types.AuthenticatorKind]uint64{
		types.AuthenticatorSecp256K1: GasSecp256K1,
		types.AuthenticatorEd25519:   GasEd25519,
		types.AuthenticatorSecp256R1: GasSecp256R1,
		types.AuthenticatorEthWallet: GasEthWallet,
	} {
		v, ok := reg.Lookup(kind)
		require.True(t, ok, kind)
		require.Equal(t, kind, v.Kind())
		require.Equal(t, gas, v.Gas(Authenticator{}, nil))
	}
}

func TestClassicalGasFloors(t *testing.T) {
	params := authtypes.DefaultParams()
	require.GreaterOrEqual(t, GasSecp256K1, params.SigVerifyCostSecp256k1)
	require.GreaterOrEqual(t, GasEthWallet, params.SigVerifyCostSecp256k1)
	require.GreaterOrEqual(t, GasEd25519, params.SigVerifyCostED25519)
	require.GreaterOrEqual(t, GasSecp256R1, params.SigVerifyCostSecp256r1())
	// a benchmarked price is a multiple of 100; a floor is the SDK's price
	for g, floor := range map[uint64]uint64{
		GasSecp256K1: params.SigVerifyCostSecp256k1,
		GasEthWallet: params.SigVerifyCostSecp256k1,
		GasEd25519:   params.SigVerifyCostED25519,
		GasSecp256R1: params.SigVerifyCostSecp256r1(),
	} {
		require.True(t, g%100 == 0 || g == floor, "gas %d", g)
	}
}

func TestClassicalVerifyBeforeTx(t *testing.T) {
	pub := mustHex(t, "03b93b0f918871cac23fac5eceb4e8ec89a15df47e44b4e7177ccd6f849438a436")
	sig := mustHex(t, "22389cd6d74f3e24a087aaa054b1a333fc98e58879903213c4ea043b4c45905615eae185f281beb1fe5dcca047fd34cf29edb012b309e373619e1728a51032bb")
	lookup := func(id uint8) (Authenticator, bool, error) {
		if id != 3 {
			return Authenticator{}, false, nil
		}
		return Authenticator{Kind: types.AuthenticatorSecp256K1, PubKey: pub}, true, nil
	}
	in := classicalInput(classicalFixtureMsg, false)
	in.Cred = append([]byte{3}, sig...)
	got := VerifyBeforeTx(in, lookup, NewRegistry(Deps{}))
	require.Equal(t, Verdict{Outcome: OutcomeAccept, Reason: ReasonOK, Kind: types.AuthenticatorSecp256K1, AuthenticatorID: 3, Gas: GasSecp256K1}, got)

	in.SignMode = signingtypes.SignMode_SIGN_MODE_LEGACY_AMINO_JSON
	got = VerifyBeforeTx(in, lookup, NewRegistry(Deps{}))
	require.Equal(t, ReasonHardeningSignMode, got.Reason)

	in.SignMode = signingtypes.SignMode_SIGN_MODE_DIRECT
	in.Cred = append([]byte{3}, flipByte(sig, 9)...)
	got = VerifyBeforeTx(in, lookup, NewRegistry(Deps{}))
	require.Equal(t, Verdict{Outcome: OutcomeReject, Reason: ReasonBadSignature, Kind: types.AuthenticatorSecp256K1, AuthenticatorID: 3, Gas: GasSecp256K1}, got)
}
