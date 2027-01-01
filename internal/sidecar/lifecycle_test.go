package sidecar

import (
	"context"
	"sync"
	"testing"
	"time"

	throne "github.com/throneproj/Throne-api"
)

func receive[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for test event")
	}
	var zero T
	return zero
}

func TestShutdownWaitsAndCoalesces(t *testing.T) {
	b := &fakeBackend{}
	accepted := make(chan struct{}, 2)
	b.stop = func(context.Context) error { accepted <- struct{}{}; return nil }
	s := fake(t, b)
	if err := s.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	stopped := make(chan error, 2)
	go func() { stopped <- s.Shutdown(t.Context()) }()
	receive(t, accepted)
	go func() { stopped <- s.Shutdown(t.Context()) }()
	if v := s.Snapshot(); v.CanOperate() || v.Phase != Stopping || !v.ProcessAlive {
		t.Fatal("accepted is not stopped")
	}
	select {
	case <-stopped:
		t.Fatal("reported an early stop")
	case <-time.After(20 * time.Millisecond):
	}
	b.live.Load().exit <- 70
	for range 2 {
		if err := receive(t, stopped); err != nil {
			t.Fatal(err)
		}
	}
	if s.Shutdown(t.Context()) != nil || b.stops.Load() != 1 || s.Snapshot().Phase != Stopped || b.launches.Load() != 1 {
		t.Fatal("idempotent stop or restart suppression")
	}
}

func TestShutdownTimeoutAndRetry(t *testing.T) {
	for _, exiting := range []bool{false, true} {
		b := &fakeBackend{stop: func(context.Context) error {
			if exiting {
				return &throne.APIError{Status: 409, Code: throne.CodeExiting}
			}
			return nil
		}}
		s := fake(t, b)
		if err := s.Start(t.Context()); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 40*time.Millisecond)
		err := s.Shutdown(ctx)
		cancel()
		if problemCode(err) != ShutdownTimeout || !s.Snapshot().ProcessAlive || s.Snapshot().CanOperate() || b.live.Load() == nil {
			t.Fatal("timeout killed child or reported success")
		}
		if problemCode(s.Start(t.Context())) != Busy {
			t.Fatal("start during stop")
		}
		result := make(chan error, 1)
		go func() { result <- s.Shutdown(t.Context()) }()
		await(t, s, func(v Snapshot) bool { return v.Phase == Stopping })
		b.live.Load().exit <- 0
		if receive(t, result) != nil || b.stops.Load() != 1 || s.Snapshot().ProcessAlive {
			t.Fatal("replayed accepted stop")
		}
	}
}

func TestExitTransitions(t *testing.T) {
	for _, tc := range []struct {
		n     int
		phase Phase
		code  Code
	}{
		{0, Stopped, OK}, {3, Stopped, InstanceConflict}, {64, Failed, Usage}, {78, Failed, Configuration}, {4, Failed, UnknownExit},
	} {
		b := &fakeBackend{}
		s := fake(t, b)
		if s.Start(t.Context()) != nil {
			t.Fatal("start")
		}
		old := s.Snapshot()
		b.live.Load().exit <- tc.n
		v := await(t, s, func(v Snapshot) bool { return v.Generation > old.Generation })
		if v.Phase != tc.phase || v.Problem.Code != tc.code || v.APIReachable || v.ProcessAlive || b.launches.Load() != 1 {
			t.Errorf("exit transition %d", tc.n)
		}
		if problemCode(s.Refresh(t.Context())) != Inactive || s.Shutdown(t.Context()) != nil {
			t.Fatal("retired child")
		}
	}
}

func TestRestartBudgets(t *testing.T) {
	for _, codes := range [][]int{{1, 70, 71, 1}, {75, 75}} {
		b := &fakeBackend{}
		s := fake(t, b)
		if s.Start(t.Context()) != nil {
			t.Fatal("start")
		}
		for i, exit := range codes {
			before := s.Snapshot()
			b.live.Load().exit <- exit
			v := await(t, s, func(v Snapshot) bool {
				return v.Generation > before.Generation && (v.CanOperate() || v.Phase == Failed)
			})
			if s.CanOperate(before.Generation) {
				t.Fatal("old intent")
			}
			if i == len(codes)-1 {
				if v.Problem.Code != RestartLimit || v.ProcessAlive || b.launches.Load() != int32(len(codes)) {
					t.Fatal("restart cap")
				}
			} else if !v.CanOperate() || b.connections.Load() != int32(i+2) {
				t.Fatal("restart failed to reauthenticate")
			}
		}
	}
}

func TestShutdownCancelsPendingRestart(t *testing.T) {
	b := &fakeBackend{}
	s := fake(t, b)
	if s.Start(t.Context()) != nil {
		t.Fatal("start")
	}
	entered := make(chan time.Duration, 1)
	stopped := make(chan struct{})
	s.wait = func(ctx context.Context, d time.Duration) bool {
		entered <- d
		<-ctx.Done()
		close(stopped)
		return false
	}
	b.live.Load().exit <- 70
	if receive(t, entered) != 500*time.Millisecond {
		t.Fatal("delay")
	}
	if err := s.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
	receive(t, stopped)
	if s.Snapshot().Phase != Stopped || b.launches.Load() != 1 || b.stops.Load() != 0 {
		t.Fatal("restart not canceled")
	}
}

func TestStaleResponseAndConcurrentReads(t *testing.T) {
	b := &fakeBackend{}
	entered, release := make(chan struct{}), make(chan struct{})
	b.status = func(_ context.Context, n int32) (*throne.Status, error) {
		st := goodStatus()
		if n == 2 {
			close(entered)
			<-release
			st.Version = "2.0.0"
		}
		return st, nil
	}
	s := fake(t, b)
	if s.Start(t.Context()) != nil {
		t.Fatal("start")
	}
	generation := s.Snapshot().Generation
	oldRead := make(chan error, 1)
	go func() { oldRead <- s.Refresh(t.Context()) }()
	receive(t, entered)
	if s.CanOperate(generation) || problemCode(s.Refresh(t.Context())) != Busy {
		t.Fatal("concurrent read gate")
	}
	var readers sync.WaitGroup
	for range 8 {
		readers.Go(func() {
			for range 100 {
				_ = s.Snapshot()
				_ = s.CanOperate(generation)
			}
		})
	}
	b.live.Load().exit <- 75
	fresh := await(t, s, func(v Snapshot) bool { return v.Generation > generation && v.CanOperate() })
	close(release)
	if problemCode(receive(t, oldRead)) != ChildExited || s.Snapshot() != fresh || s.CanOperate(generation) {
		t.Fatal("stale response applied")
	}
	readers.Wait()
	if s.Shutdown(t.Context()) != nil {
		t.Fatal("stop")
	}
}

func TestCancellationKeepsChild(t *testing.T) {
	b := &fakeBackend{}
	ctx, cancel := context.WithCancel(t.Context())
	b.status = func(_ context.Context, n int32) (*throne.Status, error) {
		if n == 1 {
			cancel()
			return nil, context.Canceled
		}
		return goodStatus(), nil
	}
	s := fake(t, b)
	if problemCode(s.Start(ctx)) != Canceled || !s.Snapshot().ProcessAlive || !s.Snapshot().Stale {
		t.Fatal("cancellation semantics")
	}
	if err := s.Shutdown(t.Context()); err != nil || b.stops.Load() != 1 {
		t.Fatal("stop with fresh ownership verification")
	}
}

func TestStopDuringStartup(t *testing.T) {
	entered := make(chan struct{})
	b := &fakeBackend{}
	b.health = func(n int32) (string, int) {
		if n <= 2 {
			return "", 2
		}
		return healthy, 0
	}
	s := fake(t, b)
	var once sync.Once
	s.wait = func(ctx context.Context, delay time.Duration) bool {
		if b.healthCalls.Load() == 0 {
			return true // Skip the initial grace and block during the first retry.
		}
		block := false
		once.Do(func() { close(entered); block = true })
		if block {
			<-ctx.Done()
			return false
		}
		return wait(ctx, time.Millisecond)
	}
	start := make(chan error, 1)
	go func() { start <- s.Start(t.Context()) }()
	receive(t, entered)
	if err := s.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
	if receive(t, start) == nil || b.stops.Load() != 1 || s.Snapshot().Phase != Stopped {
		t.Fatal("stop lost during startup")
	}
}

func TestShutdownRechecksOwnershipAndDoesNotReplayBusy(t *testing.T) {
	b := &fakeBackend{}
	s := fake(t, b)
	if err := s.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	b.wrongPID = true
	if problemCode(s.Shutdown(t.Context())) != OwnerUnknown || b.stops.Load() != 0 {
		t.Fatal("wrong owner")
	}
	b.wrongPID = false
	b.stop = func(context.Context) error { return &throne.APIError{Status: 409, Code: "busy", Message: canary} }
	if problemCode(s.Shutdown(t.Context())) != Busy || b.stops.Load() != 1 || !s.Snapshot().ProcessAlive {
		t.Fatal("unexpected retry")
	}
	assertClean(t, s.Snapshot())
	b.stop = nil
	if err := s.Shutdown(t.Context()); err != nil || b.stops.Load() != 2 {
		t.Fatal("explicit retry")
	}
}
