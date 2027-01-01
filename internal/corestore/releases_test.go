package corestore

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestAvailable(t *testing.T) {
	m := manager(t)
	calls := 0
	m.api.Transport = roundTrip(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.Method != "GET" || req.UserAgent() == "" || req.Header.Get("Accept") != "application/vnd.github+json" {
			t.Fatal("missing GitHub request headers")
		}
		makeRelease := func(s string) githubRelease {
			g := release(s, []byte("asset"))
			g.PublishedAt = time.Date(2026, 11, 15, 0, 0, 0, 0, time.UTC)
			return g
		}
		switch req.URL.String() {
		case releasesURL + "?per_page=100":
			draft, pre, other := makeRelease("2.0.0"), makeRelease("1.9.0"), makeRelease("1.8.0")
			draft.Draft = true
			pre.Prerelease = true
			other.Assets[0].Name = "Throne-1.8.0-windows-arm64.zip"
			baseline := makeRelease("v1.5.0")
			baseline.Assets[0].Name = "Throne-1.5.0-windows64.zip"
			baseline.Assets[0].URL = assetURL(baseline.Tag, baseline.Assets[0].Name)
			baseline.PublishedAt = baseline.PublishedAt.Add(time.Hour)
			res := apiResponse(t, []githubRelease{draft, pre, other, baseline, makeRelease("1.3.9"), makeRelease("nightly"), makeRelease("1.4.0")})
			res.Header.Set("Link", `</untrusted>; rel="next"`)
			return res, nil
		case releasesURL + "?per_page=100&page=2":
			g := makeRelease("1.10.0")
			g.Assets[0].Digest = ""
			return apiResponse(t, []githubRelease{makeRelease("1.4.0"), g}), nil
		}
		t.Fatal("unexpected endpoint")
		return nil, nil
	})
	list, i := m.Available(t.Context())
	expect(t, i, "")
	if calls != 2 || len(list) != 5 {
		t.Fatal("incorrect filtering or pagination")
	}
	for j, tag := range []string{"v1.5.0", "1.10.0", "1.4.0", "1.3.9", "nightly"} {
		r := list[j]
		if r.Tag != tag || r.Supported != (j < 3) || r.VerifiedBaseline != (j == 0) ||
			r.Name == "" || r.Size != 5 || (r.digest == "") != (j == 1) {
			t.Errorf("wrong release metadata at position %d", j)
		}
	}
	checkPrivateDTO(t, list)
	if _, err := os.Stat(m.dir); !os.IsNotExist(err) {
		t.Fatal("listing wrote to disk")
	}
}

func TestReleaseErrors(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		want   Code
	}{
		{"limited", 403, RateLimited}, {"forbidden", 403, Unavailable}, {"too many", 429, RateLimited},
		{"server", 500, Unavailable}, {"bad response", 200, InvalidRelease}, {"timeout", 0, TimedOut},
		{"network", -1, Unavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := manager(t)
			m.api.Transport = roundTrip(func(req *http.Request) (*http.Response, error) {
				if tc.status == 0 {
					return nil, context.DeadlineExceeded
				}
				if tc.status < 0 {
					return nil, errors.New("remote-detail")
				}
				res := response(tc.status, []byte("remote-detail"))
				if tc.status == 403 && tc.want == RateLimited {
					res.Header.Set("X-RateLimit-Remaining", "0")
				}
				return res, nil
			})
			_, i := m.Available(t.Context())
			expect(t, i, tc.want)
			if strings.Contains(i.Hint, "remote-detail") {
				t.Fatal("leaked remote error")
			}
		})
	}
	m := manager(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, i := m.Available(ctx)
	expect(t, i, Canceled)
	m.api.Timeout = 25 * time.Millisecond
	m.api.Transport = roundTrip(func(req *http.Request) (*http.Response, error) {
		<-req.Context().Done()
		return nil, req.Context().Err()
	})
	_, i = m.Available(t.Context())
	expect(t, i, TimedOut)
}

func TestInstallOnlyOfficialStableTags(t *testing.T) {
	m := manager(t)
	for _, bad := range []string{"", "../1.5.0", "1.5.0?", "v1.5/0", "1.5.0%2f", "1.5.0#", "1.5.0 ", "1.5..0", strings.Repeat("a", 65)} {
		_, i := m.Install(t.Context(), bad, nil)
		expect(t, i, InvalidTag)
	}
	for _, bad := range []string{"1.3.99", "1.04.0", "v1.4", "1.4.0-beta", "beta", "0.99.0"} {
		_, i := m.Install(t.Context(), bad, nil)
		expect(t, i, Unsupported)
	}
	if v, ok := version("v1.4.0+build.1"); !ok || v != "1.4.0+build.1" {
		t.Fatal("stable build metadata rejected")
	}
	for _, tc := range []struct {
		name   string
		change func(*githubRelease)
		want   Code
	}{
		{"draft", func(g *githubRelease) { g.Draft = true }, Unsupported},
		{"prerelease", func(g *githubRelease) { g.Prerelease = true }, Unsupported},
		{"wrong tag", func(g *githubRelease) { g.Tag = "1.4.0" }, InvalidRelease},
		{"absent", func(g *githubRelease) { g.Assets = nil }, NoAsset},
		{"wrong architecture", func(g *githubRelease) { g.Assets[0].Name = "Throne-1.5.0-windows32.zip" }, NoAsset},
		{"ambiguous", func(g *githubRelease) { g.Assets = append(g.Assets, g.Assets[0]) }, InvalidRelease},
		{"wrong location", func(g *githubRelease) { g.Assets[0].URL = assetBase + "wrong" }, UnsafeRedirect},
		{"empty", func(g *githubRelease) { g.Assets[0].Size = 0 }, InvalidRelease},
		{"oversize", func(g *githubRelease) { g.Assets[0].Size = maxAssetSize + 1 }, TooLarge},
		{"malformed digest", func(g *githubRelease) { g.Assets[0].Digest = "invalid" }, InvalidRelease},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := manager(t)
			g := release("1.5.0", []byte("asset"))
			tc.change(&g)
			m.api.Transport = roundTrip(func(req *http.Request) (*http.Response, error) {
				return apiResponse(t, g), nil
			})
			_, i := m.Install(t.Context(), baselineTag, nil)
			expect(t, i, tc.want)
			noFiles(t, m, baselineTag)
		})
	}
}

const baselineTag = "1.5.0"

func TestReleasePageBudget(t *testing.T) {
	for _, tc := range []struct {
		name  string
		stop  Code
		pages int
	}{
		{"page cap", "", 5},
		{"cancel on page two", Canceled, 2},
		{"timeout on page two", TimedOut, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := manager(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			calls := 0
			m.api.Transport = roundTrip(func(req *http.Request) (*http.Response, error) {
				calls++
				if calls > tc.pages || req.URL.Query().Get("per_page") != "100" || req.Header.Get("Accept-Encoding") != "" {
					t.Fatal("unexpected page budget, page size or explicit encoding")
				}
				page := strconv.Itoa(calls)
				if calls > 1 && req.URL.Query().Get("page") != page {
					t.Fatal("unexpected page number")
				}
				if calls == 2 {
					switch tc.stop {
					case Canceled:
						cancel()
						return nil, req.Context().Err()
					case TimedOut:
						return nil, context.DeadlineExceeded
					}
				}
				res := apiResponse(t, []githubRelease{release("1.5."+page, []byte("asset"))})
				res.Header.Set("Link", `</unused>; rel="next"`)
				return res, nil
			})
			got, i := m.Available(ctx)
			expect(t, i, tc.stop)
			if calls != tc.pages || tc.stop != "" && got != nil || tc.stop == "" && len(got) != tc.pages {
				t.Fatal("unexpected page count or partial result")
			}
		})
	}
}
