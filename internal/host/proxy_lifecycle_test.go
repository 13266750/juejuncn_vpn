package host

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/business"
	"github.com/13266750/juejuncn_vpn/internal/local"
	"github.com/13266750/juejuncn_vpn/internal/platform/sysproxy"
	"github.com/13266750/juejuncn_vpn/internal/sidecar"
)

func restoreFailure() sysproxy.Issue {
	return sysproxy.Issue{Code: sysproxy.RestoreFailed, Hint: "untrusted", Cause: sysproxy.ReadbackFailed, ConfirmExit: true, OpenSettings: true, Retry: true}
}

func TestProxyStartupRecoveryAndIdleRepair(t *testing.T) {
	for _, tc := range []struct {
		state sysproxy.State
		issue sysproxy.Issue
		code  string
	}{
		{sysproxy.State{Pending: true, Phase: "conflict"}, sysproxy.Issue{}, "recovery_required"},
		{sysproxy.State{}, sysproxy.Issue{Code: sysproxy.RecordCorrupt, Hint: "untrusted"}, "record_corrupt"},
		{sysproxy.State{Active: true}, restoreFailure(), "restore_failed"},
		{sysproxy.State{}, sysproxy.Issue{OpenSettings: true}, "recovery_required"},
	} {
		p := &fakeProxy{state: tc.state, recoverIssue: tc.issue}
		x := newM3(t, p)
		v := x.GetSnapshot()
		if v.ProxyWarning == nil || v.ProxyWarning.Code != tc.code || !v.ProxyWarning.ConfirmExit || !v.ProxyWarning.OpenSettings ||
			v.Proxy.Active || !v.Proxy.Pending || v.Notice.Code != tc.code {
			t.Fatal("missing persistent warning")
		}
		assertSafe(t, v)
		v.ProxyWarning.Code = ""
		v.Proxy.Pending = false
		if r := x.ProxyStatus(x.g, 1); r.Issue.Code != tc.code || !r.Data.Pending {
			t.Fatal("read masked startup problem")
		}
		if r := x.ProxyPreview(t.Context(), x.g, 2); r.Issue.Code != tc.code {
			t.Fatal("preview despite unresolved recovery")
		}
		if r := x.ProxyTakeover(t.Context(), x.g, 3); r.Issue.Code != tc.code || p.takes+p.previews != 0 {
			t.Fatal("takeover despite unresolved recovery")
		}
		if r := x.ProxyRestore(x.g, 4); r.Issue.Code != "" || x.GetSnapshot().ProxyWarning != nil || p.restores != 1 {
			t.Fatal("retry recovery")
		}
		x.take(t)
	}

	d := private(t)
	p := &fakeProxy{state: sysproxy.State{Pending: true}, recoverIssue: restoreFailure()}
	s, err := openService(d, Desktop{Quit: func() {}}, func(string, string) sidecar.Discovery { return sidecar.Discovery{State: sidecar.Missing} }, nil,
		func(string) adapters { return fakeAdapters(p) })
	if err != nil {
		t.Fatal("uninstalled recovery")
	}
	defer s.lock.Close()
	g := s.GetSnapshot().Generation
	if s.ProxyStatus(g, 1).Issue.Code != "restore_failed" || s.ProxyRestore(g, 2).Issue.Code != "" || s.Exit().Code != "" ||
		p.recoveries != 1 || p.restores != 1 {
		t.Fatal("repair without a sidecar")
	}
}

func TestProxyStopExitAndConfirmation(t *testing.T) {
	for _, confirm := range []bool{true, false} {
		x := newM3(t, nil)
		x.take(t)
		if p := x.ProxyConfirmExit(x.g, 3); p.Issue.Code == "" || x.quits.Load() != 0 {
			t.Fatal("premature exit bypass")
		}
		x.p.restoreIssue = restoreFailure()
		for _, exit := range []bool{false, true} {
			var p Issue
			if exit {
				p = x.Exit()
			} else {
				p = x.Stop(x.g)
			}
			if p.Code != "restore_failed" || p.Cause != "readback_failed" || !p.OpenSettings || !p.ConfirmExit || !p.Retry ||
				x.GetSnapshot().Notice != p || x.quits.Load() != 0 || !x.f.Snapshot().ProcessAlive || x.b.closed.Load() != 0 ||
				!x.b.allow() || x.GetSnapshot().Pending != "" || x.GetSnapshot().ProxyWarning == nil {
				t.Fatal("failed recovery lost ownership")
			}
			assertSafe(t, p)
			assertLocked(t, x.d)
		}
		if x.ProxyConfirmExit("old", 4).Issue.Code != "stale_generation" {
			t.Fatal("stale override")
		}
		if confirm {
			r := x.ProxyConfirmExit(x.g, 5)
			if r.Issue.Code != "" || r.Data == nil || !*r.Data || x.quits.Load() != 1 || x.b.closed.Load() != 1 ||
				x.f.Snapshot().ProcessAlive || !x.p.state.Pending || x.p.restores != 2 || x.GetSnapshot().ProxyWarning == nil {
				t.Fatal("explicit exit lost record or retried restore")
			}
			l, err := local.Acquire(x.d.State)
			if err != nil {
				t.Fatal("confirmed exit retained lock")
			}
			l.Close()
		} else {
			x.p.restoreIssue = sysproxy.Issue{}
			x.p.onRestore = func() {
				if x.b.closed.Load() != 0 || !x.f.Snapshot().ProcessAlive || x.GetSnapshot().Pending != "stop" {
					t.Error("retired before restore")
				}
				assertLocked(t, x.d)
			}
			x.f.shutdown = func(context.Context) error {
				if x.p.state.Pending || x.b.closed.Load() != 1 {
					t.Error("shutdown order")
				}
				x.f.change(func(v *sidecar.Snapshot) { v.ProcessAlive = false; v.Phase = sidecar.Stopped; v.Generation++ })
				return nil
			}
			if x.Stop(x.g).Code != "" || x.quits.Load() != 0 || x.GetSnapshot().ProxyWarning != nil {
				t.Fatal("recovery retry stop")
			}
			assertLocked(t, x.d)
			x.f.shutdown = nil
			if x.Exit().Code != "" || x.p.restores != 3 || x.quits.Load() != 1 {
				t.Fatal("exit after stop")
			}
		}
	}
}

func TestProxyFailedTakeoverAndRecoveryConflict(t *testing.T) {
	x := newM3(t, nil)
	x.p.takeIssue = restoreFailure()
	x.ProxyPreview(t.Context(), x.g, 1)
	r := x.ProxyTakeover(t.Context(), x.g, 2)
	if r.Issue.Code != "restore_failed" || !r.Data.Pending || r.Data.Active || x.b.closed.Load() != 0 || x.quits.Load() != 0 ||
		x.GetSnapshot().ProxyWarning == nil || x.p.takes != 1 {
		t.Fatal("lost failed takeover")
	}
	assertLocked(t, x.d)
	assertSafe(t, r)
	if x.ProxyRestore(x.g, 3).Issue.Code != "" {
		t.Fatal("recovery")
	}
	x.p.takeIssue = sysproxy.Issue{Code: sysproxy.WriteFailed, Hint: "untrusted"}
	x.ProxyPreview(t.Context(), x.g, 4)
	if p := x.ProxyTakeover(t.Context(), x.g, 5); p.Issue.Code != "write_failed" || p.Data.Active || x.GetSnapshot().ProxyWarning != nil {
		t.Fatal("rolled back failure")
	}
	x.p.takeIssue = sysproxy.Issue{}
	x.take(t)
	x.p.statusIssue = sysproxy.Issue{Code: sysproxy.ExternalChange, ConfirmExit: true}
	if p := x.ProxyStatus(x.g, 6); p.Issue.Code != "external_change" || p.Data.Active || !p.Data.Pending {
		t.Fatal("external override")
	}
	x.p.restoreIssue = x.p.statusIssue
	if p := x.Exit(); p.Code != "external_change" || x.quits.Load() != 0 {
		t.Fatal("exit after external change")
	}
	assertLocked(t, x.d)
}

func TestProxyReleaseBeforeEntryChanges(t *testing.T) {
	for _, op := range []string{"disconnect", "connect", "setRoute", "setTun"} {
		t.Run(op, func(t *testing.T) {
			x := newM3(t, nil)
			x.take(t)
			var calls []string
			x.b.onCall = func(name string) { calls = append(calls, name) }
			x.b.connect = func(context.Context, int, bool) (sidecar.Node, business.Issue) {
				calls = append(calls, "connect")
				return x.b.evidence.Node, business.Issue{}
			}
			x.p.onRestore = func() { calls = append(calls, "restore") }
			call := func() Issue {
				switch op {
				case "disconnect":
					return x.Disconnect(t.Context(), x.g, 10).Issue
				case "connect":
					return x.Connect(t.Context(), x.g, 10, 8, true).Issue
				case "setRoute":
					return x.SetRoute(t.Context(), x.g, 10, 0).Issue
				default:
					return x.SetTun(t.Context(), x.g, 10, true).Issue
				}
			}
			want := []string{"restore"}
			if op == "setTun" {
				want = []string{"tunStatus", "restore"}
			}
			if op == "setRoute" {
				want = []string{"routes", "restore"}
			}
			x.p.restoreIssue = restoreFailure()
			if p := call(); p.Code != "restore_failed" || !p.ConfirmExit || !slices.Equal(calls, want) ||
				x.b.disconnected != 0 || len(x.b.tunChanges) != 0 || !x.b.allow() || !awaitFull(t, x.Service, x.g).Node.Running {
				t.Fatal("continued after failure", calls)
			}
			assertLocked(t, x.d)
			calls = nil
			x.p.restoreIssue = sysproxy.Issue{}
			p := call()
			if (op != "setRoute" && p.Code != "") || !slices.Equal(calls, append(want, op)) {
				t.Fatal("release order", calls)
			}
			if op == "setTun" && (!awaitFull(t, x.Service, x.g).Node.TUN || !slices.Equal(x.b.tunChanges, []bool{true})) {
				t.Fatal("missing TUN readback")
			}
		})
	}
}

func TestProxyTunPreflightProtectsWorkingEntry(t *testing.T) {
	x := newM3(t, nil)
	x.take(t)
	before := x.b.tun
	for _, tc := range []struct {
		code   string
		change func(*business.TunStatus)
	}{
		{"kill_switch_failed", func(v *business.TunStatus) {
			x.b.tunProblem = business.Issue{Code: business.KillSwitchFailed}
			v.EnableIssue = business.Issue{Code: "tun_conflict"}
		}},
		{"needs_privileges", func(v *business.TunStatus) {
			v.EnableIssue = business.Issue{Code: sidecar.NeedsPrivileges, Hint: "untrusted"}
		}},
		{"not_headless", func(v *business.TunStatus) { v.Headless = false }},
		{"core_unavailable", func(v *business.TunStatus) { v.Core = false }},
		{"tun_capability_unknown", func(v *business.TunStatus) { v.Capability = "unknown" }},
		{"needs_privileges", func(v *business.TunStatus) { v.Capability = "unavailable" }},
		{"tun_conflict", func(v *business.TunStatus) { v.Conflict = true }},
		{"busy", func(v *business.TunStatus) { v.Node.State = "connecting" }},
		{"degraded", func(v *business.TunStatus) { v.Degraded = "unknown" }},
	} {
		x.b.tun = before
		x.b.tunProblem = business.Issue{}
		tc.change(&x.b.tun)
		r := x.SetTun(t.Context(), x.g, 10, true)
		if r.Issue.Code != tc.code || r.Issue.Hint == "" || r.Data.Current == nil || x.p.restores != 0 || !x.p.state.Active ||
			len(x.b.tunChanges) != 0 {
			t.Error("released entry before eligibility", tc.code, r.Issue.Code)
		}
		assertSafe(t, r)
	}
	x.b.tun = before
	x.p.onRestore = func() { x.f.change(func(v *sidecar.Snapshot) { v.UpdatedAt = time.Now().Add(-time.Minute) }) }
	if p := x.SetTun(t.Context(), x.g, 11, true); p.Issue.Code != "stale_generation" || p.Data != nil ||
		len(x.b.tunChanges) != 0 || x.p.restores != 1 {
		t.Fatal("write despite revoked gate")
	}
}
