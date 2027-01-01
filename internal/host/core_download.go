package host

import (
	"context"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/corestore"
)

// Publish copies only. A job error belongs to the transfer, independent of
// any error admitting the caller's request.
func (s *Service) transferResult(g string, q uint64) Result[CoreTransfer] {
	out := coreRequest[CoreTransfer](s, s.current(), g, q)
	if out.Issue.Code == "" {
		view := s.cores.progress
		out.Data = &view
	}
	return out
}

func (s *Service) CoreProgress(generation string, requestID uint64) Result[CoreTransfer] {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.transferResult(generation, requestID)
}

func (s *Service) CoreCancel(generation string, requestID uint64) Result[CoreTransfer] {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.transferResult(generation, requestID)
	if out.Issue.Code == "" && s.cores.download != nil {
		s.cores.download.cancel()
	}
	return out
}

func (s *Service) CoreDownload(generation string, requestID uint64, tag string) Result[CoreTransfer] {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.transferResult(generation, requestID)
	if out.Issue.Code != "" {
		return out
	}
	switch {
	case s.cores.download != nil || s.job != nil && s.job.name == switchCore:
		out.Issue = coreIssue(corestore.Busy)
	case !validCoreTag(tag):
		out.Issue = coreIssue(corestore.InvalidTag)
	default:
		// The window, page and business session do not own this context.
		ctx, cancel := context.WithCancel(context.Background())
		j := &job{name: "download", cancel: cancel, done: make(chan struct{})}
		s.cores.download = j
		view := CoreTransfer{Active: true, Tag: tag, Phase: "preparing"}
		s.cores.progress = view
		out.Data = &view
		go s.downloadCore(ctx, j, tag)
	}
	return out
}

func (s *Service) downloadCore(ctx context.Context, j *job, tag string) {
	defer j.cancel()
	// Install invokes callbacks serially. Coalesce frequent byte updates
	// before taking mu, but never lose a phase change or the final sample.
	view := CoreTransfer{Active: true, Tag: tag, Phase: "preparing"}
	var last time.Time
	core, p := s.cores.manager.Install(ctx, tag, func(progress corestore.Progress) {
		switch progress.Phase {
		case corestore.Downloading, corestore.Verifying, corestore.Extracting, corestore.Installing, corestore.Done:
		default:
			return
		}
		view.DoneBytes, view.TotalBytes = progress.DoneBytes, progress.TotalBytes
		if validCoreVersion(progress.Version) {
			view.Version = progress.Version
		}
		if progress.Phase == corestore.Done {
			return // Only the return value confirms completion, including cleanup.
		}
		now := time.Now()
		if view.Phase == string(progress.Phase) && now.Sub(last) < 250*time.Millisecond {
			return
		}
		view.Phase, last = string(progress.Phase), now
		s.mu.Lock()
		s.cores.progress = view
		s.mu.Unlock()
	})

	view.Active = false
	view.Issue = coreIssue(p.Code)
	switch p.Code {
	case "":
		view.Phase = "done"
		if validCoreVersion(core.Version) {
			view.Version = core.Version
		}
		if core.Size > 0 {
			view.DoneBytes, view.TotalBytes = core.Size, core.Size
		}
	case corestore.Canceled:
		view.Phase = "canceled"
	default:
		view.Phase = "failed"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cores.progress, s.cores.download = view, nil
	close(j.done)
}
