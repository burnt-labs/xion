package dockerports

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/go-connections/nat"
	"github.com/moby/moby/client"
	"github.com/stretchr/testify/require"
)

// recorder is the wrapped transport. It keeps the last request it was given.
type recorder struct {
	calls int
	req   *http.Request
}

func (r *recorder) RoundTrip(req *http.Request) (*http.Response, error) {
	r.calls++
	r.req = req
	return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody, Request: req}, nil
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("read failed") }

func createRequest(t *testing.T, body io.Reader) *http.Request {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, "http://docker/v1.51/containers/create?name=n", body)
	require.NoError(t, err)
	return req
}

func TestTransportRefusesBadBodies(t *testing.T) {
	for name, body := range map[string]io.Reader{
		"malformed":      strings.NewReader(`{"HostConfig":[]}`),
		"not json":       strings.NewReader(`not json`),
		"reader failure": failingReader{},
	} {
		t.Run(name, func(t *testing.T) {
			next := &recorder{}
			resp, err := transport{next: next}.RoundTrip(createRequest(t, body))
			require.Error(t, err)
			require.Nil(t, resp)
			require.Zero(t, next.calls, "nothing forwarded")
		})
	}
}

func TestTransportRewrittenBody(t *testing.T) {
	next := &recorder{}
	in := `{"Image":"x","HostConfig":{"PublishAllPorts":true,` +
		`"PortBindings":{"26656/tcp":[{"HostIp":"0.0.0.0","HostPort":"40001"}]}}}`
	want, err := withoutPublishAllPorts([]byte(in))
	require.NoError(t, err)

	_, err = transport{next: next}.RoundTrip(createRequest(t, strings.NewReader(in)))
	require.NoError(t, err)
	require.Equal(t, 1, next.calls)
	require.Equal(t, int64(len(want)), next.req.ContentLength)
	got, err := io.ReadAll(next.req.Body)
	require.NoError(t, err)
	require.Equal(t, string(want), string(got))
	for range 2 { // GetBody replays the rewritten body, not the original
		rc, err := next.req.GetBody()
		require.NoError(t, err)
		again, err := io.ReadAll(rc)
		require.NoError(t, err)
		require.Equal(t, string(want), string(again))
	}
}

func TestTransportPassesOtherRequests(t *testing.T) {
	for _, req := range []*http.Request{
		httptest.NewRequest(http.MethodGet, "http://docker/v1.51/containers/json", nil),
		httptest.NewRequest(http.MethodPost, "http://docker/v1.51/containers/abc/start", strings.NewReader(`x`)),
		httptest.NewRequest(http.MethodPost, "http://docker/v1.51/networks/create", strings.NewReader(`x`)),
	} {
		next := &recorder{}
		_, err := transport{next: next}.RoundTrip(req)
		require.NoError(t, err)
		require.Same(t, req, next.req, req.Method+" "+req.URL.Path)
	}
}

func TestWithoutPublishAllPorts(t *testing.T) {
	in := []byte(`{"Image":"local/xion","ExposedPorts":{"26656/tcp":{},"26660/tcp":{}},` +
		`"HostConfig":{"PublishAllPorts":true,"PortBindings":{"26656/tcp":[{"HostIp":"0.0.0.0","HostPort":"40001"}]},` +
		`"Binds":["v:/home"],"Future":{"k":[1,2]}},"NetworkingConfig":{"EndpointsConfig":{"n":{}}}}`)
	out, err := withoutPublishAllPorts(in)
	require.NoError(t, err)

	var want, got map[string]any
	require.NoError(t, json.Unmarshal(in, &want))
	require.NoError(t, json.Unmarshal(out, &got))
	want["HostConfig"].(map[string]any)["PublishAllPorts"] = false
	require.Equal(t, want, got, "only PublishAllPorts may change")

	for _, body := range []string{
		`{"Image":"x"}`, `{"Image":"x","HostConfig":null}`, `{"Image":"x","HostConfig":{}}`,
		`{"Image":"x","HostConfig":{"PublishAllPorts":false}}`,
	} {
		out, err := withoutPublishAllPorts([]byte(body))
		require.NoError(t, err)
		require.Equal(t, body, string(out), "unchanged")
	}
	for _, body := range []string{``, `[]`, `{"HostConfig":[]}`, `{"HostConfig":`} {
		_, err := withoutPublishAllPorts([]byte(body))
		require.Error(t, err, body)
	}
}

// daemon records what a real moby client sends.
type daemon struct {
	mu      sync.Mutex
	creates map[string]container.CreateRequest // by container name
	other   int
}

func (d *daemon) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/containers/create") {
		var req container.CreateRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		d.creates[r.URL.Query().Get("name")] = req
		_, _ = io.WriteString(w, `{"Id":"c1","Warnings":[]}`)
		return
	}
	d.other++
	_, _ = io.WriteString(w, `[]`)
}

func newClient(t *testing.T) (*client.Client, *daemon) {
	t.Helper()
	d := &daemon{creates: map[string]container.CreateRequest{}}
	srv := httptest.NewServer(d)
	t.Cleanup(srv.Close)
	t.Setenv("DOCKER_HOST", "tcp://"+srv.Listener.Addr().String())
	t.Setenv(client.EnvOverrideCertPath, "")
	cli, err := client.NewClientWithOpts(client.FromEnv) // as interchaintest's DockerSetup
	require.NoError(t, err)
	t.Cleanup(func() { _ = cli.Close() })
	return cli, d
}

func bindings(i int) nat.PortMap {
	return nat.PortMap{
		"26656/tcp": {{HostIP: "0.0.0.0", HostPort: fmt.Sprint(40000 + 2*i)}},
		"26657/tcp": {{HostIP: "0.0.0.0", HostPort: fmt.Sprint(40001 + 2*i)}},
	}
}

func create(cli *client.Client, name string, ports nat.PortMap) error {
	exposed := nat.PortSet{"26660/tcp": {}}
	for p := range ports {
		exposed[p] = struct{}{}
	}
	_, err := cli.ContainerCreate(context.Background(),
		&container.Config{Image: "local/xion", ExposedPorts: exposed},
		&container.HostConfig{PublishAllPorts: true, PortBindings: ports}, nil, nil, name)
	return err
}

func TestExplicitOnly(t *testing.T) {
	cli, d := newClient(t)
	before, host, version := cli, cli.DaemonHost(), cli.ClientVersion()

	require.NoError(t, create(cli, "before", bindings(0)))
	require.NoError(t, ExplicitOnly(cli))
	require.Same(t, before, cli)
	require.Equal(t, host, cli.DaemonHost())
	require.Equal(t, version, cli.ClientVersion())

	// Concurrent creates through the one changed client, plus other requests.
	const n = 32
	var wg sync.WaitGroup
	errs := make(chan error, 2*n)
	for i := 1; i <= n; i++ {
		wg.Add(2)
		go func() { defer wg.Done(); errs <- create(cli, fmt.Sprint("node-", i), bindings(i)) }()
		go func() {
			defer wg.Done()
			_, err := cli.ContainerList(context.Background(), container.ListOptions{All: true})
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}

	require.True(t, d.creates["before"].HostConfig.PublishAllPorts, "unchanged client asks Docker to pick ports")
	require.Len(t, d.creates, n+1)
	for i := 1; i <= n; i++ {
		got := d.creates[fmt.Sprint("node-", i)]
		require.False(t, got.HostConfig.PublishAllPorts)
		require.Equal(t, bindings(i), got.HostConfig.PortBindings, "explicit bindings preserved")
		require.Contains(t, got.Config.ExposedPorts, nat.Port("26660/tcp"))
	}
	require.Equal(t, n, d.other, "other requests pass through")
}
