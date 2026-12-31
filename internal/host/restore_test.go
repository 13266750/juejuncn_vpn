package host

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/business"
	"github.com/13266750/juejuncn_vpn/internal/sidecar"
)

func TestRestoreSelectionAndFileLimits(t *testing.T) {
	x := newArchive(t)
	if restoreSize(1).Code != "" || restoreSize(business.MaxRestoreBytes).Code != "" || restoreSize(business.MaxRestoreBytes+1).Code != "archive_too_large" {
		t.Fatal("size limits")
	}
	if os.WriteFile(x.path, nil, 0600) != nil {
		t.Fatal("empty fixture")
	}
	for _, tc := range []struct {
		path string
		err  error
		code string
	}{
		{"", nil, "canceled"}, {"", context.Canceled, "canceled"}, {x.path, errors.New(x.path), "picker_failed"},
		{x.dir, nil, "archive_invalid"}, {x.path, nil, "archive_invalid"}, {filepath.Join(x.dir, "missing"), nil, "archive_invalid"},
	} {
		x.desktop.OpenRestore = func() (string, error) { return tc.path, tc.err }
		r := x.RestoreChooseFile(t.Context(), x.g, 1)
		x.safe(t, r)
		if r.Issue.Code != tc.code || r.Issue.Hint == "" {
			t.Fatal("selection", r.Issue.Code)
		}
	}
	if x.a.uploads.Load() != 0 {
		t.Fatal("invalid file accepted")
	}
}

func TestRestoreProgressInterruptsBlockedUpload(t *testing.T) {
	for _, phase := range []string{"beforeID", "uploading", "inspecting"} {
		t.Run(phase, func(t *testing.T) {
			x := newArchive(t)
			x.source(t)
			entered, stopped := make(chan struct{}), make(chan struct{})
			var file *os.File
			x.a.inspect = func(ctx context.Context, src io.Reader, size int64, sum [sha256.Size]byte) (business.RestoreInspection, business.Issue) {
				file = src.(*os.File)
				if _, ok := ctx.Deadline(); !ok || !x.b.allow() {
					t.Error("missing deadline or permission")
				}
				if phase != "beforeID" {
					progress := x.complete().RestoreProgress
					progress.State = phase
					if phase == "uploading" {
						progress.ReceivedBytes = 2
					}
					x.a.setProgress(progress)
				}
				close(entered)
				<-ctx.Done()
				close(stopped)
				return business.RestoreInspection{}, business.Issue{Code: sidecar.Canceled}
			}
			ctx, cancel := context.WithCancel(t.Context())
			started := x.RestoreChooseFile(ctx, x.g, 1)
			cancel() // Canceled generated promise after selection must not own the worker.
			if started.Issue.Code != "" || started.Data.State != "hashing" {
				t.Fatal("not started", started.Issue.Code)
			}
			recv(t, entered)
			select {
			case <-stopped:
				t.Fatal("transfer tied to picker")
			default:
			}
			progress := x.RestoreProgress(x.g, 2)
			x.safe(t, progress)
			if progress.Issue.Code != "" || progress.Data.SizeBytes != int64(len(x.marker)) ||
				phase == "beforeID" && progress.Data.RestoreID != "" || phase == "uploading" && progress.Data.ReceivedBytes != 2 ||
				phase != "beforeID" && progress.Data.State != phase {
				t.Fatal("progress lost")
			}
			if v := x.RestoreStatus(t.Context(), x.g, 3); v.Issue.Code != "pending" || v.Data.Archive != nil || x.a.checks.Load() != 0 {
				t.Fatal("premature status")
			}
			if x.RestoreChooseFile(t.Context(), x.g, 4).Issue.Code != "busy" || x.SetTun(t.Context(), x.g, 5, false).Issue.Code != "busy" ||
				x.ProxyRestore(x.g, 6).Issue.Code != "busy" || x.ApplyRestore(t.Context(), x.g, 7, []string{"routes"}, true).Issue.Code != "busy" {
				t.Fatal("operation interleaved")
			}
			cancelled, stop := context.WithCancel(t.Context())
			stop()
			if x.RestoreCancel(cancelled, x.g, 8).Issue.Code != "canceled" || x.a.cancels.Load() != 0 {
				t.Fatal("local cancellation discarded upload")
			}
			discard := x.RestoreCancel(t.Context(), x.g, 9)
			if discard.Issue.Code == "busy" {
				t.Fatal("discard blocked by transfer")
			}
			recv(t, stopped)
			x.awaitGate(t)
			x.safe(t, discard)
			if _, err := file.Stat(); err == nil {
				t.Fatal("source handle retained")
			}
			if phase == "beforeID" {
				if discard.Issue.Code != "canceled" || discard.Data.Discarded || x.a.cancels.Load() != 0 {
					t.Fatal("canceled without reference")
				}
			} else if discard.Issue.Code != "" || !discard.Data.Discarded || x.a.cancels.Load() != 1 || x.RestoreProgress(x.g, 10).Data.RestoreID != "" {
				t.Fatal("discard failed", discard.Issue.Code)
			}
			if x.a.uploads.Load() != 1 || x.a.applies.Load() != 0 {
				t.Fatal("write replay")
			}
		})
	}
}

func TestRestorePendingStatusAndConfirmation(t *testing.T) {
	x := newArchive(t)
	complete := x.complete()
	start := x.a.inspect
	x.a.inspect = func(ctx context.Context, src io.Reader, size int64, sum [sha256.Size]byte) (business.RestoreInspection, business.Issue) {
		out, _ := start(ctx, src, size, sum)
		out.State, out.Archive = "inspecting", nil
		x.a.setProgress(out.RestoreProgress)
		return out, business.Issue{Code: business.Pending}
	}
	x.a.status = func(ctx context.Context, id string) (business.RestoreInspection, business.Issue) {
		if x.a.checks.Load() == 1 {
			v, _ := x.a.RestoreProgress()
			return business.RestoreInspection{RestoreProgress: v}, business.Issue{Code: business.Pending}
		}
		x.a.setProgress(complete.RestoreProgress)
		return complete, business.Issue{}
	}
	x.upload(t)
	apply := func(p []string, c bool) Issue { return x.ApplyRestore(t.Context(), x.g, 20, p, c).Issue }
	if r := x.RestoreStatus(t.Context(), x.g, 11); r.Issue.Code != "pending" || r.Data.State != "inspecting" || r.Data.Archive != nil {
		t.Fatal("pending inspection")
	}
	if apply([]string{"profiles"}, true).Code != "restore_not_ready" || x.RestoreChooseFile(t.Context(), x.g, 12).Issue.Code != "busy" {
		t.Fatal("pending restore consumed")
	}
	r := x.RestoreStatus(t.Context(), x.g, 13)
	if r.Issue.Code != "" || r.Data.Archive.Platform != "linux" || r.Data.Archive.CreatedAt != complete.Archive.CreatedAt ||
		!slices.Equal(r.Data.Archive.Parts, complete.Archive.Parts) {
		t.Fatal("summary")
	}
	x.safe(t, r)
	r.Data.Archive.Parts[0] = "otp"
	if apply([]string{"otp"}, true).Code != "part_unavailable" || apply([]string{"profiles"}, false).Code != "confirmation_required" {
		t.Fatal("invalid consent")
	}
	for _, parts := range [][]string{nil, {}, {"x"}, {"profiles", "profiles"}} {
		if apply(parts, true).Code != "bad_request" {
			t.Fatal("invalid selection")
		}
	}
	if x.a.applies.Load() != 0 || x.a.checks.Load() != 2 || x.a.uploads.Load() != 1 {
		t.Fatal("side effect before confirmation")
	}
	x.a.status = func(ctx context.Context, id string) (business.RestoreInspection, business.Issue) {
		changed := x.complete()
		changed.Archive.Parts = []string{"profiles"}
		return changed, business.Issue{}
	}
	if apply([]string{"profiles"}, true).Code != "restore_not_ready" || x.a.checks.Load() != 3 ||
		apply([]string{"profiles"}, true).Code != "restore_not_ready" || x.a.applies.Load() != 0 {
		t.Fatal("changed preview accepted")
	}
}

func TestRestoreAsyncErrorsAndDiscardReadback(t *testing.T) {
	for _, code := range []sidecar.Code{business.BadOffset, business.UploadFailed, business.InspectFailed, sidecar.TimedOut} {
		t.Run(string(code), func(t *testing.T) {
			x := newArchive(t)
			x.a.inspect = func(context.Context, io.Reader, int64, [sha256.Size]byte) (business.RestoreInspection, business.Issue) {
				v := x.complete().RestoreProgress
				v.State = "interrupted"
				if code == business.InspectFailed {
					v.State = "failed"
				}
				if code == business.UploadFailed {
					v = business.RestoreProgress{}
				}
				x.a.setProgress(v)
				return business.RestoreInspection{RestoreProgress: v, Readback: business.Issue{Code: code, Detail: "untrusted", Hint: x.path}}, business.Issue{Code: code, Hint: x.path}
			}
			x.upload(t)
			progress := x.RestoreProgress(x.g, 12)
			status := x.RestoreStatus(t.Context(), x.g, 13)
			x.safe(t, progress)
			x.safe(t, status)
			if progress.Issue.Code != string(code) || status.Issue.Code != string(code) || status.Data.Archive != nil || x.a.checks.Load() != 0 {
				t.Fatal("lost asynchronous issue")
			}
			if code == business.UploadFailed {
				return
			}
			x.a.cancel = func(_ context.Context, id string) (business.RestoreCancellation, business.Issue) {
				return business.RestoreCancellation{RestoreID: id, Readback: business.Issue{Code: business.InspectFailed, Detail: business.UploadFailed, Hint: x.path}},
					business.Issue{Code: business.Unconfirmed, Retryable: true}
			}
			c := x.RestoreCancel(t.Context(), x.g, 14)
			x.safe(t, c)
			if c.Issue.Code != "unconfirmed" || c.Issue.Retryable || c.Data.Discarded || c.Data.Readback.Detail != "upload_failed" || x.a.cancels.Load() != 1 {
				t.Fatal("false discard")
			}
		})
	}
}

func TestRestoreReadCannotReviveAfterDiscard(t *testing.T) {
	x := newArchive(t)
	x.upload(t)
	entered, release := make(chan struct{}), make(chan struct{})
	x.a.status = func(context.Context, string) (business.RestoreInspection, business.Issue) {
		close(entered)
		<-release
		return x.complete(), business.Issue{}
	}
	read := make(chan Result[RestoreInspection], 1)
	go func() { read <- x.RestoreStatus(t.Context(), x.g, 11) }()
	recv(t, entered)
	if r := x.RestoreCancel(t.Context(), x.g, 12); r.Issue.Code != "" || !r.Data.Discarded {
		t.Error("cancel")
	}
	close(release)
	if r := recv(t, read); r.Issue.Code != "superseded" || r.Data != nil {
		t.Fatal("late preview")
	}
	if x.ApplyRestore(t.Context(), x.g, 13, []string{"routes"}, true).Issue.Code != "restore_not_ready" || x.a.applies.Load() != 0 {
		t.Fatal("old preview replay")
	}
}

func TestRestoreDiscardDuringInitialReadback(t *testing.T) {
	x := newArchive(t)
	x.source(t)
	entered, release := make(chan struct{}), make(chan struct{})
	x.a.inspect = func(_ context.Context, _ io.Reader, _ int64, _ [sha256.Size]byte) (business.RestoreInspection, business.Issue) {
		v := x.complete()
		progress := v.RestoreProgress
		progress.State = "inspecting"
		x.a.setProgress(progress)
		close(entered)
		<-release // independent readback can outlive the canceled request
		return v, business.Issue{}
	}
	if r := x.RestoreChooseFile(t.Context(), x.g, 2); r.Issue.Code != "" {
		t.Fatal("choice")
	}
	recv(t, entered)
	if r := x.RestoreCancel(t.Context(), x.g, 3); r.Issue.Code != "" || !r.Data.Discarded {
		t.Error("discard blocked by inspection")
	}
	close(release)
	x.awaitGate(t)
	if r := x.RestoreStatus(t.Context(), x.g, 4); r.Issue.Code != "restore_not_ready" || r.Data.Archive != nil ||
		x.a.cancels.Load() != 1 || x.a.checks.Load() != 0 {
		t.Fatal("revived discarded archive")
	}
}

func TestRestoreRechecksDialogAndStream(t *testing.T) {
	x := newArchive(t)
	x.source(t)
	x.desktop.OpenRestore = func() (string, error) {
		x.f.change(func(v *sidecar.Snapshot) { v.Stale = true })
		return x.path, nil
	}
	if r := x.RestoreChooseFile(t.Context(), x.g, 1); r.Issue.Code != "stale_generation" || r.Data != nil {
		t.Fatal("late dialog")
	}
	x.f.change(func(v *sidecar.Snapshot) { v.Stale = false })
	x.mu.Lock()
	b := x.business
	x.mu.Unlock()
	f, err := os.Open(x.path)
	if err != nil {
		t.Fatal("fixture")
	}
	_, p := x.inspectFile(t.Context(), b, &restoreUpload{size: 1}, f)
	if p.Code != "archive_invalid" {
		t.Fatal("growth after selection")
	}
	f.Close()
	if _, p = x.inspectFile(t.Context(), b, &restoreUpload{size: 1}, f); p.Code != "upload_failed" || x.a.uploads.Load() != 0 {
		t.Fatal("source read failure")
	}
}

func TestRestoreExitDrainsBeforeProxyAndShutdown(t *testing.T) {
	x := newArchive(t)
	x.take(t)
	x.source(t)
	var drained atomic.Bool
	entered := make(chan struct{})
	x.a.inspect = func(ctx context.Context, src io.Reader, size int64, sum [sha256.Size]byte) (business.RestoreInspection, business.Issue) {
		x.a.setProgress(x.complete().RestoreProgress)
		close(entered)
		<-ctx.Done()
		drained.Store(true)
		return business.RestoreInspection{}, business.Issue{Code: sidecar.Canceled}
	}
	x.p.onRestore = func() {
		if !drained.Load() || x.b.closed.Load() != 0 || x.b.allow() {
			t.Error("proxy order")
		}
	}
	x.f.shutdown = func(context.Context) error {
		if !drained.Load() || x.p.restores != 1 || x.b.closed.Load() != 1 {
			t.Error("shutdown order")
		}
		x.f.change(func(v *sidecar.Snapshot) { v.ProcessAlive = false; v.Phase = sidecar.Stopped; v.Generation++ })
		return nil
	}
	if x.RestoreChooseFile(t.Context(), x.g, 3).Issue.Code != "" {
		t.Fatal("selection")
	}
	recv(t, entered)
	if x.Exit().Code != "" || x.a.cancels.Load() != 0 || x.quits.Load() != 1 {
		t.Fatal("exit crossed into remote deletion")
	}
}

func TestRestoreArchiveWriteGuards(t *testing.T) {
	for _, mode := range []string{"old", "stale", "future", "expired", "permission", "revoked"} {
		t.Run(mode, func(t *testing.T) {
			x := newArchive(t)
			g := x.g
			want := "stale_generation"
			switch mode {
			case "old":
				g = "1.0"
			case "stale":
				x.f.change(func(v *sidecar.Snapshot) { v.Stale = true })
			case "future":
				x.f.change(func(v *sidecar.Snapshot) { v.UpdatedAt = time.Now().Add(time.Minute) })
			case "expired":
				x.f.change(func(v *sidecar.Snapshot) { v.UpdatedAt = time.Now().Add(-time.Minute) })
			case "permission":
				x.f.deny = true
			case "revoked":
				x.mu.Lock()
				x.business.problem = archiveIssue(sidecar.Forbidden)
				x.mu.Unlock()
				want = "forbidden"
			}
			ctx := t.Context()
			for _, p := range []Issue{x.CreateBackup(ctx, g, 1, []string{"profiles"}).Issue, x.RestoreChooseFile(ctx, g, 2).Issue,
				x.RestoreCancel(ctx, g, 3).Issue, x.ApplyRestore(ctx, g, 4, []string{"profiles"}, true).Issue} {
				if p.Code != want || p.Hint == "" {
					t.Fatal("write accepted", p.Code)
				}
			}
			if x.a.backups.Load()+x.a.cancels.Load()+x.a.applies.Load()+x.a.uploads.Load() != 0 {
				t.Fatal("write reached session")
			}
			x.f.deny = false
		})
	}
}
