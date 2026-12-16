package jwksserver

import (
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func writeState(t *testing.T, dir string, s State) {
	t.Helper()
	bz, err := json.Marshal(s)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, StateFile), bz, 0o644))
}

func get(t *testing.T, h http.Handler, remote string) (int, string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, JWKSPath, nil)
	req.RemoteAddr = remote
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	body, err := io.ReadAll(rec.Result().Body)
	require.NoError(t, err)
	return rec.Code, string(body)
}

func TestHandlerBehaviours(t *testing.T) {
	dir := t.TempDir()
	h := NewHandler(dir, log.New(io.Discard, "", 0))
	h.SlowDelay = 10 * time.Millisecond

	// No state file yet: 503.
	code, _ := get(t, h, "10.0.0.1:1234")
	require.Equal(t, http.StatusServiceUnavailable, code)

	writeState(t, dir, State{
		Default: Behaviour{Mode: ModeOK, Body: `{"keys":["default"]}`},
		Clients: map[string]Behaviour{
			"10.0.0.2": {Mode: ModeDown},
			"10.0.0.3": {Mode: ModeGarbage},
			"10.0.0.4": {Mode: ModeSlow, Body: `{"keys":["slow"]}`},
			"10.0.0.5": {Mode: ModeOK, Body: `{"keys":["five"]}`},
		},
	})

	code, body := get(t, h, "10.0.0.1:1234")
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, `{"keys":["default"]}`, body)

	code, _ = get(t, h, "10.0.0.2:1234")
	require.Equal(t, http.StatusServiceUnavailable, code)

	code, body = get(t, h, "10.0.0.3:1234")
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, GarbageBody, body)

	start := time.Now()
	code, body = get(t, h, "10.0.0.4:1234")
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, `{"keys":["slow"]}`, body)
	require.GreaterOrEqual(t, time.Since(start), 10*time.Millisecond)

	code, body = get(t, h, "10.0.0.5:1234")
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, `{"keys":["five"]}`, body)

	// A half-written state file keeps the last good state.
	require.NoError(t, os.WriteFile(filepath.Join(dir, StateFile), []byte(`{"default":`), 0o644))
	code, body = get(t, h, "10.0.0.1:1234")
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, `{"keys":["default"]}`, body)

	// Unknown mode and wrong path.
	writeState(t, dir, State{Default: Behaviour{Mode: "nope"}})
	code, _ = get(t, h, "10.0.0.1:1234")
	require.Equal(t, http.StatusInternalServerError, code)
	req := httptest.NewRequest(http.MethodGet, "/other", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	require.Equal(t, http.StatusNotFound, rec.Code)

	// Every client that asked is recorded.
	seenJSON, err := os.ReadFile(filepath.Join(dir, SeenFile))
	require.NoError(t, err)
	ips, err := Seen(seenJSON)
	require.NoError(t, err)
	require.Equal(t, []string{"10.0.0.1", "10.0.0.2", "10.0.0.3", "10.0.0.4", "10.0.0.5"}, ips)
}

func TestSlowGivesUpWithTheClient(t *testing.T) {
	dir := t.TempDir()
	h := NewHandler(dir, log.New(io.Discard, "", 0))
	writeState(t, dir, State{Default: Behaviour{Mode: ModeSlow, Body: `{}`}})

	srv := httptest.NewServer(h)
	defer srv.Close()
	client := &http.Client{Timeout: 50 * time.Millisecond}
	start := time.Now()
	_, err := client.Get(srv.URL + JWKSPath)
	require.Error(t, err)
	require.Less(t, time.Since(start), 5*time.Second)
}
