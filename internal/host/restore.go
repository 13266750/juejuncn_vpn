package host

import (
	"context"
	"crypto/sha256"
	"io"
	"os"
	"sync"

	"github.com/13266750/juejuncn_vpn/internal/business"
	"github.com/13266750/juejuncn_vpn/internal/local"
	"github.com/13266750/juejuncn_vpn/internal/sidecar"
)

// Guarded by Service.mu. The business session owns the reference and the
// confirmed byte count. Only the worker owns the file and binary digest.
type restoreUpload struct {
	size            int64
	stage           string
	stop            context.CancelFunc
	stopping        bool
	issue, readback Issue
}

func (b *businessRun) invalidateInspection() {
	b.inspection = nil
	b.latest[readRestoreStatus], b.latest[readRestoreProgress] = 0, 0
}

func restoreSize(size int64) Issue {
	switch {
	case size > business.MaxRestoreBytes:
		return archiveIssue(business.ArchiveTooLarge)
	case size <= 0:
		return archiveIssue(business.ArchiveInvalid)
	default:
		return Issue{}
	}
}

// The generated promise ends after selection. Transfer lifetime belongs to
// this run and the shutdown gate, not the already-returned Wails context.
func (s *Service) RestoreChooseFile(ctx context.Context, generation string, requestID uint64) Result[RestoreProgress] {
	return invokeHost(s, ctx, generation, requestID, chooseRestore, func(ctx context.Context, b *businessRun) (RestoreProgress, Issue) {
		current, problem := b.api.RestoreProgress()
		if problem.Code != "" {
			return RestoreProgress{}, businessIssue(problem)
		}
		if current.RestoreID != "" {
			return RestoreProgress{}, archiveIssue(sidecar.Busy)
		}
		path, p := s.chooseArchive(ctx, b, s.desktop.OpenRestore)
		if p.Code != "" {
			return RestoreProgress{}, p
		}
		if !s.archiveLocation(path) {
			return RestoreProgress{}, Issue{Code: string(business.ArchiveInvalid), Hint: "请选择项目、缓存和应用数据目录之外可信的 .thrbackup 文件。"}
		}
		file, err := local.OpenArchive(path)
		if err != nil {
			return RestoreProgress{}, Issue{Code: string(business.ArchiveInvalid), Hint: "请选择本地可读的普通归档文件，不能使用链接或目录。"}
		}
		info, err := file.Stat()
		if err != nil {
			file.Close()
			return RestoreProgress{}, archiveIssue(business.UploadFailed)
		}
		if p = restoreSize(info.Size()); p.Code != "" {
			file.Close()
			return RestoreProgress{}, p
		}
		if p = s.checkWrite(ctx, b); p.Code != "" {
			file.Close()
			return RestoreProgress{}, p
		}
		s.mu.Lock()
		if !s.matches(b, s.current()) || s.closing != "" || s.ops.ctx.Err() != nil || ctx.Err() != nil {
			s.mu.Unlock()
			file.Close()
			return RestoreProgress{}, outdated
		}
		work, stop := context.WithTimeout(b.ctx, archiveBudget)
		detach := context.AfterFunc(s.ops.ctx, stop)
		u := &restoreUpload{size: info.Size(), stage: "hashing", stop: stop}
		b.invalidateInspection()
		b.upload = u
		s.ops.count++
		s.ops.uploading = b
		b.calls.Go(func() {
			defer s.finishOperation()
			defer detach()
			defer stop()
			s.runUpload(work, b, u, file)
		})
		s.mu.Unlock()
		return RestoreProgress{State: "hashing", SizeBytes: info.Size()}, Issue{}
	})
}

func (s *Service) runUpload(ctx context.Context, b *businessRun, u *restoreUpload, file *os.File) {
	// Stopping an AfterFunc does not wait for an already running callback.
	// Join the close before publishing that the upload slot is free.
	closeFile := sync.OnceFunc(func() { file.Close() })
	stop := context.AfterFunc(ctx, closeFile)
	result, p := s.inspectFile(ctx, b, u, file)
	stop()
	closeFile()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ops.uploading = nil
	if b.upload != u || !s.matches(b, s.current()) {
		return
	}
	u.stop = nil
	u.issue, u.readback = p, result.Readback
	u.issue.Retryable = false
	u.stage = "interrupted"
	if ctx.Err() != nil && u.issue.Code == "" {
		u.issue = issue(sidecar.Normalize(ctx.Err()))
	}
}

// Limit the first pass even if another writer grows the file. The session
// independently checks length, EOF and digest during the second pass.
func (s *Service) inspectFile(ctx context.Context, b *businessRun, u *restoreUpload, file *os.File) (RestoreInspection, Issue) {
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(file, u.size+1))
	if p := s.checkWrite(ctx, b); p.Code != "" {
		return RestoreInspection{}, p
	}
	if err != nil {
		return RestoreInspection{}, archiveIssue(business.UploadFailed)
	}
	if n != u.size {
		return RestoreInspection{}, archiveIssue(business.ArchiveInvalid)
	}
	if _, err = file.Seek(0, io.SeekStart); err != nil {
		return RestoreInspection{}, archiveIssue(business.UploadFailed)
	}
	var sum [sha256.Size]byte
	h.Sum(sum[:0])
	s.mu.Lock()
	u.stage = "uploading"
	s.mu.Unlock()
	if p := s.checkWrite(ctx, b); p.Code != "" {
		return RestoreInspection{}, p
	}
	return inspectionView(b.api.InspectRestore(ctx, file, u.size, sum))
}

// No service mutex across any session method, including the local progress
// read. Concurrent discard or file replacement invalidates outstanding reads.
func (s *Service) localRestore(b *businessRun) (RestoreInspection, Issue, bool) {
	s.mu.Lock()
	u := b.upload
	s.mu.Unlock()
	raw, problem := b.api.RestoreProgress()
	if problem.Code != "" {
		return RestoreInspection{}, businessIssue(problem), false
	}
	progress, p := progressView(raw)
	if p.Code != "" {
		return RestoreInspection{}, p, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if u != b.upload {
		return RestoreInspection{}, superseded, false
	}
	out := RestoreInspection{RestoreProgress: progress}
	if u == nil {
		return RestoreInspection{}, Issue{}, false
	}
	if u.stopping {
		out.State = "discarding"
		return out, archiveIssue(business.Pending), false
	}
	if u.stop != nil {
		if out.RestoreID == "" {
			out.State, out.SizeBytes = u.stage, u.size
		}
		return out, Issue{}, true
	}
	if out.RestoreID == "" {
		if u.issue.Code != "" && u.issue.Code != string(business.Pending) {
			out.State, out.SizeBytes = u.stage, u.size
			return out, u.issue, false
		}
		return RestoreInspection{}, Issue{}, false
	}
	out.Readback = u.readback
	return out, u.issue, false
}

func (s *Service) RestoreProgress(generation string, requestID uint64) Result[RestoreProgress] {
	return invokeHost(s, context.Background(), generation, requestID, readRestoreProgress, func(_ context.Context, b *businessRun) (RestoreProgress, Issue) {
		out, p, _ := s.localRestore(b)
		return out.RestoreProgress, p
	})
}

func (s *Service) RestoreStatus(ctx context.Context, generation string, requestID uint64) Result[RestoreInspection] {
	return invokeHost(s, ctx, generation, requestID, readRestoreStatus, func(ctx context.Context, b *businessRun) (RestoreInspection, Issue) {
		v, p, active := s.localRestore(b)
		if active {
			return v, archiveIssue(business.Pending)
		}
		if v.RestoreID == "" || v.State == "interrupted" || v.State == "discarding" || v.State == "failed" {
			if p.Code == "" {
				p = archiveIssue(business.RestoreNotReady)
			}
			return v, p
		}
		checked, p := inspectionView(b.api.RestoreStatus(ctx, v.RestoreID))
		if p.Code == "" && (checked.RestoreID != v.RestoreID || checked.SizeBytes != v.SizeBytes) {
			return RestoreInspection{}, archiveIssue(business.InvalidResponse)
		}
		return checked, p
	})
}

func (s *Service) RestoreCancel(ctx context.Context, generation string, requestID uint64) Result[RestoreCancellation] {
	return invokeHost(s, ctx, generation, requestID, cancelRestore, func(ctx context.Context, b *businessRun) (out RestoreCancellation, p Issue) {
		if p = s.checkWrite(ctx, b); p.Code != "" {
			return out, p
		}
		raw, problem := b.api.RestoreProgress()
		if problem.Code != "" {
			return out, businessIssue(problem)
		}
		v, p := progressView(raw)
		if p.Code != "" {
			return out, p
		}
		s.mu.Lock()
		u := b.upload
		if u == nil || u.stop == nil && v.RestoreID == "" {
			s.mu.Unlock()
			return out, archiveIssue(business.RestoreNotReady)
		}
		b.invalidateInspection()
		u.stopping = true
		if u.stop != nil {
			u.stop()
		}
		s.mu.Unlock()
		defer func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			u.stopping = false
			b.invalidateInspection()
			if out.Discarded && b.upload == u {
				b.upload = nil
			}
		}()
		if v.RestoreID == "" {
			return out, archiveIssue(sidecar.Canceled)
		}
		if p = s.checkWrite(ctx, b); p.Code != "" {
			return out, p
		}
		result, problem := b.api.CancelRestore(ctx, v.RestoreID)
		out.RestoreID = v.RestoreID
		out.Readback = businessIssue(result.Readback)
		out.Discarded = result.Discarded && result.RestoreID == v.RestoreID && problem.Code == "" && out.Readback.Code == ""
		if !out.Discarded && problem.Code == "" {
			return out, archiveIssue(business.Unconfirmed)
		}
		return out, businessIssue(problem)
	})
}
