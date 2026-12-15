package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	"github.com/cosmos/cosmos-sdk/types/bech32"
	txtypes "github.com/cosmos/cosmos-sdk/types/tx"
	"github.com/cosmos/cosmos-sdk/types/tx/signing"

	"github.com/burnt-labs/xion/x/abstractaccount/internal/parity"
	aatypes "github.com/burnt-labs/xion/x/abstractaccount/types"
)

const (
	fakeChainID = "xion-mainnet-1"
	mainnet55   = "6fd7aa76aa9ed8e6f55d16093ee64611ccfb9743ac5a07b71ad4acb342af0ebf"
	blockTimeS  = "2026-12-01T00:00:00Z"
	fakeAud     = "fake-audience"
	fakeJWKKey  = `{"kty":"RSA","alg":"RS256","n":"AQAB","e":"AQAB"}`
)

type fakeAccount struct {
	addr     string
	number   uint64
	codeID   string
	broken   bool             // contract info answers 500
	auths    map[uint8][]byte // current state
	historic map[uint8][]byte // state at earlier heights only
	// historicAt overrides historic for one height
	historicAt map[int64]map[uint8][]byte
	// historyStatus and historyBody, when set, answer every historical read
	historyStatus int
	historyBody   string
	key           *secp256k1.PrivKey
}

type fakeTx struct {
	hash   string
	height int64
	code   uint32
	raw    []byte
}

type fakeChain struct {
	t        *testing.T
	accounts map[string]*fakeAccount
	byHeight []fakeTx
	bySender map[string][]fakeTx
}

func addrOf(label string) (string, []byte) {
	sum := sha256.Sum256([]byte("extract-test/" + label))
	a, err := bech32.ConvertAndEncode("xion", sum[:])
	if err != nil {
		panic(err)
	}
	return a, sum[:]
}

func (f *fakeChain) newAccount(label string, number uint64, codeID string) *fakeAccount {
	addr, _ := addrOf(label)
	key := secp256k1.GenPrivKeyFromSecret([]byte("extract-test-key/" + label))
	auth, err := json.Marshal(map[string]any{"Secp256K1": map[string]any{"pubkey": key.PubKey().Bytes()}})
	require.NoError(f.t, err)
	a := &fakeAccount{
		addr: addr, number: number, codeID: codeID, key: key,
		auths: map[uint8][]byte{0: auth}, historic: map[uint8][]byte{},
	}
	f.accounts[addr] = a
	return a
}

// signedTx builds a TxRaw signed by a in SIGN_MODE_DIRECT with authenticator id.
func (f *fakeChain) signedTx(a *fakeAccount, id byte, memo string, mode signing.SignMode, cred func(signBytes []byte) []byte) []byte {
	_, addrBytes := addrOf("")
	if a != nil {
		_, ab, err := bech32.DecodeAndConvert(a.addr)
		require.NoError(f.t, err)
		addrBytes = ab
	}
	nilPub, err := (&aatypes.NilPubKey{AddressBytes: addrBytes}).Marshal()
	require.NoError(f.t, err)
	body := txtypes.TxBody{Memo: memo}
	bodyBz, err := body.Marshal()
	require.NoError(f.t, err)
	authInfo := txtypes.AuthInfo{
		SignerInfos: []*txtypes.SignerInfo{{
			PublicKey: &codectypes.Any{TypeUrl: nilPubKeyTypeURL, Value: nilPub},
			ModeInfo:  &txtypes.ModeInfo{Sum: &txtypes.ModeInfo_Single_{Single: &txtypes.ModeInfo_Single{Mode: mode}}},
		}},
		Fee: &txtypes.Fee{GasLimit: 200000},
	}
	authBz, err := authInfo.Marshal()
	require.NoError(f.t, err)
	var number uint64
	if a != nil {
		number = a.number
	}
	signBytes, err := (&txtypes.SignDoc{BodyBytes: bodyBz, AuthInfoBytes: authBz, ChainId: fakeChainID, AccountNumber: number}).Marshal()
	require.NoError(f.t, err)
	raw, err := (&txtypes.TxRaw{BodyBytes: bodyBz, AuthInfoBytes: authBz, Signatures: [][]byte{append([]byte{id}, cred(signBytes)...)}}).Marshal()
	require.NoError(f.t, err)
	return raw
}

func (f *fakeChain) sign(a *fakeAccount) func([]byte) []byte {
	return func(sb []byte) []byte {
		sig, err := a.key.Sign(sb)
		require.NoError(f.t, err)
		return sig
	}
}

func (f *fakeChain) add(height int64, code uint32, raw []byte, sender string) {
	sum := sha256.Sum256(raw)
	tx := fakeTx{hash: strings.ToUpper(hex.EncodeToString(sum[:])), height: height, code: code, raw: raw}
	if sender != "" {
		f.bySender[sender] = append(f.bySender[sender], tx)
		return
	}
	f.byHeight = append(f.byHeight, tx)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func (f *fakeChain) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	switch {
	case p == "/status":
		writeJSON(w, map[string]any{"result": map[string]any{
			"node_info": map[string]any{"network": fakeChainID},
			"sync_info": map[string]any{"latest_block_height": "100"},
		}})
	case p == "/tx_search":
		q := strings.Trim(r.URL.Query().Get("query"), `"`)
		var txs []fakeTx
		if strings.HasPrefix(q, "message.sender='") {
			txs = f.bySender[strings.TrimSuffix(strings.TrimPrefix(q, "message.sender='"), "'")]
		} else {
			var lo, hi int64
			if _, err := fmt.Sscanf(q, "tx.height>=%d AND tx.height<=%d", &lo, &hi); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			for _, tx := range f.byHeight {
				if tx.height >= lo && tx.height <= hi {
					txs = append(txs, tx)
				}
			}
		}
		out := []map[string]any{}
		for _, tx := range txs {
			out = append(out, map[string]any{
				"hash": tx.hash, "height": fmt.Sprint(tx.height),
				"tx_result": map[string]any{"code": tx.code}, "tx": base64.StdEncoding.EncodeToString(tx.raw),
			})
		}
		writeJSON(w, map[string]any{"result": map[string]any{"txs": out, "total_count": fmt.Sprint(len(out))}})
	case p == "/header":
		writeJSON(w, map[string]any{"result": map[string]any{"header": map[string]any{"time": blockTimeS}}})
	case p == "/cosmos/base/tendermint/v1beta1/node_info":
		writeJSON(w, map[string]any{"default_node_info": map[string]any{"network": fakeChainID}})
	case strings.HasPrefix(p, "/cosmwasm/wasm/v1/code-info/"):
		writeJSON(w, map[string]any{"checksum": strings.ToUpper(mainnet55)})
	case strings.HasPrefix(p, "/cosmos/auth/v1beta1/accounts/"):
		a := f.accounts[strings.TrimPrefix(p, "/cosmos/auth/v1beta1/accounts/")]
		writeJSON(w, map[string]any{"account": map[string]any{"account_number": fmt.Sprint(a.number)}})
	case strings.HasPrefix(p, "/xion/jwk/audience/"):
		if strings.TrimPrefix(p, "/xion/jwk/audience/") != fakeAud {
			http.NotFound(w, r)
			return
		}
		writeJSON(w, map[string]any{"audience": map[string]any{"key": fakeJWKKey}})
	case strings.HasPrefix(p, "/cosmwasm/wasm/v1/contract/"):
		f.contract(w, r, strings.Split(strings.TrimPrefix(r.URL.EscapedPath(), "/cosmwasm/wasm/v1/contract/"), "/"))
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeChain) contract(w http.ResponseWriter, r *http.Request, parts []string) {
	a, ok := f.accounts[parts[0]]
	if !ok {
		http.NotFound(w, r)
		return
	}
	switch {
	case len(parts) == 1:
		if a.broken {
			http.Error(w, `{"code":2,"message":"unable to resolve type URL"}`, http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]any{"contract_info": map[string]any{"code_id": a.codeID}})
	case parts[1] == "raw":
		keyB64, err := url.PathUnescape(parts[2])
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		key, err := base64.StdEncoding.DecodeString(keyB64)
		if err != nil || len(key) == 0 {
			http.Error(w, "bad key", http.StatusBadRequest)
			return
		}
		id := key[len(key)-1]
		value := a.auths[id]
		if h := r.Header.Get("x-cosmos-block-height"); h != "" && value == nil {
			if a.historyStatus != 0 {
				http.Error(w, a.historyBody, a.historyStatus)
				return
			}
			height, err := strconv.ParseInt(h, 10, 64)
			if err != nil {
				http.Error(w, "bad height", http.StatusBadRequest)
				return
			}
			value = a.historic[id]
			if v, ok := a.historicAt[height][id]; ok {
				value = v
			}
		}
		if value == nil {
			writeJSON(w, map[string]any{"data": nil})
			return
		}
		writeJSON(w, map[string]any{"data": base64.StdEncoding.EncodeToString(value)})
	case parts[1] == "state":
		models := []map[string]string{
			{"key": hex.EncodeToString([]byte("contract_info")), "value": base64.StdEncoding.EncodeToString([]byte(`{"contract":"account","version":"0.1.0"}`))},
			{"key": hex.EncodeToString(parity.AuthenticatorKey(0)), "value": base64.StdEncoding.EncodeToString(a.auths[0])},
		}
		next := ""
		if r.URL.Query().Get("pagination.key") == "" {
			models, next = models[:1], "page2"
		} else {
			models = models[1:]
		}
		writeJSON(w, map[string]any{"models": models, "pagination": map[string]any{"next_key": next}})
	default:
		http.NotFound(w, r)
	}
}

func newFakeChain(t *testing.T) (*fakeChain, *httptest.Server) {
	f := &fakeChain{t: t, accounts: map[string]*fakeAccount{}, bySender: map[string][]fakeTx{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return f, srv
}

func TestExtractRoundTripsThroughTheHarness(t *testing.T) {
	f, srv := newFakeChain(t)

	alice := f.newAccount("alice", 7, "55")
	bob := f.newAccount("bob", 8, "55")
	jwtAcct := f.newAccount("jwt", 9, "55")
	jwtAuth, err := json.Marshal(map[string]any{"Jwt": map[string]any{"aud": fakeAud, "sub": "s"}})
	require.NoError(t, err)
	jwtAcct.auths = map[uint8][]byte{0: jwtAuth}
	goneAud := f.newAccount("gone-audience", 10, "55")
	goneAuth, err := json.Marshal(map[string]any{"Jwt": map[string]any{"aud": "deleted", "sub": "s"}})
	require.NoError(t, err)
	goneAud.auths = map[uint8][]byte{0: goneAuth}
	removed := f.newAccount("removed", 11, "55")
	removed.historic[1] = removed.auths[0]
	removed.auths = map[uint8][]byte{0: jwtAuth}
	vanished := f.newAccount("vanished", 12, "55")
	vanished.auths = map[uint8][]byte{}
	broken := f.newAccount("broken", 13, "55")
	broken.broken = true
	otherCode := f.newAccount("other-code", 14, "999")
	badAuth := f.newAccount("bad-authenticator", 15, "55")
	badAuth.auths = map[uint8][]byte{0: []byte(`{"A":{},"B":{}}`)}

	// height-indexed transactions
	f.add(99, 0, f.signedTx(alice, 0, "alice 1", signing.SignMode_SIGN_MODE_DIRECT, f.sign(alice)), "")
	f.add(99, 0, f.signedTx(alice, 0, "alice 2", signing.SignMode_SIGN_MODE_DIRECT, f.sign(alice)), "")
	f.add(98, 0, f.signedTx(alice, 0, "alice over the account cap", signing.SignMode_SIGN_MODE_DIRECT, f.sign(alice)), "")
	f.add(98, 0, f.signedTx(bob, 0, "bob over the kind cap", signing.SignMode_SIGN_MODE_DIRECT, f.sign(bob)), "")
	f.add(97, 5, f.signedTx(alice, 0, "failed", signing.SignMode_SIGN_MODE_DIRECT, f.sign(alice)), "")
	f.add(97, 0, f.signedTx(alice, 0, "amino", signing.SignMode_SIGN_MODE_LEGACY_AMINO_JSON, f.sign(alice)), "")
	f.add(96, 0, []byte{0xff, 0xff}, "")
	f.add(96, 0, f.signedTx(broken, 0, "broken", signing.SignMode_SIGN_MODE_DIRECT, f.sign(broken)), "")
	f.add(95, 0, f.signedTx(otherCode, 0, "other code", signing.SignMode_SIGN_MODE_DIRECT, f.sign(otherCode)), "")
	f.add(95, 0, f.signedTx(vanished, 0, "vanished", signing.SignMode_SIGN_MODE_DIRECT, f.sign(vanished)), "")
	f.add(94, 0, f.signedTx(badAuth, 0, "bad authenticator", signing.SignMode_SIGN_MODE_DIRECT, f.sign(badAuth)), "")
	f.add(94, 0, f.signedTx(goneAud, 0, "deleted audience", signing.SignMode_SIGN_MODE_DIRECT, func([]byte) []byte { return []byte("a.b.c") }), "")
	f.add(93, 0, f.signedTx(jwtAcct, 0, "jwt", signing.SignMode_SIGN_MODE_DIRECT, func([]byte) []byte { return []byte("h.p.s") }), "")
	nonAA, err := (&txtypes.TxRaw{
		BodyBytes:     []byte{},
		AuthInfoBytes: mustMarshal(t, &txtypes.AuthInfo{SignerInfos: []*txtypes.SignerInfo{{PublicKey: &codectypes.Any{TypeUrl: "/cosmos.crypto.secp256k1.PubKey"}}}}),
		Signatures:    [][]byte{{1}},
	}).Marshal()
	require.NoError(t, err)
	f.add(93, 0, nonAA, "")
	// a transaction found by a sender query, signed with an authenticator the
	// account has removed since
	f.add(50, 0, f.signedTx(removed, 1, "removed since", signing.SignMode_SIGN_MODE_DIRECT, f.sign(removed)), removed.addr)

	out := filepath.Join(t.TempDir(), "corpus.jsonl")
	var stderr bytes.Buffer
	cfg := config{
		rpc: srv.URL, api: srv.URL, from: 90, to: 0, perKind: 3, perAccount: 2, window: 5,
		out: out, maxTxsScanned: 1000,
	}
	require.NoError(t, cfg.queries.Set("message.sender='"+removed.addr+"'"))
	require.Equal(t, "message.sender='"+removed.addr+"'", cfg.queries.String())
	require.NoError(t, run(cfg, &bytes.Buffer{}, &stderr))

	report := stderr.String()
	for _, want := range []string{
		"positives per kind: map[Jwt:1 Secp256K1:3]",
		"authenticators read at the transaction height: 1",
		"account cap", "kind cap", "failed tx", "sign mode SIGN_MODE_LEGACY_AMINO_JSON",
		"undecodable tx", "lookup failed", "account code not in manifest", "authenticator no longer stored",
		"unparseable authenticator", "audience no longer stored", "not an abstract account",
	} {
		require.Contains(t, report, want)
	}

	cases, err := parity.ReadCorpusFile(out)
	require.NoError(t, err)
	require.Len(t, cases, 4*4)

	var secp []parity.Case
	for _, c := range cases {
		require.Equal(t, mainnet55, c.CodeChecksum)
		require.Equal(t, fakeChainID, c.ChainID)
		require.Equal(t, "mainnet-1", c.Network)
		require.Equal(t, blockTimeS, c.BlockTime.Format(time.RFC3339))
		if c.Kind == "Jwt" {
			require.Equal(t, map[string]string{fakeAud: fakeJWKKey}, c.JWKAudiences)
			continue
		}
		secp = append(secp, c)
	}
	// the deployed contract accepts the positives and rejects the negatives:
	// the sign bytes were rebuilt correctly
	h := parity.New(t, secp)
	h.Run(t, secp, nil)
	kept, dropped := h.Filter(secp)
	require.Len(t, kept, len(secp))
	require.Empty(t, dropped)
}

func TestExtractBaseState(t *testing.T) {
	f, srv := newFakeChain(t)
	a := f.newAccount("base", 1, "55")

	var stdout bytes.Buffer
	require.NoError(t, run(config{api: srv.URL, baseState: a.addr}, &stdout, &bytes.Buffer{}))

	var entry baseStateEntry
	require.NoError(t, json.Unmarshal(stdout.Bytes(), &entry))
	require.Equal(t, mainnet55, entry.SHA256)
	require.Contains(t, entry.Source, a.addr)
	require.Len(t, entry.Models, 1, "authenticators are left out")
	require.Equal(t, "contract_info", string(entry.Models[0].Key))
}

func TestExtractArguments(t *testing.T) {
	_, srv := newFakeChain(t)
	require.ErrorContains(t, run(config{}, os.Stdout, os.Stderr), "-api is required")
	require.ErrorContains(t, run(config{api: srv.URL}, os.Stdout, os.Stderr), "-rpc is required")
	require.ErrorContains(t, run(config{api: srv.URL, rpc: srv.URL}, os.Stdout, os.Stderr), "-window 0 must be at least 1")
	require.ErrorContains(t, run(config{api: srv.URL, rpc: srv.URL, window: -5}, os.Stdout, os.Stderr), "-window -5 must be at least 1")
	require.ErrorContains(t, run(config{api: srv.URL, rpc: srv.URL, from: 200, window: 5}, os.Stdout, os.Stderr), "-from 200 must be in [1, 100]")
	require.ErrorContains(t, run(config{api: srv.URL, baseState: "xion1missing"}, os.Stdout, os.Stderr), "not found")
}

func TestUnusedID(t *testing.T) {
	require.Equal(t, uint8(255), unusedID(map[uint8]json.RawMessage{0: nil}))
	all := map[uint8]json.RawMessage{}
	for i := 0; i < 256; i++ {
		all[uint8(i)] = nil
	}
	require.Equal(t, uint8(0), unusedID(all))
	delete(all, 3)
	require.Equal(t, uint8(3), unusedID(all))
}

func TestGetJSONRetriesServerErrors(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		switch {
		case r.URL.Path == "/flaky" && calls == 1:
			http.Error(w, "busy", http.StatusServiceUnavailable)
		case r.URL.Path == "/flaky" && r.URL.Query().Get("cb") == "7" && r.Header.Get("x-cosmos-block-height") == "7":
			writeJSON(w, map[string]int{"n": 1})
		default:
			http.Error(w, "bad", http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	c := newClient(time.Millisecond)
	var out map[string]int
	require.NoError(t, c.getJSONAt(srv.URL+"/flaky", 7, &out))
	require.Equal(t, 1, out["n"])
	require.ErrorContains(t, c.getJSON(srv.URL+"/bad", &out), "400")
}

func mustMarshal(t *testing.T, m interface{ Marshal() ([]byte, error) }) []byte {
	t.Helper()
	bz, err := m.Marshal()
	require.NoError(t, err)
	return bz
}

func TestHistoricalAuthenticatorReads(t *testing.T) {
	f, srv := newFakeChain(t)
	rotated := f.newAccount("rotated", 21, "55")
	first, second := []byte(`{"Secp256K1":{"pubkey":"Zmlyc3Q="}}`), []byte(`{"Secp256K1":{"pubkey":"c2Vjb25k"}}`)
	rotated.historicAt = map[int64]map[uint8][]byte{49: {1: first}, 59: {1: second}}
	pruned := f.newAccount("pruned", 22, "55")
	pruned.historyStatus = http.StatusInternalServerError
	pruned.historyBody = `{"code":2,"message":"codespace sdk code 38: not found: failed to load state at height 49; no commit info found"}`
	failing := f.newAccount("failing", 23, "55")
	failing.historyStatus = http.StatusBadRequest
	failing.historyBody = `{"code":3,"message":"invalid request"}`

	x, err := newExtractor(newClient(0), config{rpc: srv.URL, api: srv.URL, from: 1, window: 5}, &bytes.Buffer{})
	require.NoError(t, err)
	authAt := func(a *fakeAccount, height int64) (json.RawMessage, error) {
		acct, err := x.account(a.addr)
		require.NoError(t, err)
		require.NotNil(t, acct)
		return x.authenticator(a.addr, acct, 1, height)
	}

	got, err := authAt(rotated, 49)
	require.NoError(t, err)
	require.JSONEq(t, string(first), string(got))
	got, err = authAt(rotated, 49)
	require.NoError(t, err)
	require.JSONEq(t, string(first), string(got))
	_, err = authAt(rotated, 59)
	require.ErrorIs(t, err, errAuthenticatorChanged)
	require.Equal(t, 1, x.historical)

	got, err = authAt(pruned, 49)
	require.NoError(t, err)
	require.Nil(t, got)

	_, err = authAt(failing, 49)
	require.ErrorContains(t, err, "400")
	require.NotErrorIs(t, err, errStatePruned)
}
