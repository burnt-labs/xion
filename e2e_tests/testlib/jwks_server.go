package testlib

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/network"
	"github.com/moby/moby/client"
	"github.com/moby/moby/pkg/stdcopy"
	"github.com/stretchr/testify/require"

	"github.com/cosmos/interchaintest/v11/chain/cosmos"
	"github.com/cosmos/interchaintest/v11/dockerutil"

	"github.com/burnt-labs/xion/e2e_tests/testlib/jwksserver"
)

// JWKSServerCAFile is where tests write the JWKS server's CA certificate,
// relative to each node's home directory.
const JWKSServerCAFile = "config/jwks-ca.pem"

// JWKSServer is a jwksserver container on a chain's Docker network. Its
// answers can be changed per validator while the chain runs.
type JWKSServer struct {
	t           *testing.T
	cli         *client.Client
	containerID string
	alias       string
	caPEM       []byte
	state       jwksserver.State
}

// StartJWKSServer builds the jwksserver binary, makes a CA and a TLS
// certificate for the server's network alias, and starts the server on the
// given Docker network. It serves 503 until SetDefault is called.
//
// The container runs the xion image (the same pinned Alpine base) with the
// binary copied in, so no extra image is pulled.
func StartJWKSServer(t *testing.T, ctx context.Context, cli *client.Client, networkID string) *JWKSServer {
	t.Helper()

	alias := "jwks-" + dockerutil.RandLowerCaseLetterString(8)
	caPEM, certPEM, keyPEM := jwksServerCerts(t, alias)
	binary := buildJWKSServer(t)

	image, err := GetXionImage()
	require.NoError(t, err)

	cc, err := cli.ContainerCreate(ctx,
		&container.Config{
			Image:      image,
			Entrypoint: []string{"/data/jwksserver"},
			Cmd:        []string{"-addr", jwksserver.DefaultAddr, "-dir", "/data"},
			User:       "0:0",
			Hostname:   alias,
			Labels:     map[string]string{dockerutil.CleanupLabel: t.Name()},
		},
		&container.HostConfig{},
		&network.NetworkingConfig{
			EndpointsConfig: map[string]*network.EndpointSettings{
				networkID: {Aliases: []string{alias}},
			},
		},
		nil,
		alias,
	)
	require.NoError(t, err)

	s := &JWKSServer{t: t, cli: cli, containerID: cc.ID, alias: alias, caPEM: caPEM}
	t.Cleanup(s.cleanup)

	require.NoError(t, s.copyFiles(ctx, map[string]tarFile{
		"jwksserver":        {content: binary, mode: 0o755},
		jwksserver.CertFile: {content: certPEM, mode: 0o644},
		jwksserver.KeyFile:  {content: keyPEM, mode: 0o600},
	}))
	require.NoError(t, cli.ContainerStart(ctx, cc.ID, container.StartOptions{}))
	t.Logf("JWKS server %s started (container %s)", s.URL(), cc.ID[:12])
	return s
}

// URL is the server's JWKS URL as the validators reach it.
func (s *JWKSServer) URL() string {
	return fmt.Sprintf("https://%s%s%s", s.alias, jwksserver.DefaultAddr, jwksserver.JWKSPath)
}

// CAPEM is the CA certificate that signed the server's certificate.
func (s *JWKSServer) CAPEM() []byte { return s.caPEM }

// SetDefault sets what every client without an override gets, and clears all
// per-client overrides.
func (s *JWKSServer) SetDefault(b jwksserver.Behaviour) {
	s.t.Helper()
	s.state = jwksserver.State{Default: b}
	s.writeState()
}

// SetForClients sets what the given client IPs get, keeping other overrides.
func (s *JWKSServer) SetForClients(ips []string, b jwksserver.Behaviour) {
	s.t.Helper()
	if s.state.Clients == nil {
		s.state.Clients = map[string]jwksserver.Behaviour{}
	}
	for _, ip := range ips {
		s.state.Clients[ip] = b
	}
	s.writeState()
}

// SeenClients returns the client IPs that have fetched from the server.
func (s *JWKSServer) SeenClients(ctx context.Context) []string {
	s.t.Helper()
	rc, _, err := s.cli.CopyFromContainer(ctx, s.containerID, "/data/"+jwksserver.SeenFile)
	if err != nil {
		// No request yet.
		return nil
	}
	defer rc.Close()
	tr := tar.NewReader(rc)
	_, err = tr.Next()
	require.NoError(s.t, err)
	bz, err := io.ReadAll(tr)
	require.NoError(s.t, err)
	ips, err := jwksserver.Seen(bz)
	require.NoError(s.t, err)
	return ips
}

func (s *JWKSServer) writeState() {
	s.t.Helper()
	bz, err := json.Marshal(s.state)
	require.NoError(s.t, err)
	require.NoError(s.t, s.copyFiles(context.Background(), map[string]tarFile{
		jwksserver.StateFile: {content: bz, mode: 0o644},
	}))
}

type tarFile struct {
	content []byte
	mode    int64
}

// copyFiles writes files into the container's /data directory.
func (s *JWKSServer) copyFiles(ctx context.Context, files map[string]tarFile) error {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	if err := tw.WriteHeader(&tar.Header{Name: "data/", Typeflag: tar.TypeDir, Mode: 0o755}); err != nil {
		return err
	}
	for name, f := range files {
		if err := tw.WriteHeader(&tar.Header{
			Name:    "data/" + name,
			Mode:    f.mode,
			Size:    int64(len(f.content)),
			ModTime: time.Now(),
		}); err != nil {
			return err
		}
		if _, err := tw.Write(f.content); err != nil {
			return err
		}
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return s.cli.CopyToContainer(ctx, s.containerID, "/", &buf, container.CopyToContainerOptions{})
}

func (s *JWKSServer) cleanup() {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if s.t.Failed() {
		if rc, err := s.cli.ContainerLogs(ctx, s.containerID, container.LogsOptions{ShowStdout: true, ShowStderr: true, Tail: "200"}); err == nil {
			var logs bytes.Buffer
			_, _ = stdcopy.StdCopy(&logs, &logs, rc)
			_ = rc.Close()
			s.t.Logf("JWKS server log (last 200 lines):\n%s", logs.String())
		}
	}
	_ = s.cli.ContainerRemove(ctx, s.containerID, container.RemoveOptions{Force: true})
}

// buildJWKSServer builds the jwksserver command as a static Linux binary for
// the host's architecture (the Docker daemon's, in CI and locally).
func buildJWKSServer(t *testing.T) []byte {
	t.Helper()
	_, thisFile, _, ok := runtime.Caller(0)
	require.True(t, ok)
	out := filepath.Join(t.TempDir(), "jwksserver")
	cmd := exec.Command("go", "build", "-trimpath", "-o", out, ".")
	cmd.Dir = filepath.Join(filepath.Dir(thisFile), "jwksserver", "cmd", "jwksserver")
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux", "GOARCH="+runtime.GOARCH)
	output, err := cmd.CombinedOutput()
	require.NoError(t, err, "go build jwksserver: %s", output)
	bz, err := os.ReadFile(out)
	require.NoError(t, err)
	return bz
}

// jwksServerCerts returns a CA certificate and a server certificate and key
// for host, all PEM encoded.
func jwksServerCerts(t *testing.T, host string) (caPEM, certPEM, keyPEM []byte) {
	t.Helper()
	now := time.Now()

	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "xion e2e JWKS CA"},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	require.NoError(t, err)
	caCert, err := x509.ParseCertificate(caDER)
	require.NoError(t, err)

	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	leafTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: host},
		DNSNames:     []string{host},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, caCert, &leafKey.PublicKey, caKey)
	require.NoError(t, err)
	leafKeyDER, err := x509.MarshalECPrivateKey(leafKey)
	require.NoError(t, err)

	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}),
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leafDER}),
		pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: leafKeyDER})
}

// ValidatorIPs returns each validator's IP address on the chain's Docker
// network, in validator order.
func ValidatorIPs(t *testing.T, ctx context.Context, cli *client.Client, networkID string, chain *cosmos.CosmosChain) []string {
	t.Helper()
	ips := make([]string, 0, len(chain.Validators))
	for _, v := range chain.Validators {
		info, err := cli.ContainerInspect(ctx, v.ContainerID())
		require.NoError(t, err)
		var ip string
		for _, ep := range info.NetworkSettings.Networks {
			if ep.NetworkID == networkID || strings.HasPrefix(networkID, ep.NetworkID) {
				ip = ep.IPAddress
			}
		}
		require.NotEmpty(t, ip, "validator %s has no address on network %s", v.Name(), networkID)
		ips = append(ips, ip)
	}
	return ips
}
