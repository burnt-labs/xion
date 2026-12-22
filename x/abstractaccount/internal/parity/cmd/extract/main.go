// Command extract builds a parity corpus from smart-account transactions
// included on a live network, and captures the contract-level state of a
// deployed account code.
//
// Corpus mode scans the chain's transaction index backward from -to down to
// -from and keeps successful single-signer transactions whose signer is an
// abstract account (public key type /abstractaccount.v1.NilPubKey) signed in
// SIGN_MODE_DIRECT. For each it rebuilds the sign bytes from the raw
// transaction, reads the authenticator the credential names, and writes one
// positive case plus three derived negatives:
//
//	extract -rpc https://rpc.xion-mainnet-1.burnt.com -api https://api.xion-mainnet-1.burnt.com \
//	    -from <h1> -to <h2> -per-kind 50 -out testdata/corpus/mainnet.jsonl
//
// Base-state mode prints the contract-store entries of one live contract,
// without its authenticators, for codes that cannot be instantiated on their
// own in the harness:
//
//	extract -api https://api.xion-testnet-2.burnt.com -base-state <contract address>
package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/cosmos/cosmos-sdk/types/bech32"
	txtypes "github.com/cosmos/cosmos-sdk/types/tx"
	"github.com/cosmos/cosmos-sdk/types/tx/signing"

	"github.com/burnt-labs/xion/x/abstractaccount/internal/parity"
	aatypes "github.com/burnt-labs/xion/x/abstractaccount/types"
)

const nilPubKeyTypeURL = "/abstractaccount.v1.NilPubKey"

type config struct {
	rpc, api      string
	from, to      int64
	perKind       int
	perAccount    int
	window        int64
	out           string
	queries       multiFlag
	baseState     string
	network       string
	requestDelay  time.Duration
	maxTxsScanned int
}

type multiFlag []string

func (m *multiFlag) String() string     { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }

func main() {
	var cfg config
	flag.StringVar(&cfg.rpc, "rpc", "", "CometBFT RPC endpoint")
	flag.StringVar(&cfg.api, "api", "", "REST (LCD) endpoint")
	flag.Int64Var(&cfg.from, "from", 0, "lowest block height to scan")
	flag.Int64Var(&cfg.to, "to", 0, "highest block height to scan (0: the chain tip)")
	flag.IntVar(&cfg.perKind, "per-kind", 50, "positive cases to keep per authenticator kind")
	flag.IntVar(&cfg.perAccount, "per-account", 2, "positive cases to keep per account")
	flag.Int64Var(&cfg.window, "window", 2000, "blocks per transaction-index query")
	flag.StringVar(&cfg.out, "out", "", "output JSONL file (default stdout)")
	flag.Var(&cfg.queries, "query", "extra transaction-index query to page through before the height scan (repeatable), e.g. \"message.sender='xion1...'\"")
	flag.StringVar(&cfg.baseState, "base-state", "", "print the base state of this contract and exit")
	flag.StringVar(&cfg.network, "network", "", "network label of the cases (default: derived from the chain id, e.g. mainnet-1)")
	flag.DurationVar(&cfg.requestDelay, "delay", 0, "pause between requests")
	flag.IntVar(&cfg.maxTxsScanned, "max-txs", 200000, "stop after scanning this many transactions")
	flag.Parse()

	if err := run(cfg, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "extract:", err)
		os.Exit(1)
	}
}

func run(cfg config, stdout, stderr io.Writer) error {
	if cfg.api == "" {
		return errors.New("-api is required")
	}
	c := newClient(cfg.requestDelay)
	if cfg.baseState != "" {
		return printBaseState(c, cfg.api, cfg.baseState, stdout)
	}
	if cfg.rpc == "" {
		return errors.New("-rpc is required")
	}
	if cfg.window < 1 {
		return fmt.Errorf("-window %d must be at least 1", cfg.window)
	}
	x, err := newExtractor(c, cfg, stderr)
	if err != nil {
		return err
	}
	if err := x.scan(); err != nil {
		return err
	}
	cases := x.cases()

	w := stdout
	if cfg.out != "" {
		f, err := os.Create(cfg.out)
		if err != nil {
			return err
		}
		defer f.Close()
		w = f
	}
	if err := parity.WriteCorpus(w, cases); err != nil {
		return err
	}
	x.report(stderr)
	return nil
}

// ---------------------------------------------------------------- HTTP

type client struct {
	http  *http.Client
	delay time.Duration
}

func newClient(delay time.Duration) *client {
	// The public endpoints are reached over IPv4: some hosts have no working
	// IPv6 route.
	dialer := &net.Dialer{Timeout: 30 * time.Second}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
			return dialer.DialContext(ctx, "tcp4", addr)
		},
		MaxIdleConnsPerHost: 4,
	}
	return &client{http: &http.Client{Transport: transport, Timeout: 120 * time.Second}, delay: delay}
}

func (c *client) getJSON(u string, out any) error {
	return c.getJSONAt(u, 0, out)
}

// getJSONAt reads u from the state at height (0: latest), through the
// x-cosmos-block-height header of the REST gateway. A height query parameter
// keeps an edge cache from answering with the latest state.
func (c *client) getJSONAt(u string, height int64, out any) error {
	if height > 0 {
		sep := "?"
		if strings.Contains(u, "?") {
			sep = "&"
		}
		u += sep + "cb=" + strconv.FormatInt(height, 10)
	}
	var lastErr error
	for attempt := 0; attempt < 4; attempt++ {
		if attempt > 0 {
			time.Sleep(time.Duration(attempt) * 2 * time.Second)
		}
		if c.delay > 0 {
			time.Sleep(c.delay)
		}
		req, err := http.NewRequest(http.MethodGet, u, nil)
		if err != nil {
			return err
		}
		if height > 0 {
			req.Header.Set("x-cosmos-block-height", strconv.FormatInt(height, 10))
		}
		resp, err := c.http.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			lastErr = err
			continue
		}
		if resp.StatusCode == http.StatusNotFound {
			return errNotFound
		}
		if resp.StatusCode != http.StatusOK {
			lastErr = fmt.Errorf("GET %s: %s: %.200s", u, resp.Status, body)
			if height > 0 && prunedState(body) {
				return fmt.Errorf("%w: %w", errStatePruned, lastErr)
			}
			if resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests {
				continue
			}
			return lastErr
		}
		return json.Unmarshal(body, out)
	}
	return lastErr
}

var errNotFound = errors.New("not found")

// errStatePruned is returned for a historical read the node no longer holds
// state for.
var errStatePruned = errors.New("state pruned at that height")

// errAuthenticatorChanged is returned when an authenticator read at one
// height differs from the value already used for the same account and id.
var errAuthenticatorChanged = errors.New("authenticator differs between transactions")

// prunedState reports whether a REST error body says the requested height's
// state is no longer stored.
func prunedState(body []byte) bool {
	return bytes.Contains(body, []byte("failed to load state at height")) ||
		bytes.Contains(body, []byte("version does not exist"))
}

// ---------------------------------------------------------------- base state

type baseStateEntry struct {
	SHA256 string            `json:"sha256"`
	Source string            `json:"source"`
	Models []parity.RawModel `json:"models"`
}

func printBaseState(c *client, api, contract string, w io.Writer) error {
	var info struct {
		ContractInfo struct {
			CodeID string `json:"code_id"`
		} `json:"contract_info"`
	}
	if err := c.getJSON(api+"/cosmwasm/wasm/v1/contract/"+contract, &info); err != nil {
		return err
	}
	var codeInfo struct {
		Checksum string `json:"checksum"`
	}
	if err := c.getJSON(api+"/cosmwasm/wasm/v1/code-info/"+info.ContractInfo.CodeID, &codeInfo); err != nil {
		return err
	}
	var node struct {
		DefaultNodeInfo struct {
			Network string `json:"network"`
		} `json:"default_node_info"`
	}
	if err := c.getJSON(api+"/cosmos/base/tendermint/v1beta1/node_info", &node); err != nil {
		return err
	}

	entry := baseStateEntry{
		SHA256: strings.ToLower(codeInfo.Checksum),
		Source: fmt.Sprintf("%s contract %s (code %s)", node.DefaultNodeInfo.Network, contract, info.ContractInfo.CodeID),
	}
	next := ""
	for {
		u := api + "/cosmwasm/wasm/v1/contract/" + contract + "/state?pagination.limit=100"
		if next != "" {
			u += "&pagination.key=" + url.QueryEscape(next)
		}
		var page struct {
			Models []struct {
				Key   string `json:"key"`
				Value string `json:"value"`
			} `json:"models"`
			Pagination struct {
				NextKey string `json:"next_key"`
			} `json:"pagination"`
		}
		if err := c.getJSON(u, &page); err != nil {
			return err
		}
		for _, m := range page.Models {
			key, err := hex.DecodeString(m.Key)
			if err != nil {
				return err
			}
			if parity.IsAuthenticatorKey(key) {
				continue
			}
			value, err := base64.StdEncoding.DecodeString(m.Value)
			if err != nil {
				return err
			}
			entry.Models = append(entry.Models, parity.RawModel{Key: key, Value: value})
		}
		if page.Pagination.NextKey == "" {
			break
		}
		next = page.Pagination.NextKey
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(entry)
}

// ---------------------------------------------------------------- corpus

type extractor struct {
	log      io.Writer
	c        *client
	cfg      config
	chainID  string
	network  string
	codes    map[uint64]string // code id -> checksum, from the manifest
	accounts map[string]*accountInfo
	headers  map[int64]time.Time
	positive []parity.Case
	kinds    map[string]int
	perAcct  map[string]int
	skipped  map[string]int
	scanned  int
	low      int64
	high     int64
	seen     map[string]bool
	jwkKeys  map[string]string
	// historical counts authenticators read at the transaction's height
	// because the account has removed them since
	historical int
}

type accountInfo struct {
	number   uint64
	checksum string
	auths    map[uint8]json.RawMessage
	missing  map[uint8]bool
	historic map[uint8]bool // auths[id] was read at a transaction height
}

func newExtractor(c *client, cfg config, log io.Writer) (*extractor, error) {
	var status struct {
		Result struct {
			NodeInfo struct {
				Network string `json:"network"`
			} `json:"node_info"`
			SyncInfo struct {
				LatestBlockHeight string `json:"latest_block_height"`
			} `json:"sync_info"`
		} `json:"result"`
	}
	if err := c.getJSON(cfg.rpc+"/status", &status); err != nil {
		return nil, err
	}
	chainID := status.Result.NodeInfo.Network
	if cfg.to == 0 {
		tip, err := strconv.ParseInt(status.Result.SyncInfo.LatestBlockHeight, 10, 64)
		if err != nil {
			return nil, err
		}
		cfg.to = tip
	}
	if cfg.from <= 0 || cfg.from > cfg.to {
		return nil, fmt.Errorf("-from %d must be in [1, %d]", cfg.from, cfg.to)
	}
	network := cfg.network
	if network == "" {
		network = strings.TrimPrefix(chainID, "xion-")
	}

	manifest, err := parity.LoadManifest(filepath.Join(parity.PackageDir(), "testdata", "wasm"))
	if err != nil {
		return nil, err
	}
	codes := map[uint64]string{}
	for _, e := range manifest {
		if e.Network == chainID {
			codes[e.CodeID] = e.SHA256
		}
	}
	return &extractor{
		log: log, c: c, cfg: cfg, chainID: chainID, network: network, codes: codes,
		accounts: map[string]*accountInfo{}, headers: map[int64]time.Time{},
		kinds: map[string]int{}, perAcct: map[string]int{}, skipped: map[string]int{},
		seen: map[string]bool{}, jwkKeys: map[string]string{},
	}, nil
}

type searchTx struct {
	Hash     string `json:"hash"`
	Height   string `json:"height"`
	TxResult struct {
		Code uint32 `json:"code"`
	} `json:"tx_result"`
	Tx string `json:"tx"`
}

func (x *extractor) search(query string, page int) ([]searchTx, int, error) {
	u := fmt.Sprintf("%s/tx_search?query=%s&page=%d&per_page=100&order_by=%s",
		x.cfg.rpc, url.QueryEscape(`"`+query+`"`), page, url.QueryEscape(`"desc"`))
	var res struct {
		Result struct {
			Txs        []searchTx `json:"txs"`
			TotalCount string     `json:"total_count"`
		} `json:"result"`
		Error *struct {
			Message string `json:"message"`
			Data    string `json:"data"`
		} `json:"error"`
	}
	if err := x.c.getJSON(u, &res); err != nil {
		return nil, 0, err
	}
	if res.Error != nil {
		return nil, 0, fmt.Errorf("tx_search %q: %s %s", query, res.Error.Message, res.Error.Data)
	}
	total, _ := strconv.Atoi(res.Result.TotalCount)
	return res.Result.Txs, total, nil
}

func (x *extractor) full() bool {
	return x.scanned >= x.cfg.maxTxsScanned
}

func (x *extractor) scanQuery(query string) error {
	for page := 1; ; page++ {
		txs, total, err := x.search(query, page)
		if err != nil {
			return err
		}
		for _, t := range txs {
			if err := x.consider(t); err != nil {
				return err
			}
			if x.full() {
				return nil
			}
		}
		if len(txs) == 0 || page*100 >= total {
			return nil
		}
	}
}

func (x *extractor) scan() error {
	for _, q := range x.cfg.queries {
		if err := x.scanQuery(q); err != nil {
			return err
		}
	}
	for hi := x.cfg.to; hi >= x.cfg.from && !x.full(); hi -= x.cfg.window {
		lo := max(hi-x.cfg.window+1, x.cfg.from)
		if err := x.scanQuery(fmt.Sprintf("tx.height>=%d AND tx.height<=%d", lo, hi)); err != nil {
			return err
		}
		fmt.Fprintf(x.log, "scanned %d..%d: %d txs, kept %v\n", lo, hi, x.scanned, x.kinds)
	}
	return nil
}

// lookupFailed counts a transaction whose account, authenticator, audience
// or header could not be read, and continues with the next one.
func (x *extractor) lookupFailed(hash string, err error) error {
	fmt.Fprintf(x.log, "skip %s: %v\n", hash, err)
	return x.skip("lookup failed")
}

func (x *extractor) skip(reason string) error {
	x.skipped[reason]++
	return nil
}

// consider turns one indexed transaction into a positive case, or counts why
// it was skipped.
func (x *extractor) consider(t searchTx) error {
	if x.seen[t.Hash] {
		return nil
	}
	x.seen[t.Hash] = true
	x.scanned++
	height, err := strconv.ParseInt(t.Height, 10, 64)
	if err != nil {
		return err
	}
	if x.low == 0 || height < x.low {
		x.low = height
	}
	if height > x.high {
		x.high = height
	}
	if t.TxResult.Code != 0 {
		return x.skip("failed tx")
	}
	rawBz, err := base64.StdEncoding.DecodeString(t.Tx)
	if err != nil {
		return err
	}
	var raw txtypes.TxRaw
	if err := raw.Unmarshal(rawBz); err != nil {
		return x.skip("undecodable tx")
	}
	var authInfo txtypes.AuthInfo
	if err := authInfo.Unmarshal(raw.AuthInfoBytes); err != nil {
		return x.skip("undecodable auth info")
	}
	if len(authInfo.SignerInfos) != 1 || len(raw.Signatures) != 1 {
		return x.skip("not single-signer")
	}
	si := authInfo.SignerInfos[0]
	if si.PublicKey == nil || si.PublicKey.TypeUrl != nilPubKeyTypeURL {
		return x.skip("not an abstract account")
	}
	single := si.ModeInfo.GetSingle()
	if single == nil {
		return x.skip("not single sign mode")
	}
	if single.Mode != signing.SignMode_SIGN_MODE_DIRECT {
		return x.skip("sign mode " + single.Mode.String())
	}
	var nilPub aatypes.NilPubKey
	if err := nilPub.Unmarshal(si.PublicKey.Value); err != nil {
		return x.skip("undecodable NilPubKey")
	}
	addr, err := bech32.ConvertAndEncode("xion", nilPub.AddressBytes)
	if err != nil {
		return x.skip("bad address bytes")
	}
	credBytes := raw.Signatures[0]
	if len(credBytes) < 1 {
		return x.skip("empty credential")
	}
	if x.perAcct[addr] >= x.cfg.perAccount {
		return x.skip("account cap")
	}

	acct, err := x.account(addr)
	if err != nil {
		return x.lookupFailed(t.Hash, err)
	}
	if acct == nil {
		return x.skip("account code not in manifest")
	}
	id := credBytes[0]
	auth, err := x.authenticator(addr, acct, id, height-1)
	if errors.Is(err, errAuthenticatorChanged) {
		return x.skip("authenticator changed between transactions")
	}
	if err != nil {
		return x.lookupFailed(t.Hash, err)
	}
	if auth == nil {
		return x.skip("authenticator no longer stored")
	}
	kind, err := authenticatorKind(auth)
	if err != nil {
		return x.skip("unparseable authenticator")
	}
	if x.kinds[kind] >= x.cfg.perKind {
		return x.skip("kind cap")
	}

	var audiences map[string]string
	if kind == "Jwt" {
		var a struct {
			Jwt struct {
				Aud string `json:"aud"`
			} `json:"Jwt"`
		}
		if err := json.Unmarshal(auth, &a); err != nil {
			return x.skip("unparseable Jwt authenticator")
		}
		key, err := x.jwkKey(a.Jwt.Aud)
		if err != nil {
			return x.lookupFailed(t.Hash, err)
		}
		if key == "" {
			return x.skip("audience no longer stored")
		}
		audiences = map[string]string{a.Jwt.Aud: key}
	}

	blockTime, err := x.blockTime(height)
	if err != nil {
		return x.lookupFailed(t.Hash, err)
	}
	signDoc := txtypes.SignDoc{
		BodyBytes:     raw.BodyBytes,
		AuthInfoBytes: raw.AuthInfoBytes,
		ChainId:       x.chainID,
		AccountNumber: acct.number,
	}
	signBytes, err := signDoc.Marshal()
	if err != nil {
		return err
	}

	x.kinds[kind]++
	x.perAcct[addr]++
	x.positive = append(x.positive, parity.Case{
		ID:           x.network + ":" + t.Hash,
		Network:      x.network,
		CodeChecksum: acct.checksum,
		Account:      addr,
		ChainID:      x.chainID,
		BlockTime:    blockTime,
		SignMode:     signing.SignMode_SIGN_MODE_DIRECT.String(),
		SignBytes:    signBytes,
		CredBytes:    credBytes,
		JWKAudiences: audiences,
		Expect:       parity.ExpectAccept,
		Kind:         kind,
		Source:       strings.SplitN(x.network, "-", 2)[0] + "-tx:" + t.Hash,
	})
	return nil
}

func (x *extractor) account(addr string) (*accountInfo, error) {
	if a, ok := x.accounts[addr]; ok {
		return a, nil
	}
	var info struct {
		ContractInfo struct {
			CodeID string `json:"code_id"`
		} `json:"contract_info"`
	}
	if err := x.c.getJSON(x.cfg.api+"/cosmwasm/wasm/v1/contract/"+addr, &info); err != nil {
		if errors.Is(err, errNotFound) {
			x.accounts[addr] = nil
			return nil, nil
		}
		return nil, err
	}
	codeID, err := strconv.ParseUint(info.ContractInfo.CodeID, 10, 64)
	if err != nil {
		return nil, err
	}
	checksum, ok := x.codes[codeID]
	if !ok {
		x.accounts[addr] = nil
		return nil, nil
	}
	var acc struct {
		Account struct {
			AccountNumber string `json:"account_number"`
		} `json:"account"`
	}
	if err := x.c.getJSON(x.cfg.api+"/cosmos/auth/v1beta1/accounts/"+addr, &acc); err != nil {
		return nil, err
	}
	number, err := strconv.ParseUint(acc.Account.AccountNumber, 10, 64)
	if err != nil {
		return nil, err
	}
	a := &accountInfo{number: number, checksum: checksum, auths: map[uint8]json.RawMessage{}, missing: map[uint8]bool{}, historic: map[uint8]bool{}}
	x.accounts[addr] = a
	return a, nil
}

// authenticator returns authenticator id of the account: from the latest
// state, or, when the account has removed it since, from the state at height
// (the block before the transaction). Every case of one account shares one
// authenticator set, so a historical value that differs from the one already
// taken for the same id returns errAuthenticatorChanged.
func (x *extractor) authenticator(addr string, acct *accountInfo, id uint8, height int64) (json.RawMessage, error) {
	if v, ok := acct.auths[id]; ok && !acct.historic[id] {
		return v, nil
	}
	read := func(at int64) ([]byte, error) {
		key := base64.StdEncoding.EncodeToString(parity.AuthenticatorKey(id))
		var res struct {
			Data string `json:"data"`
		}
		err := x.c.getJSONAt(x.cfg.api+"/cosmwasm/wasm/v1/contract/"+addr+"/raw/"+url.PathEscape(key), at, &res)
		if err != nil && !errors.Is(err, errNotFound) {
			return nil, err
		}
		if res.Data == "" {
			return nil, nil
		}
		return base64.StdEncoding.DecodeString(res.Data)
	}
	if !acct.missing[id] {
		value, err := read(0)
		if err != nil {
			return nil, err
		}
		if value != nil {
			acct.auths[id] = value
			return value, nil
		}
		acct.missing[id] = true
	}
	value, err := read(height)
	if errors.Is(err, errStatePruned) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if value == nil {
		return nil, nil
	}
	if prev, ok := acct.auths[id]; ok {
		if !bytes.Equal(prev, value) {
			return nil, errAuthenticatorChanged
		}
		return prev, nil
	}
	x.historical++
	acct.auths[id] = value
	acct.historic[id] = true
	return value, nil
}

func (x *extractor) jwkKey(aud string) (string, error) {
	if k, ok := x.jwkKeys[aud]; ok {
		return k, nil
	}
	var res struct {
		Audience struct {
			Key string `json:"key"`
		} `json:"audience"`
	}
	err := x.c.getJSON(x.cfg.api+"/xion/jwk/audience/"+url.PathEscape(aud), &res)
	if err != nil && !errors.Is(err, errNotFound) {
		return "", err
	}
	x.jwkKeys[aud] = res.Audience.Key
	return res.Audience.Key, nil
}

func (x *extractor) blockTime(height int64) (time.Time, error) {
	if t, ok := x.headers[height]; ok {
		return t, nil
	}
	var res struct {
		Result struct {
			Header struct {
				Time time.Time `json:"time"`
			} `json:"header"`
		} `json:"result"`
	}
	if err := x.c.getJSON(fmt.Sprintf("%s/header?height=%d", x.cfg.rpc, height), &res); err != nil {
		return time.Time{}, err
	}
	t := res.Result.Header.Time.UTC()
	x.headers[height] = t
	return t, nil
}

func authenticatorKind(raw json.RawMessage) (string, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return "", err
	}
	if len(m) != 1 {
		return "", fmt.Errorf("authenticator has %d variants", len(m))
	}
	for k := range m {
		return k, nil
	}
	return "", errors.New("unreachable")
}

// cases returns the positives, each followed by its derived negatives, with
// every account's case carrying the same authenticator set.
func (x *extractor) cases() []parity.Case {
	sort.Slice(x.positive, func(i, j int) bool {
		if x.positive[i].Kind != x.positive[j].Kind {
			return x.positive[i].Kind < x.positive[j].Kind
		}
		return x.positive[i].ID < x.positive[j].ID
	})
	var out []parity.Case
	for _, p := range x.positive {
		acct := x.accounts[p.Account]
		p.Authenticators = map[string]json.RawMessage{}
		for id, v := range acct.auths {
			p.Authenticators[strconv.Itoa(int(id))] = v
		}
		out = append(out, p)

		n := p
		n.ID, n.Source, n.Expect = p.ID+"/flip-sign-byte", p.Source+"/flip-sign-byte", parity.ExpectReject
		n.SignBytes = append([]byte{}, p.SignBytes...)
		n.SignBytes[len(n.SignBytes)/2] ^= 0x01
		out = append(out, n)

		n = p
		n.ID, n.Source, n.Expect = p.ID+"/flip-cred-byte", p.Source+"/flip-cred-byte", parity.ExpectReject
		n.CredBytes = append([]byte{}, p.CredBytes...)
		n.CredBytes[1+(len(n.CredBytes)-1)/2] ^= 0x01
		out = append(out, n)

		n = p
		n.ID, n.Source, n.Expect = p.ID+"/unused-id", p.Source+"/unused-id", parity.ExpectReject
		n.CredBytes = append([]byte{unusedID(acct.auths)}, p.CredBytes[1:]...)
		out = append(out, n)
	}
	return out
}

func unusedID(used map[uint8]json.RawMessage) uint8 {
	for id := 255; id >= 0; id-- {
		if _, ok := used[uint8(id)]; !ok {
			return uint8(id)
		}
	}
	return 0
}

func (x *extractor) report(w io.Writer) {
	fmt.Fprintf(w, "chain %s, scanned %d txs in heights %d..%d\n", x.chainID, x.scanned, x.low, x.high)
	fmt.Fprintf(w, "positives per kind: %v\n", x.kinds)
	fmt.Fprintf(w, "authenticators read at the transaction height: %d\n", x.historical)
	reasons := make([]string, 0, len(x.skipped))
	for r := range x.skipped {
		reasons = append(reasons, r)
	}
	sort.Strings(reasons)
	for _, r := range reasons {
		fmt.Fprintf(w, "skipped %-32s %d\n", r, x.skipped[r])
	}
}
