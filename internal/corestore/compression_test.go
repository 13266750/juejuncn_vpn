package corestore

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
)

// Use Go's real gzip negotiation with a loopback-only test transport.
func loopback(t *testing.T, m *Manager, handler http.HandlerFunc) {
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
	m.api.Transport = local
	m.assets.Transport = local
}

func TestReleaseCompressionAndAssetEncoding(t *testing.T) {
	m := manager(t)
	data := fixture(t)
	g := release(baselineTag, data)
	list, err := json.Marshal([]githubRelease{g})
	must(t, err)
	tag, err := json.Marshal(g)
	must(t, err)
	loopback(t, m, func(w http.ResponseWriter, r *http.Request) {
		var body []byte
		switch r.URL.Path {
		case "/repos/throneproj/Throne/releases":
			body = list
		case "/repos/throneproj/Throne/releases/tags/" + baselineTag:
			body = tag
		case "/throneproj/Throne/releases/download/" + baselineTag + "/" + g.Assets[0].Name:
			if r.Header.Get("Accept-Encoding") != "identity" {
				t.Error("ZIP request must preserve the original asset bytes")
			}
			w.Write(data)
			return
		default:
			t.Error("unexpected request")
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.Header.Get("Accept-Encoding") != "gzip" {
			t.Error("API request did not negotiate gzip")
		}
		w.Header().Set("Content-Encoding", "gzip")
		z := gzip.NewWriter(w)
		z.Write(body)
		z.Close()
	})
	items, i := m.Available(t.Context())
	expect(t, i, "")
	if len(items) != 1 || items[0].Tag != baselineTag {
		t.Fatal("compressed list was not decoded")
	}
	core, i := m.Install(t.Context(), items[0].Tag, nil)
	expect(t, i, "")
	if core.Tag != baselineTag {
		t.Fatal("compressed tag lookup did not install the expected version")
	}
}

func TestDecodedReleaseLimit(t *testing.T) {
	for _, n := range []int{maxResponseSize, maxResponseSize + 1} {
		t.Run(strconv.Itoa(n), func(t *testing.T) {
			m := manager(t)
			var encoded bytes.Buffer
			z := gzip.NewWriter(&encoded)
			// Both prefixes are valid JSON. Only the decoded size differs.
			_, err := z.Write([]byte("[]"))
			must(t, err)
			_, err = z.Write(bytes.Repeat([]byte(" "), n-2))
			must(t, err)
			must(t, z.Close())
			if encoded.Len() >= maxResponseSize {
				t.Fatal("fixture did not compress")
			}
			loopback(t, m, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Encoding", "gzip")
				w.Header().Set("Content-Length", strconv.Itoa(encoded.Len()))
				w.Write(encoded.Bytes())
			})
			items, i := m.Available(t.Context())
			managed := m.Managed()
			managed.api.Transport = m.api.Transport
			releases, managedIssue := managed.Available(t.Context(), SingBox)
			if n > maxResponseSize {
				expect(t, i, InvalidRelease)
				expect(t, managedIssue, InvalidRelease)
				if items != nil || releases.Items != nil {
					t.Fatal("oversized response returned a partial list")
				}
			} else {
				expect(t, i, "")
				expect(t, managedIssue, "")
			}
		})
	}
}
