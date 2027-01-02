//go:build windows && amd64 && m1real && m6real

package corestore

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"

	"github.com/13266750/juejuncn_vpn/internal/local"
)

// M6Install is for the isolated VM test binary only. The ZIP may be fetched
// via the guest's proxy, but both metadata requests and the digest check
// remain in the registry. No TUN approval is granted.
func (vm *M1VM) M6Install(ctx context.Context, k Kind) (string, Issue) {
	v := map[Kind]string{SingBox: "1.14.13", Xray: "26.12.31"}[k]
	p, ok := provider(k)
	if !ok || os.Getenv("M6_REAL") != "M6B-VM" {
		return "", issue(InvalidRelease)
	}
	var g remoteRelease
	if _, i := vm.metadata(ctx, p.api()+"/tags/v"+v, &g); i.Code != "" {
		return "metadata", i
	}
	o, i := vm.offer(p, g)
	if i.Code != "" {
		return "offer", i
	}
	if o.Version != v || !validDigest(o.digest) {
		return "identity", issue(InvalidDigest)
	}
	vm.approvals = append(vm.approvals, approval{kind: k, version: v, id: o.id, size: o.Size, digest: o.digest, observation: k == SingBox})
	original := vm.assets.Transport
	defer func() { vm.assets.Transport = original }()
	vm.assets.Transport = m6Zip{p.download(v), filepath.Join(filepath.Dir(vm.Root), p.asset(v))}
	_, i = vm.Install(ctx, o, nil)
	return v, i
}

// M75Registry uses the shipping approvals, release list and tag recheck.
// Only the exact ZIP transport is local to this tagged guest fixture.
func (m *Manager) M75Registry() *Registry {
	r := m.Managed()
	if os.Getenv("M75_REAL") == "protected-vm" {
		p, _ := provider(SingBox)
		r.assets.Transport = m6Zip{p.download("1.14.13"), filepath.Join(filepath.Dir(m.dir), "core.zip")}
	}
	return r
}

type m6Zip struct{ url, file string }

func (z m6Zip) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method != http.MethodGet || r.URL.String() != z.url {
		return nil, errors.New("unexpected asset")
	}
	f, err := local.OpenArchive(z.file)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	return &http.Response{Request: r, StatusCode: http.StatusOK, Body: f, ContentLength: st.Size(), Header: http.Header{"Content-Length": {strconv.FormatInt(st.Size(), 10)}}}, nil
}
