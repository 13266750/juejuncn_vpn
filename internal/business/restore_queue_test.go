package business

import (
	"context"
	"errors"
	"io"
	"reflect"
	"testing"
	"testing/synctest"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/sidecar"
	throne "github.com/throneproj/Throne-api"
)

func TestRestoreCancelInterruptsChunkAndSerializesDelete(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, f := archiveFixture(t)
		put := f.putFn
		inFlight := false
		f.putFn = func(ctx context.Context, id int, offset int64, b []byte, last bool) (*throne.RestoreUpload, error) {
			if offset == 0 {
				return put(ctx, id, offset, b, last)
			}
			inFlight = true
			<-ctx.Done()
			inFlight = false
			return nil, ctx.Err()
		}
		cancel := f.cancelFn
		f.cancelFn = func(ctx context.Context, id int) error {
			if inFlight {
				t.Error("DELETE overlapped PUT")
			}
			return cancel(ctx, id)
		}
		done := make(chan Issue, 1)
		go func() { _, p := inspect(t.Context(), s); done <- p }()
		synctest.Wait()
		r, p := s.RestoreProgress()
		check(t, p, "")
		if r.RestoreID == "" || r.State != "uploading" || r.ReceivedBytes != 5 || !inFlight {
			t.Fatal("upload progress inaccessible while blocked")
		}
		_, p = s.RestoreStatus(t.Context(), r.RestoreID)
		check(t, p, Pending)
		_, p = s.ApplyRestore(t.Context(), r.RestoreID, []string{"routes"}, true)
		check(t, p, RestoreNotReady)
		f.allowed = false
		_, p = s.CancelRestore(t.Context(), r.RestoreID)
		check(t, p, sidecar.StaleGeneration)
		f.allowed = true
		_, p = inspect(t.Context(), s)
		check(t, p, sidecar.Busy)
		out, p := s.CancelRestore(t.Context(), r.RestoreID)
		check(t, p, "")
		check(t, <-done, sidecar.Canceled)
		if !out.Discarded || out.Readback.Code != "" || f.checks != 1 || f.opens != 1 || f.puts != 2 ||
			f.cancels != 1 || f.applies != 0 || len(s.queue) != 0 {
			t.Fatal("not exactly one serialized delete and verification")
		}
		_, p = s.CancelRestore(t.Context(), r.RestoreID)
		check(t, p, RestoreNotReady)
	})
}

func TestRestoreConcurrentReadInvalidatesApplyBeforeDispatch(t *testing.T) {
	s, f := archiveFixture(t)
	id := inspected(t, s)
	// submit rechecks host permission after the successful preflight.
	// Reproduce an intervening read that discovered expiration.
	calls := 0
	s.allow = func() bool {
		calls++
		if calls == 2 {
			f.upload = nil
			_, p := s.RestoreStatus(t.Context(), id)
			check(t, p, throne.CodeNotFound)
		}
		return true
	}
	out, p := s.ApplyRestore(t.Context(), id, []string{"routes"}, true)
	check(t, p, RestoreNotReady)
	if f.applies != 0 || out.Dispatched || f.checks != 3 {
		t.Fatal("used preview revoked by an intervening read")
	}
}

func TestRestoreCancelDuringInspectionDropsLateSummary(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, f := archiveFixture(t)
		gate := make(chan struct{})
		read := f.checkFn
		f.checkFn = func(ctx context.Context, id int) (*throne.RestoreUpload, error) {
			u, err := read(ctx, id)
			if f.checks == 1 {
				<-gate
			}
			return u, err
		}
		done := make(chan Issue, 1)
		go func() {
			out, p := inspect(t.Context(), s)
			if out.Archive != nil {
				t.Error("late archive survived cancel")
			}
			done <- p
		}()
		synctest.Wait()
		r, p := s.RestoreProgress()
		check(t, p, "")
		if r.State != "inspecting" || len(s.queue) != 0 {
			t.Fatal("inspection retained the write queue")
		}
		cancel, p := s.CancelRestore(t.Context(), r.RestoreID)
		check(t, p, "")
		if !cancel.Discarded || f.cancels != 1 {
			t.Fatal("inspection not discarded")
		}
		close(gate)
		check(t, <-done, throne.CodeSuperseded)
		_, p = s.ApplyRestore(t.Context(), r.RestoreID, []string{"routes"}, true)
		check(t, p, RestoreNotReady)
		id := inspected(t, s)
		if id == r.RestoreID || f.applies != 0 {
			t.Fatal("reused a canceled reference")
		}
	})
}

func TestRestoreCancelVerificationAndExplicitLocalStop(t *testing.T) {
	for mode, want := range map[string]sidecar.Code{
		"discard": "", "present": Unconfirmed, "readLost": Unconfirmed, "lost": sidecar.Unreachable,
		"missing": throne.CodeNotFound, "forbidden": sidecar.Forbidden, "waitOnly": sidecar.Canceled,
	} {
		t.Run(mode, func(t *testing.T) {
			s, f := archiveFixture(t)
			id := inspected(t, s)
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			old := f.cancelFn
			f.cancelFn = func(ctx context.Context, id int) error {
				switch mode {
				case "lost":
					return errors.New(string(syntheticArchive()))
				case "present":
					return nil
				case "readLost":
					f.checkFn = func(context.Context, int) (*throne.RestoreUpload, error) {
						return nil, reject(throne.CodeForbidden, 403)
					}
				case "missing":
					f.upload = nil
					return reject(throne.CodeNotFound, 404)
				case "forbidden":
					return reject(throne.CodeForbidden, 403)
				}
				return old(ctx, id)
			}
			if mode == "waitOnly" {
				stop()
			}
			out, p := s.CancelRestore(ctx, id)
			check(t, p, want)
			private(t, string(syntheticArchive()), p, out)
			if mode == "waitOnly" {
				if f.cancels != 0 || f.upload == nil {
					t.Fatal("local stop discarded remote upload")
				}
				return
			}
			if out.Discarded != (mode == "discard") || f.cancels != 1 || f.checks != 2 || p.Retryable {
				t.Fatal("unverified cancellation or replay")
			}
			_, p = s.ApplyRestore(t.Context(), id, []string{"routes"}, true)
			check(t, p, RestoreNotReady)
		})
	}
}

func TestRestoreDuplicateIntentAndPendingWriteBarrier(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, f := archiveFixture(t)
		gate := make(chan struct{})
		backup := f.backupFn
		f.backupFn = func(ctx context.Context, dst io.Writer, parts []string) (*throne.BackupInfo, error) {
			<-gate
			return backup(ctx, dst, parts)
		}
		done := make(chan Issue, 3)
		go func() {
			_, p := s.CreateBackup(t.Context(), io.Discard, []string{"routes"})
			done <- p
		}()
		synctest.Wait()
		_, p := s.CreateBackup(t.Context(), io.Discard, []string{"routes"})
		check(t, p, sidecar.Busy)
		close(gate)
		check(t, <-done, "")
		id := inspected(t, s)
		_, p = inspect(t.Context(), s)
		check(t, p, sidecar.Busy)
		gate = make(chan struct{})
		f.applyFn = func(context.Context, int, []string) (*throne.RestoreResult, error) {
			<-gate
			return &throne.RestoreResult{State: throne.StateApplying}, nil
		}
		go func() {
			_, p := s.ApplyRestore(t.Context(), id, []string{"routes"}, true)
			done <- p
		}()
		synctest.Wait()
		go func() { _, p := s.Disconnect(t.Context()); done <- p }()
		go func() { _, p := s.CancelRestore(t.Context(), id); done <- p }()
		synctest.Wait()
		_, p = s.ApplyRestore(t.Context(), id, []string{"profiles"}, true)
		check(t, p, sidecar.Busy)
		_, p = s.CancelRestore(t.Context(), id)
		check(t, p, sidecar.Busy)
		if len(s.queue) != 3 || f.applies != 1 || f.statusReads != 0 || f.cancels != 0 {
			t.Fatal("queue allowed overlap")
		}
		close(gate)
		for range 3 {
			check(t, <-done, Pending)
		}
		if len(s.queue) != 0 || f.backups != 1 || f.opens != 1 || f.applies != 1 || f.cancels != 0 || f.statusReads != 1 {
			t.Fatal("write after pending restore")
		}
	})
}

func TestRestoreWriteGuards(t *testing.T) {
	for _, op := range []string{"backup", "upload", "apply", "cancel"} {
		for _, phase := range []string{"expired", "future", "generation", "revoked", "dispatch", "closed", "host"} {
			t.Run(op+"/"+phase, func(t *testing.T) {
				s, f := archiveFixture(t)
				var id string
				if op == "apply" || op == "cancel" {
					id = inspected(t, s)
				}
				before := s.revision.Load()
				switch phase {
				case "expired":
					f.view.UpdatedAt = s.now().Add(-31 * time.Second)
				case "future":
					f.view.UpdatedAt = s.now().Add(time.Minute)
				case "generation":
					f.view.Generation++
				case "revoked":
					f.allowed = false
				case "host":
					s.allow = func() bool { return false }
				case "closed":
					s.Close()
				case "dispatch":
					calls := 0
					s.allow = func() bool { calls++; return calls == 1 }
				}
				var out any
				var p Issue
				switch op {
				case "backup":
					out, p = s.CreateBackup(t.Context(), io.Discard, []string{"profiles"})
				case "upload":
					out, p = inspect(t.Context(), s)
				case "apply":
					out, p = s.ApplyRestore(t.Context(), id, []string{"routes"}, true)
				case "cancel":
					out, p = s.CancelRestore(t.Context(), id)
				}
				check(t, p, sidecar.StaleGeneration)
				if !reflect.ValueOf(out).IsZero() || s.revision.Load() != before || f.backups+f.applies+f.cancels != 0 {
					t.Fatal("sent a mutation or retained a result without a lease")
				}
			})
		}
	}
}

func TestRestoreRevocationBetweenChunksAndVerificationBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, f := archiveFixture(t)
		put := f.putFn
		f.putFn = func(ctx context.Context, id int, offset int64, b []byte, last bool) (*throne.RestoreUpload, error) {
			r, err := put(ctx, id, offset, b, last)
			time.Sleep(31 * time.Second)
			return r, err
		}
		out, p := inspect(t.Context(), s)
		check(t, p, sidecar.StaleGeneration)
		if f.puts != 1 || out.RestoreID != "" || out.Archive != nil {
			t.Fatal("retained stale upload or sent another chunk")
		}
		s, f = archiveFixture(t)
		f.checkFn = func(ctx context.Context, id int) (*throne.RestoreUpload, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		start := time.Now()
		out, p = inspect(t.Context(), s)
		check(t, p, sidecar.TimedOut)
		if time.Since(start) != 8*time.Second || out.Archive != nil || out.Readback.Code != sidecar.TimedOut ||
			out.RestoreID == "" || f.opens != 1 || f.puts != 3 || f.checks != 1 {
			t.Fatal("unbounded inspection readback or replay")
		}
	})
}

func TestRestoreIndependentStatusAfterCallerStopOrLeaseLoss(t *testing.T) {
	for _, lost := range []bool{false, true} {
		s, f := archiveFixture(t)
		ctx, cancel := context.WithCancel(t.Context())
		read := f.checkFn
		f.checkFn = func(check context.Context, id int) (*throne.RestoreUpload, error) {
			cancel()
			if lost {
				f.view.Generation++
			}
			if check.Err() != nil {
				t.Fatal("caller cancellation stopped independent readback")
			}
			return read(check, id)
		}
		out, p := inspect(ctx, s)
		cancel()
		if lost {
			check(t, p, sidecar.StaleGeneration)
			if out.RestoreID != "" || out.Archive != nil {
				t.Fatal("published preview after generation change")
			}
		} else {
			check(t, p, sidecar.Canceled)
			if out.State != "complete" || out.Archive == nil {
				t.Fatal("lost independent verification after local wait ended")
			}
		}
		if f.cancels != 0 || f.opens != 1 || f.applies != 0 {
			t.Fatal("local wait converted into a mutation")
		}
	}
}
