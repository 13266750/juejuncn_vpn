package sidecar

import (
	"context"
	"errors"
	"testing"

	throne "github.com/throneproj/Throne-api"
)

func TestRefreshLeaseFreshUntilAnswerAndRevokedOnLoss(t *testing.T) {
	entered, resume := make(chan struct{}), make(chan struct{})
	b := &fakeBackend{status: func(ctx context.Context, n int32) (*throne.Status, error) {
		switch n {
		case 2:
			close(entered)
			select {
			case <-resume:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		case 3:
			return nil, errors.New("offline")
		}
		return goodStatus(), nil
	}}
	s, a := withLease(t, b)
	g := s.Snapshot().Generation
	if problemCode(s.RefreshLease(t.Context(), g+1)) != StaleGeneration {
		t.Fatal("stale lease")
	}
	done := make(chan error, 1)
	go func() { done <- s.RefreshLease(t.Context(), g) }()
	<-entered
	if !s.CanOperate(g) || problemCode(s.Refresh(t.Context())) != Busy {
		t.Error("lost fresh evidence during probe")
	}
	close(resume)
	if <-done != nil || !s.CanOperate(g) || a.Context.Err() != nil {
		t.Fatal("valid lease lost")
	}
	if s.RefreshLease(t.Context(), g) == nil || s.CanOperate(g) || a.Context.Err() == nil || s.Snapshot().Generation == g {
		t.Fatal("failed probe did not revoke lease")
	}
	if s.Refresh(t.Context()) != nil || b.connections.Load() != 2 {
		t.Fatal("missing reauthentication")
	}
	if s.Shutdown(t.Context()) != nil {
		t.Fatal("shutdown")
	}
}
