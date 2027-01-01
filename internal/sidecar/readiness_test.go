package sidecar

import (
	"context"
	"slices"
	"testing"
	"testing/synctest"
	"time"
)

type startupBackend struct {
	*fakeBackend
	preflight   time.Duration
	healthDelay time.Duration
	calls       []string
}

func (b *startupBackend) probe(ctx context.Context, mode string) ([]byte, int, Code) {
	b.calls = append(b.calls, mode)
	if mode == checkMode && b.live.Load() == nil {
		time.Sleep(b.preflight)
	}
	if mode == healthMode && b.healthDelay > 0 {
		wait(ctx, b.healthDelay)
	}
	return b.fakeBackend.probe(ctx, mode)
}

func (b *startupBackend) connect() (client, Code) {
	b.calls = append(b.calls, "connect")
	return b.fakeBackend.connect()
}

func TestStartupHealthOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := &startupBackend{fakeBackend: &fakeBackend{}, preflight: 250 * time.Millisecond}
		s := fakeWithDefaults(t, b.fakeBackend)
		s.backend = b
		began := time.Now()
		var probes []time.Duration
		b.health = func(n int32) (string, int) {
			probes = append(probes, time.Since(began))
			if n == 1 {
				return "", 2
			}
			return healthy, 0
		}
		if err := s.Start(t.Context()); err != nil {
			t.Fatal(err)
		}
		want := []time.Duration{1250 * time.Millisecond, 1750 * time.Millisecond}
		if !slices.Equal(probes, want) {
			t.Fatalf("health times %v, want %v", probes, want)
		}
		if !slices.Equal(b.calls, []string{checkMode, healthMode, healthMode, checkMode, "connect"}) ||
			b.reads.Load() != 1 || !s.Snapshot().CanOperate() {
			t.Fatalf("unexpected readiness sequence %v", b.calls)
		}
		if err := s.Refresh(t.Context()); err != nil || time.Since(began) != want[1] {
			t.Fatal("refresh repeated startup grace")
		}
		if err := s.Shutdown(t.Context()); err != nil {
			t.Fatal(err)
		}
	})
}

func TestStartupBudgetIncludesPreflightAndGrace(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := &startupBackend{fakeBackend: &fakeBackend{}, preflight: 250 * time.Millisecond}
		s := fakeWithDefaults(t, b.fakeBackend)
		s.backend = b
		s.startup = 1100 * time.Millisecond
		began := time.Now()
		if problemCode(s.Start(t.Context())) != StartupTimeout || time.Since(began) != s.startup {
			t.Fatal("preflight and grace must share one deadline")
		}
		v := s.Snapshot()
		if !v.ProcessAlive || v.Phase != Failed || !v.Stale || b.healthCalls.Load() != 0 {
			t.Fatal("timeout probed early or lost the child")
		}
		if err := s.Refresh(t.Context()); err != nil || time.Since(began) != 1250*time.Millisecond ||
			!s.Snapshot().CanOperate() || b.launches.Load() != 1 {
			t.Fatal("refresh did not wait out the remaining grace on the same child")
		}
	})
}

func TestCancelAndStopDuringHealthGrace(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := &fakeBackend{}
		s := fakeWithDefaults(t, b)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		began := time.Now()
		start := make(chan error, 1)
		go func() { start <- s.Start(ctx) }()
		synctest.Wait()
		time.Sleep(200 * time.Millisecond)
		cancel()
		if problemCode(receive(t, start)) != Canceled || !s.Snapshot().ProcessAlive || b.healthCalls.Load() != 0 {
			t.Fatal("cancel during grace must keep the child without probing")
		}
		short, stop := context.WithTimeout(t.Context(), 100*time.Millisecond)
		defer stop()
		if problemCode(s.Shutdown(short)) != ShutdownTimeout || b.healthCalls.Load() != 0 || b.stops.Load() != 0 {
			t.Fatal("stop bypassed the grace or ignored its deadline")
		}
		if err := s.Shutdown(t.Context()); err != nil || time.Since(began) != time.Second ||
			b.healthCalls.Load() != 1 || b.stops.Load() != 1 || s.Snapshot().ProcessAlive {
			t.Fatal("stop retry did not honor the original grace")
		}
	})
}

func TestPersistentNoAnswerKeepsControlledStop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := &startupBackend{
			fakeBackend: &fakeBackend{health: func(int32) (string, int) { return "", 2 }},
			healthDelay: 3 * time.Second,
		}
		s := fakeWithDefaults(t, b.fakeBackend)
		s.backend = b
		began := time.Now()
		err := s.Start(t.Context())
		v := s.Snapshot()
		if problemCode(err) != StartupTimeout || v.Problem.Detail != NoAnswer || !v.ProcessAlive ||
			v.Phase != Failed || !v.Stale || b.healthCalls.Load() < 2 || time.Since(began) != 45*time.Second {
			t.Fatal("persistent no answer did not fail within the startup budget")
		}
		if problemCode(s.Shutdown(t.Context())) != ShutdownTimeout || time.Since(began) != 55*time.Second ||
			b.connections.Load() != 0 || b.stops.Load() != 0 || !s.Snapshot().ProcessAlive || problemCode(s.Start(t.Context())) != Busy {
			t.Fatal("unverified instance received a write, disappeared or was replaced")
		}
		b.health = nil
		if err := s.Shutdown(t.Context()); err != nil || b.stops.Load() != 1 || b.launches.Load() != 1 {
			t.Fatal("failed to stop the original child after recovery")
		}
	})
}

func TestRestartGetsItsOwnHealthGrace(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := &fakeBackend{}
		s := fakeWithDefaults(t, b)
		start := make(chan error, 1)
		go func() { start <- s.Start(t.Context()) }()
		synctest.Wait()
		b.live.Load().exit <- 75
		if problemCode(receive(t, start)) != ChildExited {
			t.Fatal("early exit did not cancel the old readiness wait")
		}
		// The restart backoff takes 500 ms. At 1 s only the old grace has expired.
		time.Sleep(time.Second)
		synctest.Wait()
		if b.launches.Load() != 2 || b.healthCalls.Load() != 0 || s.Snapshot().Phase != Starting {
			t.Fatal("replacement reused the first child's grace")
		}
		time.Sleep(500 * time.Millisecond)
		synctest.Wait()
		if !s.Snapshot().CanOperate() || b.healthCalls.Load() != 1 || b.connections.Load() != 1 {
			t.Fatal("replacement did not complete its own readiness check")
		}
	})
}
