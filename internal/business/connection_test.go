package business

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/sidecar"
	throne "github.com/throneproj/Throne-api"
)

func TestConnectionFIFOCoalescesAdjacentDuplicates(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, f := setup(t)
		var order []int
		gate := make(chan struct{})
		f.connect = func(ctx context.Context, id int, opts ...throne.Option) (*throne.Status, error) {
			order = append(order, id)
			if len(order) == 1 {
				<-gate
			}
			f.status = running(id, 0)
			return f.status, nil
		}
		f.disconnect = func() (*throne.Status, error) { order = append(order, -1); f.status = idle(); return f.status, nil }
		done := make(chan Issue, 6)
		for _, id := range []int{3, 3, 8, 3, -1, -1} {
			go func() {
				var p Issue
				if id == -1 {
					_, p = s.Disconnect(t.Context())
				} else {
					var n sidecar.Node
					n, p = s.Connect(t.Context(), id, false)
					if n.ProfileID != id || !n.Running {
						t.Error("wrong coalesced result")
					}
				}
				done <- p
			}()
			synctest.Wait()
		}
		if !slices.Equal(order, []int{3}) || len(s.queue) != 4 {
			t.Fatal("queue overlapped or collapsed distinct intents")
		}
		close(gate)
		for range 6 {
			check(t, <-done, "")
		}
		if !slices.Equal(order, []int{3, 8, 3, -1}) || f.status.State != throne.StateIdle || len(s.queue) != 0 {
			t.Fatal("wrong mutation order")
		}
	})
}

func TestConnectIdempotentRestartAndBusy(t *testing.T) {
	s, f := setup(t)
	_, p := s.Disconnect(t.Context())
	check(t, p, "")
	f.status = running(0, 0)
	f.status.RestartNeeded = true
	n, p := s.Connect(t.Context(), 0, false)
	check(t, p, "")
	if !n.RestartNeeded {
		t.Fatal("implicit restart")
	}
	f.connect = func(_ context.Context, id int, opts ...throne.Option) (*throne.Status, error) {
		if len(opts) != 1 || id != 0 {
			t.Fatal("missing explicit restart")
		}
		f.status = running(id, 0)
		return f.status, nil
	}
	n, p = s.Connect(t.Context(), 0, true)
	check(t, p, "")
	if n.RestartNeeded || !n.Running {
		t.Fatal("restart not observed")
	}
	f.disconnect = func() (*throne.Status, error) {
		f.status = running(4, 1)
		return nil, reject(throne.CodeBusy, 409)
	}
	n, p = s.Disconnect(t.Context())
	check(t, p, sidecar.Busy)
	if n.ProfileID != 4 {
		t.Fatal("busy without status refresh")
	}
	f.status.State = throne.StateConnecting
	_, p = s.Disconnect(t.Context())
	check(t, p, sidecar.Busy)
}

func TestConnectAcceptedNeedsIndependentConfirmation(t *testing.T) {
	for _, mode := range []string{"pending", "finished", "different", "lost", "timeout", "superseded", "canceled"} {
		t.Run(mode, func(t *testing.T) {
			s, f := setup(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			writes := 0
			f.connect = func(_ context.Context, id int, opts ...throne.Option) (*throne.Status, error) {
				if len(opts) != 0 {
					t.Fatal("unexpected option")
				}
				writes++
				f.status = running(id, 0)
				switch mode {
				case "different":
					f.status = running(9, 0)
					return running(id, 0), nil
				case "lost":
					return nil, errors.New(marker())
				case "timeout":
					return nil, context.DeadlineExceeded
				case "superseded":
					return nil, reject(throne.CodeSuperseded, 409)
				case "canceled":
					cancel()
					return nil, context.Canceled
				}
				accepted := idle()
				accepted.State = throne.StateConnecting
				f.statusFn = func(context.Context) (*throne.Status, error) {
					if mode == "finished" && f.statusReads > 2 {
						return f.status, nil
					}
					return accepted, nil
				}
				return accepted, nil
			}
			n, p := s.Connect(ctx, 2, false)
			want := map[string]sidecar.Code{"pending": Pending, "different": Unconfirmed, "lost": sidecar.Unreachable, "timeout": sidecar.TimedOut, "superseded": throne.CodeSuperseded, "canceled": sidecar.Canceled}
			check(t, p, want[mode])
			if writes != 1 || f.statusReads < 2 || p.Retryable {
				t.Fatal("mutation replay or no readback")
			}
			if mode == "finished" && (!n.Running || n.ProfileID != 2) {
				t.Fatal("missed readback")
			}
		})
	}
}

func TestExpiredWriteAndLateResponse(t *testing.T) {
	for _, mode := range []string{"generation", "old", "stale", "host", "guard", "readLostPermission", "late", "closed"} {
		t.Run(mode, func(t *testing.T) {
			s, f := setup(t)
			switch mode {
			case "generation":
				f.view.Generation++
			case "old":
				f.view.UpdatedAt = s.now().Add(-31 * time.Second)
			case "stale":
				f.view.Stale = true
			case "host":
				s.allow = func() bool { return false }
			case "guard":
				f.allowed = false
			case "readLostPermission":
				f.statusFn = func(context.Context) (*throne.Status, error) { f.allowed = false; return idle(), nil }
			case "closed":
				s.Close()
			case "late":
				f.connect = func(context.Context, int, ...throne.Option) (*throne.Status, error) {
					f.view.Generation++
					return running(7, 0), nil
				}
			}
			node, p := s.Connect(t.Context(), 7, false)
			check(t, p, sidecar.StaleGeneration)
			if node != (sidecar.Node{}) {
				t.Fatal("late node survived generation change")
			}
		})
	}
}

func TestQueuedCancellationAndNewerReadback(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, f := setup(t)
		release := make(chan struct{})
		releaseRead := make(chan struct{})
		f.groupsFn = func() ([]throne.Group, error) { <-releaseRead; return f.groups, nil }
		late := make(chan Issue, 1)
		go func() { _, p := s.Groups(t.Context()); late <- p }()
		synctest.Wait()
		f.connect = func(context.Context, int, ...throne.Option) (*throne.Status, error) {
			<-release
			f.status = running(3, 0)
			return f.status, nil
		}
		first := make(chan Issue, 1)
		go func() { _, p := s.Connect(t.Context(), 3, false); first <- p }()
		synctest.Wait()
		for _, id := range []int{3, 9} {
			wait, cancel := context.WithCancel(t.Context())
			done := make(chan Issue, 1)
			go func() { _, p := s.Connect(wait, id, false); done <- p }()
			synctest.Wait()
			cancel()
			check(t, <-done, sidecar.Canceled)
		}
		if len(s.queue) != 1 {
			t.Fatal("cancelled entry retained")
		}
		close(release)
		check(t, <-first, "")
		close(releaseRead)
		check(t, <-late, throne.CodeSuperseded)
	})
}

func TestDuplicateCreateDuringSubmissionAndStaleQueuedWrite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, f := setup(t)
		gate := make(chan struct{})
		f.add = func(throne.NewGroup) (*throne.GroupResult, error) {
			<-gate
			f.groups = append(f.groups, throne.Group{ID: 5})
			return &throne.GroupResult{Group: f.groups[1]}, nil
		}
		result := make(chan Issue, 2)
		go func() { _, p := s.AddGroup(t.Context(), NewGroup{Name: "组"}); result <- p }()
		synctest.Wait()
		_, p := s.AddGroup(t.Context(), NewGroup{Name: "组"})
		check(t, p, sidecar.Busy)
		queued := make(chan Issue, 1)
		go func() { _, p := s.Connect(t.Context(), 9, false); queued <- p }()
		synctest.Wait()
		time.Sleep(31 * time.Second)
		close(gate)
		check(t, <-result, "")
		check(t, <-queued, sidecar.StaleGeneration)
	})
}
