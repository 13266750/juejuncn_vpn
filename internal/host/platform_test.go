package host

import (
	"context"
	"testing"
	"testing/synctest"

	"github.com/13266750/juejuncn_vpn/internal/business"
	"github.com/13266750/juejuncn_vpn/internal/platform/autostart"
	"github.com/13266750/juejuncn_vpn/internal/platform/sysproxy"
	"github.com/13266750/juejuncn_vpn/internal/sidecar"
)

func TestAutostartExplicitOnlyAndSafeState(t *testing.T) {
	x := newM3(t, nil)
	a := x.platform.login.(*fakeLogin)
	if a.reads+a.enabled+a.disabled != 0 {
		t.Fatal("implicit login registration")
	}
	if v := x.AutostartStatus(x.g, 1); v.Data.Enabled || v.Data.Present || a.reads != 1 || v.RequestID != 1 || v.Generation != x.g {
		t.Fatal("initial registration")
	}
	if v := x.SetAutostart("old", 2, true); v.Issue.Code != "stale_generation" || v.Data != nil || a.enabled != 0 {
		t.Fatal("stale login command")
	}
	if p := x.Stop(x.g); p.Code != "" {
		t.Fatal("stop")
	}
	g := x.GetSnapshot().Generation
	on := x.SetAutostart(g, 3, true)
	if !on.Data.Enabled || !on.Data.Present || a.enabled != 1 || on.Issue.Code != "" {
		t.Fatal("enable while stopped")
	}
	off := x.SetAutostart(g, 4, false)
	if off.Data.Enabled || off.Data.Present || a.disabled != 1 || off.Issue.Code != "" {
		t.Fatal("disable")
	}
	assertSafe(t, on)
	assertSafe(t, off)
	for _, code := range []autostart.Code{autostart.ReadFailed, autostart.ReadbackFailed, autostart.RegisterFailed,
		autostart.UnregisterFailed, autostart.InvalidExecutable, autostart.ExternalChange, autostart.UnsupportedPlatform, "untrusted"} {
		a.issue = autostart.Issue{Code: code, Hint: "untrusted"}
		a.state = autostart.State{Present: code == autostart.ExternalChange}
		want := code
		if want == "untrusted" {
			want = autostart.ReadFailed
		}
		for _, v := range []Result[AutostartState]{x.AutostartStatus(g, 5), x.SetAutostart(g, 6, true), x.SetAutostart(g, 7, false)} {
			if v.Issue.Code != string(want) || v.Issue.Hint == "" || v.Data.Enabled || v.Data.Present != a.state.Present {
				t.Error("login error lost", want)
			}
			assertSafe(t, v)
		}
	}
	if a.enabled != 9 || a.disabled != 9 || a.reads != 9 {
		t.Fatal("unexpected retries")
	}
}

func (x *m3Desktop) awaitGate(t *testing.T) {
	t.Helper()
	eventually(t, func() bool {
		x.mu.Lock()
		defer x.mu.Unlock()
		return x.ops.count == 0
	})
}

func TestProxyInFlightExitJoinsAndRetainsFailedRecovery(t *testing.T) {
	x := newM3(t, nil)
	x.ProxyPreview(t.Context(), x.g, 1)
	started, release := make(chan struct{}), make(chan struct{})
	x.p.onApply = func() {
		close(started)
		<-release
	}
	take := make(chan Result[ProxyState], 1)
	go func() { take <- x.ProxyTakeover(t.Context(), x.g, 2) }()
	recv(t, started)
	if x.SetSettings(t.Context(), x.g, 3, nil).Issue.Code != "busy" || x.SetAutostart(x.g, 4, true).Issue.Code != "busy" ||
		x.Disconnect(t.Context(), x.g, 5).Issue.Code != "busy" || x.ProxyRestore(x.g, 6).Issue.Code != "busy" ||
		x.Refresh(x.g).Code != "busy" || x.ProxyPreview(t.Context(), x.g, 7).Issue.Code != "busy" {
		t.Error("transaction interleaved")
	}
	x.p.restoreIssue = restoreFailure()
	done := make(chan Issue, 1)
	go func() { done <- x.Exit() }()
	eventually(t, func() bool { return x.GetSnapshot().Pending == "exit" })
	if x.b.allow() || x.b.closed.Load() != 0 || x.Exit().Code != "busy" {
		t.Error("lost shutdown gate")
	}
	assertLocked(t, x.d)
	close(release)
	if r := recv(t, take); r.Data != nil || r.Issue.Code != "stale_generation" {
		t.Fatal("late takeover published")
	}
	if p := recv(t, done); p.Code != "restore_failed" || x.p.restores != 1 || x.quits.Load() != 0 || !x.b.allow() ||
		x.b.closed.Load() != 0 || !x.GetSnapshot().Proxy.Pending {
		t.Fatal("unreconciled in-flight takeover")
	}
	assertLocked(t, x.d)
}

func TestProxyNoRetryWhenRestoreRacesExit(t *testing.T) {
	x := newM3(t, nil)
	x.take(t)
	started, release := make(chan struct{}), make(chan struct{})
	x.p.restoreIssue = restoreFailure()
	x.p.onRestore = func() {
		close(started)
		<-release
	}
	restore := make(chan Result[ProxyState], 1)
	go func() { restore <- x.ProxyRestore(x.g, 3) }()
	recv(t, started)
	done := make(chan Issue, 1)
	go func() { done <- x.Exit() }()
	eventually(t, func() bool { return x.GetSnapshot().Pending == "exit" })
	close(release)
	recv(t, restore)
	if p := recv(t, done); p.Code != "restore_failed" || x.p.restores != 1 || x.quits.Load() != 0 {
		t.Fatal("duplicate recovery")
	}
	x.p.onRestore = nil
}

func TestProxyGenerationLossAndCoreFailure(t *testing.T) {
	for _, which := range []string{"preview", "commit", "core", "node", "read"} {
		t.Run(which, func(t *testing.T) {
			x := newM3(t, nil)
			bump := func() { x.f.change(func(v *sidecar.Snapshot) { v.Generation++ }) }
			x.p.restoreIssue = restoreFailure()
			switch which {
			case "preview":
				x.ProxyPreview(t.Context(), x.g, 1)
				x.mu.Lock()
				old := x.business
				x.mu.Unlock()
				bump()
				if x.ProxyTakeover(t.Context(), x.g, 2).Issue.Code != "stale_generation" || x.p.takes != 0 || old.preview != nil {
					t.Fatal("plan crossed generations")
				}
				return
			case "commit":
				x.ProxyPreview(t.Context(), x.g, 1)
				x.p.onApply = bump
				if p := x.ProxyTakeover(t.Context(), x.g, 2); p.Issue.Code != "stale_generation" || p.Data != nil {
					t.Fatal("late commit")
				}
			case "core":
				x.take(t)
				x.f.change(func(v *sidecar.Snapshot) { v.CoreAlive = false; v.Phase = sidecar.Degraded })
				x.GetSnapshot()
			case "node":
				x.take(t)
				x.emit(business.Event{Generation: 1, Refresh: business.Refresh{Status: true}, Node: &sidecar.Node{State: "idle"}})
			case "read":
				x.p.onStatus = bump
				if r := x.ProxyStatus(x.g, 1); r.Data != nil || r.Issue.Code != "stale_generation" {
					t.Fatal("platform response after generation loss")
				}
				return
			}
			x.awaitGate(t)
			for range 5 {
				if p := x.GetSnapshot().ProxyWarning; p == nil || p.Code != "restore_failed" {
					t.Fatal("lost recovery warning")
				}
			}
			if x.p.restores != 1 || !x.p.state.Pending {
				t.Fatal("missing or repeated recovery")
			}
			assertLocked(t, x.d)
		})
	}
}

func TestProxyWriteGateBlocksUntilBusinessReturns(t *testing.T) {
	x := newM3(t, nil)
	started, release := make(chan struct{}), make(chan struct{})
	x.b.onCall = func(op string) {
		if op == "updateGeo" {
			close(started)
			<-release
		}
	}
	done := make(chan Result[GeoChange], 1)
	go func() { done <- x.UpdateGeoAssets(t.Context(), x.g, 1, false) }()
	recv(t, started)
	if x.ProxyPreview(t.Context(), x.g, 2).Issue.Code != "busy" || x.SetTun(t.Context(), x.g, 3, true).Issue.Code != "busy" ||
		x.ProxyStatus(x.g, 4).Issue.Code != "busy" {
		t.Error("exclusive operation during business mutation")
	}
	close(release)
	if p := recv(t, done); p.Issue.Code != "pending" || len(x.b.geoFlags) != 1 {
		t.Fatal("lost write evidence")
	}
	x.take(t)
}

func TestProxyCancellationDoesNotWrite(t *testing.T) {
	x := newM3(t, nil)
	ctx, cancel := context.WithCancel(t.Context())
	x.platform.listening = func(context.Context, string, int) bool { cancel(); return true }
	if p := x.ProxyPreview(ctx, x.g, 1); p.Issue.Code != "canceled" || x.p.previews != 0 {
		t.Fatal("cancelled preflight")
	}
	x.platform.listening = func(context.Context, string, int) bool { return true }
	x.ProxyPreview(t.Context(), x.g, 2)
	if p := x.ProxyTakeover(ctx, x.g, 3); p.Issue.Code != "canceled" || x.p.takes != 0 {
		t.Fatal("cancelled takeover")
	}
	x.take(t)
	if p := x.SetTun(ctx, x.g, 4, true); p.Issue.Code != "canceled" || len(x.b.tunChanges) > 0 || x.p.restores != 0 {
		t.Fatal("cancelled switch")
	}
	if p := x.Disconnect(ctx, x.g, 5); p.Issue.Code != "canceled" || x.b.disconnected != 0 || x.p.restores != 0 {
		t.Fatal("cancelled disconnect")
	}
}

func TestProxyRecoveryAfterUnexpectedPendingFlag(t *testing.T) {
	x := newM3(t, nil)
	x.take(t)
	p := &residualProxy{fakeProxy: x.p}
	x.platform.proxy = p
	r := x.Stop(x.g)
	if r.Code != "recovery_required" || !r.ConfirmExit || !x.f.Snapshot().ProcessAlive || x.b.closed.Load() != 0 {
		t.Fatal("ignored residual state")
	}
	x.platform.proxy = x.p
}

type residualProxy struct{ *fakeProxy }

func (p *residualProxy) Restore() (sysproxy.State, sysproxy.Issue) {
	return sysproxy.State{Pending: true}, sysproxy.Issue{}
}

func TestProxyMissingRecordRequiresManualConfirmation(t *testing.T) {
	for _, poll := range []bool{false, true} {
		x := newM3(t, nil)
		x.take(t)
		x.p.state = sysproxy.State{}
		if poll {
			r := x.ProxyStatus(x.g, 3)
			if r.Issue.Code != "record_failed" || !r.Data.Pending || !r.Issue.ConfirmExit {
				t.Fatal("lost evidence on status")
			}
		}
		if p := x.Exit(); p.Code != "record_failed" || !p.ConfirmExit || !p.OpenSettings || x.quits.Load() != 0 {
			t.Fatal("unverified restore")
		}
		assertLocked(t, x.d)
		if p := x.ProxyConfirmExit(x.g, 4); p.Issue.Code != "" || x.quits.Load() != 1 {
			t.Fatal("manual confirmation")
		}
	}
}

func TestProxyShutdownDeadlineKeepsOwnership(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		x := newM3(t, nil)
		x.take(t)
		entered, release := make(chan struct{}), make(chan struct{})
		x.p.onStatus = func() { close(entered); <-release }
		done := make(chan Result[ProxyState], 1)
		go func() { done <- x.ProxyStatus(x.g, 3) }()
		<-entered
		if p := x.Exit(); p.Code != "shutdown_timeout" || x.p.restores != 0 || x.b.closed.Load() != 0 || x.quits.Load() != 0 {
			t.Error("ignored pending platform operation")
		}
		assertLocked(t, x.d)
		close(release)
		<-done
	})
}

func TestProxyNodeLostDuringCommit(t *testing.T) {
	x := newM3(t, nil)
	x.p.onApply = func() {
		x.emit(business.Event{Generation: 1, Refresh: business.Refresh{Status: true}, Node: &sidecar.Node{State: "idle"}})
	}
	x.ProxyPreview(t.Context(), x.g, 1)
	if p := x.ProxyTakeover(t.Context(), x.g, 2); p.Issue.Code != "stale_generation" || p.Data != nil {
		t.Fatal("lost node lit active indicator")
	}
	x.awaitGate(t)
	if x.p.restores != 1 || x.GetSnapshot().Proxy != nil {
		t.Fatal("failed to restore after entry loss")
	}
}

func TestProxyNoOpPreservesEntryAndConfirmedDeleteUsesGate(t *testing.T) {
	x := newM3(t, nil)
	x.take(t)
	if p := x.Connect(t.Context(), x.g, 3, 8, false); p.Issue.Code != "" || !p.Data.Running || x.p.restores != 0 {
		t.Fatal("no-op disconnected proxy")
	}
	x.b.routeProblem = business.Issue{Code: sidecar.Forbidden}
	if p := x.SetRoute(t.Context(), x.g, 4, 0); p.Issue.Code != "forbidden" || x.p.restores != 0 {
		t.Fatal("route error released entry")
	}
	x.b.routeProblem = business.Issue{}
	if p := x.SetRoute(t.Context(), x.g, 5, 42); p.Issue.Code != "not_found" || x.p.restores != 0 {
		t.Fatal("missing route released entry")
	}
	for _, whole := range []bool{true, false} {
		x.p.restoreIssue = restoreFailure()
		a := Impact{Generation: x.g, DeleteGroup: whole, GroupID: 0, StopsRunning: true, ProfileIDs: []int{8}}
		x.mu.Lock()
		x.business.pending = &a
		x.mu.Unlock()
		var r Result[Change]
		if whole {
			r = x.DeleteGroup(t.Context(), x.g, 6, 0, &a)
		} else {
			r = x.DeleteProfiles(t.Context(), x.g, 6, Filter{GroupID: new(int)}, &a)
		}
		if r.Issue.Code != "restore_failed" || !r.Issue.OpenSettings {
			t.Fatal("deletion despite failed restore")
		}
	}
}
