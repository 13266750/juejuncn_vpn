package host

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/catalog"
)

// Only these fixed errors cross the fetch boundary. A transport error may
// contain the entire locator, so it is never wrapped or returned.
type sourceFailure string

func (e sourceFailure) Error() string { return string(e) }

// Keep only the number. The server controls the reason phrase and body.
type sourceStatus int

func (s sourceStatus) failed() bool {
	// A partial representation must never replace a complete subscription.
	return s >= 100 && s < 200 || s == http.StatusPartialContent || s >= 300 && s <= 599
}

func (s sourceStatus) Error() string {
	if s >= 300 && s < 400 {
		return "source_redirect"
	}
	return "source_status"
}

// FetchSubscription is installed by the desktop, never bound to WebView.
// The caller owns the overall preview deadline and the uncommitted bytes.
func FetchSubscription(ctx context.Context, src catalog.Source) ([]byte, error) {
	return (probeNetwork{}).fetchSubscription(ctx, src)
}

func (n probeNetwork) fetchSubscription(ctx context.Context, src catalog.Source) ([]byte, error) {
	if !catalog.Locator(src.Locator) {
		return nil, sourceFailure("source_address")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, src.Locator, nil)
	if err != nil {
		return nil, sourceFailure("source_address")
	}
	req.Header.Set("Accept", "text/plain, */*;q=0.8")
	req.Header.Set("User-Agent", "juejuncn_vpn")
	// Use system roots and the original hostname for TLS. Resolve once,
	// reject the whole answer set if any address is unsafe, dial a literal.
	tr := &http.Transport{
		DisableKeepAlives: true, MaxResponseHeaderBytes: 64 << 10,
		TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: 15 * time.Second,
		DialContext: func(_ context.Context, _, address string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(address)
			if err != nil {
				return nil, sourceFailure("source_address")
			}
			p, err := strconv.Atoi(port)
			if err != nil {
				return nil, sourceFailure("source_address")
			}
			dst, code := n.address(ctx, testEndpoint{server: strings.ToLower(host), port: p, tcp: true})
			switch code {
			case "":
				return n.dialContext(ctx, "tcp", dst)
			case "unsafe_address":
				return nil, sourceFailure("source_address")
			case "timeout":
				return nil, sourceFailure("source_timeout")
			default:
				return nil, sourceFailure("source_unavailable")
			}
		},
	}
	defer tr.CloseIdleConnections()
	send := n.roundTrip
	if send == nil {
		send = (*http.Transport).RoundTrip
	}
	// A single RoundTrip never follows redirects or consults a cookie jar.
	resp, err := send(tr, req)
	if resp != nil && resp.Body != nil {
		defer resp.Body.Close()
	}
	if err != nil {
		var failure sourceFailure
		if errors.As(err, &failure) {
			return nil, failure
		}
		switch probeFailure(err, "") {
		case "tls_failed":
			return nil, sourceFailure("source_tls")
		case "timeout":
			return nil, sourceFailure("source_timeout")
		}
		return nil, sourceFailure("source_unavailable")
	}
	if resp == nil || resp.StatusCode < 100 || resp.StatusCode > 599 {
		return nil, sourceFailure("source_unavailable")
	}
	if status := sourceStatus(resp.StatusCode); status.failed() {
		return nil, status
	}
	if resp.Body == nil || resp.StatusCode == http.StatusNoContent || resp.StatusCode == http.StatusResetContent {
		return nil, sourceFailure("source_unavailable")
	}
	if resp.ContentLength > catalog.MaxBytes {
		return nil, sourceFailure("input_limit")
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, catalog.MaxBytes+1))
	if err != nil || len(body) == 0 {
		return nil, sourceFailure("source_unavailable")
	}
	if len(body) > catalog.MaxBytes {
		return nil, sourceFailure("input_limit")
	}
	return body, nil
}
