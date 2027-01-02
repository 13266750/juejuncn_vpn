package host

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"testing"

	"github.com/13266750/juejuncn_vpn/internal/catalog"
)

func TestSubscriptionAddressPreview(t *testing.T) {
	h := newManagedHarness(t)
	s := boundService(h.ManagedCoordinator)
	r := requestFor(s)
	src := managedInput("offline")
	in := []ImportInput{{Format: catalog.Links, Subscription: src.Options.Subscription}}
	calls := 0
	n := probeNetwork{roundTrip: func(tr *http.Transport, req *http.Request) (*http.Response, error) {
		calls++
		if tr.Proxy != nil || tr.TLSClientConfig != nil || req.Method != http.MethodGet || req.URL.Scheme != "https" || req.URL.String() != src.Options.Subscription {
			t.Fatal("unexpected subscription transport")
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(string(src.Data)))}, nil
	}}
	h.opts.Fetch = n.fetchSubscription
	preview := bindingData(t, s.PreviewImport(t.Context(), r, in))
	if len(preview.Nodes) != 1 || len(bindingData(t, s.Sources(r))) != 0 || calls != 1 {
		t.Fatal("preview must fetch once and leave storage untouched")
	}
	checkLinks := func(r ManagedRequest, previewID string) {
		t.Helper()
		links := s.CatalogLinks(r, preview.Profile.ID, previewID)
		if links.Issue.Code != "" || links.Data == nil || len(*links.Data) != 2 ||
			(*links.Data)[preview.Profile.SourceIDs[0]] != src.Options.Subscription || (*links.Data)[preview.Nodes[0].ID] != string(src.Data) {
			t.Fatal("display links did not match the accepted input")
		}
	}
	checkLinks(r, preview.ID)
	bindingError(t, s.CatalogLinks(r, "", preview.ID), "preview_expired")
	bindingError(t, s.CatalogLinks(r, "wrong", preview.ID), "preview_expired")
	bindingData(t, s.CommitImport(t.Context(), r, preview.ID))
	r = requestFor(s)
	bindingError(t, s.CatalogLinks(r, preview.Profile.ID, preview.ID), "preview_expired")
	checkLinks(r, "")
	sources := s.CatalogLinks(r, "", "")
	if sources.Data == nil || len(*sources.Data) != 1 || (*sources.Data)[preview.Profile.SourceIDs[0]] != src.Options.Subscription {
		t.Fatal("saved sources must expose only their addresses")
	}
	if len(bindingData(t, s.Sources(requestFor(s)))) != 1 || calls != 1 {
		t.Fatal("commit must consume the preview without fetching again")
	}
}

func TestSubscriptionFetchFailures(t *testing.T) {
	h := newManagedHarness(t)
	s := boundService(h.ManagedCoordinator)
	r := requestFor(s)
	src := managedInput("offline")
	in := []ImportInput{{Format: catalog.Links, Subscription: src.Options.Subscription}}
	for _, tc := range []struct {
		status, size int
		err          error
		code         string
	}{
		{0, 0, context.DeadlineExceeded, "source_timeout"},
		{0, 0, errors.New(syntheticMarker), "source_unavailable"},
		{0, 0, &tls.CertificateVerificationError{Err: errors.New(syntheticMarker)}, "source_tls"},
		{302, 0, nil, "source_redirect"},
		{403, 0, nil, "source_status"},
		{200, 0, nil, "source_unavailable"},
		{200, catalog.MaxBytes + 1, nil, "input_limit"},
	} {
		n := probeNetwork{roundTrip: func(*http.Transport, *http.Request) (*http.Response, error) {
			if tc.err != nil {
				return nil, tc.err
			}
			return &http.Response{StatusCode: tc.status, ContentLength: -1, Body: io.NopCloser(strings.NewReader(strings.Repeat("x", tc.size)))}, nil
		}}
		h.opts.Fetch = n.fetchSubscription
		bindingError(t, s.PreviewImport(t.Context(), r, in), tc.code)
		if h.current().Revision != r.ExpectedRevision {
			t.Fatal("failed fetch changed revision")
		}
	}
}

func TestSubscriptionRejectsLocalAnswers(t *testing.T) {
	n := probeNetwork{
		lookup: func(context.Context, string, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.IPv6Loopback()}, nil
		},
		dial: func(context.Context, string, string) (net.Conn, error) {
			t.Error("local destination dialed")
			return nil, errors.New("blocked")
		},
	}
	_, err := n.fetchSubscription(t.Context(), catalog.Source{Locator: "https://subscription.invalid/"})
	if err != sourceFailure("source_address") {
		t.Fatal("unsafe DNS response accepted")
	}
}

func TestSubscriptionHTTPResponses(t *testing.T) {
	src := managedInput("offline")
	for _, status := range []int{200, 203, 204, 206, 302, 403, 404, 500} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			h := newManagedHarness(t)
			s := boundService(h.ManagedCoordinator)
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if !strings.Contains(r.Header.Get("Accept"), "text/plain") || r.UserAgent() != "juejuncn_vpn" {
					w.WriteHeader(http.StatusNotAcceptable)
					return
				}
				for _, key := range []string{"Authorization", "Cookie", "Proxy-Authorization", "Referer"} {
					if r.Header.Get(key) != "" {
						t.Error("unexpected request metadata")
					}
				}
				w.WriteHeader(status)
				if status != http.StatusNoContent {
					_, _ = w.Write(src.Data)
				}
			}))
			defer server.Close()
			n := probeNetwork{roundTrip: func(tr *http.Transport, req *http.Request) (*http.Response, error) {
				// Only the fixture changes the destination and trust roots.
				req.URL.Host = server.Listener.Addr().String()
				tr.DialContext = nil
				tr.TLSClientConfig = server.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
				return tr.RoundTrip(req)
			}}
			h.opts.Fetch = n.fetchSubscription
			out := s.PreviewImport(t.Context(), requestFor(s), []ImportInput{{Format: catalog.Links, Subscription: src.Options.Subscription}})
			switch status {
			case 200, 203:
				if len(bindingData(t, out).Nodes) != 1 {
					t.Fatal("complete representation rejected")
				}
				return
			case 204:
				bindingError(t, out, "source_unavailable")
				return
			case 302:
				bindingError(t, out, "source_redirect")
			default:
				bindingError(t, out, "source_status")
			}
			if out.Issue.Status != status || out.Issue.Detail != "" || !strings.HasSuffix(out.Issue.Hint, "HTTP "+strconv.Itoa(status)) {
				t.Fatal("expected only the numeric HTTP status")
			}
		})
	}
}

func TestSubscriptionStatusBoundary(t *testing.T) {
	for _, p := range []Issue{
		{Code: "source_status", Status: 200}, {Code: "source_status", Status: 302},
		{Code: "source_status", Status: 888}, {Code: "source_redirect", Status: 403},
		{Code: "source_tls", Status: 404}, {Code: "config_invalid", Status: 500},
	} {
		p.Detail, p.Hint = syntheticMarker, syntheticMarker
		got := publicIssue(p)
		checkManagedSafe(t, got)
		if got.Status != 0 || strings.Contains(got.Hint, "HTTP ") {
			t.Fatal("unrelated or out-of-range status exposed")
		}
	}
}

func TestSubscriptionTLS(t *testing.T) {
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "fixture")
	}))
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.StartTLS()
	defer server.Close()
	for _, trusted := range []bool{false, true} {
		n := probeNetwork{roundTrip: func(tr *http.Transport, r *http.Request) (*http.Response, error) {
			if tr.TLSClientConfig != nil {
				t.Fatal("production TLS override")
			}
			tr.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
			}
			if trusted {
				roots := x509.NewCertPool()
				roots.AddCert(server.Certificate())
				tr.TLSClientConfig = &tls.Config{RootCAs: roots}
			}
			return tr.RoundTrip(r)
		}}
		body, err := n.fetchSubscription(t.Context(), catalog.Source{Locator: "https://example.com/"})
		if trusted && (err != nil || string(body) != "fixture") || !trusted && (err != sourceFailure("source_tls") || len(body) != 0) {
			t.Fatal("unexpected TLS verification result")
		}
	}
}
