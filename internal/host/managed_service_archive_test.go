package host

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/backup"
	"github.com/13266750/juejuncn_vpn/internal/catalog"
	"github.com/13266750/juejuncn_vpn/internal/local"
)

func archiveHarness(t *testing.T) (*managedHarness, *ManagedService, string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal("physical path")
	}
	dir := filepath.Join(root, "chosen")
	if local.EnsurePrivateDir(dir) != nil {
		t.Fatal("private path")
	}
	h := newManagedHarness(t)
	path := filepath.Join(dir, "sample.jvbackup")
	h.opts.ChooseArchive = func(ctx context.Context, action string) (string, error) {
		if action == "diagnostics" {
			return filepath.Join(dir, "summary.json"), nil
		}
		return path, nil
	}
	return h, boundService(h.ManagedCoordinator), path
}

func TestArchiveServiceRoundTrip(t *testing.T) {
	h, s, path := archiveHarness(t)
	ctx := t.Context()
	profile := h.save(managedInput("fixture"))
	r := requestFor(s)
	if !bindingData(t, s.ExportArchive(ctx, r, backup.Redacted)) {
		t.Fatal("export")
	}
	data, err := os.ReadFile(path)
	if err != nil || local.CheckPrivate(path, false) != nil || bytes.Contains(data, []byte(syntheticMarker)) ||
		bytes.Contains(data, []byte(".example")) || bytes.Contains(data, []byte("https://")) {
		t.Fatal("unsafe archive")
	}
	bindingError(t, s.ExportArchive(ctx, r, backup.Redacted), "backup_path")
	if !bindingData(t, s.ExportDiagnostics(ctx, r)) {
		t.Fatal("diagnostics")
	}
	summary, err := os.ReadFile(filepath.Join(filepath.Dir(path), "summary.json"))
	if err != nil || bytes.Contains(summary, []byte(r.Generation)) || bytes.Contains(summary, []byte(profile.ID)) ||
		bytes.Contains(summary, []byte(syntheticMarker)) || !bytes.Contains(summary, []byte("Revision")) {
		t.Fatal("diagnostics redaction")
	}
	h.save()
	r = requestFor(s)
	first := bindingData(t, s.PreviewRestore(ctx, r))
	if first.Before.Profiles != 2 || first.After.Profiles != 1 || first.After.MissingNodes != 1 || first.After.MissingSources != 1 ||
		first.Mode != backup.Redacted || first.ExpiresAt != h.now.Add(time.Minute) || h.current() != r.cursor() {
		t.Fatal("preview diff")
	}
	bindingError(t, s.CommitImport(ctx, r, first.ID), "preview_expired")
	second := bindingData(t, s.PreviewRestore(ctx, r))
	bindingError(t, s.RestoreArchive(ctx, r, first.ID), "preview_expired")
	if !bindingData(t, s.RestoreArchive(ctx, r, second.ID)) {
		t.Fatal("restore")
	}
	after := requestFor(s)
	if after.Generation == r.Generation || after.ExpectedRevision != r.ExpectedRevision+1 || !bindingData(t, s.BackupPreview(after)).Restored {
		t.Fatal("readback")
	}
	bindingError(t, s.RestoreArchive(ctx, r, second.ID), "stale_generation")
	bindingError(t, s.RestoreArchive(ctx, after, second.ID), "preview_expired")
	got, err := h.store.Load()
	prev, prevErr := h.store.Revision(r.ExpectedRevision)
	if err != nil || prevErr != nil || len(got.Profiles) != 1 || got.Profiles[0].ID != profile.ID ||
		!got.Profiles[0].Nodes[0].Missing || prev.Profiles[0].Nodes[0].Auth != syntheticMarker || !h.core.Idle() {
		t.Fatal("restore lost protected predecessor")
	}
	_, p := h.PreviewApply(ctx, h.current(), catalog.Auto)
	assertManaged(t, p, "credentials_missing")
	_, p = h.PreviewUpdate(ctx, h.current(), profile.ID)
	assertManaged(t, p, "credentials_missing")
}

func TestArchiveProtectedDiskRoundTrip(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows current-user protection")
	}
	h, s, path := archiveHarness(t)
	store, err := catalog.Open(filepath.Join(filepath.Dir(h.base), "protected"))
	if err != nil {
		t.Fatal("open protected catalog")
	}
	h.ManagedCoordinator.store = store
	h.save(managedInput("local"))
	r := requestFor(s)
	bindingData(t, s.ExportArchive(t.Context(), r, backup.Local))
	b, err := os.ReadFile(path)
	if err != nil || bytes.Contains(b, []byte(syntheticMarker)) || bytes.Contains(b, []byte("local.example")) {
		t.Fatal("protected data exposed")
	}
	h.save()
	r = requestFor(s)
	p := bindingData(t, s.PreviewRestore(t.Context(), r))
	if p.After.MissingNodes != 0 || p.Mode != backup.Local {
		t.Fatal("unexpected omissions")
	}
	bindingData(t, s.RestoreArchive(t.Context(), r, p.ID))
	a, err := store.Load()
	old, e := store.Revision(r.ExpectedRevision)
	if err != nil || e != nil || len(old.Profiles) != 2 || len(a.Profiles) != 1 || a.Profiles[0].Nodes[0].Auth != syntheticMarker || a.Sources[0].Locator == "" {
		t.Fatal("protected readback")
	}
}

func TestArchiveRejectPathsAndBadData(t *testing.T) {
	h, s, path := archiveHarness(t)
	ctx, r := t.Context(), requestFor(s)
	choose := h.opts.ChooseArchive
	dir := filepath.Dir(path)
	for _, bad := range []string{"relative.jvbackup", dir + string(os.PathSeparator) + ".." + string(os.PathSeparator) + "escape.jvbackup",
		filepath.Join(dir, "old.thrbackup"), filepath.Join(h.runtime, "unsafe.jvbackup"), filepath.Join(h.tunDir, "state.jvbackup"), filepath.Join(dir, "cores", "unsafe.jvbackup")} {
		h.opts.ChooseArchive = func(context.Context, string) (string, error) { return bad, nil }
		bindingError(t, s.ExportArchive(ctx, r, backup.Redacted), "backup_path")
		bindingError(t, s.PreviewRestore(ctx, r), "backup_path")
	}
	h.opts.ChooseArchive = func(context.Context, string) (string, error) { return "", errors.New(syntheticMarker) }
	bindingError(t, s.ExportArchive(ctx, r, backup.Redacted), "storage_unavailable")
	h.opts.ChooseArchive = func(context.Context, string) (string, error) { return "", nil }
	bindingError(t, s.PreviewRestore(ctx, r), "canceled")
	h.opts.ChooseArchive = choose
	bindingError(t, s.ExportArchive(ctx, r, syntheticMarker), "backup_invalid")
	if os.WriteFile(path, []byte(syntheticMarker), 0600) != nil {
		t.Fatal("test data")
	}
	bindingError(t, s.PreviewRestore(ctx, r), "backup_invalid")
	if h.current() != r.cursor() {
		t.Fatal("changed after invalid input")
	}
}

func TestArchiveRestoreGuards(t *testing.T) {
	h, s, path := archiveHarness(t)
	ctx, r := t.Context(), requestFor(s)
	bindingData(t, s.ExportArchive(ctx, r, backup.Redacted))
	preview := func() string { return bindingData(t, s.PreviewRestore(ctx, r)).ID }
	id := preview()
	h.now = h.now.Add(time.Minute)
	bindingError(t, s.RestoreArchive(ctx, r, id), "preview_expired")
	id = preview()
	bindingData(t, s.CancelPreview(r, id))
	bindingError(t, s.RestoreArchive(ctx, r, id), "preview_expired")
	id = preview()
	h.proxy.expectRecord = true
	bindingError(t, s.RestoreArchive(ctx, r, id), "restore_blocked")
	h.proxy.expectRecord = false
	bindingError(t, s.RestoreArchive(ctx, r, id), "preview_expired")
	id = preview()
	// Windows holds a deny-write handle. Simulate a lost handle there.
	if runtime.GOOS == "windows" {
		if os.WriteFile(path, []byte("change"), 0600) == nil {
			t.Fatal("file not locked")
		}
		h.ManagedCoordinator.preview.restore.file.Close()
	} else if os.WriteFile(path, []byte("change"), 0600) != nil {
		t.Fatal("fixture replacement")
	}
	bindingError(t, s.RestoreArchive(ctx, r, id), "backup_changed")
	if h.current() != r.cursor() {
		t.Fatal("guard changed revision")
	}
}

func TestArchiveConcurrencyAndCancel(t *testing.T) {
	h, s, path := archiveHarness(t)
	ctx, r := t.Context(), requestFor(s)
	entered := make(chan struct{})
	h.opts.ChooseArchive = func(ctx context.Context, action string) (string, error) {
		close(entered)
		<-ctx.Done()
		return path, nil
	}
	result := make(chan ManagedResult[bool], 1)
	go func() { result <- s.ExportArchive(ctx, r, backup.Redacted) }()
	awaitManaged(t, entered)
	op := h.Snapshot().OperationID
	bindingError(t, s.PreviewRestore(ctx, r), "busy")
	bindingError(t, s.ExportArchive(ctx, r, backup.Redacted), "busy")
	bindingError(t, s.CancelWait(ctx, r, catalog.NewID()), "stale_generation")
	bindingError(t, s.CancelWait(ctx, r, op), "canceled")
	bindingError(t, awaitManaged(t, result), "canceled")
	if _, err := os.Stat(path); !os.IsNotExist(err) || h.Snapshot().OperationID != "" {
		t.Fatal("canceled export published")
	}
}

func TestArchiveConfirmExclusiveAndLateCancel(t *testing.T) {
	h, s, _ := archiveHarness(t)
	r := requestFor(s)
	bindingData(t, s.ExportArchive(t.Context(), r, backup.Redacted))
	id := bindingData(t, s.PreviewRestore(t.Context(), r)).ID
	entered, release := make(chan struct{}), make(chan struct{})
	h.store.onSave = func() {
		close(entered)
		<-release
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan ManagedResult[bool], 1)
	go func() { result <- s.RestoreArchive(ctx, r, id) }()
	awaitManaged(t, entered)
	duplicate := s.RestoreArchive(t.Context(), r, id)
	cancel()
	close(release)
	bindingError(t, duplicate, "busy")
	if !bindingData(t, awaitManaged(t, result)) || h.current().Revision != 1 {
		t.Fatal("late cancellation masked commit")
	}
	bindingError(t, s.RestoreArchive(t.Context(), requestFor(s), id), "preview_expired")
}

func TestArchivePreviewBoundToRevisionAndFile(t *testing.T) {
	h, s, path := archiveHarness(t)
	r := requestFor(s)
	bindingData(t, s.ExportArchive(t.Context(), r, backup.Redacted))
	id := bindingData(t, s.PreviewRestore(t.Context(), r)).ID
	h.save()
	bindingError(t, s.RestoreArchive(t.Context(), r, id), "revision_conflict")
	bindingError(t, s.RestoreArchive(t.Context(), requestFor(s), id), "preview_expired")
	if err := os.Remove(path); err != nil {
		t.Fatal("revoked preview retained file")
	}
}

type restoreFault struct {
	managedCatalog
	err    error
	before func()
}

func (s restoreFault) Restore(a catalog.Snapshot, gate func() error) (catalog.Commit, error) {
	if s.before != nil {
		s.before()
	}
	if err := gate(); err != nil {
		return catalog.Commit{}, err
	}
	return catalog.Commit{}, s.err
}

func TestArchiveRestoreFailure(t *testing.T) {
	for _, tc := range []struct {
		code string
		err  error
	}{
		{"storage_unavailable", errors.New(syntheticMarker)}, {"restore_reverted", catalog.ErrReverted},
		{"commit_unconfirmed", catalog.ErrUncertain}, {"canceled", nil},
	} {
		t.Run(tc.code, func(t *testing.T) {
			h, s, _ := archiveHarness(t)
			h.save(managedInput("before"))
			r := requestFor(s)
			bindingData(t, s.ExportArchive(t.Context(), r, backup.Redacted))
			id := bindingData(t, s.PreviewRestore(t.Context(), r)).ID
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			fault := restoreFault{managedCatalog: h.store, err: tc.err}
			if tc.code == "canceled" {
				fault.before = cancel
			}
			h.ManagedCoordinator.store = fault
			bindingError(t, s.RestoreArchive(ctx, r, id), tc.code)
			got, err := h.store.Load()
			if err != nil || got.Profiles[0].Nodes[0].Auth != syntheticMarker || h.current() != r.cursor() {
				t.Fatal("lost original")
			}
			if tc.code == "commit_unconfirmed" {
				bindingError(t, s.PreviewRestore(t.Context(), r), tc.code)
			} else {
				bindingError(t, s.RestoreArchive(t.Context(), r, id), "preview_expired")
			}
		})
	}
}
