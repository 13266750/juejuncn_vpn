package host

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/catalog"
	"github.com/13266750/juejuncn_vpn/internal/engine"
)

// Exercise the production HTTP transport end-to-end over a pipe. Borrow
// only the ephemeral test TLS fixture. Nothing dials the external service.
func TestManagedProxyCONNECT(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "http://untrusted.example")
	fixture := httptest.NewTLSServer(http.NotFoundHandler())
	defer fixture.Close()
	pool := x509.NewCertPool()
	pool.AddCert(fixture.Certificate())
	for _, kind := range []string{catalog.SingBox, catalog.Xray} {
		t.Run(kind, func(t *testing.T) {
			h := newManagedHarness(t)
			h.save()
			assertManaged(t, h.switchTo(kind), "")
			h.opts.Now = time.Now
			done := make(chan struct{})
			var calls atomic.Int32
			h.network.dial = func(ctx context.Context, network, addr string) (net.Conn, error) {
				if network != "tcp4" || addr != "127.0.0.1:2080" || calls.Add(1) != 1 {
					t.Error("not the verified local entry")
					return nil, errors.New(syntheticMarker)
				}
				client, proxy := net.Pipe()
				go func() {
					defer close(done)
					defer proxy.Close()
					proxy.SetDeadline(time.Now().Add(4 * time.Second))
					connect, err := http.ReadRequest(bufio.NewReader(proxy))
					if err != nil || connect.Method != http.MethodConnect || connect.Host != "cp.cloudflare.com:443" || connect.Header.Get("Proxy-Authorization") != "" {
						t.Error("unexpected CONNECT")
						return
					}
					io.WriteString(proxy, "HTTP/1.1 200 Connection Established\r\n\r\n")
					tunnel := tls.Server(proxy, fixture.TLS.Clone())
					req, err := http.ReadRequest(bufio.NewReader(tunnel))
					if err != nil || req.Method != http.MethodGet || req.Host != "cp.cloudflare.com" || req.RequestURI != "/generate_204" {
						t.Error("unexpected HTTPS request")
						return
					}
					for _, k := range []string{"Cookie", "Referer", "Authorization", "User-Agent", "Proxy-Authorization", "Accept-Encoding"} {
						if req.Header.Get(k) != "" {
							t.Error("unwanted identifying header")
							return
						}
					}
					io.WriteString(tunnel, "HTTP/1.1 204 No Content\r\nConnection: close\r\n\r\n")
				}()
				return client, nil
			}
			h.network.roundTrip = func(tr *http.Transport, req *http.Request) (*http.Response, error) {
				if tr.TLSClientConfig != nil || req.URL.String() != proxyCheckURL {
					t.Error("unsafe TLS or changed URL")
				}
				// Trust just the fake peer, with normal certificate verification.
				tr.TLSClientConfig = &tls.Config{RootCAs: pool, ServerName: "127.0.0.1"}
				return tr.RoundTrip(req)
			}
			j := startManagedTest(t, h, TestRequest{Kind: ProxyHTTPS})
			v := finishedTest(t, h, j)
			awaitManaged(t, done)
			if calls.Load() != 1 || len(h.core.starts) != 1 || len(v.Results) != 1 {
				t.Fatal("extra test or proxy launch")
			}
			r := v.Results[0]
			if r.Stage != "proxy_https" || !r.ViaProxy || r.NodeID != "" || r.Scope != "当前策略路径" || r.LatencyMS == nil || r.Code != "" {
				t.Fatal("incorrect proxy classification")
			}
		})
	}
}

func TestManagedProxyClassification(t *testing.T) {
	h := newManagedHarness(t)
	h.start()
	var sent atomic.Int32
	for i, tc := range []struct {
		status    int
		size      int
		connected bool
		fail      error
		want      string
	}{
		{204, 0, false, nil, "proxy_failed"},
		{301, 0, true, nil, "unsafe_redirect"},
		{302, 0, true, nil, "unsafe_redirect"},
		{401, 0, true, nil, "unexpected_response"},
		{200, maxCheckBody + 1, true, nil, "response_limit"},
		{204, 1, true, nil, "unexpected_response"},
		{204, 0, true, errors.New(syntheticMarker), "proxy_failed"},
		{204, 0, true, context.DeadlineExceeded, "timeout"},
		{204, 0, true, &tls.CertificateVerificationError{Err: errors.New(syntheticMarker)}, "tls_failed"},
		{204, 0, true, nil, ""},
	} {
		h.network.roundTrip = func(tr *http.Transport, req *http.Request) (*http.Response, error) {
			sent.Add(1)
			u, err := tr.Proxy(req)
			end, ok := req.Context().Deadline()
			if err != nil || u.String() != "http://127.0.0.1:2080" || !ok || time.Until(end) > 8*time.Second ||
				req.URL.String() != proxyCheckURL || req.URL.RawQuery != "" || tr.MaxResponseHeaderBytes == 0 || !tr.DisableCompression || !tr.DisableKeepAlives {
				t.Error("wrong proxy, destination or HTTP limits")
			}
			if tc.connected {
				if tr.OnProxyConnectResponse(req.Context(), u, nil, &http.Response{StatusCode: 200}) != nil {
					t.Error("verified CONNECT declined")
				}
			}
			if tc.fail != nil {
				return nil, tc.fail
			}
			return &http.Response{StatusCode: tc.status, ContentLength: -1, Header: http.Header{"Location": {"https://target.example/" + syntheticMarker}},
				Body: io.NopCloser(strings.NewReader(strings.Repeat("x", tc.size)))}, nil
		}
		j := startManagedTest(t, h, TestRequest{Kind: ProxyHTTPS})
		v := finishedTest(t, h, j)
		r := v.Results[0]
		if r.Code != tc.want || (r.LatencyMS != nil) != (tc.want == "") || r.ViaProxy != tc.connected || r.NodeID != "" || sent.Load() != int32(i+1) {
			t.Fatalf("bad proxy result at case %d", i)
		}
	}
}

func TestManagedProxyRejectsChangedOwner(t *testing.T) {
	for _, lostAt := range []int32{1, 2, 3} {
		h := newManagedHarness(t)
		h.start()
		var checks, dials atomic.Int32
		h.core.verify = func(_ string, l engine.Listener) bool { return l.Purpose == engine.Mixed && checks.Add(1) < lostAt }
		h.network.dial = func(context.Context, string, string) (net.Conn, error) {
			dials.Add(1)
			return connectedPipe(), nil
		}
		job := startManagedTest(t, h, TestRequest{Kind: ProxyHTTPS})
		r := finishedTest(t, h, job).Results[0]
		if r.Code != "owner_unknown" || r.ViaProxy || r.LatencyMS != nil || (dials.Load() == 1) != (lostAt == 3) {
			t.Fatal("unconfirmed proxy owner")
		}
	}
}

func TestManagedProxyDeadlineAndCancel(t *testing.T) {
	h := newManagedHarness(t)
	h.start()
	synctest.Test(t, func(t *testing.T) {
		h.network.roundTrip = func(_ *http.Transport, r *http.Request) (*http.Response, error) {
			<-r.Context().Done()
			return nil, r.Context().Err()
		}
		for _, cancel := range []bool{true, false} {
			job := startManagedTest(t, h, TestRequest{Kind: ProxyHTTPS})
			synctest.Wait()
			if cancel {
				v, p := h.CancelJob(t.Context(), job.Generation, job.ID)
				assertManaged(t, p, "")
				if v.State != "canceled" || v.Results[0].Code != "canceled" {
					t.Fatal("pending HTTPS not canceled")
				}
				continue
			}
			time.Sleep(8 * time.Second)
			synctest.Wait()
			v := finishedTest(t, h, job)
			if v.Results[0].Code != "timeout" || v.Results[0].LatencyMS != nil {
				t.Fatal("proxy deadline")
			}
		}
	})
}
