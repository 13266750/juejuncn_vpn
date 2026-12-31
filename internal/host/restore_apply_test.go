package host

import (
	"context"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/business"
	"github.com/13266750/juejuncn_vpn/internal/platform/sysproxy"
	"github.com/13266750/juejuncn_vpn/internal/sidecar"
)

func TestRestoreProxyPreflightAndRevocation(t *testing.T) {
	for _, tc := range []struct {
		mode, code string
		restores   int
	}{
		{"read", "forbidden", 0}, {"expired", "restore_not_ready", 0}, {"incomplete", "invalid_response", 0}, {"changed", "restore_not_ready", 0},
		{"proxy", "restore_failed", 1}, {"stale", "stale_generation", 1}, {"permission", "stale_generation", 1}, {"canceled", "canceled", 1},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			x := newArchive(t)
			x.take(t)
			x.preview(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			x.a.status = func(ctx context.Context, id string) (business.RestoreInspection, business.Issue) {
				v := x.complete()
				switch tc.mode {
				case "read":
					return business.RestoreInspection{}, business.Issue{Code: sidecar.Forbidden, Hint: x.path}
				case "expired":
					return business.RestoreInspection{}, business.Issue{Code: business.RestoreNotReady}
				case "incomplete":
					v.Archive = nil
				case "changed":
					v.RestoreID = "other"
				}
				return v, business.Issue{}
			}
			x.p.onRestore = func() {
				if x.a.checks.Load() != 2 || x.a.applies.Load() != 0 {
					t.Error("proxy before status or after apply")
				}
				if x.SetTun(t.Context(), x.g, 13, true).Issue.Code != "busy" {
					t.Error("TUN interleaved")
				}
				switch tc.mode {
				case "stale":
					x.f.change(func(v *sidecar.Snapshot) { v.Stale = true })
				case "permission":
					x.f.deny = true
				case "canceled":
					cancel()
				}
			}
			if tc.mode == "proxy" {
				x.p.restoreIssue = restoreFailure()
			}
			r := x.ApplyRestore(ctx, x.g, 12, []string{"routes"}, true)
			x.safe(t, r)
			x.p.onRestore = nil
			if r.Issue.Code != tc.code || x.a.applies.Load() != 0 || x.p.restores != tc.restores || x.GetSnapshot().RestoreRecovery != nil {
				t.Fatal("bad preflight result", r.Issue.Code)
			}
			if tc.mode == "proxy" {
				if x.GetSnapshot().ProxyWarning == nil || !r.Issue.ConfirmExit || !r.Issue.OpenSettings {
					t.Fatal("missing warning")
				}
				x.p.restoreIssue = sysproxy.Issue{}
				if x.ProxyRestore(x.g, 14).Issue.Code != "" || x.GetSnapshot().ProxyWarning != nil {
					t.Fatal("manual proxy recovery")
				}
			}
			x.f.deny = false
		})
	}
}

func TestRestoreRestartRequiresReauthenticationAndFull(t *testing.T) {
	x := newArchive(t)
	x.take(t)
	x.preview(t)
	apply := x.a.apply
	x.a.apply = func(ctx context.Context, id string, parts []string, confirmed bool) (business.RestoreChange, business.Issue) {
		if x.p.restores != 1 || x.a.checks.Load() != 2 || x.GetSnapshot().Proxy != nil || x.SetAutostart(x.g, 13, true).Issue.Code != "busy" {
			t.Error("proxy or exclusive gate")
		}
		return apply(ctx, id, parts, confirmed)
	}
	var refreshes, opens atomic.Int32
	refreshed, resume := make(chan struct{}), make(chan struct{})
	x.f.refresh = func(ctx context.Context) error {
		if refreshes.Add(1) != 1 {
			t.Error("repeated reauthentication")
			return nil
		}
		if x.b.closed.Load() != 1 || x.b.allow() {
			t.Error("stale lease")
		}
		close(refreshed)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-resume:
		}
		x.f.change(func(v *sidecar.Snapshot) {
			v.APIReachable = true
			v.Stale = false
			v.Phase = sidecar.Ready
			v.UpdatedAt = time.Now()
		})
		return nil
	}
	emit := make(chan func(business.Event), 1)
	replacement := &testSession{events: func(ctx context.Context, send func(business.Event)) business.Issue {
		emit <- send
		return cancelled(ctx)
	}}
	x.mu.Lock()
	x.openBusiness = func(_ supervisor, n uint64, allow func() bool) (businessSession, business.Issue) {
		if n != 2 || opens.Add(1) != 1 || allow() {
			t.Error("new session opened prematurely")
		}
		replacement.number, replacement.allow = n, allow
		return replacement, business.Issue{}
	}
	x.mu.Unlock()
	ctx := t.Context()
	r := x.ApplyRestore(ctx, x.g, 12, []string{"routes"}, true)
	if r.Issue.Code != "" || !r.Data.Dispatched || !r.Data.NeedsVerification || !r.Data.Restarting || r.Data.State != "applied" ||
		r.Data.SkippedRules != 3 || !slices.Equal(r.Data.Restored, []string{"routes"}) || r.Data.Readback.Code != "restarting" {
		t.Fatal("lost result", r.Issue.Code)
	}
	x.safe(t, r)
	v := x.GetSnapshot()
	if v.RestoreRecovery == nil || !v.RestoreRecovery.WriteBlocked || !v.Stale || v.CanOperate || x.b.allow() ||
		v.RestoreRecovery.State != "reconnecting" || !x.GetBusinessSnapshot(x.g, 14).Data.Stale {
		t.Fatal("missing reconnect barrier")
	}
	v.RestoreRecovery.WriteBlocked = false
	if x.ApplyRestore(ctx, x.g, 15, []string{"routes"}, true).Issue.Code != "restore_already_applied" ||
		x.RestoreCancel(ctx, x.g, 16).Issue.Code != "restore_already_applied" || x.SetAutostart(x.g, 17, true).Issue.Code != "restore_already_applied" ||
		x.SetTun(ctx, x.g, 18, true).Issue.Code != "restore_already_applied" || x.CreateBackup(ctx, x.g, 19, []string{"routes"}).Issue.Code != "restore_already_applied" {
		t.Fatal("writing during restart")
	}
	x.f.change(func(v *sidecar.Snapshot) {
		v.Generation++
		v.Phase = sidecar.Failed
		v.Stale = true
		v.APIReachable = false
	})
	g := x.GetSnapshot().Generation
	recv(t, refreshed)
	if x.GetBusinessSnapshot(x.g, 20).Data != nil || x.GetSnapshot().CanOperate || x.b.closed.Load() != 1 {
		t.Fatal("old generation retained")
	}
	close(resume)
	send := recv(t, emit)
	if x.GetSnapshot().CanOperate || replacement.allow() || x.GetBusinessSnapshot(g, 21).Data != nil {
		t.Fatal("no full snapshot")
	}
	send(business.Event{Generation: 2, Full: true})
	if x.GetSnapshot().CanOperate {
		t.Fatal("incomplete event lifted barrier")
	}
	next := full(2)
	next.Profiles = []business.Profile{{ID: 99}}
	send(next)
	ready := awaitFull(t, x.Service, g)
	v = x.GetSnapshot()
	if ready.Stale || ready.Revision != 1 || ready.Profiles[0].ID != 99 || !v.CanOperate || !replacement.allow() ||
		v.RestoreRecovery.WriteBlocked || !v.RestoreRecovery.NeedsVerification || v.RestoreRecovery.State != "verify" || v.RestoreRecovery.Outcome != "applied" {
		t.Fatal("recovery not based on fresh snapshot")
	}
	if x.ApplyRestore(ctx, x.g, 22, []string{"profiles"}, true).Issue.Code != "stale_generation" || x.a.applies.Load() != 1 ||
		x.a.cancels.Load() != 0 || opens.Load() != 1 || refreshes.Load() != 1 {
		t.Fatal("replayed command")
	}
}

func TestRestoreUnconfirmedAndTimeoutNeverReplay(t *testing.T) {
	for _, mode := range []string{"pending", "unconfirmed", "timeout", "disconnected", "invalid", "canceled"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				x := newArchive(t)
				x.preview(t)
				x.a.apply = func(_ context.Context, id string, _ []string, _ bool) (business.RestoreChange, business.Issue) {
					v := business.RestoreChange{RestoreID: id, Dispatched: true, NeedsVerification: true, State: "unconfirmed", Readback: business.Issue{Code: sidecar.Unreachable, Hint: x.path}}
					switch mode {
					case "pending":
						v.State = "applying"
						return v, business.Issue{Code: business.Pending}
					case "timeout":
						return business.RestoreChange{}, business.Issue{Code: sidecar.TimedOut}
					case "canceled":
						return business.RestoreChange{}, business.Issue{Code: sidecar.Canceled}
					case "disconnected":
						return v, business.Issue{Code: sidecar.Unreachable}
					case "invalid":
						v.State = "untrusted"
						v.Restored = []string{"untrusted"}
						return v, business.Issue{}
					}
					return v, business.Issue{Code: business.Unconfirmed, Detail: sidecar.TimedOut, Hint: "untrusted"}
				}
				r := x.ApplyRestore(t.Context(), x.g, 12, []string{"profiles"}, true)
				want := "unconfirmed"
				if mode == "pending" {
					want = "pending"
				}
				x.safe(t, r)
				if r.Issue.Code != want || !r.Data.NeedsVerification || r.Data.Restored != nil || x.b.allow() {
					t.Fatal("lost uncertainty")
				}
				time.Sleep(125 * time.Second)
				synctest.Wait()
				v := x.GetSnapshot()
				if v.RestoreRecovery.State != "verification_pending" || v.RestoreRecovery.Issue.Code != "timeout" || !v.RestoreRecovery.WriteBlocked ||
					x.RestoreCancel(t.Context(), x.g, 13).Issue.Code != want || x.a.cancels.Load() != 0 ||
					x.ApplyRestore(t.Context(), x.g, 14, []string{"profiles"}, true).Issue.Code != want || x.a.applies.Load() != 1 {
					t.Fatal("timeout lost evidence")
				}
			})
		})
	}
}

func TestRestoreLateResultRetainsVerification(t *testing.T) {
	x := newArchive(t)
	x.preview(t)
	x.a.apply = func(context.Context, string, []string, bool) (business.RestoreChange, business.Issue) {
		x.f.change(func(v *sidecar.Snapshot) {
			v.Generation++
			v.Phase = sidecar.Starting
			v.Stale = true
			v.APIReachable = false
		})
		return business.RestoreChange{}, business.Issue{Code: sidecar.StaleGeneration}
	}
	r := x.ApplyRestore(t.Context(), x.g, 12, []string{"routes"}, true)
	v := x.GetSnapshot()
	if r.Issue.Code != "stale_generation" || r.Data != nil || v.RestoreRecovery == nil || v.RestoreRecovery.Outcome != "unconfirmed" ||
		!v.RestoreRecovery.NeedsVerification || !v.RestoreRecovery.WriteBlocked {
		t.Fatal("lost cross-generation warning")
	}
	x.f.change(func(v *sidecar.Snapshot) {
		v.Phase = sidecar.Ready
		v.Stale = false
		v.APIReachable = true
		v.UpdatedAt = time.Now()
	})
	awaitFull(t, x.Service, v.Generation)
	v = x.GetSnapshot()
	if v.RestoreRecovery.WriteBlocked || !v.RestoreRecovery.NeedsVerification || v.RestoreRecovery.Outcome != "unconfirmed" || x.a.applies.Load() != 1 {
		t.Fatal("late recovery replay")
	}
}

func TestRestoreRecoveryWithoutVisiblePage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		x := newArchive(t)
		x.preview(t)
		var probes int
		x.f.refresh = func(context.Context) error {
			probes++
			if probes == 1 {
				x.f.change(func(v *sidecar.Snapshot) {
					v.Generation++
					v.Stale = true
					v.APIReachable = false
					v.Phase = sidecar.Failed
				})
				return sidecar.Problem{Code: sidecar.Unreachable}
			}
			x.f.change(func(v *sidecar.Snapshot) {
				v.UpdatedAt = time.Now()
				v.Stale = false
				v.APIReachable = true
				v.Phase = sidecar.Ready
			})
			return nil
		}
		if r := x.ApplyRestore(t.Context(), x.g, 12, []string{"profiles"}, true); r.Issue.Code != "" {
			t.Fatal("submit")
		}
		// No page polls during the complete transition.
		time.Sleep(20 * time.Second)
		synctest.Wait()
		if probes != 2 || x.b.closed.Load() != 1 || x.a.applies.Load() != 1 || x.business == nil || !x.business.view.Ready ||
			x.business.generation == x.g || x.restoreBlocked() || x.recovery.view.State != "verify" {
			t.Fatal("reconnect requires a page")
		}
	})
}

func TestRestoreAmbiguityOverridesRejection(t *testing.T) {
	v, p := restoreChangeView(business.RestoreChange{RestoreID: "local7", State: "rejected", Dispatched: true},
		business.Issue{Code: business.Unconfirmed, Detail: sidecar.Canceled}, "local7", []string{"routes"})
	if p.Code != "unconfirmed" || v.State != "unconfirmed" || !v.NeedsVerification {
		t.Fatal("lost interrupted submission")
	}
}

func TestRestoreRejectedCanOnlyDiscard(t *testing.T) {
	x := newArchive(t)
	x.preview(t)
	x.a.apply = func(_ context.Context, id string, _ []string, _ bool) (business.RestoreChange, business.Issue) {
		return business.RestoreChange{RestoreID: id, Dispatched: true, State: "rejected"}, business.Issue{Code: business.ApplyFailed}
	}
	r := x.ApplyRestore(t.Context(), x.g, 12, []string{"profiles"}, true)
	if r.Issue.Code != "apply_failed" || r.Data.State != "rejected" || r.Data.NeedsVerification || x.GetSnapshot().RestoreRecovery != nil ||
		x.ApplyRestore(t.Context(), x.g, 13, []string{"profiles"}, true).Issue.Code != "restore_not_ready" ||
		!x.RestoreCancel(t.Context(), x.g, 14).Data.Discarded || x.a.applies.Load() != 1 {
		t.Fatal("rejection")
	}
}

func TestArchiveProjectionsAndCodes(t *testing.T) {
	x := newArchive(t)
	for _, c := range []sidecar.Code{"backup_failed", "backup_write_failed", "backup_cleanup_unconfirmed", "archive_too_large", "archive_invalid", "upload_failed",
		"bad_offset", "inspect_failed", "apply_failed", "restore_not_ready", "restore_already_applied", "part_unavailable"} {
		p := business.Issue{Code: c, Detail: c, Hint: x.path, Status: 999}
		issue := businessIssue(p)
		out, top := inspectionView(business.RestoreInspection{Readback: p}, p)
		if top != issue || out.Readback != issue || issue.Code != string(c) || issue.Detail != issue.Code || issue.Hint == "" || issue.Status != 0 ||
			strings.Contains(issue.Hint, x.path) {
			t.Fatal("unstable issue", c)
		}
		x.safe(t, out)
	}
	v := x.complete()
	v.Archive.Platform, v.Archive.CreatedAt = "untrusted", x.path
	out, p := inspectionView(v, business.Issue{})
	if p.Code != "" || out.Archive.Platform != "unknown" || out.Archive.CreatedAt != "" {
		t.Fatal("metadata")
	}
	x.safe(t, out)
	for _, field := range []string{"id", "state", "part", "size", "received", "short", "missing", "readback"} {
		v := x.complete()
		switch field {
		case "id":
			v.RestoreID = x.path
		case "state":
			v.State = "untrusted"
		case "part":
			v.Archive.Parts[0] = "untrusted"
		case "size":
			v.SizeBytes = -1
		case "received":
			v.ReceivedBytes++
		case "short":
			v.ReceivedBytes--
		case "missing":
			v.Archive = nil
		case "readback":
			v.Readback = business.Issue{Code: "untrusted", Hint: x.path}
		}
		out, p := inspectionView(v, business.Issue{})
		if p.Code == "" || out.Archive != nil {
			t.Fatal("malformed summary accepted", field)
		}
		x.safe(t, out)
	}
}
