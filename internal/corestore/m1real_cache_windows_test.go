//go:build windows && amd64 && m1real

package corestore

import (
	"bytes"
	"context"
	"debug/pe"
	"errors"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/13266750/juejuncn_vpn/internal/local"
)

// ConfigureTestAssets is visible to the external store test only. Leave the
// API client intact: both the release list and tag lookup must stay live.
func (vm *M1VM) ConfigureTestAssets(t *testing.T) {
	t.Helper()
	dir, set := os.LookupEnv("M1_ASSET_CACHE")
	if !set {
		t.Log("stage=assets source=direct metadata=direct")
		return
	}
	if !filepath.IsAbs(dir) || !local.SafeArchivePath(dir) {
		t.Fatal("stage=asset_cache code=invalid_directory")
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		t.Fatal("stage=asset_cache code=missing_directory")
	}
	vm.assets.Transport = m1AssetCache{dir: dir, t: t}
	t.Log("stage=assets source=test_cache metadata=direct")
}

type m1AssetCache struct {
	dir string
	t   *testing.T
}

// Match the original official GET before any CDN redirect. Use only the
// validated tag and provider-generated filename as local path components.
func (c m1AssetCache) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Body != nil {
		defer req.Body.Close()
	}
	if err := req.Context().Err(); err != nil {
		return nil, err
	}
	tag := path.Base(path.Dir(req.URL.Path))
	version, ok := strings.CutPrefix(tag, "v")
	if req.Method == http.MethodGet && ok && ValidVersion(version) {
		for _, kind := range []Kind{SingBox, Xray} {
			p, _ := provider(kind)
			if req.URL.String() == p.download(version) {
				return c.open(req, tag, p.asset(version))
			}
		}
	}
	return nil, c.failure("unexpected_asset_request")
}

// Registry.transfer maps transport errors to generic network issues. Keep a
// precise diagnostic in the VM log without exposing OS errors or local paths.
func (c m1AssetCache) failure(code string) error {
	c.t.Logf("stage=asset_cache code=%s", code)
	return errors.New(code)
}

func (c m1AssetCache) open(req *http.Request, tag, asset string) (*http.Response, error) {
	f, err := local.OpenArchive(filepath.Join(c.dir, tag, asset))
	if err != nil {
		return nil, c.failure("cache_missing_or_unreadable")
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, c.failure("cache_stat_failed")
	}
	return &http.Response{
		StatusCode:    http.StatusOK,
		Request:       req,
		Header:        http.Header{"Content-Length": {strconv.FormatInt(info.Size(), 10)}},
		ContentLength: info.Size(),
		Body:          &m1CacheBody{ReadCloser: f, ctx: req.Context(), cache: c},
	}, nil
}

type m1CacheBody struct {
	io.ReadCloser
	ctx   context.Context
	cache m1AssetCache
}

func (b *m1CacheBody) Read(buf []byte) (int, error) {
	if err := b.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := b.ReadCloser.Read(buf)
	if err != nil && err != io.EOF {
		return n, b.cache.failure("cache_read_failed")
	}
	return n, err
}

func TestM1CacheTransport(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("M1_ASSET_CACHE", dir)
	must(t, os.Unsetenv("M1_ASSET_CACHE"))
	vm := &M1VM{Registry: manager(t).Managed()}
	api, assets := vm.api.Transport, vm.assets.Transport
	vm.ConfigureTestAssets(t)
	if vm.assets.Transport != assets || vm.api.Transport != api {
		t.Fatal("unset cache changed a client")
	}
	t.Setenv("M1_ASSET_CACHE", dir)
	vm.ConfigureTestAssets(t)
	cache, ok := vm.assets.Transport.(m1AssetCache)
	if !ok || vm.api.Transport != api {
		t.Fatal("cache must replace only the asset transport")
	}
	p, _ := provider(Xray)
	url := p.download("1.2.3")
	must(t, os.Mkdir(filepath.Join(dir, "v1.2.3"), 0700))
	must(t, os.WriteFile(filepath.Join(dir, "v1.2.3", p.asset("1.2.3")), []byte("fixture"), 0600))
	for _, invalid := range []string{
		strings.Replace(url, "github.com", "example.invalid", 1),
		strings.Replace(url, p.repo, "unapproved/repo", 1),
		strings.Replace(url, "v1.2.3", "v01.2.3", 1),
		strings.Replace(url, "Xray-windows", "xray-windows", 1),
		url + "?extra=1",
	} {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, invalid, nil)
		must(t, err)
		if _, err := cache.RoundTrip(req); err == nil || err.Error() != "unexpected_asset_request" {
			t.Fatal("noncanonical asset URL reached the cache")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	must(t, err)
	res, err := cache.RoundTrip(req)
	must(t, err)
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK || res.ContentLength != 7 || res.Header.Get("Content-Length") != "7" {
		t.Fatal("cache response has incorrect length or status")
	}
	cancel()
	if _, err := res.Body.Read(make([]byte, 1)); !errors.Is(err, context.Canceled) {
		t.Fatal("cache body ignored cancellation")
	}
	if _, err := cache.RoundTrip(req); !errors.Is(err, context.Canceled) {
		t.Fatal("cache opened a canceled request")
	}
}

func TestM1CacheInstall(t *testing.T) {
	for _, k := range []Kind{SingBox, Xray} {
		t.Run(string(k), func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("M1_ASSET_CACHE", dir)
			p, _ := provider(k)
			vm := &M1VM{Registry: manager(t).Managed()}
			vm.assets.Transport = roundTrip(func(*http.Request) (*http.Response, error) {
				t.Fatal("unexpected network fallback")
				return nil, context.Canceled
			})
			var rows []remoteRelease
			for _, v := range []string{"1.2.4", "1.2.3"} {
				// Different bytes under the same Xray ZIP name, large enough
				// for multiple reads through the production copy loop.
				payload := bytes.Repeat([]byte(v), 32000)
				var data []byte
				if k == SingBox {
					data = singBoxZip(t, v, payload)
				} else {
					data = makeZip(t, entry{p.exe, peFixture(t, pe.IMAGE_FILE_MACHINE_AMD64), 0700},
						entry{"geoip.dat", payload, 0600})
				}
				row := remote(k, v, data)
				rows = append(rows, row)
				must(t, os.Mkdir(filepath.Join(dir, row.Tag), 0700))
				must(t, os.WriteFile(filepath.Join(dir, row.Tag, p.asset(v)), data, 0600))
			}
			var requests []string
			vm.api.Transport = roundTrip(func(req *http.Request) (*http.Response, error) {
				url := req.URL.String()
				requests = append(requests, url)
				if url == p.api()+"?per_page=20" {
					return apiResponse(t, rows), nil
				}
				for _, row := range rows {
					if url == p.api()+"/tags/"+row.Tag {
						return apiResponse(t, row), nil
					}
				}
				t.Fatal("unexpected metadata request")
				return nil, context.Canceled
			})
			vm.ConfigureTestAssets(t)
			list, i := vm.Candidates(t.Context(), k)
			expect(t, i, "")
			if len(list.Items) != 2 {
				t.Fatal("missing candidates")
			}
			for _, o := range list.Items {
				var phases []Phase
				partial := false
				result, i := vm.Install(t.Context(), o, func(s Progress) {
					phases = append(phases, s.Phase)
					if s.Phase == Downloading && s.DoneBytes > 0 && s.DoneBytes < o.Size {
						partial = true
					}
				})
				expect(t, i, "")
				expect(t, result.Warning, "")
				if !partial || !slices.Equal(slices.Compact(phases), []Phase{Downloading, Verifying, Extracting, Installing, Done}) {
					t.Fatal("cached ZIP bypassed transfer or installation")
				}
			}
			if !slices.Equal(requests, []string{p.api() + "?per_page=20", p.api() + "/tags/v1.2.4", p.api() + "/tags/v1.2.3"}) {
				t.Fatal("missing live metadata checks")
			}
			view, i := vm.Installed(t.Context(), k)
			expect(t, i, "")
			if len(view.Installed) != 2 || view.Selected != "" {
				t.Fatal("wrong cached installation state")
			}
		})
	}
}

func TestM1CacheFailures(t *testing.T) {
	for _, want := range []Code{Unavailable, InvalidSize, InvalidDigest, Canceled} {
		t.Run(string(want), func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("M1_ASSET_CACHE", dir)
			vm := &M1VM{Registry: manager(t).Managed()}
			data := managedZip(t, Xray, "1.2.3")
			o := serveManaged(t, vm.Registry, Xray, "1.2.3", data)
			vm.ConfigureTestAssets(t)
			must(t, os.Mkdir(filepath.Join(dir, o.Tag), 0700))
			cache := filepath.Join(dir, o.Tag, o.AssetName)
			switch want {
			case Unavailable:
				// A flat file must not substitute for the requested tag.
				must(t, os.WriteFile(filepath.Join(dir, o.AssetName), data, 0600))
			case InvalidSize:
				must(t, os.WriteFile(cache, data[1:], 0600))
			case InvalidDigest:
				bad := bytes.Clone(data)
				bad[0] ^= 1
				must(t, os.WriteFile(cache, bad, 0600))
			case Canceled:
				must(t, os.WriteFile(cache, data, 0600))
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			_, i := vm.Install(ctx, o, func(s Progress) {
				if want == Canceled && s.Phase == Downloading && s.DoneBytes > 0 {
					cancel()
				}
			})
			expect(t, i, want)
			view, i := vm.Installed(t.Context(), Xray)
			expect(t, i, "")
			if view.Revision != 0 || len(view.Installed) != 0 {
				t.Fatal("failed cache transfer published a version")
			}
		})
	}
}
