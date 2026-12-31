package host

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/business"
	"github.com/13266750/juejuncn_vpn/internal/local"
	"github.com/13266750/juejuncn_vpn/internal/sidecar"
)

func TestBackupPartsAndDialogBoundary(t *testing.T) {
	x := newArchive(t)
	catalog := x.BackupParts(x.g, 8)
	if catalog.Issue.Code != "" || catalog.Generation != x.g || catalog.RequestID != 8 || len(*catalog.Data) != 6 {
		t.Fatal("catalog")
	}
	for i, id := range []string{"profiles", "routes", "settings", "otp", "ip_lists", "icons"} {
		part := (*catalog.Data)[i]
		if id != part.ID || part.Sensitive != (i != 5) || part.Name == "" || part.Description == "" {
			t.Fatal("sensitivity")
		}
	}
	(*catalog.Data)[0].ID = ""
	if (*x.BackupParts(x.g, 9).Data)[0].ID == "" || x.BackupParts("old", 10).Issue.Code != "stale_generation" {
		t.Fatal("catalog alias or generation")
	}
	picked := 0
	x.desktop.SaveBackup = func() (string, error) { picked++; return "", nil }
	for _, parts := range [][]string{nil, {}, {"routes", "routes"}, {"other"}} {
		if r := x.CreateBackup(t.Context(), x.g, 11, parts); r.Issue.Code != "bad_request" {
			t.Fatal("invalid selection")
		}
	}
	if picked != 0 {
		t.Fatal("picker before validation")
	}
	if r := x.CreateBackup(t.Context(), x.g, 12, []string{"routes"}); r.Issue.Code != "canceled" || r.Data.Saved {
		t.Fatal("cancel")
	}
	x.desktop.SaveBackup = func() (string, error) { return x.path, errors.New(x.path) }
	r := x.CreateBackup(t.Context(), x.g, 13, []string{"routes"})
	x.safe(t, r)
	if r.Issue.Code != "picker_failed" || picked != 1 || x.a.backups.Load() != 0 {
		t.Fatal("dialog failure")
	}
}

func TestBackupPrivateCommitAndRemoteCleanup(t *testing.T) {
	x := newArchive(t)
	backup := x.a.backup
	x.a.backup = func(ctx context.Context, w io.Writer, parts []string) (business.BackupResult, business.Issue) {
		entries, err := os.ReadDir(x.dir)
		if err != nil || len(entries) != 1 || !strings.HasPrefix(entries[0].Name(), ".throne-") || !strings.HasSuffix(entries[0].Name(), ".tmp") ||
			local.CheckPrivate(filepath.Join(x.dir, entries[0].Name()), false) != nil {
			t.Fatal("temporary output not private or misplaced")
		}
		if _, err := os.Lstat(x.path); !os.IsNotExist(err) {
			t.Fatal("premature publish")
		}
		if !slices.Equal(parts, []string{"profiles", "icons"}) || !x.b.allow() {
			t.Fatal("lost user selection")
		}
		v, p := backup(ctx, w, parts[:1])
		v.Cleanup = business.Issue{Code: business.BackupCleanupUnconfirmed, Detail: sidecar.TimedOut, Hint: "untrusted"}
		return v, p
	}
	r := x.CreateBackup(t.Context(), x.g, 19, []string{"profiles", "icons"})
	if r.Issue.Code != "" || !r.Data.Saved || !r.Data.Verified || r.Data.SizeBytes != int64(len(x.marker)) || !slices.Equal(r.Data.Parts, []string{"profiles"}) ||
		r.Data.Cleanup.Code != "backup_cleanup_unconfirmed" || r.Data.Cleanup.Detail != "timeout" || r.Data.FileCleanup.Code != "" {
		t.Fatal("save", r.Issue.Code)
	}
	x.safe(t, r)
	data, err := os.ReadFile(x.path)
	entries, _ := os.ReadDir(x.dir)
	if err != nil || len(entries) != 1 || !bytes.Equal(data, x.marker) || local.CheckPrivate(x.path, false) != nil {
		t.Fatal("final output")
	}
	if x.CreateBackup(t.Context(), x.g, 20, []string{"profiles"}).Issue.Code != "backup_write_failed" || x.a.backups.Load() != 1 {
		t.Fatal("existing target overwritten")
	}
}

func TestBackupNeverPublishesPartialOutput(t *testing.T) {
	for mode, want := range map[string]string{"sdk": "backup_failed", "unverified": "backup_failed", "size": "backup_write_failed",
		"short": "backup_write_failed", "cancel": "canceled", "stale": "stale_generation", "expired": "stale_generation",
		"scope": "backup_failed", "occupied": "backup_write_failed", "cleanup": "backup_failed"} {
		t.Run(mode, func(t *testing.T) {
			x := newArchive(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			backup := x.a.backup
			x.a.backup = func(call context.Context, w io.Writer, parts []string) (business.BackupResult, business.Issue) {
				if mode == "short" {
					w.(io.Closer).Close()
				}
				v, p := backup(call, w, parts)
				switch mode {
				case "sdk":
					p = business.Issue{Code: business.BackupFailed, Hint: x.path, Retryable: true}
				case "unverified":
					v.Verified = false
				case "size":
					v.SizeBytes++
				case "cancel":
					cancel()
				case "stale":
					x.f.change(func(v *sidecar.Snapshot) { v.Generation++ })
				case "expired":
					x.f.change(func(v *sidecar.Snapshot) { v.Stale = true })
				case "scope":
					v.Parts = []string{"untrusted"}
				case "occupied":
					if os.WriteFile(x.path, nil, 0600) != nil {
						t.Fatal("target setup")
					}
				case "cleanup":
					w.(io.Closer).Close()
					entries, _ := os.ReadDir(x.dir)
					name := filepath.Join(x.dir, entries[0].Name())
					if os.Rename(name, filepath.Join(x.dir, "moved")) != nil || os.WriteFile(name, nil, 0600) != nil {
						t.Fatal("replacement setup")
					}
					p = business.Issue{Code: business.BackupFailed}
				}
				return v, p
			}
			r := x.CreateBackup(ctx, x.g, 2, []string{"profiles"})
			x.safe(t, r)
			if r.Issue.Code != want || r.Issue.Retryable || r.Data != nil && r.Data.Saved || x.a.backups.Load() != 1 {
				t.Fatal("unexpected result", r.Issue.Code)
			}
			entries, err := os.ReadDir(x.dir)
			if err != nil {
				t.Fatal("read dir")
			}
			switch mode {
			case "occupied":
				info, err := os.Stat(x.path)
				if err != nil || info.Size() != 0 || len(entries) != 1 {
					t.Fatal("late target replaced")
				}
			case "cleanup":
				if len(entries) != 2 || r.Data.FileCleanup.Code != "backup_cleanup_unconfirmed" || x.GetSnapshot().BackupWarning == nil {
					t.Fatal("cleanup evidence missing")
				}
			default:
				if len(entries) != 0 || r.Data != nil && r.Data.FileCleanup.Code != "" {
					t.Fatal("temporary output left behind")
				}
			}
		})
	}
}

func TestBackupUnsafeDestinations(t *testing.T) {
	x := newArchive(t)
	for _, path := range []string{"relative.thrbackup", filepath.Join(x.dir, "bad.ext"), filepath.Join(x.dir, "missing", "test.thrbackup"),
		filepath.Join(x.dir, "cache", "test.thrbackup"), filepath.Join(x.dir, "logs", "test.thrbackup"), filepath.Join(x.d.State, "test.thrbackup")} {
		x.desktop.SaveBackup = func() (string, error) { return path, nil }
		if r := x.CreateBackup(t.Context(), x.g, 1, []string{"routes"}); r.Issue.Code != "backup_write_failed" {
			t.Fatal("unsafe target")
		}
	}
	if os.WriteFile(filepath.Join(x.dir, "go.mod"), nil, 0600) != nil || x.archiveLocation(x.path) || x.a.backups.Load() != 0 {
		t.Fatal("project destination")
	}
}

func TestBackupLeaseHeartbeatAndShutdown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		x := newArchive(t)
		probes := 0
		x.f.refresh = func(ctx context.Context) error {
			if _, bounded := ctx.Deadline(); !bounded {
				t.Error("unbounded probe")
			}
			probes++
			x.f.change(func(v *sidecar.Snapshot) { v.UpdatedAt = time.Now() })
			return nil
		}
		x.a.backup = func(ctx context.Context, w io.Writer, parts []string) (business.BackupResult, business.Issue) {
			if _, err := w.Write(x.marker); err != nil {
				t.Error("write")
			}
			return business.BackupResult{}, cancelled(ctx)
		}
		done := make(chan Result[BackupResult], 1)
		go func() { done <- x.CreateBackup(t.Context(), x.g, 1, []string{"routes"}) }()
		synctest.Wait()
		time.Sleep(46 * time.Second)
		synctest.Wait()
		if probes != 3 || !x.b.allow() || x.Refresh(x.g).Code != "busy" || x.SetTun(t.Context(), x.g, 2, true).Issue.Code != "busy" {
			t.Error("transfer lost heartbeat or isolation", probes)
		}
		if p := x.Exit(); p.Code != "" {
			t.Error("exit", p.Code)
		}
		if r := <-done; r.Issue.Code != "stale_generation" || r.Data != nil {
			t.Fatal("late save")
		}
		entries, _ := os.ReadDir(x.dir)
		if len(entries) != 0 || x.b.closed.Load() != 1 || x.a.backups.Load() != 1 {
			t.Fatal("failed to drain backup")
		}
	})
}
