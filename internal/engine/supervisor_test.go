package engine

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestDriversAndReadiness(t *testing.T) {
	for _, k := range []Kind{SingBox, Xray, Mihomo} {
		synctest.Test(t, func(t *testing.T) {
			s, b := harness(t, k)
			b.slowUntil = 1500 * time.Millisecond
			check(t, s.Start(t.Context(), b.plan), OK)
			v := s.Snapshot()
			if !v.CanOperate() || v.Evidence.HTTP != b.expectedHTTP() || v.Evidence.Revision != 7 || v.Capabilities.TUN {
				t.Fatal("missing entry evidence")
			}
			want := []time.Duration{time.Second, 1200 * time.Millisecond, 1600 * time.Millisecond, 2400 * time.Millisecond}
			if !slices.Equal(b.times, want) {
				t.Fatalf("grace/backoff %v", b.times)
			}
			cfg := b.plan.Config
			calls := [][]string{{"version"}, {"check", "-c", cfg}, {"run", "-c", cfg}}
			port := uint16(2080)
			addr := "127.0.0.1:2080"
			if k == Xray {
				port = 2081
				addr = "127.0.0.1:2081"
				calls = [][]string{{"version"}, {"run", "-test", "-config", cfg}, {"run", "-config", cfg}}
			}
			httpAddr := "127.0.0.1:2080"
			if k == Mihomo {
				port = MihomoPort
				addr, httpAddr = "127.0.0.1:2082", "127.0.0.1:2082"
				calls = [][]string{{"-v"}, {"-t", "-d", "fixture directory", "-f", cfg}, {"-d", "fixture directory", "-f", cfg}}
			}
			if !reflect.DeepEqual(b.calls, calls) || v.Evidence.SOCKS != port ||
				!slices.Equal(b.dialHistory(), []string{httpAddr, addr, httpAddr, addr}) {
				t.Fatal("driver contract")
			}
			check(t, s.Start(t.Context(), b.plan), Busy)
			check(t, s.Refresh(t.Context(), "old"), StaleGeneration)
			check(t, s.Stop(t.Context()), OK)
			if s.CanOperate(v.Generation) || s.Snapshot().Phase != Stopped || !b.restored || !b.cleared {
				t.Fatal("stale run")
			}
			for _, p := range b.processes {
				if p.waits.Load() != 1 {
					t.Fatal("not reaped exactly once")
				}
			}
			if !slices.Equal(b.order, []string{"close", "close", "restore", "break", "cleanup", "close", "release"}) {
				t.Fatal("stop order")
			}
		})
	}
}

func TestStartupFailures(t *testing.T) {
	tests := []struct {
		setup   func(*fakeBackend)
		code    Code
		calls   int
		elapsed time.Duration
	}{
		{func(b *fakeBackend) { b.failStep = 1 }, VersionMismatch, 1, 0},
		{func(b *fakeBackend) { b.badVersion = true }, VersionMismatch, 1, 0},
		{func(b *fakeBackend) { b.failStep = 2 }, ConfigInvalid, 2, 0},
		{func(b *fakeBackend) { b.stuck = 1 }, VersionTimeout, 1, 5 * time.Second},
		{func(b *fakeBackend) { b.stuck = 2 }, CheckTimeout, 2, 10 * time.Second},
		{func(b *fakeBackend) { b.denyCheck = 3 }, IntegrityFailed, 2, 0},
		{func(b *fakeBackend) { b.jobFailure = true }, JobFailed, 1, 0},
		{func(b *fakeBackend) { b.conflict = true }, PortInUse, 2, 0},
		{func(b *fakeBackend) { b.portsTaken = true }, ListenerReplaced, 3, time.Second},
		{func(b *fakeBackend) { b.unauthorized = true }, UnauthorizedListener, 3, time.Second},
		{func(b *fakeBackend) { b.badHTTP.Store(true) }, ProbeTimeout, 3, 20 * time.Second},
		{func(b *fakeBackend) { b.badSOCKS.Store(true) }, ProbeTimeout, 3, 20 * time.Second},
		{func(b *fakeBackend) { b.noResponse = true }, ProbeTimeout, 3, 20 * time.Second},
	}
	for _, k := range []Kind{SingBox, Xray, Mihomo} {
		for _, tc := range tests {
			synctest.Test(t, func(t *testing.T) {
				s, b := harness(t, k)
				tc.setup(b)
				begin := time.Now()
				p := s.Start(t.Context(), b.plan)
				check(t, p, tc.code)
				if time.Since(begin) != tc.elapsed || len(b.calls) != tc.calls || s.Snapshot().Phase != Failed || !s.Idle() {
					t.Fatalf("unexpected failure boundary %q", tc.code)
				}
				if (b.portsTaken || b.unauthorized) && len(b.dialHistory()) > 0 {
					t.Fatal("probed foreign listener")
				}
				if b.conflict && (p.Port != b.expectedHTTP() || p.Purpose == "") {
					t.Fatal("no conflict detail")
				}
			})
		}
	}
}

func TestCancelDuringStartup(t *testing.T) {
	for _, during := range []time.Duration{900 * time.Millisecond, 1100 * time.Millisecond} {
		synctest.Test(t, func(t *testing.T) {
			s, b := harness(t, SingBox)
			b.noResponse = true
			ctx, cancel := context.WithCancel(t.Context())
			result := make(chan Problem, 1)
			go func() { result <- s.Start(ctx, b.plan) }()
			time.Sleep(during)
			if s.Snapshot().Phase != Probing {
				t.Fatal("not probing")
			}
			if during < time.Second {
				cancel()
			} else {
				check(t, s.Stop(t.Context()), OK)
			}
			check(t, <-result, Canceled)
			cancel()
			if s.Snapshot().Phase != Stopped || !b.restored || !b.cleared || during < time.Second && len(b.dialHistory()) > 0 {
				t.Fatal("canceled launch not cleaned")
			}
		})
	}
}

func TestMonitorStaleAndCoalescing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, b := harness(t, Xray)
		check(t, s.Start(t.Context(), b.plan), OK)
		gen := s.Snapshot().Generation
		ch := make(chan Problem, 2)
		b.dialBlock = make(chan struct{})
		for range 2 {
			go func() { ch <- s.Refresh(t.Context(), gen) }()
		}
		synctest.Wait()
		close(b.dialBlock)
		check(t, <-ch, OK)
		check(t, <-ch, OK)
		if len(b.dialHistory()) != 6 {
			t.Fatal("duplicate refresh")
		}
		b.badSOCKS.Store(true)
		time.Sleep(5 * time.Second)
		synctest.Wait()
		if s.CanOperate(gen) || s.Snapshot().Phase != Ready || s.Snapshot().Evidence.HTTP != 0 {
			t.Fatal("single stale probe enabled writes")
		}
		b.badSOCKS.Store(false)
		check(t, s.Refresh(t.Context(), gen), OK)
		if !s.CanOperate(gen) {
			t.Fatal("fresh evidence rejected")
		}
		b.badHTTP.Store(true)
		time.Sleep(15 * time.Second)
		synctest.Wait()
		if s.Snapshot().Phase != Failed || !b.restored || !b.cleared || s.CanOperate(gen) {
			t.Fatal("controlled recovery")
		}
	})
}

func TestRecoveryBarrier(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, b := harness(t, Xray)
		check(t, s.Start(t.Context(), b.plan), OK)
		gen := s.Snapshot().Generation
		b.denyRestore = true
		check(t, s.Stop(t.Context()), ProxyRecoveryRequired)
		if s.Snapshot().Phase != RecoveryRequired || s.CanOperate(gen) || slices.Contains(b.order, "break") {
			t.Fatal("stopped before restore")
		}
		check(t, s.Start(t.Context(), b.plan), ProxyRecoveryRequired)
		b.denyRestore = false
		b.active.changed.Store(true)
		check(t, s.Stop(t.Context()), OwnerUnknown)
		if slices.Contains(b.order, "break") || slices.Contains(b.order, "job") {
			t.Fatal("unverified kill")
		}
		b.active.changed.Store(false)
		b.active.ignoreBreak = true
		b.active.ignoreKill = true
		start := time.Now()
		check(t, s.Stop(t.Context()), StopTimeout)
		if time.Since(start) != 8*time.Second || s.Idle() {
			t.Fatal("stop escalation deadline")
		}
		b.active.end()
		synctest.Wait()
		if s.Snapshot().Phase != RecoveryRequired {
			t.Fatal("late exit bypassed recovery")
		}
		b.residue = true
		check(t, s.Stop(t.Context()), CleanupPending)
		b.residue = false
		b.denyCleanup = true
		check(t, s.Stop(t.Context()), CleanupPending)
		b.denyCleanup = false
		check(t, s.Stop(t.Context()), OK)
		if b.active.waits.Load() != 1 || !s.Idle() {
			t.Fatal("duplicate reap or stuck slot")
		}
	})
}

func TestCrashAndReplacedListener(t *testing.T) {
	for _, kind := range []Kind{SingBox, Xray, Mihomo} {
		for _, failed := range []Code{Exited, ListenerReplaced, OwnerUnknown} {
			synctest.Test(t, func(t *testing.T) {
				s, b := harness(t, kind)
				check(t, s.Start(t.Context(), b.plan), OK)
				gen := s.Snapshot().Generation
				switch failed {
				case Exited:
					b.active.end()
				case ListenerReplaced:
					b.portsTaken = true
					check(t, s.Refresh(t.Context(), gen), failed)
				case OwnerUnknown:
					b.active.changed.Store(true)
					check(t, s.Refresh(t.Context(), gen), failed)
				}
				synctest.Wait()
				if s.CanOperate(gen) || !b.restored || s.Snapshot().Problem.Code != failed {
					t.Fatal("safety invalidation")
				}
				if failed == OwnerUnknown {
					b.active.end()
					synctest.Wait()
					check(t, s.Stop(t.Context()), OK)
				}
				time.Sleep(10 * time.Minute)
				if len(b.calls) != 3 || !s.Idle() {
					t.Fatal("unexpected restart")
				}
			})
		}
	}
}

func (b *fakeBackend) expectedHTTP() uint16 {
	if b.plan.Kind == Mihomo {
		return MihomoPort
	}
	return 2080
}

func TestPortPlanAndRedaction(t *testing.T) {
	for _, tc := range []struct {
		k       Kind
		ports   Ports
		enabled bool
		want    Code
	}{
		{SingBox, DefaultPorts(), true, OK}, {Xray, DefaultPorts(), true, OK},
		{Mihomo, DefaultPorts(), true, InvalidPlan},
		{Mihomo, Ports{HTTP: MihomoPort}, false, InvalidPlan},
		{Mihomo, Ports{SOCKS: MihomoPort}, false, InvalidPlan},
		{Xray, Ports{HTTP: 2080, SOCKS: 2080}, false, InvalidPlan},
		{SingBox, Ports{HTTP: 1023}, false, InvalidPlan},
		{Xray, Ports{HTTP: 65536, SOCKS: 1024}, false, InvalidPlan},
		{SingBox, Ports{HTTP: 2090, ClashAPI: 2090}, true, InvalidPlan},
	} {
		l, p := tc.ports.Listeners(tc.k, tc.enabled)
		check(t, p, tc.want)
		if tc.want == OK && l[len(l)-1].Port != map[Kind]uint16{SingBox: 2090, Xray: 2091}[tc.k] {
			t.Fatal("observation defaults")
		}
	}
	w := stream{kind: Xray, version: "1.0.0"}
	data := []byte(strings.Repeat("x", maxLine*20) + "\nXray 1.0.0\n")
	n, err := w.Write(data)
	if err != nil || n != len(data) || w.matched || w.lines != 2 || cap(w.line) > maxLine*2 {
		t.Fatal("unbounded or ambiguous output")
	}
	synctest.Test(t, func(t *testing.T) {
		s, b := harness(t, Xray)
		check(t, s.Start(t.Context(), b.plan), OK)
		check(t, s.Stop(t.Context()), OK)
		raw, _ := json.Marshal([]any{b.plan, s.Events(), s.Snapshot()})
		if strings.Contains(string(raw), "synthetic-private-marker") || strings.Contains(string(raw), b.plan.Config) {
			t.Fatal("private log field")
		}
		for range 1100 {
			s.log.append(Event{})
		}
		if len(s.Events()) != 1000 {
			t.Fatal("log cap")
		}
	})
}
