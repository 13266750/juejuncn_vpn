package host

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/catalog"
	"github.com/13266750/juejuncn_vpn/internal/engine"
	"github.com/13266750/juejuncn_vpn/internal/local"
	"github.com/13266750/juejuncn_vpn/internal/platform/sysproxy"
)

func boundService(m *ManagedCoordinator) *ManagedService {
	s := &ManagedService{}
	s.active.Store(m)
	return s
}
func requestFor(s *ManagedService) ManagedRequest {
	v := s.GetSnapshot().Data
	return ManagedRequest{Generation: v.Generation, ExpectedRevision: v.Revision, RequestID: 17}
}
func bindingData[T any](t *testing.T, result ManagedResult[T]) T {
	t.Helper()
	checkManagedSafe(t, result)
	if result.Issue.Code != "" || result.Data == nil {
		t.Fatalf("expected data, got classification %q", result.Issue.Code)
	}
	return *result.Data
}
func bindingError[T any](t *testing.T, result ManagedResult[T], want string) {
	t.Helper()
	checkManagedSafe(t, result)
	if result.Issue.Code != want || result.Issue.Hint == "" {
		t.Fatalf("expected %q, got classification %q", want, result.Issue.Code)
	}
}

func TestManagedServiceDesktopLease(t *testing.T) {
	for _, native := range []bool{false, true} {
		desktop, dirs, quits := fixture(t, &fakeSupervisor{})
		platform := &managedProxyFake{}
		desktop.platform.proxy = platform
		s := NewManagedService(desktop, ManagedOptions{})
		if _, err := os.Stat(filepath.Join(filepath.Dir(dirs.Data), "managed")); !os.IsNotExist(err) || desktop.ops.exclusive {
			t.Fatal("eager managed open")
		}
		old := desktop.GetSnapshot()
		desktop.job = &job{name: "discover"}
		bindingError(t, s.GetSnapshot(), "busy")
		desktop.job = nil
		var wg sync.WaitGroup
		views := make([]ManagedResult[RuntimeView], 6)
		for i := range views {
			wg.Go(func() { views[i] = s.GetSnapshot() })
		}
		wg.Wait()
		r := requestFor(s)
		for _, out := range views {
			v := bindingData(t, out)
			if v.Generation != r.Generation || v.Phase != "stopped" || v.Recovery.Code != "" || v.Host != "" {
				t.Fatal("unexpected initial snapshot")
			}
		}
		if desktop.Start(old.Generation).Code != "busy" || platform.recoveries != 0 || platform.restores != 0 || platform.takes != 0 {
			t.Fatal("desktop admission or platform recovery repeated")
		}
		bindingError(t, NewManagedService(desktop, ManagedOptions{}).GetSnapshot(), "busy")
		bindingData(t, s.GetLogs(r))
		bindingData(t, s.ClearLogs(t.Context(), r))
		assertLocked(t, dirs)
		platform.restoreIssue = sysproxy.Issue{Code: sysproxy.ExternalChange, Hint: syntheticMarker}
		if native {
			if desktop.Exit().Code == "" {
				t.Fatal("window close bypassed recovery")
			}
		} else {
			bindingError(t, s.Exit(r), "proxy_recovery_required")
		}
		assertLocked(t, dirs)
		if quits.Load() != 0 || !s.GetSnapshot().Data.Stale {
			t.Fatal("quit while restoration pending")
		}
		platform.restoreIssue = sysproxy.Issue{}
		bindingData(t, s.ProxyRestore(t.Context(), requestFor(s)))
		if native {
			if desktop.Exit().Code != "" {
				t.Fatal("window close failed")
			}
		} else {
			bindingData(t, s.Exit(requestFor(s)))
		}
		l, err := local.Acquire(dirs.State)
		if err != nil || quits.Load() != 1 || !s.GetSnapshot().Data.Closed {
			t.Fatal("desktop did not release the single instance")
		}
		l.Close()
	}
}

func TestManagedServiceInheritsPendingProxy(t *testing.T) {
	desktop, dirs, quits := fixture(t, &fakeSupervisor{})
	f := &managedProxyFake{}
	f.state = sysproxy.State{Pending: true, Phase: "active"}
	desktop.platform.proxy = f
	desktop.recovered(f.state, sysproxy.Issue{Code: sysproxy.ExternalChange, Hint: syntheticMarker})
	s := NewManagedService(desktop, ManagedOptions{})
	v := bindingData(t, s.GetSnapshot())
	if v.ProxyWarning.Code != "proxy_recovery_required" || v.Recovery.Detail != string(sysproxy.ExternalChange) || f.restores != 0 {
		t.Fatal("startup recovery was lost or replayed")
	}
	bindingError(t, s.Exit(requestFor(s)), "proxy_recovery_required")
	assertLocked(t, dirs)
	bindingData(t, s.ProxyRestore(t.Context(), requestFor(s)))
	bindingData(t, s.Exit(requestFor(s)))
	if quits.Load() != 1 {
		t.Fatal("did not quit after verified restoration")
	}
}

func TestManagedServiceReadPublication(t *testing.T) {
	h := newManagedHarness(t)
	s := boundService(h.ManagedCoordinator)
	for _, change := range []string{"revision_conflict", "stale_generation"} {
		r := requestFor(s)
		out := managedRead(s, r, func(m *ManagedCoordinator) (string, Issue) {
			if change == "revision_conflict" {
				h.save()
			} else {
				bindingData(t, s.Stop(t.Context(), r))
			}
			return syntheticMarker, Issue{}
		})
		bindingError(t, out, change)
		if out.Data != nil || out.Generation != r.Generation {
			t.Fatal("superseded payload published")
		}
	}
}

func TestManagedServiceLateExitAfterTunStop(t *testing.T) {
	h := newTunHarness(t)
	h.start()
	assertManaged(t, h.toggle(true), "")
	s := boundService(h.ManagedCoordinator)
	h.mu.Lock()
	run := h.live
	h.mu.Unlock()
	h.net.failRemove = true
	assertManaged(t, h.toggle(false), "tun_cleanup_pending")
	r := requestFor(s)
	// Deliver Finished after the explicit switch returned its recovery state.
	h.watchManaged(run)
	status := s.InspectTun(t.Context(), r)
	bindingError(t, status, "tun_cleanup_pending")
	if !status.Data.Pending || h.net.removes != 1 {
		t.Fatal("late exit replayed cleanup or lost recovery")
	}
	h.net.failRemove = false
	bindingData(t, s.CleanupTun(t.Context(), r))
}

func TestManagedServiceIssueContract(t *testing.T) {
	h := newManagedHarness(t)
	s := boundService(h.ManagedCoordinator)
	r := requestFor(s)
	wrong := r
	wrong.Generation = syntheticMarker
	out := s.Settings(wrong)
	bindingError(t, out, "stale_generation")
	if out.Generation != "" || out.Data != nil || out.RequestID != r.RequestID {
		t.Fatal("untrusted envelope")
	}
	wrong = r
	wrong.RequestID = catalog.MaxRevision + 1
	bindingError(t, s.Settings(wrong), "input_limit")
	for _, code := range []string{syntheticMarker, "config_invalid", "proxy_recovery_required", "storage_unavailable", "external_change"} {
		p := publicIssue(Issue{Code: code, Cause: syntheticMarker, Hint: syntheticMarker, Detail: syntheticMarker, Status: 888, OpenSettings: true, ConfirmExit: true, Retryable: true})
		checkManagedSafe(t, p)
		data, _ := json.Marshal(p)
		var keys map[string]any
		if json.Unmarshal(data, &keys) != nil || len(keys) != 5 || p.Detail != "" || p.Status != 0 || p.Hint == "" {
			t.Fatal("issue contract")
		}
	}
	for _, call := range []func(ManagedRequest) ManagedResult[bool]{s.BackupPreview, s.CreateBackup, s.RestoreChooseFile, s.RestoreProgress, s.RestoreCancel, s.ApplyRestore, s.RestoreStatus, s.ExportDiagnostics} {
		bindingError(t, call(r), "unavailable")
	}
	bindingError(t, s.GetLogs(r), "unavailable")
}

func TestManagedServiceImportUpdateAndRemove(t *testing.T) {
	h := newManagedHarness(t)
	s := boundService(h.ManagedCoordinator)
	ctx := t.Context()
	r := requestFor(s)
	src := managedInput("subscription")
	in := ImportInput{Format: catalog.Links, Name: syntheticMarker, Subscription: src.Options.Subscription}
	bindingError(t, s.PreviewImport(ctx, r, []ImportInput{in}), "source_unavailable")
	in.Text = string(src.Data)
	preview := bindingData(t, s.PreviewImport(ctx, r, []ImportInput{in}))
	if preview.Changes[0].Added != 1 || len(preview.Nodes) != 1 || preview.Nodes[0].Engines == 0 || !preview.Profile.Selected || len(preview.Profile.SourceIDs) != 1 {
		t.Fatal("import projection")
	}
	bindingError(t, s.CommitUpdate(ctx, r, preview.ID), "preview_expired")
	bindingData(t, s.CommitImport(ctx, r, preview.ID))
	bindingError(t, s.CommitImport(ctx, r, preview.ID), "revision_conflict")
	r = requestFor(s)
	saved := bindingData(t, s.Profiles(r))[0]
	source := bindingData(t, s.Sources(r))[0]
	if !saved.Selected || source.ProfileIDs[0] != saved.ID || saved.SourceIDs[0] != source.ID {
		t.Fatal("missing source associations")
	}
	bindingError(t, s.RemoveSource(ctx, r, source.ID), "source_conflict")
	bindingError(t, s.PreviewUpdate(ctx, r, saved.ID, nil), "source_unavailable")
	bindingError(t, s.PreviewUpdate(ctx, r, saved.ID, map[string]string{"foreign": in.Text}), "input_limit")
	update := bindingData(t, s.PreviewUpdate(ctx, r, saved.ID, map[string]string{source.ID: in.Text}))
	if update.Changes[0].Kept != 1 || update.Nodes[0].ID != preview.Nodes[0].ID {
		t.Fatal("update lost identity")
	}
	bindingError(t, s.CommitImport(ctx, r, update.ID), "preview_expired")
	bindingData(t, s.CommitUpdate(ctx, r, update.ID))
	r = requestFor(s)
	bindingData(t, s.DeleteProfile(ctx, r, saved.ID))
	bindingData(t, s.RemoveSource(ctx, requestFor(s), source.ID))
	if len(bindingData(t, s.Sources(requestFor(s)))) != 0 {
		t.Fatal("source retained")
	}
}

func TestManagedServiceCatalogAndPlans(t *testing.T) {
	h := newManagedHarness(t)
	s := boundService(h.ManagedCoordinator)
	ctx := t.Context()
	r := requestFor(s)
	in := ImportInput{Format: catalog.Links, Text: string(managedLink("one", syntheticMarker)) + "\n" + string(managedLink("two", syntheticMarker))}
	v := bindingData(t, s.PreviewImport(ctx, r, []ImportInput{in}))
	bindingData(t, s.CommitImport(ctx, r, v.ID))
	r = requestFor(s)
	profile := v.Profile.ID
	nodes := bindingData(t, s.Nodes(r, profile))
	bindingData(t, s.SaveProfile(ctx, r, profile, syntheticMarker, catalog.Auto))
	r = requestFor(s)
	if len(nodes) != 2 || bindingData(t, s.Profile(r, profile)).Nodes != 2 {
		t.Fatal("missing nodes")
	}
	group := GroupInput{ProfileID: profile, Name: syntheticMarker, Selected: nodes[1].ID, Members: []string{nodes[0].ID, nodes[1].ID}}
	bindingData(t, s.SaveGroup(ctx, r, group))
	r = requestFor(s)
	saved := bindingData(t, s.Groups(r, profile))[1]
	bindingError(t, s.SelectNode(ctx, r, profile, saved.ID, catalog.NewID()), "invalid_reference")
	bindingData(t, s.SelectNode(ctx, r, profile, saved.ID, nodes[0].ID))
	r = requestFor(s)
	if s.GetSnapshot().Data.Candidate.Groups[1].NodeID != nodes[0].ID {
		t.Fatal("selection not published")
	}
	rules := []RuleInput{{Match: "domain", Value: "private.example", Target: saved.ID}}
	preview := bindingData(t, s.PreviewRoutes(ctx, r, profile, rules, catalog.Reject))
	bindingError(t, s.CommitImport(ctx, r, preview.ID), "preview_expired")
	bindingData(t, s.SaveRoutes(ctx, r, preview.ID))
	r = requestFor(s)
	route := bindingData(t, s.Routes(r, profile))
	if len(route.Rules) != 1 || route.Final != catalog.Reject || route.Compatible == 0 {
		t.Fatal("rule projection")
	}
	preview = bindingData(t, s.PreviewRoutes(ctx, r, profile, []RuleInput{{Index: 1, Target: catalog.Direct}}, saved.ID))
	h.now = h.now.Add(time.Minute)
	bindingError(t, s.SaveRoutes(ctx, r, preview.ID), "preview_expired")
	bindingError(t, s.PreviewRoutes(ctx, r, profile, []RuleInput{{Index: 2, Target: catalog.Direct}}, saved.ID), "invalid_reference")
	config := bindingData(t, s.Settings(r))
	config.HTTP = 80
	bindingError(t, s.SaveSettings(ctx, r, config), "config_invalid")
	config.HTTP = 4200
	config.LogLevel = "warning"
	bindingData(t, s.SaveSettings(ctx, r, config))
	if len(h.core.starts) != 0 {
		t.Fatal("save launched engine")
	}
	r = requestFor(s)
	plan := bindingData(t, s.PreviewApply(ctx, r, catalog.SingBox))
	if plan.HTTP != uint16(config.HTTP) || plan.SOCKS != uint16(config.HTTP) {
		t.Fatal("wrong listener projection")
	}
	receipt := s.Start(ctx, r, plan.ID)
	bindingData(t, receipt)
	snap := bindingData(t, s.GetSnapshot())
	if receipt.Generation != r.Generation || receipt.RequestID != r.RequestID || snap.Generation == r.Generation || snap.Pending || snap.HTTP != uint16(config.HTTP) || snap.Host != managedLoopback || len(snap.RunningNodes) != 1 {
		t.Fatal("start receipt or evidence")
	}
	bindingError(t, s.Stop(ctx, r), "stale_generation")
	r = requestFor(s)
	bindingData(t, s.Refresh(ctx, r))
	config.HTTP++
	bindingData(t, s.SaveSettings(ctx, r, config))
	if v := s.GetSnapshot().Data; !v.Pending || v.HTTP != 4200 || v.RunningRevision != r.ExpectedRevision {
		t.Fatal("candidate confused with live plan")
	}
	r = requestFor(s)
	plan = bindingData(t, s.PreviewApply(ctx, r, catalog.Xray))
	if !plan.Disconnect {
		t.Fatal("missing switch impact")
	}
	bindingData(t, s.ApplyPlan(ctx, r, plan.ID))
	bindingData(t, s.Stop(ctx, requestFor(s)))
	if v := s.GetSnapshot().Data; !v.Stale || v.HTTP != 0 || v.Host != "" {
		t.Fatal("stale endpoints")
	}
}

func TestManagedServiceObservationAndPlatforms(t *testing.T) {
	h, f := managedDesktop(t)
	h.start()
	s := boundService(h.ManagedCoordinator)
	r := requestFor(s)
	ctx := t.Context()
	bindingData(t, s.SetAutostart(ctx, r, true))
	if !bindingData(t, s.AutostartStatus(ctx, r)).Enabled {
		t.Fatal("login readback")
	}
	bindingError(t, s.InspectTun(ctx, r), "tun_unverified")
	bindingError(t, s.PreviewTun(ctx, r, true), "tun_unverified")
	proxy := bindingData(t, s.ProxyPreview(ctx, r, nil))
	bindingData(t, s.ProxyTakeover(ctx, r, proxy.ID))
	if !bindingData(t, s.ProxyStatus(ctx, r, nil)).Active || f.takes != 1 {
		t.Fatal("missing platform takeover")
	}
	bindingData(t, s.ProxyRestore(ctx, r))
	bindingError(t, s.SetSamplingVisible(r, true), "stats_unavailable")
	traffic := s.Traffic(r)
	bindingError(t, traffic, "stats_unavailable")
	if traffic.Data.UploadTotal != "" || !traffic.Data.Status.Stale {
		t.Fatal("fabricated samples")
	}
	bindingError(t, s.Connections(r, 0, 30), "stats_unavailable")
	bindingData(t, s.SetSamplingVisible(r, false))
	h.network.lookup = fakePublic
	started := make(chan struct{})
	h.network.dial = func(ctx context.Context, _, _ string) (net.Conn, error) {
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	test := bindingData(t, s.PreviewTest(ctx, r, string(TCPConnect), s.GetSnapshot().Data.RunningNodes))
	if test.Privacy == "" {
		t.Fatal("missing test impact")
	}
	job := bindingData(t, s.StartTest(r, test.ID))
	awaitManaged(t, started)
	bindingData(t, s.Job(r, job.ID))
	if bindingData(t, s.CancelJob(ctx, r, job.ID)).State != "canceled" {
		t.Fatal("job was not canceled")
	}
}

type eventEngine struct {
	*fakeManagedEngine
	items []engine.Event
}

func (e *eventEngine) Events() []engine.Event { return e.items }
func (e *eventEngine) ClearEvents()           { e.items = nil }
func TestManagedServiceClassifiedLogs(t *testing.T) {
	h := newManagedHarness(t)
	h.engine = &eventEngine{h.core, []engine.Event{{Phase: engine.Failed, Code: engine.ConfigInvalid, Lines: ^uint64(0)}, {Phase: engine.Phase(syntheticMarker)}, {Code: engine.Code(syntheticMarker)}}}
	s := boundService(h.ManagedCoordinator)
	r := requestFor(s)
	if !bindingData(t, s.Diagnostics(r)).LogsAvailable {
		t.Fatal("events unavailable")
	}
	lines := bindingData(t, s.GetLogs(r))
	if len(lines) != 1 || lines[0].Lines != "18446744073709551615" {
		t.Fatal("unsafe event or lost precision")
	}
	bindingData(t, s.ClearLogs(t.Context(), r))
	if len(bindingData(t, s.GetLogs(r))) != 0 {
		t.Fatal("events not cleared")
	}
}
