package sidecar

import (
	"context"
	"errors"
	"testing"
	"time"

	throne "github.com/throneproj/Throne-api"
)

type leaseBackend struct{ *fakeBackend }
type leaseAPI struct {
	BusinessClient
	backend *fakeBackend
}

func (a leaseAPI) Status(ctx context.Context) (*throne.Status, error) { return a.backend.Status(ctx) }
func (a leaseAPI) Shutdown(ctx context.Context) error                 { return a.backend.Shutdown(ctx) }
func (b leaseBackend) connect() (client, Code) {
	b.connections.Add(1)
	return leaseAPI{backend: b.fakeBackend}, OK
}
func withLease(t *testing.T, b *fakeBackend) (*Supervisor, *BusinessAccess) {
	t.Helper()
	s := fake(t, b)
	s.backend = leaseBackend{b}
	if err := s.Start(t.Context()); err != nil {
		t.Fatal("start")
	}
	a, p := s.AcquireBusiness(s.Snapshot().Generation)
	if p.Code != "" {
		t.Fatal("acquire")
	}
	return s, a
}

func TestBusinessAccessExclusiveAndBoundToChild(t *testing.T) {
	b := &fakeBackend{}
	s, a := withLease(t, b)
	g := s.Snapshot().Generation
	if _, p := s.AcquireBusiness(g); p.Code != Busy {
		t.Fatal("duplicate lease")
	}
	if _, p := s.AcquireBusiness(g - 1); p.Code != StaleGeneration {
		t.Fatal("old lease")
	}
	st, err := a.Status(t.Context())
	n, p := ProjectNode(s.Snapshot(), st)
	if err != nil || p.Code != "" || n.State != "idle" || b.connections.Load() != 1 {
		t.Fatal("did not reuse authenticated client")
	}
	if _, p = ProjectNode(s.Snapshot(), nil); p.Code != InvalidStatus {
		t.Fatal("nil status")
	}
	a.Release(false)
	next, p := s.AcquireBusiness(g)
	if a.Context.Err() == nil || p.Code != "" {
		t.Fatal("release")
	}
	a.Release(true)
	if !s.CanOperate(g) {
		t.Fatal("old lease invalidated successor")
	}
	if err := s.Shutdown(t.Context()); err != nil || next.Context.Err() == nil {
		t.Fatal("lease survived shutdown")
	}
}

func TestStreamChangeInvalidatesConcurrentRefresh(t *testing.T) {
	entered, resume := make(chan struct{}), make(chan struct{})
	b := &fakeBackend{status: func(_ context.Context, n int32) (*throne.Status, error) {
		if n == 2 {
			close(entered)
			<-resume
		}
		return goodStatus(), nil
	}}
	s, a := withLease(t, b)
	g := s.Snapshot().Generation
	done := make(chan error, 1)
	go func() { done <- s.Refresh(t.Context()) }()
	<-entered
	a.Release(true)
	close(resume)
	if problemCode(<-done) != StaleGeneration || a.Context.Err() == nil {
		t.Fatal("late status crossed run boundary")
	}
	v := s.Snapshot()
	if v.CanOperate() || v.Generation == g || !v.Stale || v.Problem.Hint() == "" {
		t.Fatal("lost instance change")
	}
	if err := s.Refresh(t.Context()); err != nil || !s.CanOperate(v.Generation) || b.connections.Load() != 2 {
		t.Fatal("did not reauthenticate")
	}
	if _, p := s.AcquireBusiness(g); p.Code != StaleGeneration {
		t.Fatal("reused previous generation")
	}
	if err := s.Shutdown(t.Context()); err != nil {
		t.Fatal("shutdown")
	}
}

func TestBusinessLeaseExpiresWhenClientIsLost(t *testing.T) {
	b := &fakeBackend{status: func(_ context.Context, n int32) (*throne.Status, error) {
		if n == 2 {
			return nil, errors.New("offline")
		}
		return goodStatus(), nil
	}}
	s, a := withLease(t, b)
	generation := s.Snapshot().Generation
	if s.Refresh(t.Context()) == nil || a.Context.Err() == nil {
		t.Fatal("stale SDK access")
	}
	if generation == s.Snapshot().Generation {
		t.Fatal("lost client left old task references usable")
	}
	if s.Refresh(t.Context()) != nil {
		t.Fatal("recover")
	}
	s.mu.Lock()
	s.view.UpdatedAt = time.Now().Add(-time.Minute)
	s.mu.Unlock()
	if _, p := s.AcquireBusiness(s.Snapshot().Generation); p.Code != StaleGeneration {
		t.Fatal("expired evidence")
	}
	if s.Shutdown(t.Context()) != nil {
		t.Fatal("stop")
	}
}

func TestBusinessRequiresFullClient(t *testing.T) {
	s := fake(t, &fakeBackend{})
	if s.Start(t.Context()) != nil {
		t.Fatal("start")
	}
	if _, p := s.AcquireBusiness(s.Snapshot().Generation); p.Code != Unsupported {
		t.Fatal("unsupported client accepted")
	}
	if s.Shutdown(t.Context()) != nil {
		t.Fatal("stop")
	}
}

func TestBusinessRuntimePreservesOnlySafeStatusEvidence(t *testing.T) {
	v := Snapshot{Preflight: Check{Version: ThroneVersion}}
	if r, p := ProjectRuntime(v, nil); p.Code != InvalidStatus || r != (RuntimeStatus{}) {
		t.Fatal("missing status used stale evidence")
	}
	st := &throne.Status{Version: ThroneVersion, Core: true, State: throne.StateIdle, KillSwitch: "off",
		Capabilities: throne.Capabilities{Headless: true, Tun: new(true)}, Route: throne.Route{ID: 0, Active: true}}
	r, p := ProjectRuntime(v, st)
	if p.Code != OK || !r.RouteKnown || !r.Capabilities.TUNKnown || !r.Capabilities.TUN || v.APIReachable {
		t.Fatal("zero route ID or independent projection")
	}
	st.Route = throne.Route{}
	st.TunConflict = new("opaque conflict text")
	st.KillSwitch = "failed"
	st.KillSwitchError = new("unrecognized detail")
	r, p = ProjectRuntime(v, st)
	if p.Code != DegradedState || r.RouteKnown || !r.TunConflict || r.Degraded != "kill_switch_failed" || r.KillSwitchError != "unknown" {
		t.Fatal("degradation evidence lost")
	}
	if n, p := ProjectNode(v, st); p.Code != DegradedState || n != (Node{}) {
		t.Fatal("diagnostic projection bypassed readiness")
	}
	st.Version = "unknown"
	if r, p = ProjectRuntime(v, st); p.Code != Unsupported || r != (RuntimeStatus{}) {
		t.Fatal("unsupported status treated as verified")
	}
}
