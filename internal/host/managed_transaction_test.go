package host

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/catalog"
	"github.com/13266750/juejuncn_vpn/internal/corestore"
	"github.com/13266750/juejuncn_vpn/internal/engine"
	"github.com/13266750/juejuncn_vpn/internal/local"
	"github.com/13266750/juejuncn_vpn/internal/render"
)

func TestManagedCrashCommitPoint(t *testing.T) {
	for _, stage := range []string{prepared, oldStopped, newReady, committed} {
		t.Run(stage, func(t *testing.T) {
			h := newManagedHarness(t)
			v := h.start()
			assertManaged(t, h.SelectNode(t.Context(), h.current(), v.ID, "", ""), "")
			assertManaged(t, h.Stop(t.Context(), h.current().Generation), "")
			before := h.current()
			r := managedRecord{Schema: 1, Stage: stage, Operation: catalog.NewID(), Old: h.lastGood,
				Target: managedTarget{2, v.ID, engine.Xray, "2.3.4"}}
			if h.journal.write(r) != nil || h.Close() != nil {
				t.Fatal("could not prepare crash fixture")
			}
			reopened, p := newManaged(h.base, h.store, h.reg, h.core, h.opts)
			assertManaged(t, p, "")
			defer reopened.Close()
			s := reopened.Snapshot()
			want := uint64(1)
			if stage == committed {
				want = 2
			}
			if s.Phase != engine.Stopped || s.Generation == before.Generation || s.LastGoodRevision != want ||
				s.Revision != 2 || s.RunningRevision != 0 || s.Kind != "" || len(h.core.starts) != 1 ||
				(s.Problem.Code == "apply_interrupted") != (stage != committed) {
				t.Fatal("incorrect startup decision")
			}
			view, p := reopened.CatalogView()
			assertManaged(t, p, "")
			if view.Active.LastGoodRevision != want {
				t.Fatal("catalog projection ignored commit point")
			}
		})
	}
}

func TestManagedJournalFaults(t *testing.T) {
	for _, tc := range []struct {
		stage           string
		late, uncertain bool
		want            string
		count           int
	}{
		{prepared, false, false, "storage_unavailable", 1},
		{oldStopped, false, false, "storage_unavailable", 2},
		{newReady, false, false, "storage_unavailable", 3},
		{committed, false, false, "storage_unavailable", 3},
		{committed, true, false, "", 2},
		{committed, true, true, "commit_unconfirmed", 2},
	} {
		t.Run(tc.stage, func(t *testing.T) {
			h := newManagedHarness(t)
			v := h.start()
			assertManaged(t, h.SelectNode(t.Context(), h.current(), v.ID, "", ""), "")
			j := &faultJournal{managedJournal: h.journal, uncertain: tc.uncertain}
			if tc.late {
				j.after = tc.stage
			} else {
				j.fail = tc.stage
			}
			h.journal = j
			p := h.switchTo(catalog.Xray)
			assertManaged(t, p, tc.want)
			s := h.Snapshot()
			checkManagedSafe(t, s)
			if len(h.core.starts) != tc.count {
				t.Fatal("unexpected restart or replay")
			}
			if tc.uncertain {
				if s.Phase != engine.RecoveryRequired || s.Recovery.Code != "commit_unconfirmed" || !h.core.Idle() ||
					!slices.Equal(j.stages, []string{prepared, oldStopped, newReady, committed}) {
					t.Fatal("unconfirmed pointer replayed or left live")
				}
			} else if tc.late {
				if s.LastGoodRevision != 2 || s.Kind != engine.Xray || s.RolledBack {
					t.Fatal("late write error undid committed revision")
				}
			} else if s.LastGoodRevision != 1 || s.Kind != engine.SingBox || s.RolledBack != (tc.stage != prepared) {
				t.Fatal("uncommitted transition lost original plan")
			}
		})
	}
}

func TestManagedCancelStartupAndSwitch(t *testing.T) {
	for _, mode := range []string{"start", "switch", "stop", "close"} {
		t.Run(mode, func(t *testing.T) {
			h := newManagedHarness(t)
			if mode == "switch" {
				h.start()
			} else {
				h.save()
			}
			old := h.current()
			out := h.preview(catalog.Xray)
			entered := make(chan struct{})
			h.core.start = func(ctx context.Context, _ int) engine.Code {
				close(entered)
				<-ctx.Done()
				return engine.OK // late readiness after cancellation is not success
			}
			done := make(chan Issue, 1)
			go func() {
				done <- h.ApplyPlan(t.Context(), old, out.ID)
			}()
			awaitManaged(t, entered)
			s := h.Snapshot()
			if s.Generation == old.Generation || s.Operation != "apply" || s.HTTP != 0 {
				t.Fatal("startup generation did not rotate")
			}
			_, p := h.PreviewApply(t.Context(), h.current(), "")
			assertManaged(t, p, "busy")
			assertManaged(t, h.Stop(t.Context(), old.Generation), "stale_generation")
			switch mode {
			case "stop":
				assertManaged(t, h.Stop(t.Context(), s.Generation), "")
			case "close":
				if h.Close() != nil || !h.Snapshot().Closed {
					t.Fatal("close did not drain active start")
				}
			default:
				after, p := h.CancelWait(t.Context(), s.OperationID)
				assertManaged(t, p, "canceled")
				if after.Phase != engine.Stopped || after.Operation != "" {
					t.Fatal("cancel did not reread actual state")
				}
			}
			assertManaged(t, awaitManaged(t, done), "canceled")
			if !h.core.Idle() || h.Snapshot().RolledBack || h.Snapshot().LastGoodRevision != s.LastGoodRevision {
				t.Fatal("canceled operation changed successful state")
			}
		})
	}
}

func TestManagedCancelAppliedAtCommitBoundary(t *testing.T) {
	for _, stage := range []string{prepared, oldStopped, newReady, committed} {
		t.Run(stage, func(t *testing.T) {
			h := newManagedHarness(t)
			h.start()
			out := h.preview(catalog.Xray)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			h.journal = &faultJournal{managedJournal: h.journal, onWrite: func(r managedRecord) {
				if r.Stage == stage {
					cancel()
				}
			}}
			p := h.ApplyPlan(ctx, h.current(), out.ID)
			s := h.Snapshot()
			if stage == committed {
				assertManaged(t, p, "")
				if s.Kind != engine.Xray || s.Phase != engine.Ready {
					t.Fatal("post-commit cancellation overrode success")
				}
			} else {
				assertManaged(t, p, "canceled")
				if s.RolledBack || (stage == prepared) != (s.Kind == engine.SingBox) || stage != prepared && !h.core.Idle() {
					t.Fatal("cancel crossed stop boundary or triggered rollback")
				}
			}
		})
	}
}

func TestManagedCancelStopWaitContinuesCleanup(t *testing.T) {
	h := newManagedHarness(t)
	h.start()
	gen := h.current().Generation
	entered, release := make(chan struct{}), make(chan struct{})
	h.core.restore = func() engine.Code { close(entered); <-release; return engine.OK }
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan Issue, 1)
	go func() { done <- h.Stop(ctx, gen) }()
	awaitManaged(t, entered)
	cancel()
	assertManaged(t, awaitManaged(t, done), "canceled")
	s := h.Snapshot()
	if s.Phase != engine.Stopping || s.Operation != "stop" || s.HTTP != 0 {
		t.Fatal("cleanup slot released when wait was canceled")
	}
	_, p := h.PreviewApply(t.Context(), s.ManagedCursor, "")
	assertManaged(t, p, "busy")
	close(release)
	assertManaged(t, h.Stop(t.Context(), s.Generation), "")
	if !h.core.Idle() || h.Snapshot().Phase != engine.Stopped {
		t.Fatal("cleanup after wait cancellation failed")
	}
}

func TestManagedStorageRejectsUnownedFiles(t *testing.T) {
	h := newManagedHarness(t)
	h.start()
	name := h.core.starts[0].Config
	other := filepath.Join(filepath.Dir(name), "other")
	if os.WriteFile(other, []byte("unowned"), 0600) != nil {
		t.Fatal("could not create test residue")
	}
	assertManaged(t, h.Stop(t.Context(), h.current().Generation), "cleanup_pending")
	if _, err := os.Stat(other); err != nil || h.Snapshot().Phase != engine.RecoveryRequired {
		t.Fatal("unowned file removed or ignored")
	}
	if os.Remove(other) != nil {
		t.Fatal("could not remove fixture")
	}
	assertManaged(t, h.Stop(t.Context(), h.current().Generation), "")
	if h.Close() != nil {
		t.Fatal("could not close fixture")
	}
	journal := filepath.Join(h.base, "transactions", journalName)
	if os.WriteFile(journal, []byte("malformed"), 0600) != nil {
		t.Fatal("could not create invalid record")
	}
	reopened, p := newManaged(h.base, h.store, h.reg, h.core, h.opts)
	assertManaged(t, p, "")
	defer reopened.Close()
	_, p = reopened.PreviewApply(t.Context(), reopened.Snapshot().ManagedCursor, "")
	assertManaged(t, p, "commit_unconfirmed")
}

func TestManagedOpenAndRevisionRetention(t *testing.T) {
	app := filepath.Join(t.TempDir(), "app")
	dirs := local.Dirs{State: filepath.Join(app, "state"), Data: filepath.Join(app, "managed")}
	manager, issue := corestore.New(t.TempDir())
	if issue.Code != "" {
		t.Fatal("failed to create empty registry")
	}
	options := ManagedOptions{Features: func(engine.Kind, string) render.Features { return ^render.Features(0) }}
	m, p := OpenManaged(dirs, manager.Managed(), options)
	assertManaged(t, p, "")
	defer m.Close()
	if _, err := os.Stat(filepath.Join(app, "throne")); !os.IsNotExist(err) {
		t.Fatal("touched legacy data directory")
	}
	other, p := OpenManaged(dirs, manager.Managed(), options)
	if other != nil {
		other.Close()
		t.Fatal("duplicate instance allowed")
	}
	assertManaged(t, p, "busy")
	if runtime.GOOS != "windows" {
		return // Unix deliberately does not persist without a secret backend.
	}
	c := m.Snapshot().ManagedCursor
	out, p := m.PreviewImport(t.Context(), c, managedInput("one"), managedInput("two"))
	assertManaged(t, p, "")
	assertManaged(t, m.CommitImport(t.Context(), c, out.ID), "")
	_, p = m.PreviewApply(t.Context(), m.Snapshot().ManagedCursor, "")
	assertManaged(t, p, "version_unverified")
	// Keep real catalog protection, locks and transaction I/O. Never start
	// an external executable, open a socket or change platform settings.
	m.engine = &fakeManagedEngine{view: engine.Snapshot{Phase: engine.Stopped}}
	m.registry = managedVersions{engine.SingBox: "1.2.3"}
	c = m.Snapshot().ManagedCursor
	plan, p := m.PreviewApply(t.Context(), c, "")
	assertManaged(t, p, "")
	assertManaged(t, m.Start(t.Context(), c, plan.ID), "")
	for range 4 {
		assertManaged(t, m.SelectNode(t.Context(), m.Snapshot().ManagedCursor, out.Profile.ID, "", ""), "")
	}
	if m.Close() != nil {
		t.Fatal("close real storage fixture")
	}
	reopened, p := OpenManaged(dirs, manager.Managed(), options)
	assertManaged(t, p, "")
	defer reopened.Close()
	s := reopened.Snapshot()
	old, err := reopened.store.Revision(1)
	if err != nil || old.Revision != 1 || s.Phase != engine.Stopped || s.LastGoodRevision != 1 || s.Revision != 5 || s.Generation == c.Generation {
		t.Fatal("lost pinned successful revision or auto-started on reopen")
	}
	if _, err = reopened.store.Revision(2); err == nil {
		t.Fatal("unexpected unused revision retained")
	}
}

func TestManagedExpiredImportPreview(t *testing.T) {
	h := newManagedHarness(t)
	c := h.current()
	out, p := h.PreviewImport(t.Context(), c, managedInput("one"))
	assertManaged(t, p, "")
	h.now = h.now.Add(60 * time.Second)
	assertManaged(t, h.CommitImport(t.Context(), c, out.ID), "preview_expired")
	if h.current() != c {
		t.Fatal("expired import committed")
	}
}

func TestManagedLateRefreshCannotOverwriteSwitch(t *testing.T) {
	h := newManagedHarness(t)
	h.start()
	gen := h.current().Generation
	entered, release := make(chan struct{}), make(chan struct{})
	h.core.refresh = func() engine.Code {
		close(entered)
		<-release
		return engine.ProbeTimeout
	}
	done := make(chan Issue, 1)
	go func() {
		_, p := h.Refresh(t.Context(), gen)
		done <- p
	}()
	awaitManaged(t, entered)
	assertManaged(t, h.switchTo(catalog.Xray), "")
	before := h.Snapshot()
	close(release)
	assertManaged(t, awaitManaged(t, done), "stale_generation")
	if h.Snapshot() != before || before.Kind != engine.Xray || before.Problem.Code != "" {
		t.Fatal("old probe affected a new run")
	}
}

func TestManagedCancelDuringRollback(t *testing.T) {
	h := newManagedHarness(t)
	h.start()
	out := h.preview(catalog.Xray)
	old := h.current()
	entered := make(chan struct{})
	h.core.start = func(ctx context.Context, n int) engine.Code {
		if n == 2 {
			return engine.ConfigInvalid
		}
		close(entered)
		<-ctx.Done()
		return engine.OK
	}
	done := make(chan Issue, 1)
	go func() { done <- h.ApplyPlan(t.Context(), old, out.ID) }()
	awaitManaged(t, entered)
	s, p := h.CancelWait(t.Context(), h.Snapshot().OperationID)
	assertManaged(t, p, "canceled")
	assertManaged(t, awaitManaged(t, done), "canceled")
	if s.RolledBack || s.Phase != engine.Stopped || s.LastGoodRevision != 1 || !h.core.Idle() || len(h.core.starts) != 3 {
		t.Fatal("late rollback completion escaped cancellation")
	}
}

func TestManagedRestartWithUnknownRuntime(t *testing.T) {
	h := newManagedHarness(t)
	if h.Close() != nil {
		t.Fatal("close fixture")
	}
	unknown := filepath.Join(h.runtime, "unowned")
	if os.WriteFile(unknown, []byte("synthetic"), 0600) != nil {
		t.Fatal("create unknown runtime fixture")
	}
	m, p := newManaged(h.base, h.store, h.reg, h.core, h.opts)
	assertManaged(t, p, "")
	defer m.Close()
	if m.Snapshot().Phase != engine.RecoveryRequired {
		t.Fatal("missing recovery barrier")
	}
	_, p = m.PreviewApply(t.Context(), m.Snapshot().ManagedCursor, "")
	assertManaged(t, p, "cleanup_pending")
	if _, err := os.Stat(unknown); err != nil {
		t.Fatal("unowned file removed")
	}
}
