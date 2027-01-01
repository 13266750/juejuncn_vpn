package host

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/corestore"
	"github.com/13266750/juejuncn_vpn/internal/platform/sysproxy"
)

func TestCoreDownloadProgressAndThrottle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		x := coreFixture(t)
		g := x.open(t)
		steps := make(chan corestore.Progress)
		x.store.install = func(_ context.Context, tag string, report func(corestore.Progress)) (corestore.InstalledCore, corestore.Issue) {
			if tag != "v1.5.0" {
				t.Error("tag changed")
			}
			for p := range steps {
				report(p)
			}
			return x.store.items[0], corestore.Issue{}
		}
		if v := x.CoreCancel(g, 1); v.Data.Active || v.Data.Phase != "idle" || v.Issue.Code != "" {
			t.Fatal("idle cancel")
		}
		for _, bad := range []string{"", "..", "a..b", "1.5.0.", "a/b", "a\\b", "v 1", "v1\n", strings.Repeat("a", 65)} {
			if x.CoreDownload(g, 2, bad).Issue.Code != "invalid_tag" {
				t.Fatal("invalid tag admitted")
			}
		}
		if v := x.CoreDownload(g, 3, "v1.5.0"); v.Issue.Code != "" || !v.Data.Active || v.Data.Phase != "preparing" {
			t.Fatal("install did not return an immediate receipt")
		}
		synctest.Wait()
		if r := x.CoreDownload(g, 4, "v1.4.1"); r.Issue.Code != "busy" || r.Data.Tag != "v1.5.0" ||
			x.CoreSetActive(g, 5, "1.4.1").Issue.Code != "busy" {
			t.Fatal("overlapping write")
		}
		check := func(phase corestore.Phase, n int64, want string, done int64) {
			t.Helper()
			steps <- corestore.Progress{Phase: phase, Version: "1.5.0", DoneBytes: n, TotalBytes: 500}
			synctest.Wait()
			r := x.CoreProgress(g, 6)
			if r.Issue.Code != "" || !r.Data.Active || r.Data.Phase != want || r.Data.DoneBytes != done ||
				r.Data.TotalBytes != 500 || r.Data.Version != "1.5.0" || r.Data.Issue.Code != "" {
				t.Fatal("progress mismatch", want)
			}
			r.Data.Phase = "mutated"
		}
		check(corestore.Downloading, 10, "downloading", 10)
		time.Sleep(249 * time.Millisecond)
		check(corestore.Downloading, 20, "downloading", 10)
		time.Sleep(time.Millisecond)
		check(corestore.Downloading, 25, "downloading", 25)
		check("untrusted", 30, "downloading", 25)
		check(corestore.Verifying, 500, "verifying", 500)
		check(corestore.Extracting, 500, "extracting", 500)
		check(corestore.Installing, 500, "installing", 500)
		check(corestore.Done, 500, "installing", 500)
		close(steps)
		synctest.Wait()
		final := x.CoreProgress(g, 7)
		if final.Data.Active || final.Data.Phase != "done" || final.Data.Issue.Code != "" || final.Data.DoneBytes != 500 ||
			*final.Data != *x.CoreCancel(g, 8).Data || x.store.active != "" || len(x.store.selected) != 0 {
			t.Fatal("completion lost or implicitly activated")
		}
		assertCoreFields(t, *final.Data, "active", "tag", "version", "phase", "doneBytes", "totalBytes", "issue")
	})
}

func TestCoreDownloadCancelAcrossGenerations(t *testing.T) {
	x := coreFixture(t)
	g := x.open(t)
	entered, canceled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	stage := filepath.Join(t.TempDir(), "stage")
	x.store.install = func(ctx context.Context, _ string, report func(corestore.Progress)) (corestore.InstalledCore, corestore.Issue) {
		if os.Mkdir(stage, 0700) != nil {
			t.Error("test stage setup")
		}
		report(corestore.Progress{Phase: corestore.Downloading, Version: "1.4.1", DoneBytes: 11, TotalBytes: 500})
		close(entered)
		<-ctx.Done()
		close(canceled)
		<-release
		if os.Remove(stage) != nil {
			t.Error("test stage cleanup")
		}
		return corestore.InstalledCore{}, corestore.Issue{Code: corestore.Canceled, Hint: "untrusted"}
	}
	if x.CoreDownload(g, 1, "v1.4.1").Issue.Code != "" {
		t.Fatal("start download")
	}
	recv(t, entered)
	if x.Start(g).Code != "" {
		t.Fatal("download blocked start")
	}
	live := settled(t, x.Service)
	if r := x.CoreProgress(live.Generation, 2); r.Data.DoneBytes != 11 || !r.Data.Active || x.Stop(live.Generation).Code != "" {
		t.Fatal("download blocked or lost on stop")
	}
	next := x.GetSnapshot().Generation
	if next == g || x.CoreCancel(g, 3).Issue != outdated || x.CoreProgress(g, 4).Data != nil ||
		!x.CoreProgress(next, 5).Data.Active || x.CoreList(next, 6).Data == nil {
		t.Fatal("job bound to retired generation")
	}
	select {
	case <-canceled:
		t.Fatal("stale cancel or stop canceled job")
	default:
	}
	if r := x.CoreCancel(next, 7); r.Issue.Code != "" || !r.Data.Active {
		t.Fatal("cancel waited for cleanup")
	}
	recv(t, canceled)
	if !x.CoreCancel(next, 8).Data.Active || x.CoreDownload(next, 9, "v1.5.0").Issue.Code != "busy" {
		t.Fatal("new job before cleanup")
	}
	close(release)
	eventually(t, func() bool { return !x.CoreProgress(next, 10).Data.Active })
	final := x.CoreProgress(next, 11)
	if final.Issue.Code != "" || final.Data.Issue != coreIssue(corestore.Canceled) || final.Data.Phase != "canceled" {
		t.Fatal("cancellation result")
	}
	if _, err := os.Stat(stage); !os.IsNotExist(err) {
		t.Fatal("cleanup still pending")
	}
}

func TestCoreDownloadFinalResultWins(t *testing.T) {
	x := coreFixture(t)
	g := x.open(t)
	for _, code := range []corestore.Code{corestore.TimedOut, corestore.CleanupFailed, ""} {
		entered := make(chan struct{})
		x.store.install = func(ctx context.Context, _ string, report func(corestore.Progress)) (corestore.InstalledCore, corestore.Issue) {
			for _, n := range []int64{10, 20} {
				report(corestore.Progress{Phase: corestore.Downloading, Version: "1.5.0", DoneBytes: n, TotalBytes: 500})
			}
			close(entered)
			<-ctx.Done()
			return x.store.items[0], corestore.Issue{Code: code, Hint: "untrusted"}
		}
		if r := x.CoreDownload(g, 1, "1.5.0"); !r.Data.Active || r.Data.Issue.Code != "" || r.Data.DoneBytes != 0 {
			t.Fatal("stale progress")
		}
		recv(t, entered)
		x.CoreCancel(g, 2)
		eventually(t, func() bool { return !x.CoreProgress(g, 3).Data.Active })
		p := x.CoreProgress(g, 4).Data
		if p.Issue != coreIssue(code) || code != "" && (p.Phase != "failed" || p.DoneBytes != 20) ||
			code == "" && (p.Phase != "done" || p.DoneBytes != 500) {
			t.Fatal("cancel masked a committed result or final error")
		}
	}
}

func TestCoreExitJoinsDownloadAfterProxyRecovery(t *testing.T) {
	x := coreFixture(t)
	x.proxy.state = sysproxy.State{Pending: true}
	x.proxy.restoreIssue = restoreFailure()
	g := x.open(t)
	entered, canceled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	x.store.install = func(ctx context.Context, _ string, _ func(corestore.Progress)) (corestore.InstalledCore, corestore.Issue) {
		close(entered)
		<-ctx.Done()
		close(canceled)
		<-release
		return corestore.InstalledCore{}, corestore.Issue{Code: corestore.Canceled}
	}
	x.CoreDownload(g, 1, "1.5.0")
	recv(t, entered)
	if p := x.Exit(); p.Code != "restore_failed" || !x.CoreProgress(g, 2).Data.Active {
		t.Fatal("failed recovery must retain ownership")
	}
	select {
	case <-canceled:
		t.Fatal("premature cancellation")
	default:
	}
	x.proxy.restoreIssue = sysproxy.Issue{}
	done := make(chan Issue, 1)
	go func() { done <- x.Exit() }()
	recv(t, canceled)
	assertLocked(t, x.dirs)
	if x.GetSnapshot().Pending != "exit" || x.CoreDownload(g, 3, "1.4.1").Issue.Code == "" {
		t.Fatal("exit released admission too early")
	}
	close(release)
	if recv(t, done).Code != "" || x.cores.progress.Phase != "canceled" || !x.closed {
		t.Fatal("exit missed cleanup")
	}
}

func TestCoreExitRetainsLockOnTimeoutOrCleanupFailure(t *testing.T) {
	for _, timeout := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			x := coreFixture(t)
			g := x.open(t)
			resume := make(chan struct{})
			x.store.install = func(ctx context.Context, _ string, _ func(corestore.Progress)) (corestore.InstalledCore, corestore.Issue) {
				<-ctx.Done()
				if timeout {
					<-resume
					return corestore.InstalledCore{}, corestore.Issue{Code: corestore.Canceled}
				}
				return corestore.InstalledCore{}, corestore.Issue{Code: corestore.CleanupFailed}
			}
			x.CoreDownload(g, 1, "1.5.0")
			synctest.Wait()
			want := "cleanup_failed"
			if timeout {
				want = "shutdown_timeout"
			}
			if p := x.Exit(); p.Code != want || x.closed || x.GetSnapshot().Notice != p {
				t.Fatal("exit hid unfinished or failed cleanup")
			}
			assertLocked(t, x.dirs)
			close(resume)
			synctest.Wait()
			if x.CoreProgress(g, 2).Data.Active || x.Exit().Code != "" || !x.closed {
				t.Fatal("cannot exit after reviewing cleanup")
			}
		})
	}
}
