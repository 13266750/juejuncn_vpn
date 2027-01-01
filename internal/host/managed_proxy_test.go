package host

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/catalog"
	"github.com/13266750/juejuncn_vpn/internal/engine"
	"github.com/13266750/juejuncn_vpn/internal/platform/sysproxy"
)

// The OS transaction itself is exercised with an in-memory journal and OS
// in sysproxy. Here simulate its strict preview, write and recovery receipts.
type managedProxyFake struct {
	fakeProxy
	manual, changed, badTarget, badReadback bool
	onPreview, onStartup                    func()
}

func (f *managedProxyFake) RecoverOnStartup() (sysproxy.State, sysproxy.Issue) {
	if f.onStartup != nil {
		f.onStartup()
	}
	return f.fakeProxy.RecoverOnStartup()
}

func (f *managedProxyFake) Inspect([]string) (sysproxy.State, sysproxy.Issue) {
	v, i := f.Status()
	v.Manual = f.manual
	return v, i
}

func (f *managedProxyFake) Restore() (sysproxy.State, sysproxy.Issue) {
	scope := f.state.Scope
	v, i := f.fakeProxy.Restore()
	if v.Scope != "" && scope != "" {
		v.Scope, f.state.Scope = scope, scope
	}
	return v, i
}

func (f *managedProxyFake) previewChecked(t sysproxy.Target) (sysproxy.State, checkedTakeover, sysproxy.Issue) {
	f.previews++
	f.target = t
	scope := "wininet_default"
	if len(t.Services) != 0 {
		scope = "network_service"
	}
	v := sysproxy.State{Scope: scope, ServiceCount: len(t.Services), Host: t.Host, Port: t.Port, Manual: f.manual,
		PreserveBypass: true, HasBypass: true, Reversible: true}
	if f.badTarget {
		v.Host = "0.0.0.0"
	}
	if f.onPreview != nil {
		f.onPreview()
	}
	return v, func(check func() bool) (sysproxy.State, sysproxy.Issue) {
		if f.changed {
			return sysproxy.State{}, sysproxy.Issue{Code: sysproxy.ExternalChange}
		}
		if !check() {
			return sysproxy.State{}, sysproxy.Issue{Code: sysproxy.InvalidTarget}
		}
		f.takes++
		if f.onApply != nil {
			f.onApply()
		}
		if f.takeIssue.Code != "" {
			return sysproxy.State{}, f.takeIssue
		}
		v.Active, v.Phase = true, "active"
		f.state = v
		if f.badReadback {
			v.Port++
		}
		return v, sysproxy.Issue{}
	}, f.previewIssue
}

func managedDesktop(t *testing.T) (*managedHarness, *managedProxyFake) {
	t.Helper()
	h, f := newManagedHarness(t), &managedProxyFake{}
	h.platform = managedPlatform{proxy: f, login: &fakeLogin{}}
	return h, f
}

func previewManagedProxy(t *testing.T, h *managedHarness, services ...string) ManagedProxyPreview {
	t.Helper()
	v, p := h.ProxyPreview(t.Context(), h.current(), services...)
	assertManaged(t, p, "")
	checkManagedSafe(t, v)
	if v.ID == "" || v.Host != managedLoopback || v.Port != h.Snapshot().HTTP || v.ExpiresAt.Sub(h.now) != time.Minute ||
		v.Impact == "" || !v.HasBypass || !slices.Equal(v.Services, services) {
		t.Fatal("wrong preview or scope")
	}
	return v
}

func takeManagedProxy(t *testing.T, h *managedHarness) {
	t.Helper()
	v := previewManagedProxy(t, h)
	assertManaged(t, h.ProxyTakeover(t.Context(), h.current(), v.ID), "")
}

func TestManagedProxyRequiresLiveEntry(t *testing.T) {
	h, f := managedDesktop(t)
	check := func(want string) {
		t.Helper()
		v, p := h.ProxyPreview(t.Context(), h.current())
		assertManaged(t, p, want)
		if v.ID != "" {
			t.Fatal("unexpected preview")
		}
	}
	check("probe_timeout")
	h.start()
	original := h.core.Snapshot()
	set := func(s engine.Snapshot) {
		h.core.mu.Lock()
		h.core.view = s
		h.core.mu.Unlock()
	}
	v := original
	v.Phase = engine.Probing
	set(v)
	check("probe_timeout")
	v = original
	v.Stale = true
	set(v)
	check("probe_timeout")
	v = original
	v.Evidence.HTTP++
	set(v)
	check("probe_timeout")
	v = original
	v.Evidence.VerifiedAt = time.Time{}
	set(v)
	check("probe_timeout")
	set(original)
	h.core.refresh = func() engine.Code { return engine.ProtocolFailed }
	check("protocol_failed")
	h.core.refresh = nil
	h.core.verify = func(string, engine.Listener) bool { return false }
	check("listener_replaced")
	if f.previews != 0 {
		t.Fatal("consulted platform without entry evidence")
	}
	h.core.verify = nil
	f.badTarget = true
	check("invalid_target")
	f.badTarget = false
	f.manual = true
	check("external_proxy")
	state, p := h.ProxyStatus(t.Context(), h.current())
	assertManaged(t, p, "")
	if !state.External || state.Active || state.Host != "" {
		t.Fatal("misreported external proxy")
	}
	f.manual = false
	for _, code := range []sysproxy.Code{sysproxy.PACConfigured, sysproxy.PolicyLocked, sysproxy.Irreversible, sysproxy.UnsupportedAutoAuth} {
		f.previewIssue = sysproxy.Issue{Code: code, Hint: syntheticMarker}
		check(string(code))
	}
	if f.takes != 0 || h.Snapshot().Recovery.Code != "" {
		t.Fatal("read-only refusals wrote or blocked recovery")
	}
}

func TestManagedProxyBoundPreview(t *testing.T) {
	h, f := managedDesktop(t)
	profile := h.start()
	c := h.current()
	v := previewManagedProxy(t, h)
	h.now = v.ExpiresAt
	assertManaged(t, h.ProxyTakeover(t.Context(), c, v.ID), "preview_expired")
	v = previewManagedProxy(t, h)
	h.core.refresh = func() engine.Code { h.now = v.ExpiresAt; return engine.OK }
	assertManaged(t, h.ProxyTakeover(t.Context(), c, v.ID), "preview_expired")
	h.core.refresh = nil
	v = previewManagedProxy(t, h)
	h.core.verify = func(string, engine.Listener) bool { return false }
	assertManaged(t, h.ProxyTakeover(t.Context(), c, v.ID), "listener_replaced")
	h.core.verify = nil
	assertManaged(t, h.ProxyTakeover(t.Context(), c, v.ID), "preview_expired")
	v = previewManagedProxy(t, h)
	f.changed = true
	assertManaged(t, h.ProxyTakeover(t.Context(), c, v.ID), "external_change")
	f.changed = false
	v = previewManagedProxy(t, h)
	assertManaged(t, h.SelectNode(t.Context(), c, profile.ID, "", ""), "")
	assertManaged(t, h.ProxyTakeover(t.Context(), c, v.ID), "revision_conflict")
	assertManaged(t, h.ProxyTakeover(t.Context(), h.current(), v.ID), "preview_expired")
	c = h.current()
	v = previewManagedProxy(t, h)
	assertManaged(t, h.switchTo(catalog.Xray), "")
	assertManaged(t, h.ProxyTakeover(t.Context(), c, v.ID), "stale_generation")
	assertManaged(t, h.ProxyTakeover(t.Context(), h.current(), v.ID), "preview_expired")
	c = h.current()
	v = previewManagedProxy(t, h)
	v.Host, v.Port = "0.0.0.0", 8888
	assertManaged(t, h.ApplyPlan(t.Context(), c, v.ID), "preview_expired")
	assertManaged(t, h.ProxyTakeover(t.Context(), c, v.ID), "")
	assertManaged(t, h.ProxyTakeover(t.Context(), c, v.ID), "preview_expired")
	_, p := h.ProxyPreview(t.Context(), c)
	assertManaged(t, p, "already_owned")
	s, p := h.ProxyStatus(t.Context(), c)
	assertManaged(t, p, "")
	if !s.Active || s.External || s.Port != 2080 || s.Host != managedLoopback || f.takes != 1 || f.target.Port != 2080 || f.target.Host != managedLoopback {
		t.Fatal("caller altered target, replayed or used SOCKS instead of HTTP")
	}
	assertManaged(t, h.ProxyRestore(t.Context(), c), "")
	if f.state.Active || h.Snapshot().Phase != engine.Ready {
		t.Fatal("restore must retain the manual entry")
	}
}

func TestManagedProxyServices(t *testing.T) {
	h, f := managedDesktop(t)
	h.start()
	f.names = []string{"Wi-Fi", "有线网络", "https://" + syntheticMarker, "runtime/config.json"}
	s, p := h.ProxyStatus(t.Context(), h.current())
	assertManaged(t, p, "")
	checkManagedSafe(t, s)
	if len(s.Services) != 2 {
		t.Fatal("unsafe service labels")
	}
	for _, names := range [][]string{{"other"}, {"Wi-Fi", "Wi-Fi"}, {f.names[2]}} {
		_, p := h.ProxyPreview(t.Context(), h.current(), names...)
		assertManaged(t, p, "invalid_target")
	}
	selected := []string{"Wi-Fi"}
	v := previewManagedProxy(t, h, selected...)
	selected[0], v.Services[0] = "other", "other"
	f.names[0] = "changed"
	assertManaged(t, h.ProxyTakeover(t.Context(), h.current(), v.ID), "external_change")
	f.names[0] = "Wi-Fi"
	v = previewManagedProxy(t, h, "Wi-Fi")
	v.Services[0] = "other"
	assertManaged(t, h.ProxyTakeover(t.Context(), h.current(), v.ID), "")
	s, p = h.ProxyStatus(t.Context(), h.current())
	assertManaged(t, p, "")
	if !s.Active || !slices.Equal(s.Selected, []string{"Wi-Fi"}) || !slices.Equal(f.target.Services, s.Selected) || f.takes != 1 {
		t.Fatal("service selection changed")
	}
	f.servicesIssue = sysproxy.Issue{Code: sysproxy.NoSession}
	s, p = h.ProxyStatus(t.Context(), h.current())
	assertManaged(t, p, "proxy_recovery_required")
	if s.Active || !s.Pending || p.Cause != "no_session" {
		t.Fatal("lost service enumeration while retaining active ownership")
	}
	f.servicesIssue = sysproxy.Issue{}
	assertManaged(t, h.ProxyRestore(t.Context(), h.current()), "")
}

func TestManagedProxyRollback(t *testing.T) {
	h, f := managedDesktop(t)
	h.start()
	before := f.restores
	v := previewManagedProxy(t, h)
	f.badReadback = true
	assertManaged(t, h.ProxyTakeover(t.Context(), h.current(), v.ID), "readback_failed")
	if f.state.Active || f.restores != before+1 || h.Snapshot().Recovery.Code != "" {
		t.Fatal("mismatched target not rolled back")
	}
	f.restoreIssue.Code = sysproxy.RestoreFailed
	v = previewManagedProxy(t, h)
	p := h.ProxyTakeover(t.Context(), h.current(), v.ID)
	assertManaged(t, p, "proxy_recovery_required")
	if p.Cause != "restore_failed" || p.ConfirmExit {
		t.Fatal("rollback failure not retained")
	}
	f.restoreIssue = sysproxy.Issue{}
	assertManaged(t, h.ProxyRestore(t.Context(), h.current()), "")
}

func TestManagedProxyConcurrentShutdown(t *testing.T) {
	for _, committed := range []bool{true, false} {
		name := "preview"
		if committed {
			name = "after write"
		}
		t.Run(name, func(t *testing.T) {
			h, f := managedDesktop(t)
			h.start()
			entered, release := make(chan struct{}), make(chan struct{})
			block := func() { close(entered); <-release }
			c := h.current()
			done := make(chan Issue, 1)
			if committed {
				v := previewManagedProxy(t, h)
				f.onApply = block
				go func() { done <- h.ProxyTakeover(t.Context(), c, v.ID) }()
			} else {
				f.onPreview = block
				go func() {
					_, p := h.ProxyPreview(t.Context(), c)
					done <- p
				}()
			}
			awaitManaged(t, entered)
			_, p := h.SetAutostart(t.Context(), c, true)
			assertManaged(t, p, "busy")
			stop := make(chan Issue, 1)
			go func() { stop <- h.Stop(context.Background(), c.Generation) }()
			waitTestCondition(t, func() bool { return h.current().Generation != c.Generation })
			close(release)
			want := "canceled"
			if committed {
				want = "stale_generation"
			}
			assertManaged(t, awaitManaged(t, done), want)
			assertManaged(t, awaitManaged(t, stop), "")
			if f.state.Active || h.Snapshot().Recovery.Code != "" || !h.core.Idle() || committed != (f.takes == 1) {
				t.Fatal("late platform result escaped shutdown")
			}
		})
	}
}

func TestManagedProxyLateStatusDoesNotBlockStop(t *testing.T) {
	h, f := managedDesktop(t)
	h.start()
	takeManagedProxy(t, h)
	entered, release := make(chan struct{}), make(chan struct{})
	h.core.verify = func(string, engine.Listener) bool {
		close(entered)
		<-release
		return false
	}
	c := h.current()
	done := make(chan Issue, 1)
	go func() {
		v, p := h.ProxyStatus(t.Context(), c)
		if v.Active || v.Pending || v.Host != "" {
			t.Error("late status escaped cursor")
		}
		done <- p
	}()
	awaitManaged(t, entered)
	stop := make(chan Issue, 1)
	go func() { stop <- h.Stop(t.Context(), c.Generation) }()
	waitTestCondition(t, func() bool { return h.current().Generation != c.Generation })
	close(release)
	assertManaged(t, awaitManaged(t, done), "canceled")
	assertManaged(t, awaitManaged(t, stop), "")
	if f.state.Active || h.Snapshot().Recovery.Code != "" {
		t.Fatal("late status prevented verified shutdown")
	}
}

func TestManagedProxyPreflightPreservesOwner(t *testing.T) {
	h, f := managedDesktop(t)
	h.start()
	takeManagedProxy(t, h)
	c := h.current()
	plan := h.preview(catalog.Xray)
	h.journal = &faultJournal{managedJournal: h.journal, fail: prepared}
	assertManaged(t, h.ApplyPlan(t.Context(), c, plan.ID), "storage_unavailable")
	s, p := h.ProxyStatus(t.Context(), c)
	assertManaged(t, p, "")
	if !s.Active || !f.state.Active || len(h.core.starts) != 1 {
		t.Fatal("failed prepare orphaned the running proxy")
	}
}

func TestManagedProxyCancelBeforeAndAfterCommit(t *testing.T) {
	h, f := managedDesktop(t)
	h.start()
	c := h.current()
	ctx, cancel := context.WithCancel(t.Context())
	v := previewManagedProxy(t, h)
	h.core.refresh = func() engine.Code { cancel(); return engine.OK }
	assertManaged(t, h.ProxyTakeover(ctx, c, v.ID), "canceled")
	if f.takes != 0 {
		t.Fatal("canceled confirmation reached platform")
	}
	h.core.refresh = nil
	ctx, cancel = context.WithCancel(t.Context())
	defer cancel()
	f.onApply = cancel
	v = previewManagedProxy(t, h)
	assertManaged(t, h.ProxyTakeover(ctx, c, v.ID), "")
	if !f.state.Active {
		t.Fatal("late cancellation forgot confirmed change")
	}
	ctx, cancel = context.WithCancel(t.Context())
	defer cancel()
	f.onRestore = cancel
	assertManaged(t, h.ProxyRestore(ctx, c), "")
	if f.state.Active || h.Snapshot().Recovery.Code != "" {
		t.Fatal("late cancellation interrupted restore")
	}
}
