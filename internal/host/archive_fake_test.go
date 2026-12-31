package host

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/13266750/juejuncn_vpn/internal/business"
	"github.com/13266750/juejuncn_vpn/internal/sidecar"
)

func (f *fakeSupervisor) RefreshLease(ctx context.Context, generation uint64) error {
	if generation != f.Snapshot().Generation {
		return sidecar.Problem{Code: sidecar.StaleGeneration}
	}
	return f.Refresh(ctx)
}

type archiveStub struct {
	businessSession
	mu                                         sync.Mutex
	progress                                   business.RestoreProgress
	backups, uploads, checks, applies, cancels atomic.Int32
	backup                                     func(context.Context, io.Writer, []string) (business.BackupResult, business.Issue)
	inspect                                    func(context.Context, io.Reader, int64, [sha256.Size]byte) (business.RestoreInspection, business.Issue)
	status                                     func(context.Context, string) (business.RestoreInspection, business.Issue)
	apply                                      func(context.Context, string, []string, bool) (business.RestoreChange, business.Issue)
	cancel                                     func(context.Context, string) (business.RestoreCancellation, business.Issue)
}

func (a *archiveStub) setProgress(v business.RestoreProgress) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.progress = v
}
func (a *archiveStub) RestoreProgress() (business.RestoreProgress, business.Issue) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.progress, business.Issue{}
}
func (a *archiveStub) CreateBackup(ctx context.Context, dst io.Writer, parts []string) (business.BackupResult, business.Issue) {
	a.backups.Add(1)
	return a.backup(ctx, dst, parts)
}
func (a *archiveStub) InspectRestore(ctx context.Context, src io.Reader, size int64, sum [sha256.Size]byte) (business.RestoreInspection, business.Issue) {
	a.uploads.Add(1)
	return a.inspect(ctx, src, size, sum)
}
func (a *archiveStub) RestoreStatus(ctx context.Context, id string) (business.RestoreInspection, business.Issue) {
	a.checks.Add(1)
	return a.status(ctx, id)
}
func (a *archiveStub) ApplyRestore(ctx context.Context, id string, parts []string, confirmed bool) (business.RestoreChange, business.Issue) {
	a.applies.Add(1)
	return a.apply(ctx, id, parts, confirmed)
}
func (a *archiveStub) CancelRestore(ctx context.Context, id string) (business.RestoreCancellation, business.Issue) {
	a.cancels.Add(1)
	return a.cancel(ctx, id)
}

type archiveDesktop struct {
	*m3Desktop
	a         *archiveStub
	dir, path string
	marker    []byte
}

func newArchive(t *testing.T) *archiveDesktop {
	t.Helper()
	x := &archiveDesktop{m3Desktop: newM3(t, nil), a: &archiveStub{}, marker: make([]byte, 19)}
	x.b.testSession.businessSession = x.a
	rand.Read(x.marker)
	// The system temp root can grant other accounts write access. Use a
	// separate protected user directory as the mock dialog destination.
	dirs := private(t)
	if dirs.Ensure() != nil {
		t.Fatal("private fixture")
	}
	dir, err := filepath.EvalSymlinks(dirs.UI)
	if err != nil {
		t.Fatal("temp dir")
	}
	x.dir = dir
	x.path = filepath.Join(dir, "模拟.thrbackup")
	x.desktop.SaveBackup = func() (string, error) { return x.path, nil }
	x.desktop.OpenRestore = x.desktop.SaveBackup
	x.a.backup = func(ctx context.Context, dst io.Writer, parts []string) (business.BackupResult, business.Issue) {
		n, err := dst.Write(x.marker)
		if err != nil {
			return business.BackupResult{}, business.Issue{Code: business.BackupWriteFailed}
		}
		return business.BackupResult{Verified: true, SizeBytes: int64(n), Parts: parts}, business.Issue{}
	}
	x.a.inspect = func(ctx context.Context, src io.Reader, size int64, sum [sha256.Size]byte) (business.RestoreInspection, business.Issue) {
		file, ok := src.(*os.File)
		if !ok || size != int64(len(x.marker)) || sum != sha256.Sum256(x.marker) {
			t.Error("unverified source stream")
		}
		if ok {
			pos, err := file.Seek(0, io.SeekCurrent)
			if pos != 0 || err != nil {
				t.Error("not rewound")
			}
		}
		data, err := io.ReadAll(src)
		if err != nil || sha256.Sum256(data) != sum {
			t.Error("wrong source bytes")
		}
		v := x.complete()
		x.a.setProgress(v.RestoreProgress)
		return v, business.Issue{}
	}
	x.a.status = func(_ context.Context, id string) (business.RestoreInspection, business.Issue) {
		if id != x.complete().RestoreID {
			t.Error("wrong status reference")
		}
		return x.complete(), business.Issue{}
	}
	x.a.apply = func(_ context.Context, id string, parts []string, confirmed bool) (business.RestoreChange, business.Issue) {
		if !confirmed || id != x.complete().RestoreID || !x.b.allow() {
			t.Error("unconfirmed application")
		}
		return business.RestoreChange{RestoreID: id, State: "applied", Dispatched: true, Restored: parts, SkippedRules: 3,
			Restarting: true, NeedsVerification: true, Readback: business.Issue{Code: sidecar.Restarting, Hint: "untrusted"}}, business.Issue{}
	}
	x.a.cancel = func(_ context.Context, id string) (business.RestoreCancellation, business.Issue) {
		if id != x.complete().RestoreID {
			t.Error("wrong cancellation reference")
		}
		x.a.setProgress(business.RestoreProgress{})
		return business.RestoreCancellation{RestoreID: id, Discarded: true}, business.Issue{}
	}
	return x
}

func (x *archiveDesktop) complete() business.RestoreInspection {
	size := int64(len(x.marker))
	return business.RestoreInspection{RestoreProgress: business.RestoreProgress{RestoreID: "local7", State: "complete", SizeBytes: size, ReceivedBytes: size},
		Archive: &business.RestoreArchive{Platform: "linux", CreatedAt: "2026-12-31 12:34:56", Parts: []string{"profiles", "routes", "icons"}}}
}
func (x *archiveDesktop) source(t *testing.T) {
	t.Helper()
	if os.WriteFile(x.path, x.marker, 0600) != nil {
		t.Fatal("fixture write")
	}
}
func (x *archiveDesktop) upload(t *testing.T) {
	t.Helper()
	x.source(t)
	r := x.RestoreChooseFile(t.Context(), x.g, 10)
	if r.Issue.Code != "" || r.Data == nil || r.Data.State != "hashing" || r.Data.SizeBytes != int64(len(x.marker)) {
		t.Fatal("selection", r.Issue.Code)
	}
	x.awaitGate(t)
}
func (x *archiveDesktop) preview(t *testing.T) {
	t.Helper()
	x.upload(t)
	r := x.RestoreStatus(t.Context(), x.g, 11)
	if r.Issue.Code != "" || r.Data == nil || r.Data.Archive == nil || r.Data.State != "complete" {
		t.Fatal("inspection", r.Issue.Code)
	}
	x.safe(t, r)
}
func (x *archiveDesktop) safe(t *testing.T, result any) {
	t.Helper()
	assertSafe(t, result)
	raw, err := json.Marshal(result)
	if err != nil {
		t.Fatal("bad result")
	}
	sum := sha256.Sum256(x.marker)
	dir, _ := json.Marshal(x.dir)
	for _, s := range []string{string(dir[1 : len(dir)-1]), filepath.Base(x.path), hex.EncodeToString(sum[:]), base64.StdEncoding.EncodeToString(x.marker),
		"remoteId", "sha256", "digest", "filePath", "untrusted"} {
		if strings.Contains(string(raw), s) {
			t.Fatal("archive output leak")
		}
	}
}
