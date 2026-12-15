package fetcher

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"syscall"
	"time"
)

// errAddressNotAllowed is returned when a request would connect to a
// non-public address while private networks are not allowed.
var errAddressNotAllowed = errors.New("address not allowed")

// maxRedirects is the most redirects one fetch follows.
const maxRedirects = 3

// publicAddress reports whether ip is a public unicast address.
func publicAddress(ip netip.Addr) bool {
	ip = ip.Unmap()
	return ip.IsValid() &&
		!ip.IsLoopback() &&
		!ip.IsPrivate() &&
		!ip.IsLinkLocalUnicast() &&
		!ip.IsLinkLocalMulticast() &&
		!ip.IsInterfaceLocalMulticast() &&
		!ip.IsMulticast() &&
		!ip.IsUnspecified() &&
		!sharedOrReserved(ip)
}

// sharedOrReserved covers ranges that netip does not classify: carrier-grade
// NAT (100.64.0.0/10), IPv4 benchmarking (198.18.0.0/15), "this network"
// (0.0.0.0/8), IETF protocol assignments (192.0.0.0/24) and reserved space
// (240.0.0.0/4).
func sharedOrReserved(ip netip.Addr) bool {
	for _, p := range blockedPrefixes {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

var blockedPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("64:ff9b:1::/48"),
}

// newDialer returns a dialer that refuses non-public addresses unless
// allowPrivate is set. The check runs on the resolved address right before
// connecting, so a DNS answer cannot steer the fetcher to an internal host.
func newDialer(timeout time.Duration, allowPrivate bool) *net.Dialer {
	d := &net.Dialer{Timeout: timeout, KeepAlive: 30 * time.Second}
	if allowPrivate {
		return d
	}
	d.Control = func(_, address string, _ syscall.RawConn) error {
		ap, err := netip.ParseAddrPort(address)
		if err != nil {
			return fmt.Errorf("%w: %s", errAddressNotAllowed, address)
		}
		if !publicAddress(ap.Addr()) {
			return fmt.Errorf("%w: %s", errAddressNotAllowed, ap.Addr())
		}
		return nil
	}
	return d
}

// newHTTPClient builds the fetcher's HTTP client from cfg: TLS 1.2 or later
// with the system roots plus cfg.ExtraCAFile, the address-checking dialer,
// HTTPS-only redirects (at most maxRedirects) and the request timeout.
//
// Proxies from the environment (HTTPS_PROXY and friends) are used only when
// cfg.AllowPrivateNetworks is set. Through a proxy the dialer sees the
// proxy's address, not the JWKS host's, so it could no longer keep requests
// (or redirects) away from internal hosts the proxy can reach.
func newHTTPClient(cfg Config) (*http.Client, error) {
	roots, err := x509.SystemCertPool()
	if err != nil || roots == nil {
		roots = x509.NewCertPool()
	}
	if cfg.ExtraCAFile != "" {
		pem, err := os.ReadFile(cfg.ExtraCAFile)
		if err != nil {
			return nil, fmt.Errorf("read extra-ca-file: %w", err)
		}
		if !roots.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("extra-ca-file %s holds no PEM certificates", cfg.ExtraCAFile)
		}
	}

	var proxy func(*http.Request) (*url.URL, error)
	if cfg.AllowPrivateNetworks {
		proxy = http.ProxyFromEnvironment
	}
	transport := &http.Transport{
		Proxy:                 proxy,
		DialContext:           newDialer(cfg.Timeout, cfg.AllowPrivateNetworks).DialContext,
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots},
		TLSHandshakeTimeout:   cfg.Timeout,
		ResponseHeaderTimeout: cfg.Timeout,
		MaxIdleConns:          16,
		IdleConnTimeout:       90 * time.Second,
		ForceAttemptHTTP2:     true,
	}
	return &http.Client{
		Transport:     transport,
		Timeout:       cfg.Timeout,
		CheckRedirect: checkRedirect,
	}, nil
}

// checkRedirect allows at most maxRedirects redirects, all to https.
func checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) > maxRedirects {
		return fmt.Errorf("stopped after %d redirects", maxRedirects)
	}
	if req.URL.Scheme != "https" {
		return fmt.Errorf("redirect to non-https URL %s", req.URL.Redacted())
	}
	return nil
}
