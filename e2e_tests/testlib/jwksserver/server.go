// Package jwksserver is a JWKS server for e2e tests whose answer can be set
// per client IP while it runs. The tests run it in a container on the chain's
// Docker network, so each validator's fetcher can be shown a different key set
// or a different failure.
//
// It depends only on the standard library, so its binary builds quickly and
// statically for the container.
package jwksserver

import (
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

// Modes a Behaviour can take.
const (
	// ModeOK answers 200 with Body.
	ModeOK = "ok"
	// ModeDown answers 503.
	ModeDown = "down"
	// ModeGarbage answers 200 with a body that is not JSON.
	ModeGarbage = "garbage"
	// ModeSlow waits SlowDelay (or until the client gives up), then answers
	// like ModeOK.
	ModeSlow = "slow"
)

// SlowDelay is how long ModeSlow waits before answering.
const SlowDelay = 30 * time.Second

// GarbageBody is what ModeGarbage serves.
const GarbageBody = "{not json"

// File names inside the server's data directory.
const (
	StateFile   = "state.json"
	SeenFile    = "seen.json"
	CertFile    = "tls.crt"
	KeyFile     = "tls.key"
	JWKSPath    = "/jwks"
	DefaultAddr = ":8443"
)

// Behaviour is how the server answers one client.
type Behaviour struct {
	Mode string `json:"mode"`
	// Body is the raw JSON served in ModeOK and ModeSlow.
	Body string `json:"body,omitempty"`
}

// State is the content of StateFile: a default behaviour, and overrides keyed
// by client IP address.
type State struct {
	Default Behaviour            `json:"default"`
	Clients map[string]Behaviour `json:"clients,omitempty"`
}

// For returns the behaviour for a client IP.
func (s State) For(ip string) Behaviour {
	if b, ok := s.Clients[ip]; ok {
		return b
	}
	return s.Default
}

// Handler serves JWKSPath from the state file in Dir, which it reads on every
// request, and records which client IPs asked in SeenFile.
type Handler struct {
	Dir       string
	SlowDelay time.Duration
	Logger    *log.Logger

	mu        sync.Mutex
	lastState State
	haveState bool
	seen      map[string]int
}

// NewHandler returns a handler for the data directory dir.
func NewHandler(dir string, logger *log.Logger) *Handler {
	if logger == nil {
		logger = log.New(os.Stdout, "jwksserver: ", log.LstdFlags|log.Lmicroseconds)
	}
	return &Handler{Dir: dir, SlowDelay: SlowDelay, Logger: logger, seen: map[string]int{}}
}

// state reads the state file. The test rewrites it while the server runs, so
// a read can catch a half-written file; the last state that parsed is used
// then, and before any state parsed the server answers 503.
func (h *Handler) state() (State, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	bz, err := os.ReadFile(filepath.Join(h.Dir, StateFile))
	if err == nil {
		var s State
		if err = json.Unmarshal(bz, &s); err == nil {
			h.lastState, h.haveState = s, true
			return s, true
		}
	}
	h.Logger.Printf("state file unreadable (%v); using the last good state", err)
	return h.lastState, h.haveState
}

func (h *Handler) recordSeen(ip string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.seen[ip]++
	bz, err := json.Marshal(h.seen)
	if err != nil {
		return
	}
	// Write then rename, so a reader never sees a partial file.
	tmp := filepath.Join(h.Dir, SeenFile+".tmp")
	if err := os.WriteFile(tmp, bz, 0o644); err == nil {
		_ = os.Rename(tmp, filepath.Join(h.Dir, SeenFile))
	}
}

// ServeHTTP implements http.Handler.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != JWKSPath || r.Method != http.MethodGet {
		http.NotFound(w, r)
		return
	}
	ip, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		ip = r.RemoteAddr
	}
	h.recordSeen(ip)

	st, ok := h.state()
	if !ok {
		http.Error(w, "no state", http.StatusServiceUnavailable)
		return
	}
	b := st.For(ip)
	h.Logger.Printf("GET %s from %s: mode %s", r.URL.Path, ip, b.Mode)

	switch b.Mode {
	case ModeOK:
	case ModeDown:
		http.Error(w, "down", http.StatusServiceUnavailable)
		return
	case ModeGarbage:
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(GarbageBody))
		return
	case ModeSlow:
		select {
		case <-time.After(h.SlowDelay):
		case <-r.Context().Done():
			return
		}
	default:
		http.Error(w, fmt.Sprintf("unknown mode %q", b.Mode), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(b.Body))
}

// Seen returns the client IPs in the content of a SeenFile, sorted.
func Seen(seenJSON []byte) ([]string, error) {
	var seen map[string]int
	if err := json.Unmarshal(seenJSON, &seen); err != nil {
		return nil, err
	}
	ips := make([]string, 0, len(seen))
	for ip := range seen {
		ips = append(ips, ip)
	}
	sort.Strings(ips)
	return ips, nil
}

// Serve runs the TLS server on addr with the certificate in dir until it
// fails.
func Serve(addr, dir string, logger *log.Logger) error {
	h := NewHandler(dir, logger)
	srv := &http.Server{
		Addr:              addr,
		Handler:           h,
		ReadHeaderTimeout: 5 * time.Second,
	}
	h.Logger.Printf("serving https://%s%s from %s", addr, JWKSPath, dir)
	return srv.ListenAndServeTLS(filepath.Join(dir, CertFile), filepath.Join(dir, KeyFile))
}
