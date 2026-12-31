package host

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/business"
	"github.com/13266750/juejuncn_vpn/internal/local"
)

const archiveBudget = 15 * time.Minute

// Keep the same 30-second permission limit during dialogs and transfers.
// A normal Refresh intentionally invalidates the current snapshot up front,
// so the exclusive operation owns the periodic, bounded lease probe instead.
func (s *Service) maintainArchive(ctx context.Context, b *businessRun) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		delay := 15*time.Second - time.Since(b.owner.Snapshot().UpdatedAt)
		timer := time.NewTimer(max(0, delay))
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-b.ctx.Done():
				return
			case <-timer.C:
			}
			if ctx.Err() != nil || s.checkWrite(ctx, b).Code != "" {
				return
			}
			probe, end := context.WithTimeout(b.ctx, 8*time.Second)
			err := b.owner.RefreshLease(probe, b.number)
			end()
			s.mu.Lock()
			s.syncBusiness(s.current())
			s.mu.Unlock()
			if err != nil {
				return
			}
			timer.Reset(15 * time.Second)
		}
	}()
	return done
}

func (s *Service) BackupParts(generation string, requestID uint64) Result[[]BackupPart] {
	s.mu.Lock()
	defer s.mu.Unlock()
	v := s.current()
	out := Result[[]BackupPart]{Generation: s.generation(v), RequestID: requestID}
	if generation != out.Generation || s.closed || s.closing != "" {
		out.Issue = outdated
		return out
	}
	parts := mapped(business.BackupParts(), func(part business.BackupPart) BackupPart { return BackupPart(part) })
	out.Data = &parts
	return out
}

func (s *Service) chooseArchive(ctx context.Context, b *businessRun, pick func() (string, error)) (string, Issue) {
	if p := s.checkWrite(ctx, b); p.Code != "" {
		return "", p
	}
	failure := Issue{Code: "picker_failed", Hint: "无法打开文件对话框，请重试。"}
	if pick == nil {
		return "", failure
	}
	path, err := pick()
	if p := s.checkWrite(ctx, b); p.Code != "" {
		return "", p
	}
	if errors.Is(err, context.Canceled) || err == nil && path == "" {
		return "", Issue{Code: "canceled", Hint: "已取消选择文件。"}
	}
	if err != nil {
		return "", failure
	}
	return path, Issue{}
}

// A picker filter is not an access check. Exclude the managed directories
// even on restore: the UI must never use the database or its state as input.
func (s *Service) archiveLocation(path string) bool {
	if !local.SafeArchivePath(path) || !strings.EqualFold(filepath.Ext(path), ".thrbackup") {
		return false
	}
	for dir := filepath.Dir(path); ; dir = filepath.Dir(dir) {
		for _, root := range []string{s.dirs.Data, s.dirs.State, s.dirs.UI} {
			if strings.EqualFold(dir, root) {
				return false
			}
		}
		switch strings.ToLower(filepath.Base(dir)) {
		case "cache", "caches", ".cache", "logs", "log", "webview2", "node_modules", ".git", ".codegraph", "go-build":
			return false
		}
		if _, err := os.Lstat(filepath.Join(dir, "go.mod")); err == nil {
			return false
		}
		if filepath.Dir(dir) == dir {
			return true
		}
	}
}

func (s *Service) CreateBackup(ctx context.Context, generation string, requestID uint64, parts []string) Result[BackupResult] {
	return invokeHost(s, ctx, generation, requestID, saveBackup, func(ctx context.Context, b *businessRun) (out BackupResult, p Issue) {
		if !validParts(parts) {
			return out, archiveIssue("bad_request")
		}
		path, p := s.chooseArchive(ctx, b, s.desktop.SaveBackup)
		if p.Code != "" {
			return out, p
		}
		targetIssue := Issue{Code: string(business.BackupWriteFailed), Hint: "请选择安全可写的本地目录和未使用的 .thrbackup 文件名，避开项目、缓存与日志目录。"}
		if !s.archiveLocation(path) {
			return out, targetIssue
		}
		temp, err := local.NewArchiveTemp(path)
		if temp != nil {
			defer func() {
				if temp.Discard() != nil {
					out.FileCleanup = Issue{Code: string(business.BackupCleanupUnconfirmed), Hint: "未能确认本地临时文件已删除，请在所选目录核对并安全清理隐藏的备份临时文件。"}
					s.mu.Lock()
					s.backupWarning = out.FileCleanup
					s.mu.Unlock()
				}
			}()
		}
		if err != nil {
			return out, targetIssue
		}
		if p = s.checkWrite(ctx, b); p.Code != "" {
			return out, p
		}
		stop := context.AfterFunc(ctx, func() { temp.Close() })
		defer stop()
		raw, problem := b.api.CreateBackup(ctx, temp, slices.Clone(parts))
		out.Cleanup = businessIssue(raw.Cleanup)
		if p = s.checkWrite(ctx, b); p.Code != "" {
			return out, p
		}
		if problem.Code != "" {
			return out, businessIssue(problem)
		}
		if !raw.Verified || !validParts(raw.Parts) || !covers(parts, raw.Parts) ||
			!covers(append(slices.Clone(raw.Parts), "icons"), parts) {
			return out, archiveIssue(business.BackupFailed)
		}
		if temp.Seal(raw.SizeBytes) != nil {
			return out, archiveIssue(business.BackupWriteFailed)
		}
		if p = s.checkWrite(ctx, b); p.Code != "" {
			return out, p
		}
		if temp.Commit() != nil {
			return out, archiveIssue(business.BackupWriteFailed)
		}
		out.Saved, out.Verified, out.Parts, out.SizeBytes = true, true, slices.Clone(raw.Parts), raw.SizeBytes
		return out, Issue{}
	})
}
