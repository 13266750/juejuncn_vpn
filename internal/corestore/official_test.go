package corestore

import (
	"context"
	"crypto/sha256"
	"debug/pe"
	"encoding/hex"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestTunApprovalScope(t *testing.T) {
	d := "sha256:" + strings.Repeat("1", 64)
	for _, k := range managedKinds() {
		a := approval{kind: k, version: "1.14.13", id: 7, size: 42, digest: d, observation: true}
		r := Registry{approvals: []approval{a}}
		if r.capabilities(k, a.version, 7, 42, d).TUN {
			t.Fatal("observation granted TUN")
		}
		r.approvals[0].tun = true
		if r.capabilities(k, a.version, 7, 42, d).TUN != (k == SingBox) ||
			r.capabilities(k, a.version, 8, 42, d).TUN || r.capabilities(k, "1.14.12", 7, 42, d).TUN ||
			r.capabilities(k, a.version, 7, 42, "sha256:"+strings.Repeat("2", 64)).TUN {
			t.Fatal("TUN approval escaped its exact asset")
		}
	}
}

func remote(k Kind, v string, data []byte) remoteRelease {
	p, _ := provider(k)
	sum := sha256.Sum256(data)
	return remoteRelease{Tag: "v" + v, Draft: new(bool), Prerelease: new(bool), Assets: []remoteAsset{{
		ID: 17, Name: p.asset(v), URL: p.download(v), Size: int64(len(data)), Digest: "sha256:" + hex.EncodeToString(sum[:]),
	}}}
}

func managedZip(t *testing.T, k Kind, v string) []byte {
	t.Helper()
	prefix := ""
	p, _ := provider(k)
	if k == Mihomo {
		return makeZip(t, entry{p.exe, peFixture(t, pe.IMAGE_FILE_MACHINE_AMD64), 0700})
	}
	if k == SingBox {
		prefix = strings.TrimSuffix(p.asset(v), ".zip") + "/"
	}
	return makeZip(t, entry{prefix + p.exe, peFixture(t, pe.IMAGE_FILE_MACHINE_AMD64), 0700}, entry{prefix + "geoip.dat", []byte("fixture"), 0600})
}

func serveManaged(t *testing.T, r *Registry, k Kind, v string, data []byte) Offer {
	t.Helper()
	p, _ := provider(k)
	g := remote(k, v, data)
	a := g.Assets[0]
	r.approvals = append(r.approvals, approval{kind: k, version: v, id: a.ID, size: a.Size, digest: a.Digest})
	r.api.Transport = roundTrip(func(req *http.Request) (*http.Response, error) {
		if req.URL.String() != p.api()+"/tags/"+g.Tag || req.Header.Get("Accept-Encoding") != "" {
			t.Fatal("unexpected API request")
		}
		return apiResponse(t, g), nil
	})
	r.assets.Transport = roundTrip(func(req *http.Request) (*http.Response, error) {
		if req.URL.String() != p.download(v) || req.Header.Get("Accept-Encoding") != "identity" {
			t.Fatal("unexpected asset request")
		}
		return response(200, data), nil
	})
	o, i := r.offer(p, g)
	expect(t, i, "")
	expect(t, o.Blocked, "")
	return o
}

func TestOfficialPages(t *testing.T) {
	for _, k := range managedKinds() {
		p, _ := provider(k)
		r := manager(t).Managed()
		pages := 0
		var budget time.Time
		r.api.Transport = roundTrip(func(req *http.Request) (*http.Response, error) {
			pages++
			if pages > 2 {
				t.Fatal("requested a third managed release page")
			}
			deadline, ok := req.Context().Deadline()
			if pages == 1 {
				budget = deadline
			}
			url := p.api() + "?per_page=20"
			if pages > 1 {
				url += "&page=" + strconv.Itoa(pages)
			}
			if !ok || !deadline.Equal(budget) || time.Until(budget) > time.Minute || url != req.URL.String() {
				t.Fatal("wrong paging budget or origin")
			}
			row := remote(k, []string{"25.9.1", "25.10.1"}[pages-1], []byte{0})
			draft, pre := row, row
			yes := true
			draft.Draft = &yes
			pre.Prerelease = &yes
			batch := []remoteRelease{draft, pre, remote(k, "1.2.3-beta", nil), remote(k, "01.2.3", nil)}
			for len(batch) < 19 {
				batch = append(batch, pre)
			}
			res := apiResponse(t, append(batch, row))
			res.Header.Set("Link", "<ignored>; rel=\"next\"")
			return res, nil
		})
		out, i := r.Available(t.Context(), k)
		expect(t, i, "")
		if pages != 2 || !out.Truncated || len(out.Items) != 2 || out.Items[0].Version != "25.10.1" || out.Items[1].Version != "25.9.1" {
			t.Fatal("wrong versions or truncation")
		}
		for _, o := range out.Items {
			expect(t, o.Blocked, Unverified)
		}
		row := remote(k, "2.0.0", []byte{0})
		r.api.Transport = roundTrip(func(*http.Request) (*http.Response, error) { return apiResponse(t, []remoteRelease{row, row}), nil })
		_, i = r.Available(t.Context(), k)
		expect(t, i, InvalidRelease)
	}
}

func TestMihomoAsset(t *testing.T) {
	r := manager(t).Managed()
	p, ok := provider(Mihomo)
	const version = "1.19.36"
	if !ok || p.download(version) != "https://github.com/MetaCubeX/mihomo/releases/download/v1.19.36/mihomo-windows-amd64-v1.19.36.zip" ||
		!p.entry(version, "mihomo-windows-amd64.exe") || p.entry(version, "mihomo.exe") || p.entry(version, "nested/mihomo-windows-amd64.exe") {
		t.Fatal("unexpected release layout")
	}
	for _, name := range []string{"mihomo-windows-amd64-compatible-v1.19.36.zip", "mihomo-windows-amd64-v3-v1.19.36.zip", "mihomo-windows-arm64-v1.19.36.zip", "mihomo-linux-amd64-v1.19.36.gz", "Source code (zip)"} {
		g := remote(Mihomo, version, []byte{1})
		g.Assets[0].Name = name
		_, i := r.offer(p, g)
		expect(t, i, NoAsset)
	}
	g := remote(Mihomo, version, []byte{1})
	g.Assets[0].Digest = ""
	o, i := r.offer(p, g)
	expect(t, i, "")
	expect(t, o.Blocked, NoDigest)
	_, i = r.Install(t.Context(), o, nil)
	expect(t, i, NoDigest)
}

func TestOfficialMetadataAndTransport(t *testing.T) {
	r := manager(t).Managed()
	p, _ := provider(Xray)
	for _, tc := range []struct {
		change func(*remoteAsset)
		want   Code
	}{
		{func(a *remoteAsset) { a.Digest = "" }, NoDigest},
		{func(a *remoteAsset) { a.Digest = "sha1:invalid" }, InvalidDigest},
		{func(a *remoteAsset) { a.Digest = "sha256:short" }, InvalidDigest},
		{func(a *remoteAsset) { a.Size = maxAssetSize + 1 }, TooLarge},
		{func(a *remoteAsset) { a.Size = 0 }, InvalidRelease},
		{func(a *remoteAsset) { a.Name = "Xray-windows-32.zip" }, NoAsset},
		{func(a *remoteAsset) { a.ID = 0 }, InvalidRelease},
		{func(a *remoteAsset) { a.URL = "https://github.com/other" }, UnsafeRedirect},
	} {
		g := remote(Xray, "1.0.0", []byte{0})
		tc.change(&g.Assets[0])
		o, i := r.offer(p, g)
		if i.Code == "" {
			i = o.Blocked
		}
		expect(t, i, tc.want)
	}
	for _, s := range []string{"1.0.0", "v1.0.1+build", "v1.2.3/..", "v1.2", "v1.2.03", "vx.y.z", "v2.3.4-rc1"} {
		g := remote(Xray, "2.3.4", nil)
		g.Tag = s
		if g.stable() {
			t.Fatal("invalid tag accepted")
		}
	}
	for _, s := range []string{"127.0.0.1", "169.254.169.254", "10.1.1.1", "100.64.1.1", "192.0.2.1", "::1", "::ffff:192.168.1.1", "fc00::1", "2001:db8::1", "224.0.0.1"} {
		if publicIP(netip.MustParseAddr(s)) {
			t.Fatal("unsafe resolution accepted")
		}
	}
	if r.api.Transport.(*http.Transport).Proxy != nil || r.assets.Transport.(*http.Transport).Proxy != nil ||
		r.api.Transport.(*http.Transport).DisableCompression || !r.assets.Transport.(*http.Transport).DisableCompression {
		t.Fatal("incorrect proxy/compression policy")
	}
	for _, addr := range []string{"http://" + assetHost + "/a", "https://github.com/a", "https://" + assetHost + ".invalid/a", "https://" + assetHost + ":444/a", "https://" + assetHost + "/a"} {
		req, _ := http.NewRequest("GET", addr, nil)
		req.Header.Set("Referer", "forbidden")
		if r.api.CheckRedirect(req, []*http.Request{req}) == nil || r.assets.CheckRedirect(req, make([]*http.Request, 4)) == nil {
			t.Fatal("unchecked redirect")
		}
		valid := r.assets.CheckRedirect(req, []*http.Request{req}) == nil
		if valid != (addr == "https://"+assetHost+"/a") || valid && req.Referer() != "" {
			t.Fatal("bad redirect policy")
		}
	}
	for _, data := range []string{"[" + strings.Repeat(" ", maxResponseSize) + "]", "[{\"tag_name\":\"a\",\"tag_name\":\"b\"}]", "[] []", "null"} {
		r.api.Transport = roundTrip(func(*http.Request) (*http.Response, error) {
			res := response(200, []byte(data))
			res.Uncompressed = true
			res.ContentLength = -1
			return res, nil
		})
		_, i := r.Available(t.Context(), Xray)
		expect(t, i, InvalidRelease)
	}
}

func TestManagedTamperAndStall(t *testing.T) {
	r := manager(t).Managed()
	v := "1.0.0"
	data := managedZip(t, Xray, v)
	o := serveManaged(t, r, Xray, v, data)
	api := r.api.Transport
	for _, change := range []func(*remoteAsset){
		func(a *remoteAsset) { a.ID++ }, func(a *remoteAsset) { a.Size++ }, func(a *remoteAsset) { a.Digest = remote(Xray, v, []byte{9}).Assets[0].Digest },
	} {
		g := remote(Xray, v, data)
		change(&g.Assets[0])
		r.api.Transport = roundTrip(func(*http.Request) (*http.Response, error) { return apiResponse(t, g), nil })
		_, i := r.Install(t.Context(), o, nil)
		expect(t, i, Conflict)
	}
	r.api.Transport = api
	data[0] ^= 1
	_, i := r.Install(t.Context(), o, nil)
	expect(t, i, InvalidDigest)
	r.assets.Transport = roundTrip(func(req *http.Request) (*http.Response, error) { <-req.Context().Done(); return nil, context.Canceled })
	r.idle = 5 * time.Millisecond
	_, i = r.Install(t.Context(), o, nil)
	expect(t, i, TimedOut)
}
