package corestore

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
)

// Approximate the decoded size of the two upstream responses without
// retaining release notes, publisher data or signed URLs from the network.
func TestOfficialLargeReleasePages(t *testing.T) {
	for _, tc := range []struct {
		kind            Kind
		bytesPerRelease int
		versions        []string
	}{
		{SingBox, 285000, []string{"1.14.13", "1.14.12"}},
		{Xray, 108000, []string{"26.12.31", "26.12.22", "26.11.9"}},
	} {
		t.Run(string(tc.kind), func(t *testing.T) {
			m := manager(t)
			p, _ := provider(tc.kind)
			type row struct {
				remoteRelease
				Body   string         `json:"body"`
				Author map[string]any `json:"author"`
			}
			batch := make([]row, 20)
			for j := range batch {
				g := remote(tc.kind, "1.15.0-beta."+strconv.Itoa(j+1), nil)
				*g.Prerelease = true
				if j%2 == 1 && j/2 < len(tc.versions) {
					v := tc.versions[j/2]
					g = remote(tc.kind, v, []byte("synthetic"))
					g.Assets = append(g.Assets, remoteAsset{ID: 18, Name: p.asset(v) + ".dgst"}, remoteAsset{ID: 19, Name: "other-platform.zip"})
				} else if j == 0 {
					g = remote(tc.kind, tc.versions[0], nil)
					*g.Draft = true
				} else if j == 2 {
					g = remote(tc.kind, tc.versions[0], nil)
					*g.Prerelease = true
				}
				batch[j] = row{g, strings.Repeat("a", tc.bytesPerRelease), map[string]any{"id": j + 1, "labels": []string{"fixture"}}}
			}
			decoded, err := json.Marshal(batch)
			must(t, err)
			if len(decoded) > 8<<20 || len(decoded) < 2<<20 {
				t.Fatal("invalid release size fixture")
			}
			loopback(t, m, func(w http.ResponseWriter, req *http.Request) {
				if req.URL.Path != "/repos/"+p.repo+"/releases" || req.URL.RawQuery != "per_page=20" || req.Header.Get("Accept-Encoding") != "gzip" {
					t.Error("unexpected release page or encoding")
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				w.Header().Set("Content-Encoding", "gzip")
				z := gzip.NewWriter(w)
				_, _ = z.Write(decoded)
				_ = z.Close()
			})
			r := m.Managed()
			r.api.Transport = m.api.Transport
			got, i := r.Available(t.Context(), tc.kind)
			expect(t, i, "")
			if got.Truncated || len(got.Items) != len(tc.versions) {
				t.Fatal("draft or prerelease changed stable results")
			}
			for j, v := range tc.versions {
				o := got.Items[j]
				if o.Version != v || o.Tag != "v"+v || o.AssetName != p.asset(v) || o.id != 17 || !validDigest(o.digest) {
					t.Fatal("incorrect stable tag, order or asset")
				}
				expect(t, o.Blocked, Unverified)
			}
			t.Logf("decoded bytes=%d releases=%d stable=%d", len(decoded), len(batch), len(got.Items))
		})
	}
}

func TestOfficialSecondPageInterrupted(t *testing.T) {
	for _, want := range []Code{Canceled, TimedOut} {
		t.Run(string(want), func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			r := manager(t).Managed()
			calls := 0
			r.api.Transport = roundTrip(func(req *http.Request) (*http.Response, error) {
				calls++
				if calls == 1 {
					res := apiResponse(t, []remoteRelease{remote(SingBox, "1.14.13", []byte("fixture"))})
					res.Header.Set("Link", "<ignored>; rel=\"next\"")
					return res, nil
				}
				if want == Canceled {
					cancel()
					return nil, req.Context().Err()
				}
				return nil, context.DeadlineExceeded
			})
			out, i := r.Available(ctx, SingBox)
			expect(t, i, want)
			if calls != 2 || out.Items != nil || out.Truncated {
				t.Fatal("interrupted page returned a partial list or retried")
			}
		})
	}
}

func TestOfficialRejectsExcessRowsAndCrossPageDuplicates(t *testing.T) {
	for _, duplicate := range []bool{false, true} {
		r := manager(t).Managed()
		calls := 0
		r.api.Transport = roundTrip(func(req *http.Request) (*http.Response, error) {
			calls++
			if !duplicate {
				return apiResponse(t, make([]remoteRelease, 21)), nil
			}
			res := apiResponse(t, []remoteRelease{remote(Xray, "26.12.31", []byte("fixture"))})
			if calls == 1 {
				res.Header.Set("Link", "<ignored>; rel=\"next\"")
			}
			return res, nil
		})
		out, i := r.Available(t.Context(), Xray)
		expect(t, i, InvalidRelease)
		if out.Items != nil || duplicate && calls != 2 || !duplicate && calls != 1 {
			t.Fatal("unexpected partial list or page count")
		}
	}
}
