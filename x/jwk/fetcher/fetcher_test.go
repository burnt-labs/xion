package fetcher

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/burnt-labs/xion/x/jwk/types"
)

// ecJWKS returns a JWKS document with one fresh P-256 key.
func ecJWKS(t *testing.T, kid string) string {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	x := base64.RawURLEncoding.EncodeToString(priv.X.FillBytes(make([]byte, 32)))
	y := base64.RawURLEncoding.EncodeToString(priv.Y.FillBytes(make([]byte, 32)))
	return fmt.Sprintf(`{"keys":[{"alg":"ES256","crv":"P-256","kid":%q,"kty":"EC","x":%q,"y":%q}]}`, kid, x, y)
}

func hashOf(t *testing.T, doc string) [32]byte {
	t.Helper()
	set, err := types.ParseTrackedJWKS([]byte(doc), 4)
	require.NoError(t, err)
	return set.Hash
}

// jwksServer is a TLS server whose /jwks handler can be swapped at run time.
type jwksServer struct {
	*httptest.Server
	mu      sync.Mutex
	handler http.HandlerFunc
	hits    atomic.Int64
}

func newJWKSServer(t *testing.T) *jwksServer {
	t.Helper()
	s := &jwksServer{}
	s.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.hits.Add(1)
		s.mu.Lock()
		h := s.handler
		s.mu.Unlock()
		if h == nil {
			http.NotFound(w, r)
			return
		}
		h(w, r)
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *jwksServer) set(h http.HandlerFunc) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.handler = h
}

func (s *jwksServer) serve(doc string) {
	s.set(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(doc))
	})
}

func testConfig() Config {
	c := DefaultConfig()
	c.Timeout = time.Second
	c.Interval = 50 * time.Millisecond
	return c
}

func newTestFetcher(t *testing.T, s *jwksServer, cfg Config) *Fetcher {
	t.Helper()
	f, err := New(cfg, nil, s.Client())
	require.NoError(t, err)
	f.SetTargets([]Target{{IssuerID: "test", JWKSURI: s.URL + "/jwks", MaxKeys: 4}})
	return f
}

func requireObservation(t *testing.T, f *Fetcher, want [32]byte) {
	t.Helper()
	set, ok := f.Observation("test", time.Now())
	require.True(t, ok)
	require.Equal(t, want, set.Hash)
}

func TestFetcherStableAfterTwoFetches(t *testing.T) {
	s := newJWKSServer(t)
	docA := ecJWKS(t, "a")
	s.serve(docA)
	f := newTestFetcher(t, s, testConfig())
	ctx := context.Background()

	f.FetchAll(ctx)
	_, ok := f.Observation("test", time.Now())
	require.False(t, ok, "one fetch is not enough")
	f.FetchAll(ctx)
	requireObservation(t, f, hashOf(t, docA))
	require.Equal(t, uint64(0), f.failures.Load())

	// The Accept header asks for JSON.
	s.set(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "application/json", r.Header.Get("Accept"))
		_, _ = w.Write([]byte(docA))
	})
	f.FetchAll(ctx)
	requireObservation(t, f, hashOf(t, docA))
}

func TestFetcherChangedSetNeedsTwoFetches(t *testing.T) {
	s := newJWKSServer(t)
	docA, docB := ecJWKS(t, "a"), ecJWKS(t, "b")
	s.serve(docA)
	f := newTestFetcher(t, s, testConfig())
	ctx := context.Background()
	f.FetchAll(ctx)
	f.FetchAll(ctx)

	// Flapping between B and A never replaces A.
	for i := 0; i < 3; i++ {
		s.serve(docB)
		f.FetchAll(ctx)
		requireObservation(t, f, hashOf(t, docA))
		s.serve(docA)
		f.FetchAll(ctx)
		requireObservation(t, f, hashOf(t, docA))
	}

	s.serve(docB)
	f.FetchAll(ctx)
	requireObservation(t, f, hashOf(t, docA))
	f.FetchAll(ctx)
	requireObservation(t, f, hashOf(t, docB))
}

func TestFetcherFailureResetsCandidate(t *testing.T) {
	s := newJWKSServer(t)
	docA, docB := ecJWKS(t, "a"), ecJWKS(t, "b")
	s.serve(docA)
	f := newTestFetcher(t, s, testConfig())
	ctx := context.Background()
	f.FetchAll(ctx)
	f.FetchAll(ctx)

	// B, a failed fetch, then B again is not two consecutive fetches of B.
	s.serve(docB)
	f.FetchAll(ctx)
	s.set(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "down", http.StatusServiceUnavailable)
	})
	f.FetchAll(ctx)
	requireObservation(t, f, hashOf(t, docA))
	s.serve(docB)
	f.FetchAll(ctx)
	requireObservation(t, f, hashOf(t, docA))

	// One more B completes the run.
	f.FetchAll(ctx)
	requireObservation(t, f, hashOf(t, docB))
}

func TestFetcherFailuresKeepStable(t *testing.T) {
	s := newJWKSServer(t)
	docA := ecJWKS(t, "a")
	s.serve(docA)
	f := newTestFetcher(t, s, testConfig())
	ctx := context.Background()
	f.FetchAll(ctx)
	f.FetchAll(ctx)

	big := `{"keys":[],"pad":"` + strings.Repeat("x", 70*1024) + `"}`
	cases := map[string]http.HandlerFunc{
		"503": func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "down", http.StatusServiceUnavailable)
		},
		"invalid JSON": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{not json`))
		},
		"70 KiB body": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(big))
		},
		"redirect to http": func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "http://"+r.Host+"/jwks", http.StatusFound)
		},
		"too many redirects": func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/jwks?n="+r.URL.Query().Get("n")+"x", http.StatusFound)
		},
		"slow": func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-time.After(5 * time.Second):
			}
			_, _ = w.Write([]byte(docA))
		},
		"private key": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"keys":[{"kty":"EC","crv":"P-256","alg":"ES256","x":"f83OJ3D2xF1Bg8vub9tLe1gHMzV76e8Tus9uPHvRVEU","y":"x_FEzRu9m36HLN_tue659LNpXW6pCyStikYjKIWI5a0","d":"jpsQnnGQmL-YBIffH1136cspYG6-0iY7X1fCE9-E9LI"}]}`))
		},
	}
	for name, h := range cases {
		t.Run(name, func(t *testing.T) {
			before := f.failures.Load()
			s.set(h)
			start := time.Now()
			f.FetchAll(ctx)
			require.Equal(t, before+1, f.failures.Load())
			require.Less(t, time.Since(start), 4*time.Second)
			requireObservation(t, f, hashOf(t, docA))
		})
	}

	// A redirect to https within the limit is followed.
	s.set(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("final") == "" {
			http.Redirect(w, r, "/jwks?final=1", http.StatusFound)
			return
		}
		_, _ = w.Write([]byte(docA))
	})
	before := f.failures.Load()
	f.FetchAll(ctx)
	require.Equal(t, before, f.failures.Load())
}

func TestObservationMaxAge(t *testing.T) {
	s := newJWKSServer(t)
	docA := ecJWKS(t, "a")
	s.serve(docA)
	f := newTestFetcher(t, s, testConfig())
	f.FetchAll(context.Background())
	f.FetchAll(context.Background())

	_, ok := f.Observation("test", time.Now().Add(9*time.Minute))
	require.True(t, ok)
	_, ok = f.Observation("test", time.Now().Add(11*time.Minute))
	require.False(t, ok)
	_, ok = f.Observation("unknown", time.Now())
	require.False(t, ok)
}

func TestSetTargets(t *testing.T) {
	s := newJWKSServer(t)
	docA := ecJWKS(t, "a")
	s.serve(docA)
	f := newTestFetcher(t, s, testConfig())
	f.FetchAll(context.Background())
	f.FetchAll(context.Background())
	requireObservation(t, f, hashOf(t, docA))

	// Same target again: the cache is kept.
	f.SetTargets([]Target{{IssuerID: "test", JWKSURI: s.URL + "/jwks", MaxKeys: 4}, {IssuerID: "test", JWKSURI: "https://dup.example/"}})
	requireObservation(t, f, hashOf(t, docA))

	// A changed jwks_uri starts over.
	f.SetTargets([]Target{{IssuerID: "test", JWKSURI: s.URL + "/jwks?v=2", MaxKeys: 4}})
	_, ok := f.Observation("test", time.Now())
	require.False(t, ok)

	// A dropped issuer is forgotten.
	f.FetchAll(context.Background())
	f.FetchAll(context.Background())
	f.SetTargets(nil)
	_, ok = f.Observation("test", time.Now())
	require.False(t, ok)
}

// TestTargetsLapse checks that a node stops fetching once ExtendVote stops
// renewing its targets, and resumes when it renews them.
func TestTargetsLapse(t *testing.T) {
	s := newJWKSServer(t)
	s.serve(ecJWKS(t, "a"))
	cfg := testConfig()
	f, err := New(cfg, nil, s.Client())
	require.NoError(t, err)
	now := time.Now()
	f.now = func() time.Time { return now }
	targets := []Target{{IssuerID: "test", JWKSURI: s.URL + "/jwks", MaxKeys: 4}}
	f.SetTargets(targets)

	now = now.Add(cfg.MaxObservationAge)
	f.FetchAll(context.Background())
	require.Equal(t, int64(1), s.hits.Load())

	now = now.Add(time.Second)
	f.FetchAll(context.Background())
	require.Equal(t, int64(1), s.hits.Load())

	f.SetTargets(targets)
	f.FetchAll(context.Background())
	require.Equal(t, int64(2), s.hits.Load())
}

func TestFetcherLoopFetchesOnlyTargets(t *testing.T) {
	s := newJWKSServer(t)
	docA := ecJWKS(t, "a")
	s.serve(docA)
	f, err := New(testConfig(), nil, s.Client())
	require.NoError(t, err)

	f.Start(context.Background())
	f.Start(context.Background()) // no effect
	time.Sleep(200 * time.Millisecond)
	require.Equal(t, int64(0), s.hits.Load(), "no targets, no requests")

	f.SetTargets([]Target{{IssuerID: "test", JWKSURI: s.URL + "/jwks", MaxKeys: 4}})
	require.Eventually(t, func() bool {
		_, ok := f.Observation("test", time.Now())
		return ok
	}, 5*time.Second, 10*time.Millisecond)

	f.Stop()
	f.Stop() // no effect
	hits := s.hits.Load()
	time.Sleep(200 * time.Millisecond)
	require.Equal(t, hits, s.hits.Load(), "no requests after Stop")
}

func TestStopWithoutStart(t *testing.T) {
	f, err := New(testConfig(), nil, nil)
	require.NoError(t, err)
	f.Stop()
	f.Start(context.Background()) // no effect after Stop
	f.Stop()
}

func TestDialerRefusesPrivateAddresses(t *testing.T) {
	s := newJWKSServer(t)
	s.serve(ecJWKS(t, "a"))
	require.True(t, strings.HasPrefix(s.URL, "https://127.0.0.1:"))

	f, err := New(testConfig(), nil, nil) // real dialer, private networks refused
	require.NoError(t, err)
	_, err = f.fetch(context.Background(), Target{IssuerID: "test", JWKSURI: s.URL + "/jwks", MaxKeys: 4})
	require.ErrorIs(t, err, errAddressNotAllowed)
	require.ErrorContains(t, err, "address not allowed")
	require.Equal(t, int64(0), s.hits.Load())

	f.SetTargets([]Target{{IssuerID: "test", JWKSURI: s.URL + "/jwks", MaxKeys: 4}})
	f.FetchAll(context.Background())
	require.Equal(t, uint64(1), f.failures.Load())

	_, err = f.fetch(context.Background(), Target{IssuerID: "test", JWKSURI: "http://jwks.example/jwks"})
	require.ErrorContains(t, err, "https")
}

// TestEnvironmentProxyIgnoredWithoutPrivateNetworks checks that HTTPS_PROXY
// does not route around the address check: with private networks refused the
// fetcher dials the JWKS host itself, so a private host is still refused
// instead of being reached through a public proxy.
func TestEnvironmentProxyIgnoredWithoutPrivateNetworks(t *testing.T) {
	// 203.0.113.1 (TEST-NET-3) passes publicAddress, so the dialer would let
	// a CONNECT to it through.
	t.Setenv("HTTPS_PROXY", "http://203.0.113.1:3128")
	t.Setenv("HTTP_PROXY", "http://203.0.113.1:3128")
	t.Setenv("NO_PROXY", "")

	s := newJWKSServer(t)
	s.serve(ecJWKS(t, "a"))

	client, err := newHTTPClient(testConfig())
	require.NoError(t, err)
	require.Nil(t, client.Transport.(*http.Transport).Proxy)

	f, err := New(testConfig(), nil, nil)
	require.NoError(t, err)
	_, err = f.fetch(context.Background(), Target{IssuerID: "test", JWKSURI: s.URL + "/jwks", MaxKeys: 4})
	require.ErrorIs(t, err, errAddressNotAllowed)
	require.Equal(t, int64(0), s.hits.Load())

	// With private networks allowed the operator's proxy is honoured.
	cfg := testConfig()
	cfg.AllowPrivateNetworks = true
	client, err = newHTTPClient(cfg)
	require.NoError(t, err)
	require.NotNil(t, client.Transport.(*http.Transport).Proxy)
}

func TestExtraCAFileWithPrivateNetworks(t *testing.T) {
	s := newJWKSServer(t)
	docA := ecJWKS(t, "a")
	s.serve(docA)

	dir := t.TempDir()
	caFile := filepath.Join(dir, "ca.pem")
	require.NoError(t, os.WriteFile(caFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.Certificate().Raw}), 0o600))

	cfg := testConfig()
	cfg.AllowPrivateNetworks = true
	cfg.ExtraCAFile = caFile
	f, err := New(cfg, nil, nil)
	require.NoError(t, err)
	set, err := f.fetch(context.Background(), Target{IssuerID: "test", JWKSURI: s.URL + "/jwks", MaxKeys: 4})
	require.NoError(t, err)
	require.Equal(t, hashOf(t, docA), set.Hash)

	// Without the CA the server's certificate is not trusted.
	cfg.ExtraCAFile = ""
	f, err = New(cfg, nil, nil)
	require.NoError(t, err)
	_, err = f.fetch(context.Background(), Target{IssuerID: "test", JWKSURI: s.URL + "/jwks", MaxKeys: 4})
	require.Error(t, err)

	cfg.ExtraCAFile = filepath.Join(dir, "missing.pem")
	_, err = New(cfg, nil, nil)
	require.ErrorContains(t, err, "extra-ca-file")
	notPEM := filepath.Join(dir, "not.pem")
	require.NoError(t, os.WriteFile(notPEM, []byte("hello"), 0o600))
	cfg.ExtraCAFile = notPEM
	_, err = New(cfg, nil, nil)
	require.ErrorContains(t, err, "no PEM certificates")

	cfg = DefaultConfig()
	cfg.StableFetches = 0
	_, err = New(cfg, nil, nil)
	require.ErrorContains(t, err, "stable-fetches")
}

func TestPublicAddress(t *testing.T) {
	for addr, public := range map[string]bool{
		"8.8.8.8":         true,
		"2606:4700::1111": true,
		"127.0.0.1":       false,
		"::1":             false,
		"10.1.2.3":        false,
		"172.16.0.1":      false,
		"192.168.1.1":     false,
		"169.254.169.254": false,
		"fe80::1":         false,
		"fc00::1":         false,
		"0.0.0.0":         false,
		"::":              false,
		"224.0.0.1":       false,
		"ff02::1":         false,
		"100.64.0.1":      false,
		"198.18.0.1":      false,
		"240.0.0.1":       false,
		"::ffff:10.0.0.1": false,
	} {
		require.Equal(t, public, publicAddress(netip.MustParseAddr(addr)), addr)
	}
}

func TestJitteredInterval(t *testing.T) {
	f, err := New(DefaultConfig(), nil, nil)
	require.NoError(t, err)
	for i := 0; i < 100; i++ {
		d := f.jittered()
		require.GreaterOrEqual(t, d, 54*time.Second)
		require.LessOrEqual(t, d, 66*time.Second)
	}
	f.cfg.Interval = 1
	require.Equal(t, time.Duration(1), f.jittered())
}
