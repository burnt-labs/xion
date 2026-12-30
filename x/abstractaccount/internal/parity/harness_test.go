package parity

import (
	"crypto/sha256"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/bech32"
)

// refilter rewrites the chain corpus files, dropping positive cases (and
// their derived negatives) that the deployed contract no longer accepts with
// the account state recorded at extraction time.
var refilter = flag.Bool("refilter", false, "drop chain corpus cases the contract no longer accepts and rewrite the files")

const mainnet55 = "6fd7aa76aa9ed8e6f55d16093ee64611ccfb9743ac5a07b71ad4acb342af0ebf"

func testAccount(label string) string {
	sum := sha256.Sum256([]byte("parity-test/" + label))
	addr, err := bech32.ConvertAndEncode("xion", sum[:])
	if err != nil {
		panic(err)
	}
	return addr
}

func secp256k1Case(t *testing.T, id string, signBytes []byte) Case {
	t.Helper()
	key := secp256k1.GenPrivKeyFromSecret([]byte("parity-test-key"))
	auth, err := json.Marshal(map[string]any{"Secp256K1": map[string]any{"pubkey": key.PubKey().Bytes()}})
	require.NoError(t, err)
	sig, err := key.Sign(signBytes)
	require.NoError(t, err)
	return Case{
		ID:             id,
		Network:        "synthetic",
		CodeChecksum:   mainnet55,
		Account:        testAccount("secp256k1"),
		Authenticators: map[string]json.RawMessage{"0": auth},
		ChainID:        "xion-mainnet-1",
		BlockTime:      time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC),
		SignMode:       "SIGN_MODE_DIRECT",
		SignBytes:      signBytes,
		CredBytes:      append([]byte{0}, sig...),
		Expect:         ExpectAccept,
		Kind:           "Secp256K1",
		Source:         "synthetic:harness_test/" + id,
	}
}

func TestHarnessContractVerdictSecp256K1(t *testing.T) {
	signBytes := []byte("sign bytes of a test transaction")
	valid := secp256k1Case(t, "valid", signBytes)

	flipped := valid
	flipped.ID = "flipped-sign-byte"
	flipped.SignBytes = append([]byte{}, signBytes...)
	flipped.SignBytes[0] ^= 0x01
	flipped.Expect = ExpectReject

	short := valid
	short.ID = "short-credential"
	short.CredBytes = valid.CredBytes[:64]
	short.Expect = ExpectReject

	unknownID := valid
	unknownID.ID = "unknown-authenticator-id"
	unknownID.CredBytes = append([]byte{7}, valid.CredBytes[1:]...)
	unknownID.Expect = ExpectReject

	cases := []Case{valid, flipped, short, unknownID}
	h := New(t, cases)

	accept, outOfGas, err := h.ContractVerdict(valid)
	require.NoError(t, err)
	require.True(t, accept)
	require.False(t, outOfGas)

	accept, outOfGas, err = h.ContractVerdict(flipped)
	require.Error(t, err)
	require.False(t, accept)
	require.False(t, outOfGas)

	h.Run(t, cases, nil)

	// the native side sees the same context the contract ran on
	var nativeCalls int
	h.Run(t, cases, func(ctx sdk.Context, c Case) bool {
		nativeCalls++
		require.Equal(t, c.ChainID, ctx.ChainID())
		require.True(t, c.BlockTime.Equal(ctx.BlockTime()))
		return c.Expect == ExpectAccept
	})
	require.Equal(t, len(cases), nativeCalls)
}

func TestHarnessCheckReportsMismatches(t *testing.T) {
	valid := secp256k1Case(t, "valid", []byte("sign bytes"))
	h := New(t, []Case{valid})

	require.Empty(t, h.check([]Case{valid}, nil))

	wrongExpect := valid
	wrongExpect.Expect = ExpectReject
	failures := h.check([]Case{wrongExpect}, nil)
	require.Len(t, failures, 1)
	require.Contains(t, failures[0], "valid (synthetic:harness_test/valid): contract accept=true")

	failures = h.check([]Case{valid}, func(sdk.Context, Case) bool { return false })
	require.Len(t, failures, 1)
	require.Contains(t, failures[0], "native accept=false, contract accept=true")
}

func TestHarnessFilterDropsStalePositives(t *testing.T) {
	valid := secp256k1Case(t, "tx1", []byte("sign bytes"))
	stale := valid
	stale.ID = "tx2"
	stale.SignBytes = []byte("other sign bytes") // the signature no longer verifies
	derived := stale
	derived.ID = "tx2/flip-sign-byte"
	derived.Expect = ExpectReject
	kept, dropped := New(t, []Case{valid, stale, derived}).Filter([]Case{valid, stale, derived})
	require.Equal(t, []string{"tx1"}, []string{kept[0].ID})
	require.Len(t, kept, 1)
	require.Equal(t, map[string]int{"Secp256K1": 1}, dropped)
}

func TestHarnessRejectsCorruptWasm(t *testing.T) {
	valid := secp256k1Case(t, "valid", []byte("sign bytes"))

	src := filepath.Join(PackageDir(), "testdata", "wasm")
	dir := t.TempDir()
	manifest, err := os.ReadFile(filepath.Join(src, "manifest.json"))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "manifest.json"), manifest, 0o600)) //nolint:gosec // test temp dir
	code, err := os.ReadFile(filepath.Join(src, "mainnet-55.wasm"))
	require.NoError(t, err)
	code[len(code)-1] ^= 0xff
	require.NoError(t, os.WriteFile(filepath.Join(dir, "mainnet-55.wasm"), code, 0o600)) //nolint:gosec // test temp dir

	tb := &fatalTB{TB: t}
	func() {
		defer func() {
			if r := recover(); r != nil && r != errFailNow {
				panic(r)
			}
		}()
		newHarness(tb, []Case{valid}, withWasmDir(dir))
	}()
	require.True(t, tb.failed, "a corrupt wasm must fail the harness")
	require.Contains(t, tb.msg.String(), "does not match the manifest value "+mainnet55)
}

func TestHarnessRejectsInconsistentCases(t *testing.T) {
	a := secp256k1Case(t, "a", []byte("one"))
	b := a
	b.ID = "b"
	b.Authenticators = map[string]json.RawMessage{"0": json.RawMessage(`{"Secp256K1":{"pubkey":"AA=="}}`)}
	_, _, _, err := groupCases([]Case{a, b})
	require.ErrorContains(t, err, "shared with a case of different code or authenticators")

	c := a
	c.Expect = "maybe"
	_, _, _, err = groupCases([]Case{c})
	require.ErrorContains(t, err, `expect "maybe"`)

	d := a
	d.Authenticators = map[string]json.RawMessage{"256": json.RawMessage(`{}`)}
	_, _, _, err = groupCases([]Case{d})
	require.ErrorContains(t, err, `authenticator id "256"`)

	e1, e2 := a, a
	e1.JWKAudiences = map[string]string{"aud": "k1"}
	e2.ID = "e2"
	e2.JWKAudiences = map[string]string{"aud": "k2"}
	_, _, _, err = groupCases([]Case{e1, e2})
	require.ErrorContains(t, err, "audience aud is shared")

	f1, f2 := a, a
	f1.DKIMPubKeys = []DKIMPubKey{{Domain: "example.com", Selector: "s1", PubKey: "k1"}}
	f2.ID = "f2"
	f2.DKIMPubKeys = []DKIMPubKey{{Domain: "example.com", Selector: "s1", PubKey: "k2"}}
	_, _, _, err = groupCases([]Case{f1, f2})
	require.ErrorContains(t, err, "dkim key example.com/s1 is shared")

	f2.DKIMPubKeys = f1.DKIMPubKeys
	_, _, keys, err := groupCases([]Case{f1, f2})
	require.NoError(t, err)
	require.Len(t, keys, 1)
}

func TestBaseStates(t *testing.T) {
	var key HexBytes
	require.NoError(t, json.Unmarshal([]byte(`"00ff"`), &key))
	require.Equal(t, HexBytes{0x00, 0xff}, key)
	bz, err := json.Marshal(key)
	require.NoError(t, err)
	require.Equal(t, `"00ff"`, string(bz))
	require.Error(t, json.Unmarshal([]byte(`"0g"`), &key))
	require.Error(t, json.Unmarshal([]byte(`1`), &key))

	dir := t.TempDir()
	states, err := loadBaseStates(dir)
	require.NoError(t, err)
	require.Empty(t, states, "the file is optional")

	write := func(v string) {
		require.NoError(t, os.WriteFile(filepath.Join(dir, "base_state.json"), []byte(v), 0o600)) //nolint:gosec // test temp dir
	}
	write(`[{"sha256":"aa","source":"s","models":[{"key":"6161","value":"Zg=="}]}]`)
	states, err = loadBaseStates(dir)
	require.NoError(t, err)
	require.Equal(t, []byte("aa"), []byte(states["aa"].Models[0].Key))

	write(`[{"sha256":"aa","models":[{"key":"` + fmt.Sprintf("%x", AuthenticatorKey(0)) + `","value":"Zg=="}]}]`)
	_, err = loadBaseStates(dir)
	require.ErrorContains(t, err, "carries an authenticator")

	write(`{`)
	_, err = loadBaseStates(dir)
	require.ErrorContains(t, err, "base_state.json")

	// the committed file covers the codes that are not instantiated alone
	states, err = loadBaseStates(filepath.Join(PackageDir(), "testdata", "wasm"))
	require.NoError(t, err)
	require.Len(t, states, 2)
}

func TestReadCorpus(t *testing.T) {
	valid := secp256k1Case(t, "valid", []byte("sign bytes"))
	var sb strings.Builder
	require.NoError(t, WriteCorpus(&sb, []Case{valid}))
	got, err := ReadCorpus(strings.NewReader(sb.String()+"\n"), "mem")
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Equal(t, valid.SignBytes, got[0].SignBytes)
	require.True(t, valid.BlockTime.Equal(got[0].BlockTime))

	_, err = ReadCorpus(strings.NewReader(sb.String()+sb.String()), "mem")
	require.ErrorContains(t, err, "duplicate case id valid")

	_, err = ReadCorpus(strings.NewReader(`{"id":"x","extra":1}`), "mem")
	require.ErrorContains(t, err, "mem:1")

	_, err = ReadCorpus(strings.NewReader(`{"expect":"accept"}`), "mem")
	require.ErrorContains(t, err, "case has no id")
}

func TestLoadCorpusAppendsPrivateFile(t *testing.T) {
	valid := secp256k1Case(t, "extra-file-case", []byte("sign bytes"))
	path := filepath.Join(t.TempDir(), "extra.jsonl")
	f, err := os.Create(path)
	require.NoError(t, err)
	require.NoError(t, WriteCorpus(f, []Case{valid}))
	require.NoError(t, f.Close())

	t.Setenv(PrivateCorpusEnv, path)
	require.Len(t, LoadCorpus(t, ""), 1)
	require.Len(t, LoadCorpus(t, "Secp256K1"), 1)
	require.Empty(t, LoadCorpus(t, "Ed25519"))
}

// TestSyntheticCorpusAgainstContracts runs the generated corpus against the
// deployed codes: every case's verdict must be the generator's expectation.
func TestSyntheticCorpusAgainstContracts(t *testing.T) {
	t.Setenv(PrivateCorpusEnv, "")
	cases := LoadCorpus(t, "", "synthetic")
	require.NotEmpty(t, cases)
	New(t, cases).Run(t, cases, nil)
}

// TestChainCorpusAgainstContracts runs the cases extracted from mainnet and
// testnet transactions against the deployed codes.
func TestChainCorpusAgainstContracts(t *testing.T) {
	t.Setenv(PrivateCorpusEnv, "")
	for _, name := range []string{"mainnet", "testnet"} {
		t.Run(name, func(t *testing.T) {
			cases := LoadCorpus(t, "", name)
			require.NotEmpty(t, cases)
			h := New(t, cases)
			if *refilter {
				kept, dropped := h.Filter(cases)
				t.Logf("%s: kept %d cases, dropped %v", name, len(kept), dropped)
				path := filepath.Join(CorpusDir(), name+".jsonl")
				f, err := os.Create(path)
				require.NoError(t, err)
				require.NoError(t, WriteCorpus(f, kept))
				require.NoError(t, f.Close())
				cases = kept
			}
			h.Run(t, cases, nil)
		})
	}
}

// TestPrivateCorpusAgainstContracts runs only the file named by
// XION_AA_PRIVATE_CORPUS; it is skipped when the variable is unset.
func TestPrivateCorpusAgainstContracts(t *testing.T) {
	if os.Getenv(PrivateCorpusEnv) == "" {
		t.Skip(PrivateCorpusEnv + " is not set")
	}
	cases := LoadCorpus(t, "")
	require.NotEmpty(t, cases)
	h := New(t, cases)
	for _, c := range cases {
		accept, outOfGas, err := h.ContractVerdict(c)
		t.Logf("%s (%s): contract accept=%t out_of_gas=%t err=%v", c.ID, c.Source, accept, outOfGas, err)
	}
	h.Run(t, cases, nil)
}

func TestCorpusFilesCarryNoPrivateCases(t *testing.T) {
	for _, name := range []string{"synthetic", "mainnet", "testnet"} {
		cases, err := ReadCorpusFile(filepath.Join(CorpusDir(), name+".jsonl"))
		require.NoError(t, err)
		for _, c := range cases {
			require.False(t, strings.HasPrefix(c.Source, "private:"), "%s: case %s", name, c.ID)
		}
	}
}

// FuzzSecp256K1CredentialMutations drives FuzzDifferential with a native side
// that accepts only the exact seed inputs the contract accepted; any mutation
// of the credential that the contract still accepts is reported by the
// contract verdict, not the native side, so this exercises the driver.
func FuzzSecp256K1CredentialMutations(f *testing.F) {
	key := secp256k1.GenPrivKeyFromSecret([]byte("parity-fuzz-key"))
	signBytes := []byte("fuzz sign bytes")
	sig, err := key.Sign(signBytes)
	require.NoError(f, err)
	auth, err := json.Marshal(map[string]any{"Secp256K1": map[string]any{"pubkey": key.PubKey().Bytes()}})
	require.NoError(f, err)
	seed := Case{
		ID: "fuzz-seed", Network: "synthetic", CodeChecksum: mainnet55, Account: testAccount("fuzz"),
		Authenticators: map[string]json.RawMessage{"0": auth}, ChainID: "xion-mainnet-1",
		BlockTime: time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC), SignMode: "SIGN_MODE_DIRECT",
		SignBytes: signBytes, CredBytes: append([]byte{0}, sig...), Expect: ExpectAccept,
		Kind: "Secp256K1", Source: "synthetic:fuzz/seed",
	}
	native := func(_ sdk.Context, c Case) bool {
		return string(c.CredBytes) == string(seed.CredBytes) && string(c.SignBytes) == string(seed.SignBytes)
	}
	mutate := func(c Case, data []byte) Case {
		cred := append([]byte{}, c.CredBytes...)
		for i, b := range data {
			cred[1+i%(len(cred)-1)] ^= b
		}
		c.CredBytes = cred
		return c
	}
	FuzzDifferential(f, []Case{seed}, mutate, native)
}

var errFailNow = fmt.Errorf("FailNow")

// fatalTB records failures instead of ending the test, so a test can assert
// that a helper fails its caller.
type fatalTB struct {
	testing.TB
	failed bool
	msg    strings.Builder
}

func (f *fatalTB) Helper() {}

func (f *fatalTB) Errorf(format string, args ...any) {
	f.failed = true
	fmt.Fprintf(&f.msg, format, args...)
}

func (f *fatalTB) Fatalf(format string, args ...any) {
	f.Errorf(format, args...)
	f.FailNow()
}

func (f *fatalTB) FailNow() {
	f.failed = true
	panic(errFailNow)
}

// withWasmDir reads the wasm files and manifest from dir instead of
// testdata/wasm.
func withWasmDir(dir string) option {
	return func(o *options) { o.wasmDir = dir }
}
