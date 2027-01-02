package host

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/backup"
	"github.com/13266750/juejuncn_vpn/internal/catalog"
	"github.com/13266750/juejuncn_vpn/internal/engine"
	"github.com/13266750/juejuncn_vpn/internal/local"
)

type ArchiveCounts backup.Counts

type BackupView struct {
	Counts         ArchiveCounts `json:"counts"`
	LocalAvailable bool          `json:"localAvailable"`
	Restored       bool          `json:"restored"`
}

type RestorePreview struct {
	ID              string        `json:"id"`
	ExpiresAt       time.Time     `json:"expiresAt"`
	Mode            string        `json:"mode"`
	Before          ArchiveCounts `json:"before"`
	After           ArchiveCounts `json:"after"`
	SettingsChanged bool          `json:"settingsChanged"`
	SingBoxSelected bool          `json:"singBoxSelected"`
	XraySelected    bool          `json:"xraySelected"`
	MihomoSelected  bool          `json:"mihomoSelected"`
}

func (s *ManagedService) BackupPreview(r ManagedRequest) ManagedResult[BackupView] {
	return readManaged(s, r, func(a catalog.Snapshot) (BackupView, Issue) {
		m := s.coordinator
		m.mu.Lock()
		defer m.mu.Unlock()
		return BackupView{ArchiveCounts(backup.Count(a)), runtime.GOOS == "windows", a.Revision != 0 && a.Revision == m.restoredRevision}, Issue{}
	})
}

func archiveIssue(err error) Issue {
	switch {
	case errors.Is(err, backup.ErrPassphrase):
		return managedIssue("backup_passphrase")
	case errors.Is(err, catalog.ErrProtection):
		return managedIssue("backup_protection")
	case errors.Is(err, backup.ErrInvalid), errors.Is(err, catalog.ErrIntegrity):
		return managedIssue("backup_invalid")
	case errors.Is(err, local.ErrUnsafe):
		return managedIssue("backup_path")
	default:
		return managedStorageIssue(err)
	}
}

// Only native dialogs (or the injected test picker) can provide file names.
// Check the physical directory chain as well as the spelling of the path.
func (m *ManagedCoordinator) archivePath(j *managedJob, action string) (string, Issue) {
	if m.opts.ChooseArchive == nil {
		return "", Issue{Code: "unavailable"}
	}
	path, err := m.opts.ChooseArchive(j.ctx, action)
	if err != nil {
		return "", archiveIssue(err)
	}
	if path == "" || j.ctx.Err() != nil {
		return "", managedIssue("canceled")
	}
	ext := ".jvbackup"
	if action == "diagnostics" {
		ext = ".json"
	}
	if !strings.EqualFold(filepath.Ext(path), ext) || !local.SafeArchivePath(path) {
		return "", managedIssue("backup_path")
	}
	base, baseErr := os.Stat(filepath.Dir(m.runtime))
	state, stateErr := os.Stat(m.tunDir)
	if baseErr != nil || stateErr != nil {
		return "", managedIssue("backup_path")
	}
	for dir := filepath.Dir(path); ; dir = filepath.Dir(dir) {
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() || os.SameFile(base, info) || os.SameFile(state, info) || strings.EqualFold(filepath.Base(dir), "cores") {
			return "", managedIssue("backup_path")
		}
		if dir == filepath.Dir(dir) {
			break
		}
	}
	return path, Issue{}
}

func (m *ManagedCoordinator) writeArchive(j *managedJob, target string, b []byte) (issue Issue) {
	if j.ctx.Err() != nil {
		return managedIssue("canceled")
	}
	tmp, err := local.NewArchiveTemp(target)
	if tmp != nil {
		defer func() {
			if tmp.Discard() != nil {
				issue = managedIssue("cleanup_pending")
			}
		}()
	}
	if err != nil {
		return archiveIssue(err)
	}
	if n, err := tmp.Write(b); err != nil || n != len(b) || tmp.Seal(int64(n)) != nil {
		return managedIssue("storage_unavailable")
	}
	if err := tmp.Verify(b); err != nil {
		return archiveIssue(err)
	}
	m.mu.Lock()
	issue = m.checkLocked(j)
	j.sealed = issue.Code == ""
	m.mu.Unlock()
	if issue.Code != "" {
		return issue
	}
	return archiveIssue(tmp.Commit())
}

func (s *ManagedService) ExportArchive(ctx context.Context, r ManagedRequest, mode string) ManagedResult[bool] {
	return s.exportArchive(ctx, r, mode, "")
}

func (s *ManagedService) ExportPortable(ctx context.Context, r ManagedRequest, passphrase string) ManagedResult[bool] {
	return s.exportArchive(ctx, r, backup.Portable, passphrase)
}

func (s *ManagedService) exportArchive(ctx context.Context, r ManagedRequest, mode, passphrase string) ManagedResult[bool] {
	return managedChange(s, r, func(m *ManagedCoordinator) (issue Issue) {
		if mode == backup.Portable {
			if !catalog.ValidPassphrase(passphrase) {
				return managedIssue("backup_passphrase")
			}
		} else if mode != backup.Redacted && mode != backup.Local {
			return managedIssue("backup_invalid")
		}
		j, p := m.begin(ctx, r.cursor(), "export_archive")
		if p.Code != "" {
			return p
		}
		defer m.finish(j, &issue)
		path, p := m.archivePath(j, "backup")
		if p.Code != "" {
			return p
		}
		a, p := m.loadManaged(j)
		if p.Code != "" {
			return p
		}
		var data []byte
		var err error
		if mode == backup.Portable {
			data, err = backup.EncodePortable(a, m.opts.Now(), passphrase)
			if err == nil {
				_, _, err = backup.DecodePortable(data, passphrase)
			}
		} else {
			data, err = backup.Encode(a, mode, m.opts.Now())
			if err == nil {
				_, _, err = backup.Decode(data)
			}
		}
		if err != nil {
			return archiveIssue(err)
		}
		return m.writeArchive(j, path, data)
	})
}

// Diagnostics are a separate, non-restorable summary. Never serialize the
// runtime DTO, events, identifiers, paths, ports or raw backend messages.
func (s *ManagedService) ExportDiagnostics(ctx context.Context, r ManagedRequest) ManagedResult[bool] {
	return managedChange(s, r, func(m *ManagedCoordinator) (issue Issue) {
		j, p := m.begin(ctx, r.cursor(), "export_diagnostics")
		if p.Code != "" {
			return p
		}
		defer m.finish(j, &issue)
		path, p := m.archivePath(j, "diagnostics")
		if p.Code != "" {
			return p
		}
		v := m.runtimeView()
		_, logs := m.engine.(classifiedEvents)
		data, err := json.Marshal(struct {
			Schema                                                                    int
			Phase, Kind                                                               string
			Revision, RunningRevision, LastGoodRevision                               uint64
			CatalogOpen, RegistryOpen, LogsAvailable, Verified, Observing, RolledBack bool
		}{1, v.Phase, v.Kind, v.Revision, v.RunningRevision, v.LastGoodRevision, m.store != nil, m.registry != nil, logs, v.Verified, v.Observing, v.RolledBack})
		if err != nil {
			return managedIssue("storage_unavailable")
		}
		return m.writeArchive(j, path, data)
	})
}

type restoreFile struct {
	file   *os.File
	digest [sha256.Size]byte
}

func (f *restoreFile) read() ([]byte, bool) {
	stat, err := f.file.Stat()
	if err != nil || stat.Size() <= 0 || stat.Size() > backup.MaxBytes {
		return nil, false
	}
	data := make([]byte, stat.Size())
	if _, err := f.file.ReadAt(data, 0); err != nil || !local.SafeArchivePath(f.file.Name()) {
		return nil, false
	}
	now, err := os.Lstat(f.file.Name())
	return data, err == nil && os.SameFile(stat, now) && now.Size() == stat.Size()
}

func (s *ManagedService) PreviewRestore(ctx context.Context, r ManagedRequest) ManagedResult[RestorePreview] {
	return s.previewRestore(ctx, r, nil)
}

func (s *ManagedService) PreviewPortable(ctx context.Context, r ManagedRequest, passphrase string) ManagedResult[RestorePreview] {
	return s.previewRestore(ctx, r, &passphrase)
}

func (s *ManagedService) previewRestore(ctx context.Context, r ManagedRequest, passphrase *string) ManagedResult[RestorePreview] {
	return managedCall(s, r, func(m *ManagedCoordinator) (out RestorePreview, issue Issue) {
		j, p := m.begin(ctx, r.cursor(), "preview_restore")
		if p.Code != "" {
			return out, p
		}
		defer m.finish(j, &issue)
		m.mu.Lock()
		m.invalidateLocked()
		m.mu.Unlock()
		if passphrase != nil && !catalog.ValidPassphrase(*passphrase) {
			return out, managedIssue("backup_passphrase")
		}
		path, p := m.archivePath(j, "restore")
		if p.Code != "" {
			return out, p
		}
		before, p := m.loadManaged(j)
		if p.Code != "" {
			return out, p
		}
		file, err := local.OpenArchive(path)
		if err != nil {
			return out, archiveIssue(err)
		}
		input := &restoreFile{file: file}
		defer func() {
			if issue.Code != "" {
				file.Close()
			}
		}()
		data, ok := input.read()
		if !ok {
			return out, managedIssue("backup_invalid")
		}
		input.digest = sha256.Sum256(data)
		var next catalog.Snapshot
		var mode string
		if passphrase != nil {
			next, mode, err = backup.DecodePortable(data, *passphrase)
		} else {
			next, mode, err = backup.Decode(data)
		}
		if err != nil {
			return out, archiveIssue(err)
		}
		backup.Rebase(&next, before.Revision+1)
		// Keep only the local success pin. Never import an application journal.
		next.Active.LastGoodRevision = before.Active.LastGoodRevision
		if next.Validate() != nil {
			return out, managedIssue("catalog_limit")
		}
		sing, _ := m.selected(j.ctx, engine.SingBox)
		ray, _ := m.selected(j.ctx, engine.Xray)
		meta, _ := m.selected(j.ctx, engine.Mihomo)
		out = RestorePreview{ID: j.id, ExpiresAt: m.opts.Now().Add(time.Minute), Mode: mode,
			Before: ArchiveCounts(backup.Count(before)), After: ArchiveCounts(backup.Count(next)),
			SettingsChanged: before.Settings != next.Settings, SingBoxSelected: sing.Number != "", XraySelected: ray.Number != "", MihomoSelected: meta.Number != ""}
		return out, m.publish(j, &managedPreview{expires: out.ExpiresAt, restore: input, candidate: &next})
	})
}

// The same admission check runs before staging and at the pointer switch.
// No engine, network or platform mutations are made by a restore.
func (m *ManagedCoordinator) restoreGate(j *managedJob, seal bool) Issue {
	m.platformMu.Lock()
	defer m.platformMu.Unlock()
	record, _, p := m.readTun()
	if p.Code != "" {
		return p
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if p = m.checkLocked(j); p.Code != "" {
		return p
	}
	if m.live != nil || !m.engine.Idle() || m.proxy.owner != nil || m.proxy.expectRecord || record != (tunRecord{}) {
		return managedIssue("restore_blocked")
	}
	j.sealed = seal
	return Issue{}
}

func (s *ManagedService) RestoreArchive(ctx context.Context, r ManagedRequest, previewID string) ManagedResult[bool] {
	return managedChange(s, r, func(m *ManagedCoordinator) (issue Issue) {
		j, p := m.begin(ctx, r.cursor(), "restore")
		if p.Code != "" {
			return p
		}
		defer m.finish(j, &issue)
		preview, p := m.consume(j, previewID)
		if p.Code != "" {
			return p
		}
		defer preview.restore.file.Close()
		m.mu.Lock()
		m.restoredRevision = 0
		m.mu.Unlock()
		if p = m.restoreGate(j, false); p.Code != "" {
			return p
		}
		data, ok := preview.restore.read()
		if !ok || sha256.Sum256(data) != preview.restore.digest {
			return managedIssue("backup_changed")
		}
		next := *preview.candidate
		commit, err := m.store.Restore(next, func() error {
			if p = m.restoreGate(j, true); p.Code != "" {
				return catalog.ErrConflict
			}
			return nil
		})
		if p.Code != "" {
			return p
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		switch {
		case errors.Is(err, catalog.ErrReverted):
			return managedIssue("restore_reverted")
		case errors.Is(err, catalog.ErrUncertain), err == nil && commit.Revision != next.Revision:
			m.recovery, m.frozen = managedIssue("commit_unconfirmed"), true
			return m.recovery
		case err != nil:
			return managedStorageIssue(err)
		}
		m.cursor.Revision, m.restoredRevision, m.selection = next.Revision, next.Revision, selectionOf(next)
		m.problem, m.rollback, m.rolledBack = Issue{}, Issue{}, false
		if commit.CleanupWarning {
			m.problem = managedIssue("cleanup_pending")
		}
		m.rotateLocked()
		return Issue{}
	})
}
