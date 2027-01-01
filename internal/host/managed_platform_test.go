package host

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/13266750/juejuncn_vpn/internal/catalog"
	"github.com/13266750/juejuncn_vpn/internal/corestore"
	"github.com/13266750/juejuncn_vpn/internal/engine"
	"github.com/13266750/juejuncn_vpn/internal/local"
	"github.com/13266750/juejuncn_vpn/internal/platform/autostart"
	"github.com/13266750/juejuncn_vpn/internal/platform/sysproxy"
)

func TestManagedProxyRestoreBeforeStop(t *testing.T) {
	for _, op := range []string{"switch", "stop", "exit", "close"} {
		t.Run(op, func(t *testing.T) {
			h, f := managedDesktop(t)
			h.start()
			takeManagedProxy(t, h)
			gen := h.current().Generation
			var restored bool
			f.onRestore = func() {
				if !h.core.Idle() && f.state.Active {
					restored = true
				}
			}
			h.core.restore = func() engine.Code {
				if !restored || f.state.Active {
					t.Error("engine stop preceded proxy restoration")
				}
				return engine.OK
			}
			switch op {
			case "switch":
				assertManaged(t, h.switchTo(catalog.Xray), "")
				if h.Snapshot().Kind != engine.Xray || h.current().Generation == gen {
					t.Fatal("switch did not commit")
				}
			case "stop":
				assertManaged(t, h.Stop(t.Context(), gen), "")
			case "exit":
				assertManaged(t, h.Exit(t.Context(), ""), "stale_generation")
				assertManaged(t, h.Exit(t.Context(), gen), "")
			case "close":
				if h.Close() != nil {
					t.Fatal("close failed")
				}
			}
			if !restored || f.state.Active || f.takes != 1 || (op == "close" || op == "exit") != h.Snapshot().Closed {
				t.Fatal("missing restoration or automatic reattachment")
			}
		})
	}
}

func TestManagedProxyRecoveryBarrier(t *testing.T) {
	for _, op := range []string{"switch", "stop", "exit", "status", "missing record"} {
		t.Run(op, func(t *testing.T) {
			h, f := managedDesktop(t)
			h.start()
			takeManagedProxy(t, h)
			gen := h.current().Generation
			f.restoreIssue = sysproxy.Issue{Code: sysproxy.ExternalChange, Hint: syntheticMarker, ConfirmExit: true}
			var p Issue
			switch op {
			case "switch":
				p = h.switchTo(catalog.Xray)
			case "stop":
				p = h.Stop(t.Context(), gen)
			case "exit":
				p = h.Exit(t.Context(), gen)
			case "status":
				f.statusIssue = f.restoreIssue
				_, p = h.ProxyStatus(t.Context(), h.current())
			case "missing record":
				f.state, f.restoreIssue = sysproxy.State{}, sysproxy.Issue{}
				p = h.ProxyRestore(t.Context(), h.current())
				if p.Cause != "record_failed" {
					t.Fatal("vanished record taken for verified recovery")
				}
			}
			assertManaged(t, p, "proxy_recovery_required")
			s := h.Snapshot()
			checkManagedSafe(t, s)
			if h.core.Idle() || s.Phase != engine.RecoveryRequired || len(h.core.starts) != 1 || s.Recovery.ConfirmExit || s.Recovery.Cause == "" {
				t.Fatal("recovery failure released core, restarted or allowed bypass")
			}
			c := h.current()
			state, p := h.ProxyStatus(t.Context(), c)
			assertManaged(t, p, "proxy_recovery_required")
			if state.Active || !state.Pending || state.Warning != s.Recovery {
				t.Fatal("failed recovery reported as active")
			}
			_, p = h.PreviewApply(t.Context(), c, "")
			assertManaged(t, p, "proxy_recovery_required")
			assertManaged(t, h.Start(t.Context(), c, "invalid"), "proxy_recovery_required")
			assertManaged(t, h.ProxyTakeover(t.Context(), c, "invalid"), "proxy_recovery_required")
			_, p = h.SetAutostart(t.Context(), c, true)
			assertManaged(t, p, "proxy_recovery_required")
			_, p = h.AutostartStatus(t.Context(), c)
			assertManaged(t, p, "")
			before := f.restores
			if h.Close() == nil || h.Snapshot().Closed || f.restores != before || h.platform.login.(*fakeLogin).enabled != 0 {
				t.Fatal("closed, wrote login or replayed recovery")
			}
			f.restoreIssue, f.statusIssue = sysproxy.Issue{}, sysproxy.Issue{}
			// Simulate the original, identifiable record being available again.
			f.state = sysproxy.State{Scope: "wininet_default", Pending: true, Phase: "active"}
			assertManaged(t, h.ProxyRestore(t.Context(), h.current()), "")
			if h.Snapshot().Recovery.Code != "" || f.state.Active {
				t.Fatal("explicit retry did not clear only the proxy barrier")
			}
			assertManaged(t, h.Stop(t.Context(), h.current().Generation), "")
		})
	}
}

func TestManagedProxyAutonomousLoss(t *testing.T) {
	h, f := managedDesktop(t)
	h.start()
	gen := h.core.Snapshot().Generation
	hooks := h.platformHooks(engine.Hooks{})
	preview := previewManagedProxy(t, h)
	hooks.EntryLost(gen)
	assertManaged(t, h.ProxyTakeover(t.Context(), h.current(), preview.ID), "preview_expired")
	takeManagedProxy(t, h)
	hooks.EntryLost("obsolete")
	if !f.state.Active {
		t.Fatal("obsolete notification affected current entry")
	}
	hooks.EntryLost(gen)
	if f.state.Active || h.Snapshot().Phase != engine.Ready {
		t.Fatal("no restore on loss of evidence")
	}
	takeManagedProxy(t, h)
	h.core.crash()
	waitTestCondition(t, func() bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		return h.live == nil
	})
	if f.state.Active || h.Snapshot().Phase != engine.Failed || f.takes != 2 {
		t.Fatal("crash did not retire owned proxy")
	}
	assertManaged(t, h.ProxyRestore(t.Context(), h.current()), "")
}

func TestManagedProxyBeforeStopHooks(t *testing.T) {
	h, f := managedDesktop(t)
	h.start()
	takeManagedProxy(t, h)
	gen := h.core.Snapshot().Generation
	called := false
	hooks := h.platformHooks(engine.Hooks{BeforeStop: func(context.Context, string) error {
		called = true
		if f.state.Active {
			t.Fatal("next hook preceded restoration")
		}
		return nil
	}})
	f.restoreIssue.Code = sysproxy.RestoreFailed
	if hooks.BeforeStop(t.Context(), gen) == nil || called {
		t.Fatal("ignored autonomous recovery failure")
	}
	f.restoreIssue = sysproxy.Issue{}
	assertManaged(t, h.ProxyRestore(t.Context(), h.current()), "")
	if hooks.BeforeStop(t.Context(), gen) != nil || !called {
		t.Fatal("did not preserve caller hooks")
	}
}

func TestManagedOpenProxyFirst(t *testing.T) {
	for _, mode := range []string{"healthy", "missing registry", "damaged catalog"} {
		t.Run(mode, func(t *testing.T) {
			app := filepath.Join(t.TempDir(), "app")
			dirs := local.Dirs{State: filepath.Join(app, "state"), Data: filepath.Join(app, "managed")}
			manager, e := corestore.New(t.TempDir())
			if e.Code != "" {
				t.Fatal("test registry")
			}
			reg := manager.Managed()
			if mode == "missing registry" {
				reg = nil
			}
			f := &managedProxyFake{}
			f.onStartup = func() {
				if lock, err := local.Acquire(dirs.State); err == nil {
					lock.Close()
					t.Fatal("startup recovery without instance lock")
				}
				managed := filepath.Join(app, "managed")
				if _, err := os.Stat(managed); !os.IsNotExist(err) {
					t.Fatal("catalog opened before recovery")
				}
				if mode == "damaged catalog" && os.WriteFile(managed, []byte("invalid"), 0600) != nil {
					t.Fatal("create broken catalog fixture")
				}
			}
			f.state = sysproxy.State{Scope: "wininet_default", Pending: true, Phase: "active"}
			f.recoverIssue = sysproxy.Issue{Code: sysproxy.ExternalChange}
			a := managedPlatform{proxy: f, login: &fakeLogin{}}
			m, p := openManaged(dirs, reg, ManagedOptions{}, a)
			assertManaged(t, p, "")
			defer m.Close()
			c := m.Snapshot().ManagedCursor
			if f.recoveries != 1 || m.Snapshot().Recovery.Code != "proxy_recovery_required" || !m.engine.Idle() {
				t.Fatal("startup recovery not first")
			}
			if m.Close() == nil {
				t.Fatal("closed with a pending transaction")
			}
			other, p := openManaged(dirs, reg, ManagedOptions{}, a)
			if other != nil || p.Code != "busy" || f.recoveries != 1 {
				t.Fatal("lost instance lock on recovery failure")
			}
			assertManaged(t, m.ProxyRestore(t.Context(), c), "stale_generation")
			assertManaged(t, m.ProxyRestore(t.Context(), m.Snapshot().ManagedCursor), "")
			s := m.Snapshot()
			if !m.engine.Idle() || s.Recovery.Code == "proxy_recovery_required" || (s.Recovery.Code == "") != (mode == "healthy") {
				t.Fatal("proxy recovery lost independent catalog or core failure")
			}
			if _, p := m.CatalogView(); (p.Code == "") != (mode == "healthy") {
				t.Fatal("unexpected catalog access in degraded startup")
			}
			if m.Close() != nil {
				t.Fatal("verified restore did not release lock")
			}
		})
	}
}

func TestManagedOpenProxyLegacyJournal(t *testing.T) {
	app := filepath.Join(t.TempDir(), "app")
	dirs := local.Dirs{State: filepath.Join(app, "state"), Data: filepath.Join(app, "managed")}
	if local.EnsurePrivateDir(app) != nil || local.EnsurePrivateDir(dirs.State) != nil {
		t.Fatal("private test directories")
	}
	// An invalid journal is rejected before any native system access.
	file := filepath.Join(dirs.State, "proxy-transaction.json")
	if os.WriteFile(file, []byte("malformed"), 0600) != nil {
		t.Fatal("test journal")
	}
	m, p := OpenManaged(dirs, nil, ManagedOptions{})
	assertManaged(t, p, "")
	defer m.Close()
	if s := m.Snapshot(); s.Recovery.Code != "proxy_recovery_required" || s.Recovery.Cause != "record_corrupt" {
		t.Fatal("ignored legacy journal")
	}
	assertManaged(t, m.ProxyRestore(t.Context(), m.Snapshot().ManagedCursor), "proxy_recovery_required")
	if b, err := os.ReadFile(file); err != nil || string(b) != "malformed" {
		t.Fatal("modified corrupt record")
	}
	if os.Remove(file) != nil {
		t.Fatal("remove synthetic journal")
	}
	assertManaged(t, m.ProxyRestore(t.Context(), m.Snapshot().ManagedCursor), "")
}

type managedLoginFake struct {
	fakeLogin
	writeCode autostart.Code
	noEffect  bool
}

func (l *managedLoginFake) Enable() (autostart.State, autostart.Issue) {
	if l.writeCode != "" || l.noEffect {
		l.enabled++
		return autostart.State{Present: true, Enabled: true}, autostart.Issue{Code: l.writeCode, Hint: syntheticMarker}
	}
	return l.fakeLogin.Enable()
}

func (l *managedLoginFake) Disable() (autostart.State, autostart.Issue) {
	if l.writeCode != "" {
		return autostart.State{}, autostart.Issue{Code: l.writeCode}
	}
	return l.fakeLogin.Disable()
}

func TestManagedAutostart(t *testing.T) {
	h, f := managedDesktop(t)
	l := &managedLoginFake{}
	h.platform.login = l
	c := h.current()
	status, p := h.AutostartStatus(t.Context(), c)
	assertManaged(t, p, "")
	if status.Present || status.Enabled {
		t.Fatal("fictional registration")
	}
	for _, enable := range []bool{true, true, false, false} {
		v, p := h.SetAutostart(t.Context(), c, enable)
		assertManaged(t, p, "")
		read, p := h.AutostartStatus(t.Context(), c)
		assertManaged(t, p, "")
		if read != v || read.Enabled != enable || read.Present != enable {
			t.Fatal("registration not confirmed")
		}
	}
	l.state = autostart.State{Present: true}
	for _, enable := range []bool{true, false} {
		_, p = h.SetAutostart(t.Context(), c, enable)
		assertManaged(t, p, "external_change")
	}
	if l.enabled != 1 || l.disabled != 1 {
		t.Fatal("conflict overwritten or repeated write")
	}
	l.state = autostart.State{}
	l.noEffect = true
	_, p = h.SetAutostart(t.Context(), c, true)
	assertManaged(t, p, "readback_failed")
	l.writeCode = autostart.RegisterFailed
	status, p = h.SetAutostart(t.Context(), c, true)
	assertManaged(t, p, "register_failed")
	if status.Enabled {
		t.Fatal("trusted a failed write receipt")
	}
	checkManagedSafe(t, p)
	l.state = autostart.State{Present: true, Enabled: true}
	l.writeCode = autostart.UnregisterFailed
	status, p = h.SetAutostart(t.Context(), c, false)
	assertManaged(t, p, "unregister_failed")
	if !status.Enabled {
		t.Fatal("lost active registration after failed removal")
	}
	l.state = autostart.State{}
	l.issue = autostart.Issue{Code: autostart.Code(syntheticMarker), Hint: syntheticMarker}
	_, p = h.SetAutostart(t.Context(), c, true)
	assertManaged(t, p, "read_failed")
	checkManagedSafe(t, p)
	on, p := h.TunStatus()
	assertManaged(t, p, "tun_unavailable")
	if on || f.takes != 0 || f.restores != 0 || len(h.core.starts) != 0 || h.current() != c {
		t.Fatal("registration affected runtime or networking")
	}
}
