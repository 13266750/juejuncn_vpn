package host

import (
	"context"
	"testing"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/catalog"
	"github.com/13266750/juejuncn_vpn/internal/corestore"
)

type bindingRegistry struct {
	managedVersions
	available corestore.Issue
	started   chan struct{}
	complete  chan struct{}
	committed bool
	invalid   bool
}

func (b *bindingRegistry) Available(_ context.Context, k corestore.Kind) (corestore.Releases, corestore.Issue) {
	if b.invalid {
		return corestore.Releases{Items: []corestore.Offer{{Version: syntheticMarker, Kind: k}}}, corestore.Issue{}
	}
	return corestore.Releases{Items: []corestore.Offer{
		{Kind: k, Version: "1.0.0", Tag: "v1.0.0", Size: 1024, AssetName: syntheticMarker, Blocked: corestore.Issue{Code: corestore.Unverified, Hint: syntheticMarker}},
		{Kind: k, Version: "2.0.0", Tag: "v2.0.0", Size: 2048, AssetName: syntheticMarker, Capabilities: corestore.Capabilities{Verified: true}},
	}}, b.available
}
func (b *bindingRegistry) Install(ctx context.Context, o corestore.Offer, report func(corestore.Progress)) (corestore.Commit, corestore.Issue) {
	if o.AssetName != syntheticMarker || !o.Capabilities.Verified || o.Tag != "v2.0.0" {
		return corestore.Commit{}, corestore.Issue{Code: corestore.InvalidRelease}
	}
	report(corestore.Progress{Phase: corestore.Downloading, Version: syntheticMarker, DoneBytes: 300})
	report(corestore.Progress{Phase: corestore.Phase(syntheticMarker), DoneBytes: 301})
	close(b.started)
	select {
	case <-ctx.Done():
		if !b.committed {
			return corestore.Commit{}, corestore.Issue{Code: corestore.Canceled, Hint: syntheticMarker}
		}
	case <-b.complete:
	}
	return corestore.Commit{Revision: 1}, corestore.Issue{}
}
func (b *bindingRegistry) SetActive(ctx context.Context, k corestore.Kind, v string, expected uint64, gate corestore.SelectionGate) (corestore.Commit, corestore.Issue) {
	if expected != 1 {
		return corestore.Commit{}, corestore.Issue{Code: corestore.RevisionConflict}
	}
	if !gate.Ready() || gate.InspectVersion(ctx, corestore.Program{}).Code != "" {
		return corestore.Commit{}, corestore.Issue{Code: corestore.SelectionBlocked}
	}
	b.managedVersions[k] = v
	return corestore.Commit{Revision: 2}, corestore.Issue{}
}

type bindingInspector struct {
	*fakeManagedEngine
	checks int
}

func (i *bindingInspector) InspectVersion(context.Context, corestore.Program) corestore.Issue {
	i.checks++
	return corestore.Issue{}
}

func TestManagedServiceCoreLeases(t *testing.T) {
	for _, kind := range []string{catalog.SingBox, catalog.Xray} {
		t.Run(kind, func(t *testing.T) {
			h := newManagedHarness(t)
			reg := &bindingRegistry{managedVersions: h.reg, started: make(chan struct{}), complete: make(chan struct{})}
			inspector := &bindingInspector{fakeManagedEngine: h.core}
			h.registry, h.engine = reg, inspector
			s := boundService(h.ManagedCoordinator)
			ctx, r := t.Context(), requestFor(s)
			bindingError(t, s.CoreList(ctx, r, syntheticMarker), "invalid_release")
			bindingError(t, s.CoreDownload(r, kind, "v2.0.0"), "preview_expired")
			reg.available = corestore.Issue{Code: corestore.Code(syntheticMarker), Hint: syntheticMarker}
			bindingError(t, s.CoreAvailable(ctx, r, kind), "integrity_failed")
			reg.available = corestore.Issue{}
			reg.invalid = true
			bindingError(t, s.CoreAvailable(ctx, r, kind), "integrity_failed")
			reg.invalid = false
			releases := bindingData(t, s.CoreAvailable(ctx, r, kind))
			if releases.Items[0].Blocked.Code != "version_unverified" || !releases.Items[1].Capabilities.Verified || !releases.ExpiresAt.Equal(h.now.Add(time.Minute)) {
				t.Fatal("release or approval view")
			}
			bindingError(t, s.CoreDownload(r, kind, "v1.0.0"), "version_unverified")
			bindingError(t, s.CoreDownload(r, kind, syntheticMarker), "invalid_tag")
			h.now = h.now.Add(time.Minute)
			bindingError(t, s.CoreDownload(r, kind, "v2.0.0"), "preview_expired")
			bindingData(t, s.CoreAvailable(ctx, r, kind))
			transfer := bindingData(t, s.CoreDownload(r, kind, "v2.0.0"))
			awaitManaged(t, reg.started)
			got := bindingData(t, s.CoreProgress(r))
			if got.JobID != transfer.JobID || got.DoneBytes != "300" || got.Phase != "downloading" || !got.Active {
				t.Fatal("progress")
			}
			bindingError(t, s.CoreCancel(ctx, r, catalog.NewID()), "stale_generation")
			bindingError(t, s.CoreSetActive(ctx, r, kind, "2.0.0", 1), "busy")
			bindingError(t, s.CoreCancel(ctx, r, transfer.JobID), "canceled")
			if got := bindingData(t, s.CoreProgress(r)); got.Phase != "canceled" || got.Active {
				t.Fatal("canceled progress")
			}
			bindingError(t, s.CoreDownload(r, kind, "v2.0.0"), "preview_expired")
			reg.started = make(chan struct{})
			reg.committed = true
			bindingData(t, s.CoreAvailable(ctx, r, kind))
			transfer = bindingData(t, s.CoreDownload(r, kind, "v2.0.0"))
			awaitManaged(t, reg.started)
			bindingData(t, s.CoreCancel(ctx, r, transfer.JobID))
			if got := bindingData(t, s.CoreProgress(r)); got.Phase != "done" || got.Revision != 1 || got.DoneBytes != "2048" {
				t.Fatal("late cancellation replaced committed install")
			}
			bindingError(t, s.CoreSetActive(ctx, r, kind, "2.0.0", 0), "revision_conflict")
			selection := bindingData(t, s.CoreSetActive(ctx, r, kind, "2.0.0", 1))
			if selection.Revision != 2 || inspector.checks != 1 {
				t.Fatal("selection gate")
			}
			bindingError(t, s.CoreList(ctx, r, kind), "stale_generation")
			if bindingData(t, s.CoreList(ctx, requestFor(s), kind)).Selected != "2.0.0" {
				t.Fatal("wrong selected version")
			}
			h.start()
			bindingError(t, s.CoreSetActive(ctx, requestFor(s), kind, "2.0.0", 1), "selection_blocked")
		})
	}
}

func TestManagedServiceTUN(t *testing.T) {
	h := newTunHarness(t)
	h.start()
	s := boundService(h.ManagedCoordinator)
	r := requestFor(s)
	ctx := t.Context()
	if !bindingData(t, s.InspectTun(ctx, r)).Approved {
		t.Fatal("fake approval not reflected")
	}
	plan := bindingData(t, s.PreviewTun(ctx, r, true))
	bindingData(t, s.SetTun(ctx, r, plan.ID))
	bindingError(t, s.TunStatus(ctx, r), "stale_generation")
	r = requestFor(s)
	if !bindingData(t, s.TunStatus(ctx, r)) {
		t.Fatal("missing TUN state")
	}
	bindingData(t, s.Stop(ctx, r))
	bindingData(t, s.CleanupTun(ctx, requestFor(s)))
}

func TestManagedServiceCancelAndRecovery(t *testing.T) {
	h := newManagedHarness(t)
	entered := make(chan struct{})
	h.opts.Fetch = func(ctx context.Context, _ catalog.Source) ([]byte, error) {
		close(entered)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	s := boundService(h.ManagedCoordinator)
	ctx, r := t.Context(), requestFor(s)
	done := make(chan ManagedResult[ImportPreview], 1)
	go func() {
		done <- s.PreviewImport(ctx, r, []ImportInput{{Format: catalog.Links, Subscription: managedInput("single").Options.Subscription}})
	}()
	awaitManaged(t, entered)
	v := bindingData(t, s.GetSnapshot())
	bindingError(t, s.CancelWait(ctx, r, catalog.NewID()), "stale_generation")
	bindingError(t, s.CancelWait(ctx, r, v.OperationID), "canceled")
	bindingError(t, awaitManaged(t, done), "canceled")
	if requestFor(s) != r {
		t.Fatal("unexpected write after cancellation")
	}
	h.block(managedIssue("commit_unconfirmed"), true)
	bindingError(t, s.SaveSettings(ctx, r, ManagedSettings{}), "commit_unconfirmed")
	if bindingData(t, s.Diagnostics(r)).Runtime.Recovery.Code != "commit_unconfirmed" {
		t.Fatal("missing recovery barrier")
	}
}
