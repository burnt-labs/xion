// Package dockerports stops e2e containers from asking Docker to publish
// unbound exposed ports.
//
// interchaintest creates its containers with HostConfig.PublishAllPorts set,
// so Docker also publishes every exposed port that has no explicit binding,
// on a host port it chooses itself. For node containers interchaintest picks
// the explicit host ports with dockerutil.GetPort, which holds a temporary
// listener and closes it just before the container starts. Docker's own picks
// are not coordinated with that, so a one-off command container or a node's
// unbound exposed port can take a port a node is about to bind. The node then
// fails with "Bind for 0.0.0.0:N failed: port is already allocated", at chain
// start or when nodes are recreated.
//
// With PublishAllPorts off, explicit PortBindings are sent unchanged and
// Docker publishes only those. A binding with no host port still lets Docker
// choose one. The host ports this harness reads back are explicitly bound.
package dockerports

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/moby/moby/client"
)

// ExplicitOnly changes cli in place so that its container create requests
// have PublishAllPorts off. Call it on a freshly created client before
// anything else uses it. The client keeps its own transport, now wrapped, so
// its daemon address, TLS, API version, dialer, tracing and Close are kept.
func ExplicitOnly(cli *client.Client) error {
	hc := cli.HTTPClient() // shallow copy: same Transport, timeout and jar
	hc.Transport = transport{next: hc.Transport}
	return client.WithHTTPClient(hc)(cli)
}

type transport struct{ next http.RoundTripper }

func (t transport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method != http.MethodPost || !strings.HasSuffix(req.URL.Path, "/containers/create") || req.Body == nil {
		return t.next.RoundTrip(req)
	}
	body, err := io.ReadAll(req.Body)
	_ = req.Body.Close()
	if err != nil {
		return nil, err
	}
	body, err = withoutPublishAllPorts(body)
	if err != nil {
		return nil, fmt.Errorf("dockerports: container create body: %w", err)
	}
	out := req.Clone(req.Context())
	out.Body = io.NopCloser(bytes.NewReader(body))
	out.ContentLength = int64(len(body))
	out.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(body)), nil }
	return t.next.RoundTrip(out)
}

// withoutPublishAllPorts turns HostConfig.PublishAllPorts off in a container
// create body and leaves every other field, including PortBindings, as sent.
func withoutPublishAllPorts(body []byte) ([]byte, error) {
	var create map[string]json.RawMessage
	if err := json.Unmarshal(body, &create); err != nil {
		return nil, err
	}
	raw, ok := create["HostConfig"]
	if !ok || string(raw) == "null" {
		return body, nil
	}
	var host map[string]json.RawMessage
	if err := json.Unmarshal(raw, &host); err != nil {
		return nil, err
	}
	if v, ok := host["PublishAllPorts"]; !ok || string(v) != "true" {
		return body, nil
	}
	host["PublishAllPorts"] = json.RawMessage("false")
	raw, err := json.Marshal(host)
	if err != nil {
		return nil, err
	}
	create["HostConfig"] = raw
	return json.Marshal(create)
}
