package corestore

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// Use Go's real gzip negotiation with a loopback-only test transport.
func loopback(t *testing.T, registry *Registry, handler http.HandlerFunc) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	tr := &http.Transport{}
	t.Cleanup(tr.CloseIdleConnections)
	local := roundTrip(func(req *http.Request) (*http.Response, error) {
		r := req.Clone(req.Context())
		r.URL.Scheme = "http"
		r.URL.Host = server.Listener.Addr().String()
		r.Host = r.URL.Host
		return tr.RoundTrip(r)
	})
	registry.api.Transport = local
}

func TestManagedAssetResponse(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*http.Response)
		want   Code
	}{
		{"encoded", func(r *http.Response) { r.Header.Set("Content-Encoding", "gzip") }, InvalidSize},
		{"decoded", func(r *http.Response) { r.Uncompressed = true }, InvalidSize},
		{"wrong size", func(r *http.Response) { r.ContentLength++ }, InvalidSize},
		{"rate limited", func(r *http.Response) {
			r.StatusCode = http.StatusForbidden
			r.Header.Set("X-RateLimit-Remaining", "0")
		}, RateLimited},
	} {
		t.Run(tc.name, func(t *testing.T) {
			registry := manager(t).Managed()
			data := managedZip(t, Xray, "1.0.0")
			offer := serveManaged(t, registry, Xray, "1.0.0", data)
			registry.assets.Transport = roundTrip(func(req *http.Request) (*http.Response, error) {
				if req.Header.Get("Accept-Encoding") != "identity" {
					t.Fatal("asset must request the original bytes")
				}
				res := response(http.StatusOK, data)
				tc.change(res)
				return res, nil
			})
			_, i := registry.Install(t.Context(), offer, nil)
			expect(t, i, tc.want)
			state, i := registry.Installed(t.Context(), Xray)
			expect(t, i, "")
			if state.Revision != 0 || len(state.Installed) != 0 {
				t.Fatal("rejected response changed the manifest")
			}
		})
	}
}
