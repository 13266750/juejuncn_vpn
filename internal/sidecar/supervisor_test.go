package sidecar

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	throne "github.com/throneproj/Throne-api"
)

func ownedCheck(pid int) string {
	return fmt.Sprintf("[INFO] build: Throne 1.5.0, Qt 6\n[INFO] instance: running: headless (PID %d, since 2026-01-01 00:00:00); connection idle, API listening (127.0.0.1:9095)\n", pid)
}

type fakeProcess struct {
	host *fakeBackend
	pid  int
	exit chan int
}

func (p *fakeProcess) PID() int { return p.pid }
func (p *fakeProcess) Wait() int {
	code := <-p.exit
	p.host.live.CompareAndSwap(p, nil)
	return code
}

type fakeBackend struct {
	ownerVersion                                     string
	live                                             atomic.Pointer[fakeProcess]
	launches, healthCalls, connections, reads, stops atomic.Int32
	check                                            string
	wrongPID                                         bool
	connectCode                                      Code
	health                                           func(int32) (string, int)
	status                                           func(context.Context, int32) (*throne.Status, error)
	stop                                             func(context.Context) error
}

func (b *fakeBackend) probe(ctx context.Context, mode string) ([]byte, int, Code) {
	if ctx.Err() != nil {
		return nil, -1, contextCode(ctx.Err())
	}
	if mode == checkMode {
		if p := b.live.Load(); p != nil {
			pid := p.pid
			if b.wrongPID {
				pid++
			}
			check := ownedCheck(pid)
			if b.ownerVersion != "" {
				check = strings.Replace(check, BaselineThroneVersion, b.ownerVersion, 1)
			}
			return []byte(check), 0, OK
		}
		if b.check != "" {
			return []byte(b.check), 0, OK
		}
		return []byte(cleanCheck), 0, OK
	}
	n := b.healthCalls.Add(1)
	if b.health != nil {
		line, exit := b.health(n)
		return []byte(line), exit, OK
	}
	return []byte(healthy), 0, OK
}

func (b *fakeBackend) launch() (process, Code) {
	p := &fakeProcess{host: b, pid: 100 + int(b.launches.Add(1)), exit: make(chan int, 1)}
	b.live.Store(p)
	return p, OK
}
func (b *fakeBackend) connect() (client, Code) {
	b.connections.Add(1)
	if b.connectCode != OK {
		return nil, b.connectCode
	}
	return b, OK
}

func goodStatus() *throne.Status {
	return &throne.Status{State: throne.StateIdle, Version: ThroneVersion, Core: true, KillSwitch: "off", LastProfileID: -1,
		Capabilities: throne.Capabilities{Headless: true, KillSwitch: true}}
}

func (b *fakeBackend) Status(ctx context.Context) (*throne.Status, error) {
	n := b.reads.Add(1)
	if b.status != nil {
		return b.status(ctx, n)
	}
	return goodStatus(), nil
}

func (b *fakeBackend) Shutdown(ctx context.Context) error {
	b.stops.Add(1)
	if b.stop != nil {
		return b.stop(ctx)
	}
	if p := b.live.Load(); p != nil {
		p.exit <- 0
	}
	return nil
}

func fake(t *testing.T, b *fakeBackend) *Supervisor {
	t.Helper()
	s := fakeWithDefaults(t, b)
	s.startup, s.shutdown = time.Second, time.Second
	s.wait = func(ctx context.Context, _ time.Duration) bool { return wait(ctx, time.Millisecond) }
	return s
}

// Use the production wait function and time budgets inside synctest.
func fakeWithDefaults(t *testing.T, b *fakeBackend) *Supervisor {
	t.Helper()
	s := New(Config{})
	s.backend = b
	t.Cleanup(func() {
		if p := b.live.Load(); p != nil {
			select {
			case p.exit <- 0:
			default:
			}
		}
	})
	return s
}

func await(t *testing.T, s *Supervisor, match func(Snapshot) bool) Snapshot {
	t.Helper()
	end := time.Now().Add(3 * time.Second)
	for {
		v := s.Snapshot()
		if match(v) {
			return v
		}
		if time.Now().After(end) {
			t.Fatalf("unexpected phase %s code %s", v.Phase, v.Problem.Code)
		}
		time.Sleep(time.Millisecond)
	}
}

func problemCode(err error) Code {
	if err == nil {
		return OK
	}
	var p Problem
	if !errors.As(err, &p) {
		return "unstructured"
	}
	return p.Code
}

func TestStartReadyAndRefresh(t *testing.T) {
	b := &fakeBackend{}
	b.health = func(n int32) (string, int) {
		switch n {
		case 1:
			return "", 2
		case 2:
			return `{"ok":false,"ready":false,"state":"starting"}`, 1
		}
		return healthy, 0
	}
	b.status = func(_ context.Context, n int32) (*throne.Status, error) {
		switch n {
		case 1:
			return nil, &throne.APIError{Status: 503, Code: "starting", Message: canary}
		case 2:
			return nil, errors.New(canary)
		case 3:
			return goodStatus(), nil
		case 4:
			return nil, errors.New(canary)
		}
		st := goodStatus()
		tun := true
		st.Tun = true
		st.Capabilities.Tun = &tun
		st.Profile = &throne.Profile{ID: 42, Group: 7, Name: canary}
		st.State = throne.StateRunning
		st.Route = throne.Route{ID: 4, Name: canary}
		return st, nil
	}
	s := fake(t, b)
	if err := s.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	v := s.Snapshot()
	if !v.CanOperate() || !v.APIReachable || !v.ProcessAlive || v.Node.Running || v.Capabilities.TUNKnown || b.healthCalls.Load() != 5 {
		t.Fatal("readiness gates")
	}
	if err := s.Start(t.Context()); err != nil || b.launches.Load() != 1 {
		t.Fatal("duplicate start")
	}
	if err := s.Refresh(t.Context()); problemCode(err) != Unreachable || !s.Snapshot().Stale || s.CanOperate(v.Generation) {
		t.Fatal("stale gate")
	}
	if err := s.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	after := s.Snapshot()
	if !after.Node.Running || after.Node.ProfileID != 42 || after.Node.GroupID != 7 || after.Node.RouteID != 4 || !after.Node.TUN || !after.Capabilities.TUN || after.Generation != v.Generation {
		t.Fatal("status projection")
	}
	assertClean(t, after)
	after.Node.ProfileID = 0
	if s.Snapshot().Node.ProfileID != 42 {
		t.Fatal("snapshot alias")
	}
	if err := s.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
	if s.Snapshot().Node.HasProfile || s.CanOperate(v.Generation) || s.Snapshot().Generation <= v.Generation {
		t.Fatal("retired state")
	}
}

func TestPreflightBlocksLaunch(t *testing.T) {
	for _, tc := range []struct {
		check string
		want  Code
	}{
		{cleanCheck + "[FAIL] port 9095: in use", PortConflict},
		{strings.Replace(cleanCheck, "1.5.0", "1.3.2", 1), Unsupported},
		{strings.Replace(cleanCheck, "build", "localized", 1), Unsupported},
		{ownedCheck(12), InstanceConflict},
		{"[INFO] build: Throne 1.5.0", OwnerUnknown},
	} {
		b := &fakeBackend{check: tc.check}
		s := fake(t, b)
		if problemCode(s.Start(t.Context())) != tc.want || b.launches.Load() != 0 || b.connections.Load() != 0 || s.Snapshot().Phase != Failed {
			t.Errorf("preflight expected %s", tc.want)
		}
	}
	s := New(Config{})
	if problemCode(s.Start(t.Context())) != NotInstalled || s.Snapshot().Phase != Uninstalled {
		t.Fatal("not installed")
	}
	if s.Shutdown(t.Context()) != nil {
		t.Fatal("stop before start")
	}
}

func TestReadinessFailsClosed(t *testing.T) {
	for _, tc := range []struct {
		name   string
		modify func(*fakeBackend)
		want   Code
	}{
		{"ownership", func(b *fakeBackend) { b.wrongPID = true }, OwnerUnknown},
		{"unsafe-key", func(b *fakeBackend) { b.connectCode = KeyUnsafe }, KeyUnsafe},
		{"listener", func(b *fakeBackend) {
			b.health = func(int32) (string, int) { return strings.Replace(healthy, "listening", "failed", 1), 0 }
		}, ListenFailed},
		{"refusal", func(b *fakeBackend) {
			b.status = func(context.Context, int32) (*throne.Status, error) { return nil, throne.ErrRejected }
		}, Refused},
		{"authorization", func(b *fakeBackend) {
			b.status = func(context.Context, int32) (*throne.Status, error) {
				return nil, &throne.APIError{Status: 401, Code: canary, Message: canary}
			}
		}, Refused},
		{"version", func(b *fakeBackend) {
			b.status = func(context.Context, int32) (*throne.Status, error) {
				st := goodStatus()
				st.Version = canary
				return st, nil
			}
		}, Unsupported},
		{"capability", func(b *fakeBackend) {
			b.status = func(context.Context, int32) (*throne.Status, error) {
				st := goodStatus()
				st.Capabilities.Headless = false
				return st, nil
			}
		}, NotHeadless},
		{"node", func(b *fakeBackend) {
			b.status = func(context.Context, int32) (*throne.Status, error) {
				st := goodStatus()
				st.State = canary
				return st, nil
			}
		}, InvalidStatus},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := &fakeBackend{}
			tc.modify(b)
			s := fake(t, b)
			if err := s.Start(t.Context()); problemCode(err) != tc.want {
				t.Fatalf("got %s want %s", problemCode(err), tc.want)
			}
			v := s.Snapshot()
			if v.CanOperate() || v.Phase != Failed || !v.ProcessAlive || !v.Stale || b.reads.Load() > 1 {
				t.Fatal("unsafe readiness")
			}
			if (tc.want == OwnerUnknown || tc.want == ListenFailed) && b.connections.Load() != 0 {
				t.Fatal("premature key read")
			}
			assertClean(t, v)
			if s.Shutdown(t.Context()) == nil || b.stops.Load() != 0 {
				t.Fatal("untrusted stop")
			}
		})
	}
}

func TestDegradedStillPermitsSafeStop(t *testing.T) {
	for _, reason := range []string{"tun_unavailable", "kill_switch_failed", "resume_suppressed", canary, "core_unavailable"} {
		b := &fakeBackend{}
		b.status = func(context.Context, int32) (*throne.Status, error) {
			st := goodStatus()
			st.Degraded = reason
			st.Core = reason != "core_unavailable"
			return st, nil
		}
		s := fake(t, b)
		if err := s.Start(t.Context()); err != nil {
			t.Fatal(err)
		}
		v := s.Snapshot()
		if v.Phase != Degraded || v.CanOperate() || !v.APIReachable || v.Degraded == "" {
			t.Fatal("degraded gate")
		}
		assertClean(t, v)
		if err := s.Shutdown(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDeadlineAndRecovery(t *testing.T) {
	synctest.Test(t, testDeadlineAndRecovery)
}

func testDeadlineAndRecovery(t *testing.T) {
	for _, want := range []Code{NoAnswer, Unreachable, APIStarting, KeyMissing} {
		var recoverNow atomic.Bool
		b := &fakeBackend{}
		b.health = func(int32) (string, int) {
			if !recoverNow.Load() && want == NoAnswer {
				return "", 2
			}
			return healthy, 0
		}
		b.status = func(context.Context, int32) (*throne.Status, error) {
			if !recoverNow.Load() {
				if want == Unreachable {
					return nil, errors.New(canary)
				}
				if want == APIStarting {
					return nil, &throne.APIError{Status: 503, Code: "starting"}
				}
			}
			return goodStatus(), nil
		}
		if want == KeyMissing {
			b.connectCode = KeyMissing
		}
		s := fakeWithDefaults(t, b)
		s.startup = startupHealthGrace + 80*time.Millisecond
		if problemCode(s.Start(t.Context())) != StartupTimeout || s.Snapshot().Problem.Detail != want || !s.Snapshot().ProcessAlive || b.launches.Load() != 1 {
			t.Errorf("startup budget for %s", want)
		}
		recoverNow.Store(true)
		b.connectCode = OK
		if s.Refresh(t.Context()) != nil || !s.Snapshot().CanOperate() || b.launches.Load() != 1 {
			t.Fatal("recover same child")
		}
		if s.Shutdown(t.Context()) != nil {
			t.Fatal("stop")
		}
	}
}
