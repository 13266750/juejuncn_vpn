package corestore

import (
	"net/http"
	"runtime"
	"testing"
)

// Independent copies of the official tag metadata, without network access or
// executable fixtures in the source tree.
func TestProductionApprovals(t *testing.T) {
	windows64 := runtime.GOOS == "windows" && runtime.GOARCH == "amd64"
	if n := len(approvedVersions()); windows64 && n != 6 || !windows64 && n != 0 {
		t.Fatal("unexpected approval set")
	}
	for _, a := range []approval{
		{kind: Mihomo, version: "1.19.36", id: 934760264, size: 24829029,
			digest: "sha256:be7d4d65be38412824e1e2b0a416ca05ddacaaf74153756b4f0b7285c678cde7"},
		{kind: Mihomo, version: "1.19.35", id: 869492338, size: 22403183, digest: "sha256:802bfedf75c9ae55dbf8140941467dffb38750e802a2332dc3f6ad66fc436a18"},
		{kind: SingBox, version: "1.14.13", id: 977324468, size: 31412280, tun: true, digest: "sha256:1f26cda2c91e9b295ca9d19d593bfa31cc42265638c36df7c0d24400d22eab11"},
		{kind: SingBox, version: "1.14.12", id: 959052444, size: 31405525, digest: "sha256:9ac21f14aa2b5e7c9f93109959403fcdbce16932af774e134c34f0ee0da89a47"},
		{kind: Xray, version: "26.12.31", id: 976034009, size: 17187063, digest: "sha256:541f954e95784443e84a0fe5fd09d636d139e155273b095cd810adc008bcd4b3"},
		{kind: Xray, version: "26.12.22", id: 922437879, size: 17059899, digest: "sha256:911102b2e68f91e38c44a54081657c25c586a1f4119a809b68e24c2e382a369d"},
	} {
		t.Run(string(a.kind)+"/"+a.version, func(t *testing.T) {
			r := manager(t).Managed()
			p, _ := provider(a.kind)
			row := remote(a.kind, a.version, nil)
			row.Assets[0].ID, row.Assets[0].Size, row.Assets[0].Digest = a.id, a.size, a.digest
			newer := remote(a.kind, "99.99.99", nil)
			newer.Assets[0].ID, newer.Assets[0].Size, newer.Assets[0].Digest = a.id, a.size, a.digest
			r.api.Transport = roundTrip(func(req *http.Request) (*http.Response, error) {
				if req.URL.String() != p.api()+"?per_page=20" {
					t.Fatal("unexpected metadata request")
				}
				return apiResponse(t, []remoteRelease{newer, row}), nil
			})
			list, i := r.Available(t.Context(), a.kind)
			expect(t, i, "")
			if len(list.Items) != 2 || list.Items[1].Version != a.version {
				t.Fatal("missing pinned offer")
			}
			unknown, o := list.Items[0], list.Items[1]
			expect(t, unknown.Blocked, Unverified)
			unknown.Capabilities = Capabilities{Verified: true, TUN: true}
			_, i = r.Install(t.Context(), unknown, nil)
			expect(t, i, Unverified)
			if !windows64 {
				expect(t, o.Blocked, Unverified)
				_, i = r.Install(t.Context(), o, nil)
				expect(t, i, Unverified)
				return
			}
			expect(t, o.Blocked, "")
			if o.Capabilities != (Capabilities{Verified: true, TUN: a.tun}) {
				t.Fatal("unexpected runtime capabilities")
			}
			_, i = r.validateOffer(o)
			expect(t, i, "")
			for _, change := range []func(*Offer){
				func(o *Offer) { o.id++ }, func(o *Offer) { o.Size++ },
				func(o *Offer) { o.digest = remote(a.kind, a.version, nil).Assets[0].Digest },
				func(o *Offer) {
					if o.Kind == SingBox {
						o.Kind = Xray
					} else {
						o.Kind = SingBox
					}
				},
			} {
				bad := o
				change(&bad)
				_, i = r.Install(t.Context(), bad, nil)
				expect(t, i, Unverified)
			}
			// An approved offer still needs a fresh matching tag and a real
			// asset with the declared size. A short response cannot install.
			r.api.Transport = roundTrip(func(req *http.Request) (*http.Response, error) {
				if req.URL.String() != p.api()+"/tags/v"+a.version {
					t.Fatal("missing tag confirmation")
				}
				return apiResponse(t, row), nil
			})
			r.assets.Transport = roundTrip(func(req *http.Request) (*http.Response, error) {
				if req.URL.String() != p.download(a.version) {
					t.Fatal("unexpected download URL")
				}
				return response(200, []byte("short")), nil
			})
			_, i = r.Install(t.Context(), o, nil)
			expect(t, i, InvalidSize)
		})
	}
}

// A synthetic package exercises the installer through Pin. Reopening the
// same manifest with the shipping registry must never inherit test approval.
func TestProductionRejectsForeignInstall(t *testing.T) {
	for kind, versions := range map[Kind][]string{
		SingBox: {"1.14.13", "1.14.12"}, Xray: {"26.12.31", "26.12.22"}, Mihomo: {"1.19.36", "1.19.35"},
	} {
		for _, version := range append(versions, "99.99.99") {
			t.Run(string(kind)+"/"+version, func(t *testing.T) {
				m := manager(t)
				fixture := m.Managed()
				o := serveManaged(t, fixture, kind, version, managedZip(t, kind, version))
				ctx := t.Context()
				installed, i := fixture.Install(ctx, o, nil)
				expect(t, i, "")
				selected, i := fixture.SetActive(ctx, kind, version, installed.Revision, gateOK())
				expect(t, i, "")
				program, i := fixture.Active(ctx, kind, version)
				expect(t, i, "")
				lease, i := program.Pin(ctx)
				expect(t, i, "")
				lease.Close()
				prod := m.Managed()
				_, i = prod.Install(ctx, o, nil)
				expect(t, i, Unverified)
				snap, i := prod.Installed(ctx, kind)
				expect(t, i, "")
				if snap.Selected != "" || len(snap.Installed) != 1 || snap.Installed[0].Capabilities != (Capabilities{}) {
					t.Fatal("foreign package trusted")
				}
				_, i = prod.SetActive(ctx, kind, version, selected.Revision, gateOK())
				expect(t, i, Unverified)
				_, i = prod.Active(ctx, kind, version)
				expect(t, i, Unverified)
				program.registry = prod
				_, i = program.Pin(ctx)
				expect(t, i, Unverified)
			})
		}
	}
}
