// Package parity runs the account contract code deployed on XION networks,
// byte for byte, against a corpus of before_tx cases, so that a native
// verifier can be compared with the contract verdict for the same input.
//
// The harness stores the deployed wasm (testdata/wasm, sha256-checked against
// manifest.json) in a test app, imports one contract per case account with
// the case's authenticator state, and calls the contract's before_tx sudo
// entry point exactly as the ante handler does.
package parity

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	wasmkeeper "github.com/CosmWasm/wasmd/x/wasm/keeper"
	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"
	"github.com/stretchr/testify/require"

	"cosmossdk.io/collections"

	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"

	xionapp "github.com/burnt-labs/xion/app"
	aatypes "github.com/burnt-labs/xion/x/abstractaccount/types"
	dkimtypes "github.com/burnt-labs/xion/x/dkim/types"
	jwktypes "github.com/burnt-labs/xion/x/jwk/types"
)

// BeforeTxGasLimit is the gas limit of one before_tx call; it equals the
// mainnet max_gas_before parameter.
const BeforeTxGasLimit = 5_000_000

// authenticatorsNamespace is the cw-storage-plus namespace of the account
// contract's AUTHENTICATORS map, with its two-byte length prefix.
var authenticatorsNamespace = append([]byte{0x00, 0x0e}, []byte("authenticators")...)

// AuthenticatorKey returns the raw contract-store key of authenticator id.
func AuthenticatorKey(id uint8) []byte {
	key := make([]byte, 0, len(authenticatorsNamespace)+1)
	key = append(key, authenticatorsNamespace...)
	return append(key, id)
}

// IsAuthenticatorKey reports whether key is an entry of the AUTHENTICATORS map.
func IsAuthenticatorKey(key []byte) bool {
	return len(key) == len(authenticatorsNamespace)+1 && strings.HasPrefix(string(key), string(authenticatorsNamespace))
}

// HexBytes is a byte slice that encodes as lowercase hex in JSON.
type HexBytes []byte

// MarshalJSON implements json.Marshaler.
func (b HexBytes) MarshalJSON() ([]byte, error) {
	return json.Marshal(hex.EncodeToString(b))
}

// UnmarshalJSON implements json.Unmarshaler.
func (b *HexBytes) UnmarshalJSON(data []byte) error {
	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		return err
	}
	bz, err := hex.DecodeString(s)
	if err != nil {
		return err
	}
	*b = bz
	return nil
}

// RawModel is one contract-store entry.
type RawModel struct {
	Key   HexBytes `json:"key"`
	Value []byte   `json:"value"`
}

// BaseState is the contract-level state (everything but the authenticators)
// of a live instance of a code that cannot be instantiated on its own in the
// harness, because its instantiation depends on other contracts.
type BaseState struct {
	SHA256 string     `json:"sha256"`
	Source string     `json:"source"`
	Models []RawModel `json:"models"`
}

// loadBaseStates reads base_state.json from dir, keyed by code checksum. The
// file is optional.
func loadBaseStates(dir string) (map[string]BaseState, error) {
	bz, err := os.ReadFile(filepath.Join(dir, "base_state.json"))
	if errors.Is(err, os.ErrNotExist) {
		return map[string]BaseState{}, nil
	}
	if err != nil {
		return nil, err
	}
	var entries []BaseState
	if err := json.Unmarshal(bz, &entries); err != nil {
		return nil, fmt.Errorf("base_state.json: %w", err)
	}
	out := make(map[string]BaseState, len(entries))
	for _, e := range entries {
		for _, m := range e.Models {
			if IsAuthenticatorKey(m.Key) {
				return nil, fmt.Errorf("base_state.json: %s carries an authenticator", e.SHA256)
			}
		}
		out[e.SHA256] = e
	}
	return out, nil
}

// ManifestEntry describes one deployed code under testdata/wasm.
type ManifestEntry struct {
	File    string `json:"file"`
	Network string `json:"network"`
	CodeID  uint64 `json:"code_id"`
	SHA256  string `json:"sha256"`
}

// PackageDir returns the directory of this package's sources, so that the
// testdata is found from tests and from the generator commands alike.
func PackageDir() string {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		panic("parity: cannot locate package directory")
	}
	return filepath.Dir(file)
}

// LoadManifest reads manifest.json from dir.
func LoadManifest(dir string) ([]ManifestEntry, error) {
	bz, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return nil, err
	}
	var entries []ManifestEntry
	if err := json.Unmarshal(bz, &entries); err != nil {
		return nil, fmt.Errorf("manifest.json: %w", err)
	}
	return entries, nil
}

// loadCode returns the wasm whose manifest sha256 is checksum, after checking
// that the file's sha256 is the manifest value.
func loadCode(dir string, manifest []ManifestEntry, checksum string) ([]byte, error) {
	for _, e := range manifest {
		if e.SHA256 != checksum {
			continue
		}
		bz, err := os.ReadFile(filepath.Join(dir, e.File))
		if err != nil {
			return nil, err
		}
		sum := sha256.Sum256(bz)
		if got := hex.EncodeToString(sum[:]); got != e.SHA256 {
			return nil, fmt.Errorf("%s: sha256 %s does not match the manifest value %s", e.File, got, e.SHA256)
		}
		return bz, nil
	}
	return nil, fmt.Errorf("code checksum %s is not in the manifest", checksum)
}

// Harness holds a test app with the deployed account codes and the case
// accounts imported.
type Harness struct {
	App *xionapp.WasmApp
	Ctx sdk.Context
}

type options struct {
	wasmDir string
}

type option func(*options)

// New stores every wasm referenced by the cases (from testdata/wasm,
// sha256-checked against manifest.json), imports one contract per case at
// Case.Account with the case's authenticator state through
// wasmkeeper.InitGenesis, makes each an AbstractAccount in x/auth, and stores
// the x/jwk audiences and x/dkim records. Cases sharing an Account must share
// Authenticators and CodeChecksum.
func New(t testing.TB, cases []Case) *Harness {
	t.Helper()
	return newHarness(t, cases)
}

func newHarness(t testing.TB, cases []Case, opts ...option) *Harness {
	t.Helper()

	o := options{wasmDir: filepath.Join(PackageDir(), "testdata", "wasm")}
	for _, opt := range opts {
		opt(&o)
	}
	manifest, err := LoadManifest(o.wasmDir)
	require.NoError(t, err)
	baseStates, err := loadBaseStates(o.wasmDir)
	require.NoError(t, err)

	accounts, audiences, dkimKeys, err := groupCases(cases)
	require.NoError(t, err)

	require.NoError(t, useXionPrefixes())
	app := xionapp.Setup(t)
	ctx := app.NewContext(false).
		WithBlockHeight(app.LastBlockHeight() + 1).
		WithBlockTime(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	contractKeeper := wasmkeeper.NewDefaultPermissionKeeper(&app.WasmKeeper)

	creatorKey := secp256k1.GenPrivKeyFromSecret([]byte("parity-harness-creator"))
	creator := sdk.AccAddress(creatorKey.PubKey().Address())

	// store each referenced code once and capture the contract-level state
	// (cw2 contract_info) a real instantiation of that code writes, or take
	// it from base_state.json for codes that cannot be instantiated alone
	codeIDs := map[string]uint64{}
	baseState := map[string][]wasmtypes.Model{}
	for _, checksum := range sortedChecksums(accounts) {
		code, err := loadCode(o.wasmDir, manifest, checksum)
		require.NoError(t, err)

		codeID, stored, err := contractKeeper.Create(ctx, creator, code, nil)
		require.NoError(t, err)
		require.Equal(t, checksum, hex.EncodeToString(stored), "stored checksum")
		codeIDs[checksum] = codeID

		if bs, ok := baseStates[checksum]; ok {
			for _, m := range bs.Models {
				baseState[checksum] = append(baseState[checksum], wasmtypes.Model{Key: []byte(m.Key), Value: m.Value})
			}
			continue
		}
		models, err := instantiationState(ctx, app, contractKeeper, creator, codeID, stored)
		require.NoError(t, err, "instantiate code %s", checksum)
		baseState[checksum] = models
	}

	genesis := wasmtypes.GenesisState{Params: app.WasmKeeper.GetParams(ctx)}
	for _, addr := range sortedAccounts(accounts) {
		a := accounts[addr]
		models := append([]wasmtypes.Model{}, baseState[a.checksum]...)
		for _, id := range sortedIDs(a.authenticators) {
			models = append(models, wasmtypes.Model{
				Key:   AuthenticatorKey(id),
				Value: a.authenticators[id],
			})
		}
		codeID := codeIDs[a.checksum]
		genesis.Contracts = append(genesis.Contracts, wasmtypes.Contract{
			ContractAddress: addr,
			ContractInfo: wasmtypes.ContractInfo{
				CodeID:  codeID,
				Creator: creator.String(),
				Admin:   addr,
				Label:   "parity",
			},
			ContractState: models,
			ContractCodeHistory: []wasmtypes.ContractCodeHistoryEntry{{
				Operation: wasmtypes.ContractCodeHistoryOperationTypeInit,
				CodeID:    codeID,
				Updated:   &wasmtypes.AbsoluteTxPosition{BlockHeight: 1},
				Msg:       wasmtypes.RawContractMessage(`{}`),
			}},
		})
	}
	_, err = wasmkeeper.InitGenesis(ctx, &app.WasmKeeper, genesis)
	require.NoError(t, err, "import contracts")

	for _, addr := range sortedAccounts(accounts) {
		accAddr, err := sdk.AccAddressFromBech32(addr)
		require.NoError(t, err)
		if existing := app.AccountKeeper.GetAccount(ctx, accAddr); existing != nil {
			app.AccountKeeper.RemoveAccount(ctx, existing)
		}
		app.AccountKeeper.SetAccount(ctx, app.AccountKeeper.NewAccount(ctx, aatypes.NewAbstractAccount(addr, 0, 0)))
	}

	for _, aud := range sortedKeys(audiences) {
		app.JwkKeeper.SetAudience(ctx, jwktypes.Audience{Aud: aud, Key: audiences[aud], Admin: creator.String()})
	}

	for _, k := range sortedDKIMKeys(dkimKeys) {
		hash, err := dkimtypes.ComputePoseidonHash(k.PubKey)
		require.NoError(t, err, "dkim key %s/%s", k.Domain, k.Selector)
		require.NoError(t, app.DkimKeeper.DkimPubKeys.Set(ctx, collections.Join(k.Domain, k.Selector), dkimtypes.DkimPubKey{
			Domain:       k.Domain,
			Selector:     k.Selector,
			PubKey:       k.PubKey,
			PoseidonHash: hash.Bytes(),
		}))
	}

	return &Harness{App: app, Ctx: ctx}
}

// useXionPrefixes sets the chain's bech32 prefixes on the SDK config, as
// xiond does at start: contracts validate addresses (for example the ADR-036
// signer) against them.
func useXionPrefixes() (err error) {
	cfg := sdk.GetConfig()
	if cfg.GetBech32AccountAddrPrefix() == xionapp.Bech32PrefixAccAddr {
		return nil
	}
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("set the %s bech32 prefixes: %v", xionapp.Bech32PrefixAccAddr, r)
		}
	}()
	cfg.SetBech32PrefixForAccount(xionapp.Bech32PrefixAccAddr, xionapp.Bech32PrefixAccPub)
	cfg.SetBech32PrefixForValidator(xionapp.Bech32PrefixValAddr, xionapp.Bech32PrefixValPub)
	cfg.SetBech32PrefixForConsensusNode(xionapp.Bech32PrefixConsAddr, xionapp.Bech32PrefixConsPub)
	return nil
}

// instantiationState instantiates codeID once on a discarded context with a
// Secp256K1 authenticator and returns every contract-store entry it wrote
// except the authenticators themselves.
func instantiationState(
	ctx sdk.Context, app *xionapp.WasmApp, contractKeeper wasmtypes.ContractOpsKeeper,
	creator sdk.AccAddress, codeID uint64, checksum []byte,
) ([]wasmtypes.Model, error) {
	scratch, _ := ctx.CacheContext()
	salt := []byte("parity")
	addr := wasmkeeper.BuildContractAddressPredictable(checksum, creator, salt, nil)

	key := secp256k1.GenPrivKeyFromSecret([]byte("parity-harness-instantiate"))
	sig, err := key.Sign([]byte(addr.String()))
	if err != nil {
		return nil, err
	}
	msg, err := json.Marshal(map[string]any{
		"authenticator": map[string]any{
			"Secp256K1": map[string]any{
				"id":        0,
				"pubkey":    key.PubKey().Bytes(),
				"signature": sig,
			},
		},
	})
	if err != nil {
		return nil, err
	}
	got, _, err := contractKeeper.Instantiate2(scratch, codeID, creator, creator, msg, "parity", nil, salt, false)
	if err != nil {
		return nil, err
	}
	if !got.Equals(addr) {
		return nil, fmt.Errorf("instantiated at %s, expected %s", got, addr)
	}

	var models []wasmtypes.Model
	app.WasmKeeper.IterateContractState(scratch, got, func(key, value []byte) bool {
		if !IsAuthenticatorKey(key) {
			models = append(models, wasmtypes.Model{Key: append([]byte{}, key...), Value: append([]byte{}, value...)})
		}
		return false
	})
	if len(models) == 0 {
		return nil, errors.New("instantiation wrote no contract-level state")
	}
	return models, nil
}

// CaseContext returns the cache context ContractVerdict uses, for the native
// side: Ctx's state, the case's chain id and block time, and a fresh gas
// meter with BeforeTxGasLimit.
func (h *Harness) CaseContext(c Case) sdk.Context {
	ctx, _ := h.Ctx.CacheContext()
	return ctx.
		WithChainID(c.ChainID).
		WithBlockTime(c.BlockTime).
		WithGasMeter(storetypes.NewGasMeter(BeforeTxGasLimit)).
		WithEventManager(sdk.NewEventManager())
}

// BeforeTxMsg is the sudo message the ante handler sends for c, with
// simulate false and no messages.
func BeforeTxMsg(c Case) ([]byte, error) {
	return json.Marshal(&aatypes.AccountSudoMsg{
		BeforeTx: &aatypes.BeforeTx{
			Msgs:      []*aatypes.Any{},
			TxBytes:   c.SignBytes,
			CredBytes: c.CredBytes,
			Simulate:  false,
		},
	})
}

// ContractVerdict runs sudo {"before_tx":{"msgs":[],"tx_bytes":..,"cred_bytes":..,"simulate":false}}
// on a cache context with Ctx's chain id, Case.BlockTime and a 5,000,000 gas limit.
// accept == (err == nil). outOfGas reports an out-of-gas error separately.
func (h *Harness) ContractVerdict(c Case) (accept bool, outOfGas bool, err error) {
	addr, err := sdk.AccAddressFromBech32(c.Account)
	if err != nil {
		return false, false, err
	}
	msg, err := BeforeTxMsg(c)
	if err != nil {
		return false, false, err
	}
	ctx := h.CaseContext(c)

	defer func() {
		if r := recover(); r != nil {
			if _, ok := r.(storetypes.ErrorOutOfGas); ok {
				accept, outOfGas, err = false, true, fmt.Errorf("out of gas: %v", r)
				return
			}
			panic(r)
		}
	}()

	_, err = wasmkeeper.NewDefaultPermissionKeeper(&h.App.WasmKeeper).Sudo(ctx, addr, msg)
	if err != nil {
		return false, isOutOfGas(err), err
	}
	return true, false, nil
}

func isOutOfGas(err error) bool {
	return errors.Is(err, sdkerrors.ErrOutOfGas) ||
		strings.Contains(strings.ToLower(err.Error()), "out of gas")
}

// Run asserts, per case: contract verdict == c.Expect, then native verdict ==
// contract verdict. A nil native checks the contract verdict only. Failures
// list case IDs and Sources.
func (h *Harness) Run(t *testing.T, cases []Case, native NativeFunc) {
	t.Helper()
	if failures := h.check(cases, native); len(failures) > 0 {
		t.Errorf("%d of %d cases failed:\n%s", len(failures), len(cases), strings.Join(failures, "\n"))
	}
}

func (h *Harness) check(cases []Case, native NativeFunc) []string {
	var failures []string
	for _, c := range cases {
		accept, outOfGas, err := h.ContractVerdict(c)
		want := c.Expect == ExpectAccept
		if outOfGas || accept != want {
			failures = append(failures, fmt.Sprintf("%s (%s): contract accept=%t out_of_gas=%t, expect %s: %v",
				c.ID, c.Source, accept, outOfGas, c.Expect, err))
			continue
		}
		if native == nil {
			continue
		}
		if got := native(h.CaseContext(c), c); got != accept {
			failures = append(failures, fmt.Sprintf("%s (%s): native accept=%t, contract accept=%t",
				c.ID, c.Source, got, accept))
		}
	}
	return failures
}

// Filter drops every positive case the contract rejects, together with the
// cases derived from it (IDs "<positive id>/..."), and counts the dropped
// positives per kind. It is used on cases extracted from chain, where the
// account's authenticator or an audience key may have changed since the
// transaction.
func (h *Harness) Filter(cases []Case) (kept []Case, dropped map[string]int) {
	dropped = map[string]int{}
	stale := map[string]struct{}{}
	for _, c := range cases {
		if c.Expect != ExpectAccept {
			continue
		}
		if accept, _, _ := h.ContractVerdict(c); !accept {
			stale[c.ID] = struct{}{}
			dropped[c.Kind]++
		}
	}
	for _, c := range cases {
		root, _, _ := strings.Cut(c.ID, "/")
		if _, ok := stale[root]; ok {
			continue
		}
		kept = append(kept, c)
	}
	return kept, dropped
}

type accountState struct {
	checksum       string
	authenticators map[uint8][]byte
}

// groupCases collects one contract per account, the x/jwk audiences and the
// x/dkim records, and rejects cases that disagree about an account's code or
// state, an audience's key or a DKIM record.
func groupCases(cases []Case) (map[string]*accountState, map[string]string, map[[2]string]DKIMPubKey, error) {
	accounts := map[string]*accountState{}
	audiences := map[string]string{}
	dkimKeys := map[[2]string]DKIMPubKey{}
	for _, c := range cases {
		if c.Expect != ExpectAccept && c.Expect != ExpectReject {
			return nil, nil, nil, fmt.Errorf("case %s: expect %q is neither %q nor %q", c.ID, c.Expect, ExpectAccept, ExpectReject)
		}
		auths := map[uint8][]byte{}
		for id, raw := range c.Authenticators {
			n, err := strconv.ParseUint(id, 10, 8)
			if err != nil {
				return nil, nil, nil, fmt.Errorf("case %s: authenticator id %q: %w", c.ID, id, err)
			}
			auths[uint8(n)] = []byte(raw)
		}
		if a, ok := accounts[c.Account]; ok {
			if a.checksum != c.CodeChecksum || !sameAuthenticators(a.authenticators, auths) {
				return nil, nil, nil, fmt.Errorf("case %s: account %s is shared with a case of different code or authenticators", c.ID, c.Account)
			}
		} else {
			accounts[c.Account] = &accountState{checksum: c.CodeChecksum, authenticators: auths}
		}
		for aud, key := range c.JWKAudiences {
			if prev, ok := audiences[aud]; ok && prev != key {
				return nil, nil, nil, fmt.Errorf("case %s: audience %s is shared with a case of a different key", c.ID, aud)
			}
			audiences[aud] = key
		}
		for _, k := range c.DKIMPubKeys {
			id := [2]string{k.Domain, k.Selector}
			if prev, ok := dkimKeys[id]; ok && prev != k {
				return nil, nil, nil, fmt.Errorf("case %s: dkim key %s/%s is shared with a case of a different key", c.ID, k.Domain, k.Selector)
			}
			dkimKeys[id] = k
		}
	}
	return accounts, audiences, dkimKeys, nil
}

func sortedDKIMKeys(m map[[2]string]DKIMPubKey) []DKIMPubKey {
	out := make([]DKIMPubKey, 0, len(m))
	for _, k := range m {
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Domain != out[j].Domain {
			return out[i].Domain < out[j].Domain
		}
		return out[i].Selector < out[j].Selector
	})
	return out
}

func sameAuthenticators(a, b map[uint8][]byte) bool {
	if len(a) != len(b) {
		return false
	}
	for id, v := range a {
		if string(b[id]) != string(v) {
			return false
		}
	}
	return true
}

func sortedChecksums(accounts map[string]*accountState) []string {
	set := map[string]struct{}{}
	for _, a := range accounts {
		set[a.checksum] = struct{}{}
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func sortedAccounts(accounts map[string]*accountState) []string {
	out := make([]string, 0, len(accounts))
	for k := range accounts {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func sortedIDs(m map[uint8][]byte) []uint8 {
	out := make([]uint8, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func sortedKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
