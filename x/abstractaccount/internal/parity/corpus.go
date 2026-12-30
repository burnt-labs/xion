package parity

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	sdk "github.com/cosmos/cosmos-sdk/types"
)

// PrivateCorpusEnv names the environment variable holding the path of an
// extra corpus file that lives outside this repository. LoadCorpus appends
// its cases when it is set.
const PrivateCorpusEnv = "XION_AA_PRIVATE_CORPUS"

// Case.Expect values.
const (
	ExpectAccept = "accept"
	ExpectReject = "reject"
)

// Case is one before_tx input together with the account state it runs
// against and the verdict the deployed contract is expected to return.
type Case struct {
	ID             string                     `json:"id"`
	Network        string                     `json:"network"`        // "mainnet-1" | "testnet-2" | "synthetic"
	CodeChecksum   string                     `json:"code_checksum"`  // lowercase hex
	Account        string                     `json:"account"`        // bech32; the contract is imported at this address
	Authenticators map[string]json.RawMessage `json:"authenticators"` // decimal id -> stored Authenticator JSON
	ChainID        string                     `json:"chain_id"`
	BlockTime      time.Time                  `json:"block_time"`
	SignMode       string                     `json:"sign_mode"`               // e.g. "SIGN_MODE_DIRECT"
	SignBytes      []byte                     `json:"sign_bytes"`              // base64 in JSON
	CredBytes      []byte                     `json:"cred_bytes"`              // base64 in JSON
	JWKAudiences   map[string]string          `json:"jwk_audiences,omitempty"` // aud -> stored x/jwk key string
	DKIMPubKeys    []DKIMPubKey               `json:"dkim_pubkeys,omitempty"`  // x/dkim records the case needs
	Expect         string                     `json:"expect"`                  // "accept" | "reject"
	Kind           string                     `json:"kind"`                    // authenticator kind under test
	Source         string                     `json:"source"`                  // "mainnet-tx:<hash>", "synthetic:<generator>/<variant>", "private:<label>"
}

// DKIMPubKey is an x/dkim record a case needs, for example the key of the
// domain a ZKEmail proof was made for. The harness computes its Poseidon hash.
type DKIMPubKey struct {
	Domain   string `json:"domain"`
	Selector string `json:"selector"`
	PubKey   string `json:"pub_key"` // base64 DER, as x/dkim stores it
}

// NativeFunc is the native verdict for one case, evaluated on the harness context.
type NativeFunc func(ctx sdk.Context, c Case) (accept bool)

// CorpusDir returns testdata/corpus of this package.
func CorpusDir() string {
	return filepath.Join(PackageDir(), "testdata", "corpus")
}

// LoadCorpus reads JSONL files from testdata/corpus by name ("synthetic", "mainnet", "testnet"),
// filtered by kind when kind != "", and appends the file at $XION_AA_PRIVATE_CORPUS when set.
func LoadCorpus(t testing.TB, kind string, names ...string) []Case {
	t.Helper()

	paths := make([]string, 0, len(names)+1)
	for _, name := range names {
		paths = append(paths, filepath.Join(CorpusDir(), name+".jsonl"))
	}
	if private := os.Getenv(PrivateCorpusEnv); private != "" {
		paths = append(paths, private)
	}

	var out []Case
	for _, path := range paths {
		cases, err := ReadCorpusFile(path)
		require.NoError(t, err)
		for _, c := range cases {
			if kind == "" || c.Kind == kind {
				out = append(out, c)
			}
		}
	}
	return out
}

// ReadCorpusFile reads one JSONL corpus file.
func ReadCorpusFile(path string) ([]Case, error) {
	f, err := os.Open(path) //nolint:gosec // a corpus file of this package or the file an operator names in PrivateCorpusEnv
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return ReadCorpus(f, path)
}

// ReadCorpus reads JSONL cases from r; name labels errors.
func ReadCorpus(r io.Reader, name string) ([]Case, error) {
	var out []Case
	seen := map[string]struct{}{}
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	line := 0
	for scanner.Scan() {
		line++
		raw := bytes.TrimSpace(scanner.Bytes())
		if len(raw) == 0 {
			continue
		}
		var c Case
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&c); err != nil {
			return nil, fmt.Errorf("%s:%d: %w", name, line, err)
		}
		if c.ID == "" {
			return nil, fmt.Errorf("%s:%d: case has no id", name, line)
		}
		if _, dup := seen[c.ID]; dup {
			return nil, fmt.Errorf("%s:%d: duplicate case id %s", name, line, c.ID)
		}
		seen[c.ID] = struct{}{}
		out = append(out, c)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return out, nil
}

// WriteCorpus writes cases to w as JSONL, one case per line.
func WriteCorpus(w io.Writer, cases []Case) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	for _, c := range cases {
		if err := enc.Encode(c); err != nil {
			return fmt.Errorf("case %s: %w", c.ID, err)
		}
	}
	return nil
}
