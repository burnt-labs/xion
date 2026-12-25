package authenticator_test

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/decred/dcrd/dcrec/secp256k1/v4"
	secpecdsa "github.com/decred/dcrd/dcrec/secp256k1/v4/ecdsa"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ripemd160" //nolint:staticcheck,gosec // the account contract derives the ADR-036 signer with RIPEMD-160
	"golang.org/x/crypto/sha3"

	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/bech32"
	signingtypes "github.com/cosmos/cosmos-sdk/types/tx/signing"

	"github.com/burnt-labs/xion/x/abstractaccount/authenticator"
	"github.com/burnt-labs/xion/x/abstractaccount/internal/parity"
)

// classicalKinds are the authenticator kinds verified by the classical
// verifiers, as named in the parity corpus.
var classicalKinds = []string{"Secp256K1", "Ed25519", "Secp256R1", "EthWallet"}

// strictEthAddressCodes are the deployed codes whose EthWallet address
// parsing requires a "0x" prefix and 42 characters, as the deployed bytes
// decide in the synthetic corpus.
var strictEthAddressCodes = map[string]bool{
	"mainnet-55":   true,
	"testnet-1":    true,
	"testnet-95":   true,
	"testnet-1880": true,
}

// classicalCases is the parity corpus of kind plus the edge cases below.
func classicalCases(t testing.TB, kind string) []parity.Case {
	t.Helper()
	cases := parity.LoadCorpus(t, kind, "synthetic", "mainnet", "testnet")
	cases = append(cases, classicalEdgeCases(t, kind)...)
	require.NotEmpty(t, cases)
	return cases
}

func TestClassicalParity(t *testing.T) {
	for _, kind := range classicalKinds {
		t.Run(kind, func(t *testing.T) {
			cases := classicalCases(t, kind)
			h := parity.New(t, cases)
			reg := authenticator.NewRegistry(authenticator.Deps{})
			h.Run(t, cases, func(ctx sdk.Context, c parity.Case) bool {
				account, err := sdk.AccAddressFromBech32(c.Account)
				require.NoError(t, err)
				k := h.App.AbstractAccountKeeper
				_, checksum, ok := k.AccountCodeChecksum(ctx, account)
				require.True(t, ok, c.ID)
				require.Equal(t, c.CodeChecksum, hex.EncodeToString(checksum), c.ID)

				// the chain state the harness imported is what the case carries
				if len(c.CredBytes) > 0 {
					fromChain, foundChain, errChain := k.NativeLookup(ctx, account)(c.CredBytes[0])
					fromCase, foundCase, errCase := caseLookup(c)(c.CredBytes[0])
					require.Equal(t, foundCase, foundChain, c.ID)
					require.Equal(t, errCase == nil, errChain == nil, c.ID)
					require.Equal(t, fromCase, fromChain, c.ID)
				}
				return nativeAccepts(ctx, c, checksum, k.NativeLookup(ctx, account), reg)
			})
		})
	}
}

// TestClassicalProfilesMatchCorpus pins every profile's EthWallet address
// rule to the deployed code's behaviour recorded in the corpus.
func TestClassicalProfilesMatchCorpus(t *testing.T) {
	manifest, err := parity.LoadManifest(filepath.Join(parity.PackageDir(), "testdata", "wasm"))
	require.NoError(t, err)
	require.Len(t, manifest, 7)
	for _, e := range manifest {
		label := strings.TrimSuffix(e.File, ".wasm")
		checksum, err := hex.DecodeString(e.SHA256)
		require.NoError(t, err)
		p, ok := authenticator.ProfileForChecksum(checksum)
		require.True(t, ok, label)
		require.Equal(t, label, p.Name)
		require.Equal(t, strictEthAddressCodes[label], p.EthAddressStrict, label)
	}
}

// nativeAccepts is the native verdict for one case.
func nativeAccepts(ctx sdk.Context, c parity.Case, checksum []byte, lookup authenticator.Lookup, reg *authenticator.Registry) bool {
	profile, ok := authenticator.ProfileForChecksum(checksum)
	if !ok {
		return false
	}
	account, err := sdk.AccAddressFromBech32(c.Account)
	if err != nil {
		return false
	}
	signMode := signingtypes.SignMode_SIGN_MODE_DIRECT
	if c.SignMode != "" {
		signMode = signingtypes.SignMode(signingtypes.SignMode_value[c.SignMode])
	}
	in := authenticator.Input{
		Ctx:       ctx,
		Account:   account,
		Profile:   profile,
		SignMode:  signMode,
		SignBytes: c.SignBytes,
		Cred:      c.CredBytes,
	}
	return authenticator.VerifyBeforeTx(in, lookup, reg).Outcome == authenticator.OutcomeAccept
}

// caseLookup reads authenticators from the case, which carries the state the
// harness imported for its account.
func caseLookup(c parity.Case) authenticator.Lookup {
	return func(id uint8) (authenticator.Authenticator, bool, error) {
		raw, ok := c.Authenticators[strconv.Itoa(int(id))]
		if !ok {
			return authenticator.Authenticator{}, false, nil
		}
		a, err := authenticator.Parse(raw)
		if err != nil {
			return authenticator.Authenticator{}, true, err
		}
		return a, true, nil
	}
}

// ---------------------------------------------------------------- edge cases

// edgeBlockTime is the block time of every edge case.
var edgeBlockTime = time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)

type edgeGen struct {
	t     testing.TB
	label string
	code  parity.ManifestEntry
	cases []parity.Case
}

func classicalEdgeCases(t testing.TB, kind string) []parity.Case {
	t.Helper()
	manifest, err := parity.LoadManifest(filepath.Join(parity.PackageDir(), "testdata", "wasm"))
	require.NoError(t, err)
	var out []parity.Case
	for _, e := range manifest {
		g := &edgeGen{t: t, label: strings.TrimSuffix(e.File, ".wasm"), code: e}
		switch kind {
		case "Secp256K1":
			g.secp256k1()
		case "Ed25519":
			g.ed25519()
		case "Secp256R1":
			g.secp256r1()
		case "EthWallet":
			g.ethWallet()
		default:
			t.Fatalf("no edge cases for %s", kind)
		}
		out = append(out, g.cases...)
	}
	return out
}

func (g *edgeGen) account(kind string) string {
	sum := sha256.Sum256([]byte("classical-edge/" + g.label + "/" + kind))
	addr, err := bech32.ConvertAndEncode("xion", sum[:])
	require.NoError(g.t, err)
	return addr
}

func (g *edgeGen) signBytes(kind, variant string) []byte {
	return []byte(fmt.Sprintf("classical edge sign bytes %s %s %s", g.code.Network, kind, variant))
}

func (g *edgeGen) add(kind, variant string, auths map[string]json.RawMessage, signBytes, cred []byte, expect string) {
	g.cases = append(g.cases, parity.Case{
		ID:             g.label + ":" + strings.ToLower(kind) + ":edge-" + variant,
		Network:        "synthetic",
		CodeChecksum:   g.code.SHA256,
		Account:        g.account(kind),
		Authenticators: auths,
		ChainID:        g.code.Network,
		BlockTime:      edgeBlockTime,
		SignMode:       "SIGN_MODE_DIRECT",
		SignBytes:      signBytes,
		CredBytes:      cred,
		Expect:         expect,
		Kind:           kind,
		Source:         "synthetic:classical_parity_test/" + strings.ToLower(kind) + "/" + variant,
	})
}

func authJSON(t testing.TB, kind string, fields map[string]any) json.RawMessage {
	bz, err := json.Marshal(map[string]any{kind: fields})
	require.NoError(t, err)
	return bz
}

func credential(id byte, sig []byte) []byte {
	return append([]byte{id}, sig...)
}

func edgeSeed(label string) []byte {
	sum := sha256.Sum256([]byte("classical edge seed/" + label))
	return sum[:]
}

func fixed32(v *big.Int) []byte {
	return v.FillBytes(make([]byte, 32))
}

// replaceRS returns sig with r and/or s replaced (nil keeps the value).
func replaceRS(sig []byte, r, s *big.Int) []byte {
	out := append([]byte(nil), sig...)
	if r != nil {
		copy(out[:32], fixed32(r))
	}
	if s != nil {
		copy(out[32:64], fixed32(s))
	}
	return out
}

func negateS(sig []byte, n *big.Int) []byte {
	return replaceRS(sig, nil, new(big.Int).Sub(n, new(big.Int).SetBytes(sig[32:64])))
}

func secp256k1Compact(sig *secpecdsa.Signature) []byte {
	r, s := sig.R(), sig.S()
	rb, sb := r.Bytes(), s.Bytes()
	return append(rb[:], sb[:]...)
}

func adr036Signer(t testing.TB, pubKey []byte) string {
	sum := sha256.Sum256(pubKey)
	h := ripemd160.New() //nolint:gosec // see import
	h.Write(sum[:])
	addr, err := bech32.ConvertAndEncode("xion", h.Sum(nil))
	require.NoError(t, err)
	return addr
}

func adr036Doc(signBytes []byte, signer string) []byte {
	return []byte(fmt.Sprintf(`{"account_number":"0","chain_id":"","fee":{"amount":[],"gas":"0"},"memo":"","msgs":[{"type":"sign/MsgSignData","value":{"data":"%s","signer":"%s"}}],"sequence":"0"}`,
		base64.StdEncoding.EncodeToString(signBytes), signer))
}

func (g *edgeGen) secp256k1() {
	const kind = "Secp256K1"
	key := secp256k1.PrivKeyFromBytes(edgeSeed("secp256k1"))
	other := secp256k1.PrivKeyFromBytes(edgeSeed("secp256k1-other"))
	compressed := key.PubKey().SerializeCompressed()
	uncompressed := key.PubKey().SerializeUncompressed()
	hybrid := append([]byte{0x06 | uncompressed[64]&1}, uncompressed[1:]...)
	offCurve := append([]byte(nil), uncompressed...)
	offCurve[64] ^= 0x01
	otherParity := append([]byte{compressed[0] ^ 0x01}, compressed[1:]...)
	xOverflow := append([]byte{0x02}, allOnes32()...)
	auths := map[string]json.RawMessage{
		"0": authJSON(g.t, kind, map[string]any{"pubkey": compressed}),
		"1": authJSON(g.t, kind, map[string]any{"pubkey": uncompressed}),
		"2": authJSON(g.t, kind, map[string]any{"pubkey": hybrid}),
		"3": authJSON(g.t, kind, map[string]any{"pubkey": xOverflow}),
		"4": authJSON(g.t, kind, map[string]any{"pubkey": []byte{}}),
		"5": authJSON(g.t, kind, map[string]any{"pubkey": compressed[1:]}),
		"6": authJSON(g.t, kind, map[string]any{"pubkey": offCurve}),
		"7": authJSON(g.t, kind, map[string]any{"pubkey": otherParity}),
	}
	sign := func(k *secp256k1.PrivateKey, msg []byte) []byte {
		h := sha256.Sum256(msg)
		return secp256k1Compact(secpecdsa.Sign(k, h[:]))
	}
	n := secp256k1.S256().N

	for id, variant := range map[byte]string{2: "hybrid-pubkey", 3: "pubkey-x-overflow", 4: "empty-pubkey", 5: "x-only-pubkey", 6: "off-curve-pubkey", 7: "other-parity-pubkey"} {
		sb := g.signBytes(kind, variant)
		g.add(kind, variant, auths, sb, credential(id, sign(key, sb)), parity.ExpectReject)
	}
	sb := g.signBytes(kind, "rs-range")
	valid := sign(key, sb)
	g.add(kind, "r-zero", auths, sb, credential(0, replaceRS(valid, big.NewInt(0), nil)), parity.ExpectReject)
	g.add(kind, "s-zero", auths, sb, credential(0, replaceRS(valid, nil, big.NewInt(0))), parity.ExpectReject)
	g.add(kind, "r-equals-n", auths, sb, credential(0, replaceRS(valid, n, nil)), parity.ExpectReject)
	g.add(kind, "s-equals-n", auths, sb, credential(0, replaceRS(valid, nil, n)), parity.ExpectReject)
	g.add(kind, "r-n-plus-one", auths, sb, credential(0, replaceRS(valid, new(big.Int).Add(n, big.NewInt(1)), nil)), parity.ExpectReject)
	g.add(kind, "s-all-ones", auths, sb, credential(0, replaceRS(valid, nil, new(big.Int).SetBytes(allOnes32()))), parity.ExpectReject)

	sb = g.signBytes(kind, "other-key")
	g.add(kind, "other-key", auths, sb, credential(0, sign(other, sb)), parity.ExpectReject)

	sb = g.signBytes(kind, "empty-sign-bytes")[:0]
	g.add(kind, "empty-sign-bytes", auths, sb, credential(0, sign(key, sb)), parity.ExpectAccept)

	sb = g.signBytes(kind, "adr036-uncompressed")
	g.add(kind, "adr036-uncompressed", auths, sb, credential(1, sign(key, adr036Doc(sb, adr036Signer(g.t, uncompressed)))), parity.ExpectAccept)

	sb = g.signBytes(kind, "adr036-signer-of-other-encoding")
	g.add(kind, "adr036-signer-of-other-encoding", auths, sb, credential(1, sign(key, adr036Doc(sb, adr036Signer(g.t, compressed)))), parity.ExpectReject)

	sb = g.signBytes(kind, "adr036-high-s")
	g.add(kind, "adr036-high-s", auths, sb, credential(0, negateS(sign(key, adr036Doc(sb, adr036Signer(g.t, compressed))), n)), parity.ExpectAccept)

	sb = g.signBytes(kind, "adr036-other-sign-bytes")
	g.add(kind, "adr036-other-sign-bytes", auths, sb, credential(0, sign(key, adr036Doc(append(sb, '!'), adr036Signer(g.t, compressed)))), parity.ExpectReject)
}

func allOnes32() []byte {
	out := make([]byte, 32)
	for i := range out {
		out[i] = 0xff
	}
	return out
}

// zip215Vectors are small-order keys with signatures that ZIP-215
// verification accepts for every message, one per key, from
// github.com/hdevalence/ed25519consensus v0.2.0 zip215_test.go (cases 0, 15,
// 30, ..., 195: key i with R i).
var zip215Vectors = func() [][2]string {
	keys := []string{
		"0100000000000000000000000000000000000000000000000000000000000000",
		"c7176a703d4dd84fba3c0b760d10670f2a2053fa2c39ccc64ec7fd7792ac037a",
		"0000000000000000000000000000000000000000000000000000000000000080",
		"26e8958fc2b227b045c3f489f2ef98f0d5dfac05d3c63339b13802886d53fc05",
		"ecffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f",
		"26e8958fc2b227b045c3f489f2ef98f0d5dfac05d3c63339b13802886d53fc85",
		"0000000000000000000000000000000000000000000000000000000000000000",
		"c7176a703d4dd84fba3c0b760d10670f2a2053fa2c39ccc64ec7fd7792ac03fa",
		"0100000000000000000000000000000000000000000000000000000000000080",
		"ecffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff",
		"edffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f",
		"edffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff",
		"eeffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f",
		"eeffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff",
	}
	out := make([][2]string, len(keys))
	for i, k := range keys {
		// R is the i-th small-order encoding; s = 0
		out[i] = [2]string{k, keys[i] + strings.Repeat("00", 32)}
	}
	return out
}()

func (g *edgeGen) ed25519() {
	const kind = "Ed25519"
	key := ed25519.NewKeyFromSeed(edgeSeed("ed25519"))
	pub := []byte(key.Public().(ed25519.PublicKey))
	auths := map[string]json.RawMessage{
		"0": authJSON(g.t, kind, map[string]any{"pubkey": pub}),
		"1": authJSON(g.t, kind, map[string]any{"pubkey": pub[:31]}),
		"2": authJSON(g.t, kind, map[string]any{"pubkey": append(append([]byte(nil), pub...), 0)}),
	}
	for i, v := range zip215Vectors {
		vk, err := hex.DecodeString(v[0])
		require.NoError(g.t, err)
		auths[strconv.Itoa(10+i)] = authJSON(g.t, kind, map[string]any{"pubkey": vk})
	}
	sign := func(msg []byte) []byte {
		h := sha256.Sum256(msg)
		return ed25519.Sign(key, h[:])
	}

	sb := g.signBytes(kind, "pubkey-length")
	g.add(kind, "short-pubkey", auths, sb, credential(1, sign(sb)), parity.ExpectReject)
	g.add(kind, "long-pubkey", auths, sb, credential(2, sign(sb)), parity.ExpectReject)

	for i, v := range zip215Vectors {
		sig, err := hex.DecodeString(v[1])
		require.NoError(g.t, err)
		variant := fmt.Sprintf("zip215-%02d", i)
		g.add(kind, variant, auths, g.signBytes(kind, variant), credential(byte(10+i), sig), parity.ExpectAccept)
	}

	sb = g.signBytes(kind, "non-canonical-s")
	g.add(kind, "non-canonical-s", auths, sb, credential(0, ed25519AddL(sign(sb))), parity.ExpectReject)
	g.add(kind, "zero-signature", auths, sb, credential(0, make([]byte, 64)), parity.ExpectReject)
	sb = g.signBytes(kind, "empty-sign-bytes")[:0]
	g.add(kind, "empty-sign-bytes", auths, sb, credential(0, sign(sb)), parity.ExpectAccept)
}

// ed25519Order is the order l of the ed25519 base point.
var ed25519Order, _ = new(big.Int).SetString("7237005577332262213973186563042994240857116359379907606001950938285454250989", 10)

// ed25519AddL returns sig with s replaced by s + l, the same scalar in a
// non-canonical encoding.
func ed25519AddL(sig []byte) []byte {
	le := func(b []byte) []byte {
		out := make([]byte, len(b))
		for i := range b {
			out[len(b)-1-i] = b[i]
		}
		return out
	}
	s := new(big.Int).SetBytes(le(sig[32:]))
	s.Add(s, ed25519Order)
	if s.BitLen() > 256 {
		return append([]byte(nil), sig...)
	}
	out := append([]byte(nil), sig[:32]...)
	return append(out, le(fixed32(s))...)
}

func p256Key(t testing.TB, label string) *ecdsa.PrivateKey {
	for i := 0; ; i++ {
		key, err := ecdsa.ParseRawPrivateKey(elliptic.P256(), edgeSeed(fmt.Sprintf("%s/%d", label, i)))
		if err == nil {
			return key
		}
		require.Less(t, i, 100)
	}
}

// p256KeyWithSmallerY returns a deterministic key whose y is (smaller ==
// true) or is not the smaller of the two roots for its x.
func p256KeyWithSmallerY(t testing.TB, label string, smaller bool) *ecdsa.PrivateKey {
	p := elliptic.P256().Params().P
	for i := 0; i < 100; i++ {
		key := p256Key(t, fmt.Sprintf("%s/%d", label, i))
		pub, err := key.PublicKey.Bytes()
		require.NoError(t, err)
		y := new(big.Int).SetBytes(pub[33:])
		if (y.Cmp(new(big.Int).Sub(p, y)) < 0) == smaller {
			return key
		}
	}
	t.Fatal("no key found")
	return nil
}

func (g *edgeGen) secp256r1() {
	const kind = "Secp256R1"
	key := p256KeyWithSmallerY(g.t, "secp256r1-small-y", true)
	largeY := p256KeyWithSmallerY(g.t, "secp256r1-large-y", false)
	uncompressed, err := key.PublicKey.Bytes()
	require.NoError(g.t, err)
	compressed := append([]byte{0x02 | uncompressed[64]&1}, uncompressed[1:33]...)
	largeYUncompressed, err := largeY.PublicKey.Bytes()
	require.NoError(g.t, err)
	offCurve := append([]byte(nil), uncompressed...)
	offCurve[64] ^= 0x01
	auths := map[string]json.RawMessage{
		"0": authJSON(g.t, kind, map[string]any{"pubkey": uncompressed}),
		"1": authJSON(g.t, kind, map[string]any{"pubkey": compressed}),
		"2": authJSON(g.t, kind, map[string]any{"pubkey": append([]byte{0x05}, uncompressed[1:33]...)}),
		"3": authJSON(g.t, kind, map[string]any{"pubkey": append([]byte{0x05}, largeYUncompressed[1:33]...)}),
		"4": authJSON(g.t, kind, map[string]any{"pubkey": append([]byte{0x06 | uncompressed[64]&1}, uncompressed[1:]...)}),
		"5": authJSON(g.t, kind, map[string]any{"pubkey": []byte{0x00}}),
		"6": authJSON(g.t, kind, map[string]any{"pubkey": offCurve}),
		"7": authJSON(g.t, kind, map[string]any{"pubkey": append([]byte{0x02}, allOnes32()...)}),
		"8": authJSON(g.t, kind, map[string]any{"pubkey": []byte{}}),
		"9": authJSON(g.t, kind, map[string]any{"pubkey": uncompressed[1:]}),
	}
	sign := func(k *ecdsa.PrivateKey, msg []byte) []byte {
		once := sha256.Sum256(msg)
		twice := sha256.Sum256(once[:])
		r, s, err := ecdsa.Sign(rand.Reader, k, twice[:])
		require.NoError(g.t, err)
		return append(fixed32(r), fixed32(s)...)
	}
	n := elliptic.P256().Params().N

	sb := g.signBytes(kind, "compact-smaller-root")
	g.add(kind, "compact-smaller-root", auths, sb, credential(2, sign(key, sb)), parity.ExpectAccept)
	sb = g.signBytes(kind, "compact-larger-root")
	g.add(kind, "compact-larger-root", auths, sb, credential(3, sign(largeY, sb)), parity.ExpectReject)
	for id, variant := range map[byte]string{4: "hybrid-pubkey", 5: "identity-pubkey", 6: "off-curve-pubkey", 7: "pubkey-x-overflow", 8: "empty-pubkey", 9: "untagged-pubkey"} {
		sb := g.signBytes(kind, variant)
		g.add(kind, variant, auths, sb, credential(id, sign(key, sb)), parity.ExpectReject)
	}
	sb = g.signBytes(kind, "rs-range")
	valid := sign(key, sb)
	g.add(kind, "uncompressed-high-s", auths, sb, credential(0, negateS(valid, n)), parity.ExpectAccept)
	g.add(kind, "r-zero", auths, sb, credential(0, replaceRS(valid, big.NewInt(0), nil)), parity.ExpectReject)
	g.add(kind, "s-zero", auths, sb, credential(0, replaceRS(valid, nil, big.NewInt(0))), parity.ExpectReject)
	g.add(kind, "r-equals-n", auths, sb, credential(0, replaceRS(valid, n, nil)), parity.ExpectReject)
	g.add(kind, "s-equals-n", auths, sb, credential(0, replaceRS(valid, nil, n)), parity.ExpectReject)
	g.add(kind, "s-n-plus-one", auths, sb, credential(0, replaceRS(valid, nil, new(big.Int).Add(n, big.NewInt(1)))), parity.ExpectReject)
	g.add(kind, "r-all-ones", auths, sb, credential(0, replaceRS(valid, new(big.Int).SetBytes(allOnes32()), nil)), parity.ExpectReject)
	sb = g.signBytes(kind, "empty-sign-bytes")[:0]
	g.add(kind, "empty-sign-bytes", auths, sb, credential(1, sign(key, sb)), parity.ExpectAccept)
}

func keccak(b []byte) []byte {
	h := sha3.NewLegacyKeccak256()
	h.Write(b)
	return h.Sum(nil)
}

func (g *edgeGen) ethWallet() {
	const kind = "EthWallet"
	key := secp256k1.PrivKeyFromBytes(edgeSeed("ethwallet"))
	other := secp256k1.PrivKeyFromBytes(edgeSeed("ethwallet-other"))
	pub := key.PubKey().SerializeUncompressed()
	lower := hex.EncodeToString(keccak(pub[1:])[12:])
	mixed := []byte(lower)
	for i := range mixed {
		if i%2 == 0 {
			mixed[i] = strings.ToUpper(string(mixed[i]))[0]
		}
	}
	strict := strictEthAddressCodes[g.label]
	addresses := []struct {
		address       string
		strict, loose string // expectations under each address rule
	}{
		0: {"0x" + lower, parity.ExpectAccept, parity.ExpectAccept},
		1: {"0x" + string(mixed), parity.ExpectAccept, parity.ExpectAccept},
		2: {"zz" + lower, parity.ExpectReject, parity.ExpectAccept},
		3: {"\u00e9" + lower, parity.ExpectReject, parity.ExpectAccept}, // a two-byte character as the prefix
		4: {"0x" + lower + "00", parity.ExpectReject, parity.ExpectReject},
		5: {"", parity.ExpectReject, parity.ExpectReject},
		6: {"0", parity.ExpectReject, parity.ExpectReject},
		7: {"0x" + lower[:39], parity.ExpectReject, parity.ExpectReject},
		8: {"0x" + lower[:38] + " ", parity.ExpectReject, parity.ExpectReject},
		9: {"a\u00e9" + lower, parity.ExpectReject, parity.ExpectReject}, // index 2 inside a character
	}
	auths := map[string]json.RawMessage{}
	for id, a := range addresses {
		auths[strconv.Itoa(id)] = authJSON(g.t, kind, map[string]any{"address": a.address})
	}
	// sign returns r || s || recovery id over the EIP-191 hash of msg.
	sign := func(k *secp256k1.PrivateKey, msg []byte) []byte {
		h := keccak([]byte(fmt.Sprintf("\x19Ethereum Signed Message:\n%d%s", len(msg), msg)))
		c := secpecdsa.SignCompact(k, h, false)
		return append(append([]byte{}, c[1:]...), c[0]-27)
	}
	withV := func(sig []byte, v byte) []byte {
		out := append([]byte(nil), sig...)
		out[64] = v
		return out
	}
	n := secp256k1.S256().N

	for id, a := range addresses {
		variant := fmt.Sprintf("address-%d", id)
		sb := g.signBytes(kind, variant)
		expect := a.loose
		if strict {
			expect = a.strict
		}
		g.add(kind, variant, auths, sb, credential(byte(id), sign(key, sb)), expect)
	}

	sb := g.signBytes(kind, "signature-forms")
	valid := sign(key, sb)
	g.add(kind, "high-s-flipped-v", auths, sb, credential(0, withV(negateS(valid, n), valid[64]^1)), parity.ExpectAccept)
	g.add(kind, "high-s-same-v", auths, sb, credential(0, negateS(valid, n)), parity.ExpectReject)
	g.add(kind, "high-s-flipped-v27", auths, sb, credential(0, withV(negateS(valid, n), 27+(valid[64]^1))), parity.ExpectAccept)
	g.add(kind, "r-zero", auths, sb, credential(0, replaceRS(valid, big.NewInt(0), nil)), parity.ExpectReject)
	g.add(kind, "s-zero", auths, sb, credential(0, replaceRS(valid, nil, big.NewInt(0))), parity.ExpectReject)
	g.add(kind, "r-equals-n", auths, sb, credential(0, replaceRS(valid, n, nil)), parity.ExpectReject)
	g.add(kind, "s-equals-n", auths, sb, credential(0, replaceRS(valid, nil, n)), parity.ExpectReject)
	g.add(kind, "r-not-on-curve", auths, sb, credential(0, replaceRS(valid, secp256k1XNotOnCurve(), nil)), parity.ExpectReject)
	for _, v := range []byte{2, 3, 26, 29, 31, 255} {
		g.add(kind, fmt.Sprintf("v-%d", v), auths, sb, credential(0, withV(valid, v)), parity.ExpectReject)
	}
	g.add(kind, "other-key", auths, sb, credential(0, sign(other, sb)), parity.ExpectReject)
	g.add(kind, "zero-signature", auths, sb, credential(0, make([]byte, 65)), parity.ExpectReject)
	sb = g.signBytes(kind, "empty-sign-bytes")[:0]
	g.add(kind, "empty-sign-bytes", auths, sb, credential(0, sign(key, sb)), parity.ExpectAccept)
}

// secp256k1XNotOnCurve returns the smallest r for which no curve point has
// x = r.
func secp256k1XNotOnCurve() *big.Int {
	for i := int64(1); ; i++ {
		var x, y secp256k1.FieldVal
		x.SetByteSlice(fixed32(big.NewInt(i)))
		if !secp256k1.DecompressY(&x, false, &y) {
			return big.NewInt(i)
		}
	}
}
