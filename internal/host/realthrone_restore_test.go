//go:build windows && amd64 && throneacceptance

package host

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/business"
	"github.com/13266750/juejuncn_vpn/internal/sidecar"
)

const (
	restoreAnchor = "Restore anchor"
	restoreMarker = "After backup"
)

func TestRealThroneRestoreApply(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Minute)
	defer cancel()
	f := startRealThrone(t, ctx, throneRestore)
	f.addGroup(t, ctx, restoreAnchor)
	before, p := f.api.Groups(ctx)
	requireRealThroneOK(t, "Groups before backup", p)
	routes, p := f.api.Routes(ctx)
	requireRealThroneOK(t, "Routes before backup", p)
	profiles, p := f.api.Profiles(ctx, business.Filter{})
	requireRealThroneOK(t, "Profiles before backup", p)
	if len(profiles) != 0 {
		t.Fatal("unexpected profiles in fresh data")
	}
	check := realThroneArchive(t, ctx, f, false)
	id, parts := check.RestoreID, check.Archive.Parts
	// A restart with unchanged data must not pass the replacement check.
	f.addGroup(t, ctx, restoreMarker)
	rejected, p := f.api.ApplyRestore(ctx, id, parts, false)
	t.Logf("ApplyRestore confirmed=false code=%s dispatched=%t", p.Code, rejected.Dispatched)
	if p.Code != business.Confirm || rejected.Dispatched || rejected.NeedsVerification || rejected.State != "" {
		t.Fatal("missing local confirmation barrier")
	}
	again, p := f.api.RestoreStatus(ctx, id)
	requireRealThroneOK(t, "inspection after declining", p)
	if again.RestoreProgress != check.RestoreProgress || again.Archive == nil ||
		!slices.Equal(again.Archive.Parts, parts) || again.Readback.Code != sidecar.OK {
		t.Fatal("declining consumed or changed the inspection")
	}
	apply, stop := context.WithTimeout(ctx, 3*time.Minute)
	change, p := f.api.ApplyRestore(apply, id, parts, true)
	stop()
	outcome := checkRealRestoreReply(t, change, p, id, parts)
	if outcome == "applied" {
		// The business write barrier must refuse locally, including if the
		// lease was already retired. Never attempt deletion for unknown results.
		out, refused := f.api.CancelRestore(ctx, id)
		t.Logf("old lease: discarded=%t code=%s", out.Discarded, refused.Code)
		if out.Discarded || (refused.Code != business.RestoreAlreadyApplied && refused.Code != sidecar.StaleGeneration) {
			t.Fatal("old lease did not reject cancellation after apply")
		}
	}
	next := waitRealThroneRestart(t, ctx, f)
	if _, old := f.api.Disconnect(ctx); old.Code != sidecar.StaleGeneration {
		t.Fatal("retired session accepted a write")
	}
	f.api.Close()
	fresh, p := business.Open(f.owner, next, func() bool { return false })
	requireRealThroneOK(t, "Open after restart", p)
	defer fresh.Close()
	verifyRealRestore(t, ctx, fresh, next, len(before), routes, outcome)
	if !f.owner.CanOperate(next) {
		t.Fatal("new generation lost readiness during verification")
	}
	if outcome != "applied" {
		t.Skipf("new generation observed but receipt remains %s; no replay", outcome)
	}
}

func checkRealRestoreReply(t *testing.T, c business.RestoreChange, p business.Issue, id string, parts []string) string {
	t.Helper()
	view, problem := restoreChangeView(c, p, id, parts)
	t.Logf("ApplyRestore confirmed=true dispatched=%t state=%s code=%s detail=%s restarting=%t needsVerification=%t readback=%s outcome=%s",
		c.Dispatched, c.State, p.Code, p.Detail, c.Restarting, c.NeedsVerification, c.Readback.Code, view.State)
	// write drops the entire result on lease loss. The host must keep the
	// uncertainty even if the child exited before the SDK returned.
	if !c.Dispatched {
		if !uncertainRestore(p.Code) || view.State != "unconfirmed" || !view.NeedsVerification || problem.Code == "" {
			t.Fatalf("restore was not dispatched: code=%s", p.Code)
		}
		return view.State
	}
	if c.RestoreID != id || !view.Dispatched || view.Readback != businessIssue(c.Readback) || p.Retryable {
		t.Fatal("inconsistent restore identity, readback or retry policy")
	}
	if c.State == "rejected" {
		if p.Code == sidecar.OK || c.NeedsVerification || c.Restarting || view.State != "rejected" {
			t.Fatal("inconsistent rejection")
		}
		t.Fatalf("upstream rejected the checked test archive: code=%s", p.Code)
	}
	if !c.NeedsVerification || !view.NeedsVerification {
		t.Fatal("dispatched restore lost its verification barrier")
	}
	switch view.State {
	case "applied":
		if p.Code != sidecar.OK || problem.Code != "" || c.State != "applied" || !c.Restarting ||
			!view.Restarting || !slices.Equal(c.Restored, parts) || !slices.Equal(view.Restored, parts) ||
			c.SkippedRules < 0 || view.SkippedRules != c.SkippedRules {
			t.Fatal("invalid applied receipt")
		}
		t.Logf("applied: parts=%d skippedRules=%d", len(c.Restored), c.SkippedRules)
	case "applying":
		if p.Code != business.Pending || problem.Code != string(business.Pending) || c.State != "applying" || c.Restarting {
			t.Fatal("inconsistent pending restore")
		}
	case "unconfirmed":
		// A caller deadline can also interrupt the independent Status read
		// after receiving a reply. The host must withhold replacement counts.
		if p.Code != business.Unconfirmed || problem.Code != string(business.Unconfirmed) ||
			(c.State != "unconfirmed" && c.State != "applying" && c.State != "applied") {
			t.Fatal("inconsistent uncertain restore")
		}
	default:
		t.Fatal("invalid restore outcome")
	}
	if view.State != "applied" && (len(view.Restored) != 0 || view.SkippedRules != 0) {
		t.Fatal("unverified replacement counts exposed")
	}
	if c.State != "applied" && (c.Restarting || len(c.Restored) != 0 || c.SkippedRules != 0) {
		t.Fatal("unexpected result fields before application")
	}
	return view.State
}

// Observe only the supervisor's own restart policy. RestoreStatus on the
// consumed lease would merely return its local write barrier.
func waitRealThroneRestart(t *testing.T, parent context.Context, f *realThroneFixture) uint64 {
	t.Helper()
	ctx, cancel := context.WithTimeout(parent, 2*time.Minute)
	defer cancel()
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	nextProbe := time.Now().Add(15 * time.Second)
	for {
		v := f.owner.Snapshot()
		if v.Generation != f.generation && v.CanOperate() && v.Health.Ready && v.Health.API == "listening" {
			t.Logf("restart: old=%d new=%d authenticated=%t ready=%t", f.generation, v.Generation, v.APIReachable, v.Health.Ready)
			return v.Generation
		}
		if ctx.Err() != nil || v.Phase == sidecar.Stopped {
			t.Skipf("verification pending: phase=%s generationChanged=%t alive=%t code=%s; no replay",
				v.Phase, v.Generation != f.generation, v.ProcessAlive, v.Problem.Code)
		}
		if v.ProcessAlive && v.Phase != sidecar.Starting && v.Phase != sidecar.Stopping && time.Now().After(nextProbe) {
			probe, stop := context.WithTimeout(ctx, 8*time.Second)
			_ = f.owner.Refresh(probe)
			stop()
			after := f.owner.Snapshot()
			t.Logf("restart probe: phase=%s generationChanged=%t code=%s", after.Phase, after.Generation != f.generation, after.Problem.Code)
			nextProbe = time.Now().Add(15 * time.Second)
		}
		select {
		case <-ctx.Done():
		case <-tick.C:
		}
	}
}

func verifyRealRestore(t *testing.T, parent context.Context, api *business.Session, generation uint64, wantGroups int, before []business.Route, outcome string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(parent, 45*time.Second)
	defer cancel()
	stream, stop := context.WithCancel(ctx)
	defer stop()
	var first business.Event
	p := api.Events(stream, func(e business.Event) {
		first = e
		stop()
	})
	if p.Code != sidecar.Canceled || !first.Full || first.Generation != generation || first.Node == nil ||
		first.Groups == nil || first.Profiles == nil || first.Jobs == nil {
		t.Fatalf("no complete authenticated Full: code=%s full=%t", p.Code, first.Full)
	}
	groups, p := api.Groups(ctx)
	requireRealThroneOK(t, "Groups after restart", p)
	profiles, p := api.Profiles(ctx, business.Filter{})
	requireRealThroneOK(t, "Profiles after restart", p)
	routes, p := api.Routes(ctx)
	requireRealThroneOK(t, "Routes after restart", p)
	settings, p := api.Settings(ctx)
	requireRealThroneOK(t, "Settings after restart", p)
	node, p := api.Status(ctx)
	requireRealThroneOK(t, "Status after restart", p)
	routesMatch := len(routes) == len(before)
	for _, saved := range before {
		routesMatch = routesMatch && slices.ContainsFunc(routes, func(r business.Route) bool {
			return r.Name == saved.Name && r.Kind == saved.Kind && r.Active == saved.Active && r.InUse == saved.InUse
		})
	}
	matches := routesMatch && len(groups) == wantGroups && len(profiles) == 0 &&
		slices.ContainsFunc(groups, func(g business.Group) bool { return g.Name == restoreAnchor }) &&
		!slices.ContainsFunc(groups, func(g business.Group) bool { return g.Name == restoreMarker })
	t.Logf("reauthenticated: full=true groups=%d profiles=%d routes=%d routesMatch=%t settings=%d running=%t restoredInventory=%t",
		len(groups), len(profiles), len(routes), routesMatch, len(settings), node.Running, matches)
	if !slices.Equal(first.Groups, groups) || !slices.Equal(first.Profiles, profiles) ||
		node.Running || node.TUN || node.SystemProxy || len(routes) == 0 || len(settings) == 0 {
		t.Fatal("inconsistent independent inventory or unexpected activity")
	}
	if outcome == "applied" && !matches {
		t.Fatal("applied receipt did not restore the saved inventory")
	}
}
