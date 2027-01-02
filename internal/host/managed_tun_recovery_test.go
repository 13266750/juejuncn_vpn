package host

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/catalog"
	"github.com/13266750/juejuncn_vpn/internal/engine"
	"github.com/13266750/juejuncn_vpn/internal/local"
	"github.com/13266750/juejuncn_vpn/internal/platform/tun"
	"github.com/13266750/juejuncn_vpn/internal/render"
)

func TestManagedTunResidualBarrier(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*tunFake)
		writes int
	}{
		{"unowned", func(f *tunFake) { f.state.Owner = "" }, 0},
		{"lost witness", func(f *tunFake) { f.state.OwnershipReady = false }, 0},
		{"traffic after stop", func(f *tunFake) { f.state.Traffic = f.traffic }, 0},
		{"live generation after stop", func(f *tunFake) { f.state.CreatorGeneration = f.creator }, 0},
		{"unproven interface", func(f *tunFake) { f.state.Proven.Interface = 0 }, 0},
		{"unproven IPv4", func(f *tunFake) { f.state.Proven.IPv4 = 0 }, 0},
		{"unproven IPv6", func(f *tunFake) { f.state.Proven.IPv6 = 0 }, 0},
		{"unproven DNS", func(f *tunFake) { f.state.Proven.DNS = 0 }, 0},
		{"replaced", func(f *tunFake) { f.state.Present.Interface++ }, 0},
		{"changed DNS", func(f *tunFake) { f.state.Baseline.DNS++ }, 0},
		{"changed route", func(f *tunFake) { f.state.Present.IPv6++ }, 0},
		{"lost permissions", func(f *tunFake) { f.state.Elevated = false }, 0},
		{"mutation failed", func(f *tunFake) { f.failRemove = true }, 1},
		{"readback failed", func(f *tunFake) { f.noEffect = true }, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newTunHarness(t)
			h.start()
			assertManaged(t, h.toggle(true), "")
			before := h.net.state
			tc.mutate(h.net)
			assertManaged(t, h.toggle(false), "tun_cleanup_pending")
			s := h.Snapshot()
			if s.Phase != engine.RecoveryRequired || s.Recovery.Code != "tun_cleanup_pending" ||
				!h.core.Idle() || h.net.removes != tc.writes || len(h.core.starts) != 2 {
				t.Fatal("residual did not block restart")
			}
			checkManagedSafe(t, s)
			v, p := h.InspectTun(t.Context(), h.current())
			assertManaged(t, p, "tun_cleanup_pending")
			if v.Enabled || !v.Pending || v.Warning.Code != p.Code {
				t.Fatal("missing pending status")
			}
			_, p = h.PreviewApply(t.Context(), h.current(), "")
			assertManaged(t, p, "tun_cleanup_pending")
			_, p = h.PreviewTun(t.Context(), h.current(), true)
			assertManaged(t, p, "tun_cleanup_pending")
			_, p = h.ProxyPreview(t.Context(), h.current())
			assertManaged(t, p, "tun_cleanup_pending")
			if h.Close() == nil || h.net.removes != tc.writes {
				t.Fatal("close bypassed or retried failed cleanup")
			}
			assertManaged(t, h.CleanupTun(t.Context(), h.current()), "tun_cleanup_pending")
			if _, fi, err := readManagedRecord[tunRecord](h.tunDir, tunJournal); err != nil || fi == nil {
				t.Fatal("lost recovery evidence")
			}
			h.net.state = before
			h.net.state.Present.IPv6 = 0 // one object has already disappeared
			h.net.state.Proven.IPv6 = 0
			h.net.failRemove, h.net.noEffect = false, false
			assertManaged(t, h.CleanupTun(t.Context(), h.current()), "")
			if h.Snapshot().Recovery.Code != "" || h.net.state.Present != (tun.Objects{}) || len(h.core.starts) != 2 {
				t.Fatal("explicit cleanup failed or reconnected")
			}
			vp := h.preview("")
			assertManaged(t, h.Start(t.Context(), h.current(), vp.ID), "")
			if h.Snapshot().Mode != render.Manual {
				t.Fatal("unexpected auto-enable")
			}
		})
	}
}

func TestManagedTunCreatorGeneration(t *testing.T) {
	for _, wrong := range []string{"", "previous"} {
		h := newTunHarness(t)
		h.start()
		h.net.onInspect = func() {
			if h.net.state.Owner != "" {
				// Keep the correct operation, objects and dual-stack traffic.
				// None of those can repair a stale or missing creator.
				h.net.creator = wrong
			}
		}
		p := h.toggle(true)
		assertManaged(t, p, "tun_cleanup_pending")
		r, fi, err := readManagedRecord[tunRecord](h.tunDir, tunJournal)
		if p.Cause != "tun_owner_unknown" || err != nil || fi == nil || r.Owned != (tun.Objects{}) ||
			h.net.removes != 0 || !h.core.Idle() || len(h.core.starts) != 2 {
			t.Fatal("wrong creator authorized recording, removal or restart")
		}
		h.net.state = testTunState()
		assertManaged(t, h.CleanupTun(t.Context(), h.current()), "")
	}
}

func TestManagedTunTrafficProof(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*tun.TrafficProof)
	}{
		{"no packets", func(p *tun.TrafficProof) { *p = tun.TrafficProof{} }},
		{"missing IPv4", func(p *tun.TrafficProof) { p.IPv4 = false }},
		{"missing IPv6", func(p *tun.TrafficProof) { p.IPv6 = false }},
		{"previous process", func(p *tun.TrafficProof) { p.Generation = "previous" }},
		{"different interface", func(p *tun.TrafficProof) { p.Objects.Interface++ }},
		{"different route set", func(p *tun.TrafficProof) { p.Objects.IPv6++ }},
		{"different DNS", func(p *tun.TrafficProof) { p.Objects.DNS++ }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newTunHarness(t)
			h.start()
			h.net.changeTraffic = tc.change
			assertManaged(t, h.toggle(true), "tun_unverified")
			s := h.Snapshot()
			if !s.RolledBack || s.Mode != render.Manual || s.Recovery.Code != "" ||
				h.net.removes != 1 || h.net.state.Present != (tun.Objects{}) || len(h.core.starts) != 3 {
				t.Fatal("data path failure must clean verified objects before one manual rollback")
			}
		})
	}
}

func TestManagedTunTrafficFailureKeepsUnknownResidual(t *testing.T) {
	h := newTunHarness(t)
	h.start()
	h.net.changeTraffic = func(p *tun.TrafficProof) {
		p.IPv6 = false
		// The next read, after the process exits, sees a replacement.
		h.net.state.Present.DNS++
	}
	p := h.toggle(true)
	assertManaged(t, p, "tun_cleanup_pending")
	if p.Cause != "tun_unverified" || h.net.removes != 0 || !h.core.Idle() || len(h.core.starts) != 2 {
		t.Fatal("traffic failure authorized a foreign deletion or restart")
	}
	r, fi, err := readManagedRecord[tunRecord](h.tunDir, tunJournal)
	if err != nil || fi == nil || r.Owned != testObjects() {
		t.Fatal("lost original object identities")
	}
	h.net.state.Present = r.Owned
	assertManaged(t, h.CleanupTun(t.Context(), h.current()), "")
}

func TestManagedTunUncommittedResidual(t *testing.T) {
	h := newTunHarness(t)
	h.start()
	h.child.noProof = true
	h.core.start = func(_ context.Context, n int) engine.Code {
		if n == 2 {
			h.net.state.Present = testObjects()
		}
		return engine.OK
	}
	p := h.toggle(true)
	assertManaged(t, p, "tun_cleanup_pending")
	if p.Cause != "tun_owner_unknown" || !h.core.Idle() || h.net.removes != 0 || len(h.core.starts) != 2 {
		t.Fatal("unproven activation was deleted or relaunched")
	}
	h.net.state.Present = tun.Objects{}
	assertManaged(t, h.CleanupTun(t.Context(), h.current()), "")
}

func TestManagedTunLateProxy(t *testing.T) {
	h := newTunHarness(t)
	h.start()
	h.core.start = func(_ context.Context, n int) engine.Code {
		if n == 2 {
			h.desktop.state.Phase = "active"
			h.desktop.state.Active = true
			h.desktop.state.Scope = "wininet_default"
		}
		return engine.OK
	}
	p := h.toggle(true)
	assertManaged(t, p, "tun_cleanup_pending")
	if !h.core.Idle() || !h.desktop.state.Active || h.net.removes != 0 || h.Snapshot().Recovery.Code != "proxy_recovery_required" {
		t.Fatal("late proxy was touched or tunnel remained live")
	}
	assertManaged(t, h.ProxyRestore(t.Context(), h.current()), "")
	if h.Snapshot().Recovery.Code != "tun_cleanup_pending" {
		t.Fatal("proxy repair dropped TUN barrier")
	}
	assertManaged(t, h.CleanupTun(t.Context(), h.current()), "")
	if h.net.removes != 1 || len(h.core.starts) != 2 {
		t.Fatal("cleanup did not settle both recoveries")
	}
}

func TestManagedTunLostJournal(t *testing.T) {
	h := newTunHarness(t)
	h.start()
	assertManaged(t, h.toggle(true), "")
	r, _, err := readManagedRecord[tunRecord](h.tunDir, tunJournal)
	if err != nil || os.Remove(filepath.Join(h.tunDir, tunJournal)) != nil {
		t.Fatal("fixture journal")
	}
	assertManaged(t, h.Stop(t.Context(), h.current().Generation), "tun_cleanup_pending")
	assertManaged(t, h.CleanupTun(t.Context(), h.current()), "tun_cleanup_pending")
	if h.net.removes != 0 {
		t.Fatal("removed without durable ownership")
	}
	if writeManagedRecord(h.tunDir, tunJournal, r) != nil {
		t.Fatal("restore fixture")
	}
	assertManaged(t, h.CleanupTun(t.Context(), h.current()), "")
}

func TestManagedTunStartup(t *testing.T) {
	for _, mode := range []string{"owned", "partial", "replaced DNS", "no proof", "already gone", "unknown absence", "foreign", "malformed"} {
		t.Run(mode, func(t *testing.T) {
			app := filepath.Join(t.TempDir(), "app")
			dirs := local.Dirs{State: filepath.Join(app, "state"), Data: filepath.Join(app, "data")}
			if local.EnsurePrivateDir(app) != nil || local.EnsurePrivateDir(dirs.State) != nil {
				t.Fatal("private fixture")
			}
			f := &tunFake{state: testTunState()}
			r := tunRecord{Schema: 1, Operation: catalog.NewID(), Baseline: f.state.Baseline, Owned: testObjects()}
			f.state.Present, f.state.Owner = r.Owned, r.Operation
			f.state.Proven = r.Owned
			switch mode {
			case "partial", "replaced DNS":
				// A crash can leave only some objects. Even a fresh witness
				// with the same owner cannot replace the journal's identity.
				f.state.Present = tun.Objects{IPv4: r.Owned.IPv4, DNS: r.Owned.DNS}
				if mode == "replaced DNS" {
					f.state.Present.DNS++
				}
				f.state.Proven = f.state.Present
			case "no proof":
				r.Owned = tun.Objects{}
			case "already gone", "unknown absence":
				f.state.OwnershipReady = mode == "already gone"
				f.state.Proven = tun.Objects{}
				f.state.Present, f.state.Owner = tun.Objects{}, ""
			case "foreign":
				f.state.Owner = catalog.NewID()
			}
			if writeManagedRecord(dirs.State, tunJournal, r) != nil {
				t.Fatal("startup record")
			}
			if mode == "malformed" && os.WriteFile(filepath.Join(dirs.State, tunJournal), []byte("invalid"), 0600) != nil {
				t.Fatal("malformed fixture")
			}
			proxy := &managedProxyFake{}
			f.onInspect = func() {
				if proxy.recoveries != 1 {
					t.Error("proxy must recover first")
				}
				if lock, err := local.Acquire(dirs.State); err == nil {
					lock.Close()
					t.Error("no instance lock")
				}
			}
			m, p := openManaged(dirs, nil, ManagedOptions{}, managedPlatform{proxy: proxy, tun: f})
			assertManaged(t, p, "")
			defer m.Close()
			s := m.Snapshot()
			wantRemoves := 0
			if mode == "owned" || mode == "partial" {
				wantRemoves = 1
			}
			if !m.engine.Idle() || s.Mode != "" || f.removes != wantRemoves {
				t.Fatal("unsafe startup")
			}
			if wantRemoves == 0 && mode != "already gone" {
				if s.Recovery.Code != "tun_cleanup_pending" || m.Close() == nil {
					t.Fatal("lost recovery barrier")
				}
				if mode == "replaced DNS" {
					got, fi, err := readManagedRecord[tunRecord](dirs.State, tunJournal)
					if err != nil || fi == nil || got != r || f.removes != 0 {
						t.Fatal("replacement changed the journal or authorized a partial removal")
					}
				}
				if mode == "malformed" && writeManagedRecord(dirs.State, tunJournal, r) != nil {
					t.Fatal("repair fixture")
				}
				// Simulate external reconciliation. No force-delete path.
				f.state.OwnershipReady = true
				f.state.Proven = tun.Objects{}
				f.state.Present, f.state.Owner = tun.Objects{}, ""
				assertManaged(t, m.CleanupTun(t.Context(), m.Snapshot().ManagedCursor), "")
			}
			if m.Snapshot().Recovery.Code != "version_unverified" || m.Close() != nil {
				t.Fatal("TUN cleanup erased an independent registry failure")
			}
		})
	}
}

func TestManagedTunAutonomousExit(t *testing.T) {
	for _, foreign := range []bool{false, true} {
		h := newTunHarness(t)
		h.start()
		assertManaged(t, h.toggle(true), "")
		if foreign {
			h.net.state.Owner = ""
		}
		h.core.crash()
		deadline := time.Now().Add(3 * time.Second)
		for {
			h.mu.Lock()
			settled := h.live == nil || h.tunWarning.Code == "tun_cleanup_pending"
			h.mu.Unlock()
			if settled {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("exit watcher did not settle")
			}
			time.Sleep(time.Millisecond)
		}
		if foreign {
			if h.net.removes != 0 || h.Snapshot().Recovery.Code != "tun_cleanup_pending" {
				t.Fatal("removed unknown object")
			}
			h.net.state.Proven = tun.Objects{}
			h.net.state.Present = tun.Objects{}
			assertManaged(t, h.CleanupTun(t.Context(), h.current()), "")
		} else if h.net.removes != 1 || h.Snapshot().Recovery.Code != "" {
			t.Fatal("owned residual survived autonomous exit")
		}
		if len(h.core.starts) != 2 || !h.core.Idle() || h.Snapshot().Mode != "" {
			t.Fatal("restarted after crash")
		}
	}
}

func TestManagedTunLateCancellation(t *testing.T) {
	h := newTunHarness(t)
	h.start()
	v := h.previewTun(true)
	entered, release := make(chan struct{}), make(chan struct{})
	h.net.onInspect = func() {
		h.net.onInspect = nil
		close(entered)
		<-release
	}
	result := make(chan Issue, 1)
	c := h.current()
	go func() { result <- h.SetTun(context.Background(), c, v.ID) }()
	awaitManaged(t, entered)
	_, p := h.ProxyPreview(t.Context(), c)
	assertManaged(t, p, "busy")
	done := make(chan Issue, 1)
	go func() { done <- h.Stop(context.Background(), c.Generation) }()
	deadline := time.Now().Add(3 * time.Second)
	for h.current() == c {
		if time.Now().After(deadline) {
			close(release)
			t.Fatal("stop did not revoke cursor")
		}
		time.Sleep(time.Millisecond)
	}
	close(release)
	assertManaged(t, awaitManaged(t, result), "canceled")
	assertManaged(t, awaitManaged(t, done), "")
	if len(h.core.starts) != 1 || !h.core.Idle() || h.net.removes != 0 {
		t.Fatal("late preview activated TUN")
	}
}

func TestManagedTunPreflightAndDisableFailures(t *testing.T) {
	h := newTunHarness(t)
	h.start()
	c := h.current()
	journal := &faultJournal{managedJournal: h.journal, onWrite: func(r managedRecord) {
		if r.Stage == prepared {
			h.net.state.Elevated = false
		}
	}}
	h.journal = journal
	assertManaged(t, h.toggle(true), "tun_permission")
	if h.current() != c || h.Snapshot().Mode != render.Manual || len(h.core.starts) != 1 {
		t.Fatal("late permission loss stopped live entry")
	}
	h.net.state.Elevated = true
	journal.onWrite = nil
	assertManaged(t, h.toggle(true), "")
	h.core.start = func(context.Context, int) engine.Code { return engine.LaunchFailed }
	assertManaged(t, h.toggle(false), "launch_failed")
	if !h.core.Idle() || len(h.core.starts) != 3 || h.core.starts[2].TUN || h.net.removes != 1 || h.Snapshot().RolledBack {
		t.Fatal("disable failure retried or reactivated TUN")
	}
}
