package host

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/local"
	"github.com/13266750/juejuncn_vpn/internal/sidecar"
)

type fakeSupervisor struct {
	mu                       sync.Mutex
	v                        sidecar.Snapshot
	start, refresh, shutdown func(context.Context) error
	deny                     bool
}

func (f *fakeSupervisor) change(fn func(*sidecar.Snapshot)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(&f.v)
}

func (f *fakeSupervisor) Snapshot() sidecar.Snapshot {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.v
}
func (f *fakeSupervisor) CanOperate(g uint64) bool {
	v := f.Snapshot()
	return !f.deny && v.Generation == g && v.CanOperate()
}
func (f *fakeSupervisor) Start(ctx context.Context) error {
	if f.start != nil {
		return f.start(ctx)
	}
	f.change(func(v *sidecar.Snapshot) {
		*v = sidecar.Snapshot{
			Phase: sidecar.Ready, Generation: v.Generation + 1, UpdatedAt: time.Now(),
			ProcessAlive: true, APIReachable: true, CoreAlive: true, Version: sidecar.ThroneVersion,
			Capabilities: sidecar.Capabilities{Headless: true, TUNKnown: true},
			Node:         sidecar.Node{State: "running", Running: true, HasProfile: true, ProfileID: 0},
		}
	})
	return nil
}

func (f *fakeSupervisor) Refresh(ctx context.Context) error {
	if f.refresh != nil {
		return f.refresh(ctx)
	}
	return nil
}
func (f *fakeSupervisor) Shutdown(ctx context.Context) error {
	if f.shutdown != nil {
		return f.shutdown(ctx)
	}
	f.change(func(v *sidecar.Snapshot) { *v = sidecar.Snapshot{Phase: sidecar.Stopped, Generation: v.Generation + 1} })
	return nil
}

func private(t *testing.T) local.Dirs {
	t.Helper()
	base := filepath.Join(t.TempDir(), "juejuncn_vpn")
	return local.Dirs{UI: filepath.Join(base, "ui"), State: filepath.Join(base, "state"), Data: filepath.Join(base, "throne")}
}

func candidate(path string) sidecar.Discovery {
	return sidecar.Discovery{State: sidecar.Found, Candidates: []sidecar.Installation{{Path: path}}}
}

func fixture(t *testing.T, f *fakeSupervisor) (*Service, local.Dirs, *atomic.Int32) {
	t.Helper()
	dirs := private(t)
	count := new(atomic.Int32)
	s, err := open(dirs, Desktop{Quit: func() { count.Add(1) }}, func(string, string) sidecar.Discovery { return candidate(dirs.UI) }, func(c sidecar.Config) supervisor {
		if c.DataDir != dirs.Data || c.Installation.Path != dirs.UI {
			t.Fatal("unexpected config")
		}
		return f
	})
	if err != nil {
		t.Fatal("open failed")
	}
	t.Cleanup(func() { s.lock.Close() })
	return s, dirs, count
}

func settled(t *testing.T, s *Service) Snapshot {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if v := s.GetSnapshot(); v.Pending == "" {
			return v
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("job did not finish")
	return Snapshot{}
}

func assertLocked(t *testing.T, d local.Dirs) {
	t.Helper()
	l, err := local.Acquire(d.State)
	if l != nil {
		l.Close()
	}
	if !errors.Is(err, local.ErrLocked) {
		t.Fatal("instance lock not held")
	}
}

func TestExclusiveAndOrder(t *testing.T) {
	f := &fakeSupervisor{}
	s, d, quits := fixture(t, f)
	_, err := open(d, Desktop{}, func(string, string) sidecar.Discovery {
		t.Fatal("discovery after lock conflict")
		return sidecar.Discovery{}
	}, nil)
	if !errors.Is(err, local.ErrLocked) {
		t.Fatal("second session did not exit")
	}
	if err := s.Start(s.GetSnapshot().Generation); err.Code != "" {
		t.Fatal(err.Code)
	}
	v := settled(t, s)
	if !v.CanOperate || !v.CoreAlive || !v.APIReachable || !v.NodeRunning || v.ProfileID != "0" || !v.TUNKnown {
		t.Fatal("bad ready projection")
	}
	f.deny = true
	if s.GetSnapshot().CanOperate {
		t.Fatal("supervisor gate bypassed")
	}
	if s.Stop(v.Generation).Code != "stale_generation" {
		t.Fatal("changed supervisor accepted an old request")
	}
	f.deny = false
	f.change(func(v *sidecar.Snapshot) { v.UpdatedAt = time.Now().Add(-time.Minute) })
	if v := s.GetSnapshot(); v.CanOperate || !v.Stale {
		t.Fatal("older state was actionable")
	}
	if s.Stop("old").Code != "stale_generation" {
		t.Fatal("stale intent accepted")
	}
	if p := s.Stop(v.Generation); p.Code != "" {
		t.Fatal(p.Code)
	}
	assertLocked(t, d)
	if quits.Load() != 0 || s.GetSnapshot().Generation == v.Generation {
		t.Fatal("stop/exit confused")
	}
	if p := s.Start(v.Generation); p.Code != "stale_generation" {
		t.Fatal("old launch accepted")
	}
	if p := s.Start(s.GetSnapshot().Generation); p.Code != "" {
		t.Fatal(p.Code)
	}
	settled(t, s)
	f.shutdown = func(context.Context) error {
		assertLocked(t, d)
		if quits.Load() != 0 {
			t.Fatal("quit before shutdown")
		}
		f.change(func(v *sidecar.Snapshot) { v.ProcessAlive = false; v.Phase = sidecar.Stopped })
		return nil
	}
	s.desktop.Quit = func() {
		l, err := local.Acquire(d.State)
		if err != nil {
			t.Fatal("quit before unlock")
		}
		l.Close()
		quits.Add(1)
	}
	if s.Exit().Code != "" || s.Exit().Code != "" || quits.Load() != 1 || s.GetSnapshot().CanStart {
		t.Fatal("exit not idempotent")
	}
}

func TestFailedExitRetainsOwnership(t *testing.T) {
	f := &fakeSupervisor{}
	s, d, quits := fixture(t, f)
	s.Start(s.GetSnapshot().Generation)
	settled(t, s)
	for _, fail := range []error{sidecar.Problem{Code: sidecar.ShutdownTimeout, Detail: sidecar.NoAnswer, Retryable: true}, sidecar.Problem{Code: sidecar.OwnerUnknown}, errors.New(d.Data), nil} {
		f.shutdown = func(context.Context) error { return fail }
		p := s.Exit()
		if p.Code == "" || p.Hint == "" || quits.Load() != 0 || s.GetSnapshot().Notice != p {
			t.Fatal("missing shutdown warning")
		}
		assertLocked(t, d)
		assertPrivate(t, s, d)
	}
	f.shutdown = nil
	if s.Exit().Code != "" || quits.Load() != 1 {
		t.Fatal("retry failed")
	}
}

func assertPrivate(t *testing.T, s *Service, d local.Dirs) {
	t.Helper()
	b, err := json.Marshal(s.GetSnapshot())
	// The leaf of t.TempDir is a short counter that can occur in an RFC3339
	// timestamp. Check the private root shared by UI, State and Data instead.
	if err != nil || strings.Contains(string(b), filepath.Base(filepath.Dir(d.Data))) {
		t.Fatal("unsafe snapshot")
	}
}

func TestDiscoveryAndPicker(t *testing.T) {
	d := private(t)
	found := candidate(d.UI)
	multiple := sidecar.Discovery{State: sidecar.Multiple, Reason: sidecar.ChooseInstallation, Candidates: []sidecar.Installation{{Path: d.State}, {Path: d.UI}}}
	result := sidecar.Discovery{State: sidecar.Missing, Reason: sidecar.NotInstalled}
	var chosen string
	made := 0
	s, err := open(d, Desktop{Quit: func() {}, Pick: func() (string, error) { return chosen, nil }}, func(configured, selected string) sidecar.Discovery {
		if configured != "" && configured == chosen {
			return found
		}
		return result
	}, func(c sidecar.Config) supervisor {
		made++
		if c.Installation.Path != d.UI {
			t.Fatal("wrong choice")
		}
		return &fakeSupervisor{}
	})
	if err != nil {
		t.Fatal("open failed")
	}
	defer s.lock.Close()
	v := s.GetSnapshot()
	if v.Phase != "not_installed" || v.CanStart || s.Start(v.Generation).Code != "not_installed" {
		t.Fatal("missing installation mishandled")
	}
	result = sidecar.Discovery{State: sidecar.Rejected, Reason: sidecar.MissingCore}
	s.Rediscover(v.Generation)
	v = s.GetSnapshot()
	if v.Problem.Code != "missing_core" || v.CanStart || v.Phase != "error" {
		t.Fatal("rejection mishandled")
	}
	s.SetInstallation(v.Generation)
	if s.GetSnapshot().Generation != v.Generation {
		t.Fatal("cancel changed choice")
	}
	chosen = d.State
	s.SetInstallation(v.Generation)
	v = s.GetSnapshot()
	if v.Problem.Code != "installation_changed" {
		t.Fatal("silent fallback")
	}
	chosen = d.UI
	s.SetInstallation(v.Generation)
	v = s.GetSnapshot()
	if !v.CanStart || len(v.Candidates) != 1 || v.Candidates[0].Source != "手动选择" {
		t.Fatal("native choice failed")
	}
	if p := s.Refresh(v.Generation); p.Code != "" {
		t.Fatal(p.Code)
	}
	v = s.GetSnapshot()
	if !v.CanStart || v.Candidates[0].Source != "手动选择" || len(v.Diagnostics) != 1 || v.Diagnostics[0].Operation != "discover" {
		t.Fatal("refresh forgot native selection")
	}
	result = multiple
	s.Rediscover(v.Generation)
	v = s.GetSnapshot()
	assertPrivate(t, s, d)
	if v.Discovery != "multiple" || v.CanStart || len(v.Candidates) != 2 || s.ChooseCandidate(v.Generation, -1).Code == "" || s.ChooseCandidate(v.Generation, 2).Code == "" {
		t.Fatal("candidate limits")
	}
	if s.ChooseCandidate(v.Generation, 1).Code != "" || made != 0 {
		t.Fatal("unconfirmed launch")
	}
	if s.Start(v.Generation).Code == "" {
		t.Fatal("stale selection accepted")
	}
	if s.Start(s.GetSnapshot().Generation).Code != "" || made != 1 {
		t.Fatal("confirmation failed")
	}
	v = settled(t, s)
	if s.Rediscover(v.Generation).Code != "busy" || s.SetInstallation(v.Generation).Code != "busy" || s.Start(v.Generation).Code != "busy" {
		t.Fatal("replaced active child")
	}
	s.Exit()
}

func TestNoRefreshQueueAndHistory(t *testing.T) {
	entered := make(chan struct{})
	f := &fakeSupervisor{refresh: func(ctx context.Context) error { close(entered); <-ctx.Done(); return ctx.Err() }}
	s, _, _ := fixture(t, f)
	s.Start(s.GetSnapshot().Generation)
	v := settled(t, s)
	for i := 0; i < 29; i++ {
		f.change(func(v *sidecar.Snapshot) {
			v.Phase = sidecar.Degraded
			v.Degraded = "core_unavailable"
			v.Problem = sidecar.Problem{Code: sidecar.CoreDown, Status: 503}
			v.Diagnostic = sidecar.Diagnostic{At: time.Unix(int64(i), 0), Operation: "readiness", ElapsedMS: int64(i)}
		})
		s.GetSnapshot()
		s.GetSnapshot()
	}
	v = s.GetSnapshot()
	if v.CanOperate || v.Degraded != "core_unavailable" || len(v.Diagnostics) != 24 || v.Diagnostics[0].ElapsedMS != 28 || v.Diagnostics[23].ElapsedMS != 5 || v.Diagnostics[0].Result.Status != 503 {
		t.Fatal("history or degradation")
	}
	v.Diagnostics[0].Operation = ""
	if s.GetSnapshot().Diagnostics[0].Operation == "" {
		t.Fatal("shared slice")
	}
	if s.Refresh(v.Generation).Code != "" {
		t.Fatal("refresh failed")
	}
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("not dispatched")
	}
	for range 10 {
		if s.Refresh(v.Generation).Code != "busy" {
			t.Fatal("refresh queued")
		}
	}
	if s.Stop(v.Generation).Code != "" || len(s.GetSnapshot().Diagnostics) != 0 {
		t.Fatal("did not retire old generation")
	}
	s.Exit()
}

func TestCancelWaitAndImmediateExit(t *testing.T) {
	for _, cancelWait := range []bool{true, false} {
		entered := make(chan struct{})
		f := &fakeSupervisor{}
		f.start = func(ctx context.Context) error {
			f.change(func(v *sidecar.Snapshot) { v.ProcessAlive = true; v.Phase = sidecar.Starting; v.Generation++ })
			close(entered)
			<-ctx.Done()
			f.change(func(v *sidecar.Snapshot) {
				v.Phase = sidecar.Failed
				v.Problem = sidecar.Problem{Code: sidecar.Canceled}
			})
			return ctx.Err()
		}
		s, _, quits := fixture(t, f)
		s.Start(s.GetSnapshot().Generation)
		if cancelWait {
			select {
			case <-entered:
			case <-time.After(time.Second):
				t.Fatal("start blocked")
			}
			v := s.GetSnapshot()
			if !v.CanCancel || s.CancelWait(v.Generation).Code != "" || !settled(t, s).ProcessAlive {
				t.Fatal("local cancel stopped process")
			}
		}
		if s.Exit().Code != "" || f.Snapshot().ProcessAlive || quits.Load() != 1 {
			t.Fatal("launch outlived exit")
		}
	}
}

func TestConcurrentCloseAndPicker(t *testing.T) {
	f := &fakeSupervisor{}
	s, dirs, quits := fixture(t, f)
	picking, release := make(chan struct{}), make(chan struct{})
	s.desktop.Pick = func() (string, error) {
		close(picking)
		<-release
		return "", errors.New(dirs.State)
	}
	done := make(chan Issue, 1)
	g := s.GetSnapshot().Generation
	go func() { done <- s.SetInstallation(g) }()
	select {
	case <-picking:
	case <-time.After(time.Second):
		t.Fatal("no picker")
	}
	if s.GetSnapshot().CanStart || s.Exit().Code != "busy" || s.Start(g).Code != "busy" {
		t.Fatal("picker interleaving")
	}
	close(release)
	if p := <-done; p.Code != "picker_failed" || strings.Contains(p.Hint, dirs.State) {
		t.Fatal("picker failure")
	}
	entered, resume := make(chan struct{}), make(chan struct{})
	f.shutdown = func(context.Context) error {
		close(entered)
		<-resume
		f.change(func(v *sidecar.Snapshot) { v.ProcessAlive = false; v.Phase = sidecar.Stopped })
		return nil
	}
	s.Start(g)
	v := settled(t, s)
	go func() { done <- s.Exit() }()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("shutdown not started")
	}
	if s.Exit().Code != "busy" || s.Stop(v.Generation).Code != "busy" || s.GetSnapshot().Pending != "exit" || quits.Load() != 0 {
		t.Fatal("duplicate close accepted")
	}
	assertLocked(t, dirs)
	close(resume)
	if p := <-done; p.Code != "" || quits.Load() != 1 {
		t.Fatal("close was lost")
	}
}

func TestFailedStorageDoesNotDiscover(t *testing.T) {
	_, err := open(local.Dirs{}, Desktop{}, func(string, string) sidecar.Discovery {
		t.Fatal("scanned without private storage")
		return sidecar.Discovery{}
	}, nil)
	if !errors.Is(err, local.ErrUnsafe) {
		t.Fatal("unsafe storage accepted")
	}
}
