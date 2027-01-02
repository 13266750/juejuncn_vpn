package host

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/catalog"
)

// Private injection points for offline tests. No public API accepts an
// address, port, client, request headers, resolver or proxy override.
type probeNetwork struct {
	lookup    func(context.Context, string, string) ([]netip.Addr, error)
	dial      func(context.Context, string, string) (net.Conn, error)
	roundTrip func(*http.Transport, *http.Request) (*http.Response, error)
}

func (n probeNetwork) dialContext(ctx context.Context, network, address string) (net.Conn, error) {
	if n.dial != nil {
		return n.dial(ctx, network, address)
	}
	return (&net.Dialer{}).DialContext(ctx, network, address)
}

func probeFailure(err error, fallback string) string {
	var n net.Error
	var cert *tls.CertificateVerificationError
	switch {
	case errors.Is(err, context.DeadlineExceeded) || errors.As(err, &n) && n.Timeout():
		return "timeout"
	case errors.As(err, &cert):
		return "tls_failed"
	default:
		return fallback
	}
}

// Azure's platform virtual IP is special despite passing ordinary global
// unicast checks. Also reject zones before unmapping IPv4.
func publicProbeIP(ip netip.Addr) bool {
	if !ip.IsValid() || ip.Zone() != "" {
		return false
	}
	s := ip.Unmap().String()
	return catalog.Server(s) && s != "168.63.129.16"
}

// Validate every DNS answer, then dial one literal. A second lookup at
// connect time could change the destination.
func (n probeNetwork) address(ctx context.Context, e testEndpoint) (string, string) {
	if !e.tcp || !catalog.Server(e.server) || e.port < 1 || e.port > 65535 {
		return "", "unsafe_address"
	}
	ip, err := netip.ParseAddr(e.server)
	addrs := []netip.Addr{ip}
	if err != nil {
		lookup := n.lookup
		if lookup == nil {
			lookup = net.DefaultResolver.LookupNetIP
		}
		addrs, err = lookup(ctx, "ip", e.server+".")
		if err != nil || len(addrs) == 0 {
			return "", probeFailure(err, "resolve_failed")
		}
	}
	for _, a := range addrs {
		if !publicProbeIP(a) {
			return "", "unsafe_address"
		}
	}
	return net.JoinHostPort(addrs[0].Unmap().String(), strconv.Itoa(e.port)), ""
}

func (m *ManagedCoordinator) connectTCP(ctx context.Context, r *managedRun, e testEndpoint, result *TestResult) {
	if !m.testReady(ctx, r) {
		result.Code = "stale_generation"
		return
	}
	address, code := m.network.address(ctx, e)
	if code != "" {
		result.Stage, result.Code = "resolve", code
		return
	}
	if !m.testReady(ctx, r) {
		result.Code = "stale_generation"
		return
	}
	start := m.opts.Now()
	conn, err := m.network.dialContext(ctx, "tcp", address)
	if err != nil || conn == nil {
		result.Code = probeFailure(err, "connect_failed")
		return
	}
	defer conn.Close()
	result.LatencyMS = m.elapsed(start)
}

const (
	proxyCheckURL = "https://cp.cloudflare.com/generate_204"
	maxCheckBody  = 1024
)

func (m *ManagedCoordinator) verifyProxy(ctx context.Context, r *managedRun, result *TestResult) {
	status, body := m.proxyResponse(ctx, r, proxyCheckURL, result)
	if result.Code == "" && (status != http.StatusNoContent || len(body) != 0) {
		result.Code, result.LatencyMS = "unexpected_response", nil
	}
}

// Only trusted Go callers choose the fixed HTTPS target. CONNECT proves the
// local entry, not which outbound a general policy selected.
func (m *ManagedCoordinator) proxyResponse(ctx context.Context, r *managedRun, target string, result *TestResult) (int, []byte) {
	owns := func() bool {
		return m.testReady(ctx, r) && m.engine.VerifyListener(ctx, r.generation, r.http)
	}
	if !owns() {
		result.Code = "owner_unknown"
		return 0, nil
	}
	loopback := r.http.Address()
	proxy := &url.URL{Scheme: "http", Host: loopback}
	var connected, revoked atomic.Bool
	t := &http.Transport{
		Proxy:             http.ProxyURL(proxy),
		DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: 16 << 10,
		TLSHandshakeTimeout: 8 * time.Second, ResponseHeaderTimeout: 8 * time.Second,
		DialContext: func(_ context.Context, _, address string) (net.Conn, error) {
			if address != loopback || !owns() {
				revoked.Store(true)
				return nil, errors.New("owner_unknown")
			}
			conn, err := m.network.dialContext(ctx, "tcp4", loopback)
			if err != nil {
				return nil, err
			}
			if !owns() {
				revoked.Store(true)
				conn.Close()
				return nil, errors.New("owner_unknown")
			}
			return conn, nil
		},
		OnProxyConnectResponse: func(_ context.Context, u *url.URL, _ *http.Request, resp *http.Response) error {
			if u.Scheme != "http" || u.Host != loopback || !owns() {
				revoked.Store(true)
				return errors.New("owner_unknown")
			}
			connected.Store(resp.StatusCode == http.StatusOK)
			return nil
		},
	}
	defer t.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil || (target != proxyCheckURL && target != egressCheckURL) {
		result.Code = "proxy_failed"
		return 0, nil
	}
	req.Header.Set("User-Agent", "")
	// One RoundTrip never follows a redirect and carries no cookie jar.
	start := m.opts.Now()
	send := m.network.roundTrip
	if send == nil {
		send = (*http.Transport).RoundTrip
	}
	resp, err := send(t, req)
	if resp != nil && resp.Body != nil {
		defer resp.Body.Close()
	}
	if revoked.Load() || !owns() {
		result.Code = "owner_unknown"
		return 0, nil
	}
	result.ViaProxy = connected.Load()
	switch {
	case err != nil || resp == nil || resp.Body == nil || !result.ViaProxy:
		result.Code = probeFailure(err, "proxy_failed")
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		result.Code = "unsafe_redirect"
	case resp.ContentLength > maxCheckBody:
		result.Code = "response_limit"
	default:
		body, err := io.ReadAll(io.LimitReader(resp.Body, maxCheckBody+1))
		switch {
		case err != nil:
			result.Code = probeFailure(err, "response_failed")
		case len(body) > maxCheckBody:
			result.Code = "response_limit"
		case !owns():
			result.Code = "owner_unknown"
		default:
			result.LatencyMS = m.elapsed(start)
			return resp.StatusCode, body
		}
	}
	return 0, nil
}
