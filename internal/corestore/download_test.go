package corestore

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"testing"
)

func redirect(where string) *http.Response {
	res := response(http.StatusFound, nil)
	res.Header.Set("Location", where)
	return res
}

func TestAssetRedirects(t *testing.T) {
	const allowed = "https://release-assets.githubusercontent.com/package"
	for _, tc := range []struct {
		name, location string
		hops           int
		want           Code
	}{
		{"allowed", allowed, 1, ""},
		{"chain", allowed, 10, ""},
		{"limit", allowed, 11, UnsafeRedirect},
		{"untrusted", "https://github.com.invalid/package", 1, UnsafeRedirect},
		{"downgrade", "http://github.com/package", 1, UnsafeRedirect},
		{"port", "https://github.com:8443/package", 1, UnsafeRedirect},
		{"userinfo", "https://invalid@github.com/package", 1, UnsafeRedirect},
		{"second hop", "https://untrusted.invalid/package", 2, UnsafeRedirect},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := manager(t)
			data := fixture(t)
			serve(t, m, baselineTag, data)
			calls := 0
			m.assets.Transport = roundTrip(func(req *http.Request) (*http.Response, error) {
				calls++
				if req.Header.Get("Referer") != "" || calls > 1 && req.URL.String() != allowed {
					t.Fatal("untrusted request or leaked referrer")
				}
				if calls < tc.hops {
					return redirect(allowed), nil
				}
				if calls == tc.hops {
					return redirect(tc.location), nil
				}
				return response(200, data), nil
			})
			_, i := m.Install(t.Context(), baselineTag, nil)
			expect(t, i, tc.want)
			if tc.want != "" {
				noFiles(t, m, baselineTag)
				if calls != tc.hops {
					t.Fatal("redirect checks ran too late")
				}
			}
		})
	}
}

func TestDownloadChecks(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*http.Response, *githubRelease)
		want   Code
	}{
		{"no digest", func(_ *http.Response, g *githubRelease) { g.Assets[0].Digest = "" }, ""},
		{"wrong digest", func(_ *http.Response, g *githubRelease) { g.Assets[0].Digest = release("1", nil).Assets[0].Digest }, InvalidDigest},
		{"size header", func(r *http.Response, _ *githubRelease) { r.ContentLength++ }, InvalidSize},
		{"short stream", func(r *http.Response, g *githubRelease) { r.ContentLength = -1; g.Assets[0].Size++ }, InvalidSize},
		{"long stream", func(r *http.Response, g *githubRelease) { r.ContentLength = -1; g.Assets[0].Size-- }, InvalidSize},
		{"HTTP failure", func(r *http.Response, _ *githubRelease) { r.StatusCode = 503 }, Unavailable},
		{"HTTP partial", func(r *http.Response, _ *githubRelease) { r.StatusCode = 206 }, Unavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := manager(t)
			data := fixture(t)
			g := release(baselineTag, data)
			res := response(200, data)
			tc.change(res, &g)
			m.api.Transport = roundTrip(func(req *http.Request) (*http.Response, error) {
				return apiResponse(t, g), nil
			})
			m.assets.Transport = roundTrip(func(req *http.Request) (*http.Response, error) {
				return res, nil
			})
			_, i := m.Install(t.Context(), baselineTag, nil)
			expect(t, i, tc.want)
			if tc.want != "" {
				noFiles(t, m, baselineTag)
			}
		})
	}
}

func TestCancelAtEveryPhase(t *testing.T) {
	for _, phase := range []Phase{Downloading, Verifying, Extracting, Installing} {
		t.Run(string(phase), func(t *testing.T) {
			m := manager(t)
			serve(t, m, baselineTag, fixture(t))
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			_, i := m.Install(ctx, baselineTag, func(p Progress) {
				if p.Phase == phase && p.DoneBytes > 0 {
					cancel()
				}
				if p.Phase == Done {
					t.Error("unexpected completion after cancellation")
				}
			})
			expect(t, i, Canceled)
			noFiles(t, m, baselineTag)
		})
	}
}

type slowBody struct {
	ctx     context.Context
	started chan struct{}
}

func (b slowBody) Read([]byte) (int, error) {
	close(b.started)
	<-b.ctx.Done()
	return 0, b.ctx.Err()
}

func TestBusyAndSlowCancellation(t *testing.T) {
	m := manager(t)
	a := install(t, m, baselineTag)
	_, i := m.SetActive(a.Version)
	expect(t, i, "")
	data := fixture(t)
	serve(t, m, "1.6.0", data)
	started := make(chan struct{})
	m.assets.Transport = roundTrip(func(req *http.Request) (*http.Response, error) {
		res := response(200, data)
		res.Body = io.NopCloser(io.MultiReader(bytes.NewReader(data[:32]), slowBody{req.Context(), started}))
		return res, nil
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	finished := make(chan Issue, 1)
	go func() {
		_, i := m.Install(ctx, "1.6.0", nil)
		finished <- i
	}()
	select {
	case <-started:
	case <-finished:
		t.Fatal("download did not start")
	}
	_, i = m.Install(t.Context(), "1.6.0", nil)
	expect(t, i, Busy)
	_, i = m.SetActive(a.Version)
	expect(t, i, Busy)
	if v, i := m.Active(); v != a.Version || i.Code != "" {
		t.Error("previous selection unavailable while downloading")
	}
	cancel()
	expect(t, <-finished, Canceled)
	clean(t, m)
	got, i := m.Installed()
	expect(t, i, "")
	if len(got) != 1 || !got[0].Active || got[0].Version != a.Version {
		t.Fatal("cancellation damaged earlier installation")
	}
}
