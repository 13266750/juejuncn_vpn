package host

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/catalog"
	"github.com/13266750/juejuncn_vpn/internal/corestore"
	"github.com/13266750/juejuncn_vpn/internal/engine"
	"github.com/13266750/juejuncn_vpn/internal/platform/tun"
	"github.com/13266750/juejuncn_vpn/internal/render"
)

type tunRegistry struct {
	managedVersions
	approved bool
}

func (r *tunRegistry) Installed(ctx context.Context, k engine.Kind) (corestore.Snapshot, corestore.Issue) {
	s, i := r.managedVersions.Installed(ctx, k)
	if k == engine.SingBox && len(s.Installed) != 0 {
		s.Installed[0].Capabilities.TUN = r.approved
	}
	return s, i
}

type tunFake struct {
	state                          tun.Snapshot
	creator                        string
	traffic                        tun.TrafficProof
	changeTraffic                  func(*tun.TrafficProof)
	failRead, failRemove, noEffect bool
	removes                        int
	checkIdle                      func() bool
	onInspect                      func()
}

func testTunState() tun.Snapshot {
	return tun.Snapshot{Elevated: true, Protected: true, Driver: tun.DriverRunning, OwnershipReady: true,
		Baseline: tun.Baseline{Uplink: 1, Routes: 2, DNS: 3}}
}

func testObjects() tun.Objects {
	return tun.Objects{Interface: 11, IPv4: 12, IPv6: 13, DNS: 14}
}

func (f *tunFake) Inspect(_ context.Context, target tun.Target, gen string) (tun.Snapshot, error) {
	if f.onInspect != nil {
		f.onInspect()
	}
	if f.failRead || target.Name == "" || target.Name != render.TunName(target.Operation) ||
		gen != "" && f.state.Owner != target.Operation {
		return tun.Snapshot{}, errors.New(syntheticMarker)
	}
	s := f.state
	if gen != "" {
		s.CreatorGeneration = f.creator
		s.Traffic = f.traffic
		if f.changeTraffic != nil {
			f.changeTraffic(&s.Traffic)
		}
	}
	return s, nil
}

func (f *tunFake) RemoveOwned(_ context.Context, target tun.Target, expected tun.Snapshot) error {
	f.removes++
	if f.failRemove || expected != f.state || !f.state.Proves(target.Operation, testObjects()) ||
		f.checkIdle != nil && !f.checkIdle() {
		return errors.New(syntheticMarker)
	}
	if !f.noEffect {
		f.state.Proven = tun.Objects{}
		f.state.Present, f.state.Owner = tun.Objects{}, ""
	}
	return nil
}

type tunCore struct {
	*fakeManagedEngine
	host            *managedHarness
	network         *tunFake
	noProof, denied bool
}

func (e *tunCore) Start(ctx context.Context, p engine.Plan) engine.Problem {
	b, err := os.ReadFile(p.Config)
	defer clear(b)
	if err != nil || bytes.Contains(b, []byte(`"type":"tun"`)) != p.TUN {
		e.host.t.Error("TUN flag and runtime file disagree")
	}
	record, fi, err := readManagedRecord[tunRecord](e.host.tunDir, tunJournal)
	if err != nil || (fi != nil) != p.TUN || p.TUN && (!bytes.Contains(b, []byte(record.target().Name)) ||
		record.Baseline != e.network.state.Baseline || record.Owned != (tun.Objects{})) {
		e.host.t.Error("missing prelaunch baseline or uncleared journal")
	}
	result := e.fakeManagedEngine.Start(ctx, p)
	if result.Code == "" {
		e.mu.Lock()
		e.view.Capabilities.TUN = p.Kind == engine.SingBox && (!p.TUN || !e.denied)
		e.mu.Unlock()
		if p.TUN && !e.noProof && !e.denied {
			e.network.creator = e.Snapshot().Generation
			e.network.state.Proven = testObjects()
			e.network.state.Present, e.network.state.Owner = testObjects(), record.Operation
			e.network.traffic = tun.TrafficProof{Generation: e.Snapshot().Generation, Objects: testObjects(), IPv4: true, IPv6: true}
		}
	}
	return result
}

type tunHarness struct {
	*managedHarness
	net      *tunFake
	versions *tunRegistry
	desktop  *managedProxyFake
	child    *tunCore
}

func newTunHarness(t *testing.T) *tunHarness {
	t.Helper()
	h, proxy := managedDesktop(t)
	h.reg[engine.SingBox] = "1.14.13"
	v := &tunRegistry{h.reg, true}
	f := &tunFake{state: testTunState(), checkIdle: h.core.Idle}
	child := &tunCore{fakeManagedEngine: h.core, host: h, network: f}
	h.engine, h.registry, h.platform.tun = child, v, f
	return &tunHarness{h, f, v, proxy, child}
}

func (h *tunHarness) previewTun(enable bool) ManagedTunPreview {
	h.t.Helper()
	v, p := h.PreviewTun(h.t.Context(), h.current(), enable)
	assertManaged(h.t, p, "")
	checkManagedSafe(h.t, v)
	if !v.Disconnect || v.Enable != enable || v.Kind != engine.SingBox || v.Version != "1.14.13" ||
		v.ExpiresAt != h.now.Add(time.Minute) || !strings.Contains(v.Impact, "DNS") || v.ID == "" {
		h.t.Fatal("incomplete impact preview")
	}
	return v
}

func (h *tunHarness) toggle(enable bool) Issue {
	h.t.Helper()
	v := h.previewTun(enable)
	return h.SetTun(h.t.Context(), h.current(), v.ID)
}

func TestManagedTunGate(t *testing.T) {
	for _, tc := range []struct {
		name, code string
		change     func(*tunHarness)
	}{
		{"not elevated", "tun_permission", func(h *tunHarness) { h.net.state.Elevated = false }},
		{"driver", "tun_driver_missing", func(h *tunHarness) { h.net.state.Driver = tun.DriverAbsent }},
		{"unknown driver", "tun_driver_missing", func(h *tunHarness) { h.net.state.Driver = "" }},
		{"untrusted driver", "tun_driver_missing", func(h *tunHarness) { h.net.state.Driver = tun.DriverUntrusted }},
		{"shared driver image", "tun_driver_missing", func(h *tunHarness) { h.net.state.Driver = tun.DriverSharedImage }},
		{"replaceable inputs", "tun_unprotected", func(h *tunHarness) { h.net.state.Protected = false }},
		{"unapproved", "tun_unverified", func(h *tunHarness) { h.versions.approved = false }},
		{"version", "tun_unverified", func(h *tunHarness) { h.reg[engine.SingBox] = "1.14.12" }},
		{"uplink", "tun_baseline_unknown", func(h *tunHarness) { h.net.state.Baseline.Uplink = 0 }},
		{"routes unavailable", "tun_baseline_unknown", func(h *tunHarness) { h.net.state.Baseline.Routes = 0 }},
		{"DNS unavailable", "tun_baseline_unknown", func(h *tunHarness) { h.net.state.Baseline.DNS = 0 }},
		{"no ownership source", "tun_owner_unknown", func(h *tunHarness) { h.net.state.OwnershipReady = false }},
		{"occupied", "tun_conflict", func(h *tunHarness) { h.net.state.Present.Interface = 1 }},
		{"stale traffic", "tun_conflict", func(h *tunHarness) { h.net.state.Traffic.IPv6 = true }},
		{"stale creator", "tun_conflict", func(h *tunHarness) { h.net.state.CreatorGeneration = "previous" }},
		{"other tunnel", "tun_conflict", func(h *tunHarness) { h.net.state.OtherTun = true }},
		{"route", "tun_conflict", func(h *tunHarness) { h.net.state.RouteConflict = true }},
		{"DNS", "tun_conflict", func(h *tunHarness) { h.net.state.DNSConflict = true }},
		{"external listener", "tun_conflict", func(h *tunHarness) { h.net.state.UnsafeListener = true }},
		{"read error", "tun_baseline_unknown", func(h *tunHarness) { h.net.failRead = true }},
		{"owner", "listener_replaced", func(h *tunHarness) { h.core.verify = func(string, engine.Listener) bool { return false } }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newTunHarness(t)
			h.start()
			c := h.current()
			tc.change(h)
			status, p := h.InspectTun(t.Context(), c)
			assertManaged(t, p, tc.code)
			if status.Warning.Code != tc.code || status.Warning.Hint == "" {
				t.Fatal("missing safe gate reason")
			}
			checkManagedSafe(t, status)
			preview, p := h.PreviewTun(t.Context(), c, true)
			assertManaged(t, p, tc.code)
			checkManagedSafe(t, p)
			if preview.ID != "" || status.Enabled || status.Available || len(h.core.starts) != 1 || h.current() != c || h.Snapshot().Mode != render.Manual || h.net.removes != 0 {
				t.Fatal("gate changed running mode")
			}
		})
	}
}

func TestManagedTunXrayAndProxy(t *testing.T) {
	h := newTunHarness(t)
	h.start()
	assertManaged(t, h.switchTo(catalog.Xray), "")
	on, p := h.TunStatus()
	assertManaged(t, p, "tun_unavailable")
	if on || !strings.Contains(p.Hint, "sing-box") {
		t.Fatal("missing Xray guidance")
	}
	_, p = h.PreviewTun(t.Context(), h.current(), true)
	assertManaged(t, p, "tun_unavailable")
	assertManaged(t, h.switchTo(catalog.SingBox), "")
	takeManagedProxy(t, h.managedHarness)
	_, p = h.PreviewTun(t.Context(), h.current(), true)
	assertManaged(t, p, "tun_proxy_active")
	if !h.desktop.state.Active || len(h.core.starts) != 3 {
		t.Fatal("TUN displaced proxy")
	}
	assertManaged(t, h.ProxyRestore(t.Context(), h.current()), "")
	assertManaged(t, h.toggle(true), "")
	_, p = h.ProxyPreview(t.Context(), h.current())
	assertManaged(t, p, "tun_active")
	assertManaged(t, h.ProxyTakeover(t.Context(), h.current(), "invalid"), "tun_active")
	_, p = h.PreviewApply(t.Context(), h.current(), catalog.Xray)
	assertManaged(t, p, "tun_active")
	assertManaged(t, h.toggle(false), "")
	takeManagedProxy(t, h.managedHarness)
}

func TestManagedTunConfirmation(t *testing.T) {
	for _, tc := range []struct {
		name, code string
		change     func(*tunHarness)
	}{
		{"expires", "preview_expired", func(h *tunHarness) { h.now = h.now.Add(time.Minute) }},
		{"clock reversed", "preview_expired", func(h *tunHarness) { h.now = h.now.Add(-time.Second) }},
		{"capabilities", "tun_unverified", func(h *tunHarness) { h.versions.approved = false }},
		{"permission", "tun_permission", func(h *tunHarness) { h.net.state.Elevated = false }},
		{"driver gained a link", "tun_driver_missing", func(h *tunHarness) { h.net.state.Driver = tun.DriverSharedImage }},
		{"DNS marker", "preview_expired", func(h *tunHarness) { h.net.state.Baseline.DNS++ }},
		{"proxy snapshot", "preview_expired", func(h *tunHarness) { h.desktop.manual = true }},
		{"entry loss", "preview_expired", func(h *tunHarness) { h.entryLost(h.core.Snapshot().Generation) }},
		{"saved revision", "revision_conflict", func(h *tunHarness) { h.save(managedInput("new")) }},
		{"host generation", "stale_generation", func(h *tunHarness) { assertManaged(h.t, h.Stop(h.t.Context(), h.current().Generation), "") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newTunHarness(t)
			h.start()
			c := h.current()
			assertManaged(t, h.SetTun(t.Context(), c, ""), "preview_expired")
			v := h.previewTun(true)
			tc.change(h)
			assertManaged(t, h.SetTun(t.Context(), c, v.ID), tc.code)
			assertManaged(t, h.SetTun(t.Context(), h.current(), v.ID), "preview_expired")
			if len(h.core.starts) != 1 || h.net.removes != 0 {
				t.Fatal("stale confirmation launched")
			}
		})
	}
}

func TestManagedTunRoundTrip(t *testing.T) {
	h := newTunHarness(t)
	profile := h.start()
	c := h.current()
	v := h.previewTun(true)
	assertManaged(t, h.SetTun(t.Context(), c, v.ID), "")
	assertManaged(t, h.SetTun(t.Context(), h.current(), v.ID), "preview_expired")
	s := h.Snapshot()
	on, p := h.TunStatus()
	assertManaged(t, p, "")
	if !on || s.Mode != render.TUN || s.Generation == c.Generation || !s.Capabilities.TUN || !h.core.starts[1].TUN {
		t.Fatal("TUN was not committed")
	}
	assertManaged(t, h.CleanupTun(t.Context(), h.current()), "busy")
	assertManaged(t, h.SelectNode(t.Context(), h.current(), profile.ID, "", ""), "")
	h.versions.approved = false // loss of TUN approval cannot prevent a safe stop
	assertManaged(t, h.toggle(false), "")
	s = h.Snapshot()
	if s.Mode != render.Manual || s.Revision == s.RunningRevision || s.RunningRevision != c.Revision ||
		len(h.core.starts) != 3 || h.core.starts[2].TUN || h.net.removes != 1 || h.desktop.takes != 0 {
		t.Fatal("did not restore original manual revision")
	}
	if _, err := os.Stat(filepath.Join(h.tunDir, tunJournal)); !os.IsNotExist(err) {
		t.Fatal("journal survived verified cleanup")
	}
}

func TestManagedTunRollback(t *testing.T) {
	for _, tc := range []struct{ name, code string }{{"launch", "launch_failed"}, {"proof", "tun_owner_unknown"}, {"approval", "tun_unverified"}, {"commit", "storage_unavailable"}} {
		t.Run(tc.name, func(t *testing.T) {
			h := newTunHarness(t)
			h.start()
			switch tc.name {
			case "launch":
				h.core.start = func(_ context.Context, n int) engine.Code {
					if n == 2 {
						return engine.LaunchFailed
					}
					return engine.OK
				}
			case "proof":
				h.child.noProof = true
			case "approval":
				h.child.denied = true
			case "commit":
				h.journal = &faultJournal{managedJournal: h.journal, fail: committed}
			}
			assertManaged(t, h.toggle(true), tc.code)
			s := h.Snapshot()
			if !s.RolledBack || s.Mode != render.Manual || len(h.core.starts) != 3 || h.core.starts[2].TUN ||
				s.Recovery.Code != "" || h.net.state.Present != (tun.Objects{}) || h.desktop.takes != 0 {
				t.Fatal("expected one safe rollback")
			}
		})
	}
}
