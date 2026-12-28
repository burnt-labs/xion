package abstractaccount

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"

	"cosmossdk.io/log/v2"
)

// ShadowRecordFile is the file, inside the record directory, that receives
// one JSON line per disagreement.
const ShadowRecordFile = "disagreements.jsonl"

// shadowRecord is one line of the disagreement record: enough to replay the
// transaction against both the contract and native verification.
type shadowRecord struct {
	Height          int64           `json:"height"`
	TxHash          string          `json:"tx_hash"`
	TxBytes         []byte          `json:"tx_bytes"` // base64
	Account         string          `json:"account"`
	Code            string          `json:"code"`
	Checksum        string          `json:"checksum"`
	Authenticator   json.RawMessage `json:"authenticator"`
	AuthenticatorID uint8           `json:"authenticator_id"`
	SignMode        string          `json:"sign_mode"`
	Class           string          `json:"class"`
	Reason          string          `json:"reason"`
	ContractError   string          `json:"contract_error"`
}

// recordJSON embeds a stored authenticator value as JSON when it is valid
// JSON, as a JSON string of its bytes otherwise, and as null when absent.
func recordJSON(raw []byte) json.RawMessage {
	if len(raw) == 0 {
		return json.RawMessage("null")
	}
	if json.Valid(raw) {
		return json.RawMessage(raw)
	}
	quoted, err := json.Marshal(string(raw))
	if err != nil {
		return json.RawMessage("null")
	}
	return quoted
}

// shadowRecorder appends disagreement records to a node-local file, up to a
// size limit. Its failures are logged once and never reach the caller.
type shadowRecorder struct {
	mu       sync.Mutex
	path     string // "" disables recording
	maxBytes int64
	logger   log.Logger
	metrics  shadowMetrics
	failed   bool
}

func newShadowRecorder(cfg ShadowConfig, home string, logger log.Logger, m shadowMetrics) *shadowRecorder {
	r := &shadowRecorder{maxBytes: cfg.RecordMaxBytes, logger: logger, metrics: m}
	if cfg.RecordDir == "" {
		return r
	}
	dir := cfg.RecordDir
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(home, dir)
	}
	r.path = filepath.Join(dir, ShadowRecordFile)
	return r
}

// Path returns the record file, or "" when recording is disabled.
func (r *shadowRecorder) Path() string {
	return r.path
}

func (r *shadowRecorder) write(rec shadowRecord) {
	if r == nil || r.path == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	line, err := json.Marshal(rec)
	if err != nil {
		r.fail("encoding a disagreement record", err)
		return
	}
	line = append(line, '\n')
	if err := os.MkdirAll(filepath.Dir(r.path), 0o700); err != nil {
		r.fail("creating the disagreement record directory", err)
		return
	}
	f, err := os.OpenFile(r.path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		r.fail("opening the disagreement record", err)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		r.fail("reading the disagreement record size", err)
		return
	}
	if info.Size()+int64(len(line)) > r.maxBytes {
		r.metrics.recordDropped()
		return
	}
	if _, err := f.Write(line); err != nil {
		r.fail("writing the disagreement record", err)
	}
}

// fail logs the first recording failure; later ones are silent.
func (r *shadowRecorder) fail(what string, err error) {
	if r.failed {
		return
	}
	r.failed = true
	r.logger.Error("shadow verification: "+what+" failed; further record errors are not logged",
		"path", r.path, "error", err.Error())
}
