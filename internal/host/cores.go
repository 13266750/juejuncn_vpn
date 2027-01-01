package host

import (
	"context"
	"path/filepath"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/corestore"
	"github.com/13266750/juejuncn_vpn/internal/sidecar"
)

// The factory and manager never cross the binding boundary. A single manager
// owns all access to this executable's store for the lifetime of the lock.
type coreManager interface {
	Active() (string, corestore.Issue)
	Installed() ([]corestore.InstalledCore, corestore.Issue)
	Available(context.Context) ([]corestore.Release, corestore.Issue)
	Install(context.Context, string, func(corestore.Progress)) (corestore.InstalledCore, corestore.Issue)
	SetActive(string) (string, corestore.Issue)
}

type coreRuntime struct {
	manager   coreManager
	initIssue Issue
	// Below this line, access only under Service.mu.
	problem  Issue
	download *job
	progress CoreTransfer
}

func (s *Service) initCores() {
	s.cores.progress.Phase = "idle"
	if s.platform.cores == nil {
		return
	}
	m, p := s.platform.cores()
	if p.Code != "" {
		s.cores.initIssue = coreIssue(p.Code)
	} else if m == nil {
		s.cores.initIssue = coreIssue(corestore.StorageFailed)
	} else {
		s.cores.manager = m
	}
}

// Discover can fall through to standard locations if the configured file
// disappeared. A native pick or a managed path must match exactly.
func (s *Service) discoverExact(path string) sidecar.Discovery {
	d := s.discover(path, "")
	if d.State == sidecar.Multiple || d.State == sidecar.Found && (len(d.Candidates) != 1 || d.Candidates[0].Path != path) {
		return sidecar.Discovery{State: sidecar.Rejected, Reason: sidecar.InstallChanged}
	}
	return d
}

func (s *Service) checkCore(item corestore.InstalledCore) sidecar.Discovery {
	if item.Supported && filepath.IsAbs(item.Path) {
		d := s.discoverExact(item.Path)
		if d.State == sidecar.Found {
			return d
		}
	}
	return sidecar.Discovery{State: sidecar.Rejected, Reason: sidecar.InvalidInstall}
}

// Read the store outside Service.mu. Only a clean, empty Active permits
// ordinary discovery. Damage to another version does not hide a healthy pick.
func (s *Service) discoverPreferred(previous, source string) (sidecar.Discovery, string, Issue) {
	rejected := sidecar.Discovery{State: sidecar.Rejected, Reason: sidecar.InvalidInstall}
	if p := s.cores.initIssue; p.Code != "" {
		return rejected, "managed", p
	}
	if m := s.cores.manager; m != nil {
		version, p := m.Active()
		if p.Code != "" {
			return rejected, "managed", coreIssue(p.Code)
		}
		if version != "" {
			items, problem := m.Installed()
			d, issue := s.activeDiscovery(version, items, problem.Code)
			return d, "managed", issue
		}
	}
	if previous != "" {
		return s.discoverExact(previous), source, Issue{}
	}
	return s.discover("", ""), "standard", Issue{}
}

func (s *Service) activeDiscovery(version string, items []corestore.InstalledCore, code corestore.Code) (sidecar.Discovery, Issue) {
	if code == "" || code == corestore.InvalidInstall {
		for _, item := range items {
			if item.Active && item.Version == version {
				if d := s.checkCore(item); d.State == sidecar.Found {
					return d, Issue{}
				}
				break
			}
		}
		code = corestore.InvalidActive
	}
	return sidecar.Discovery{State: sidecar.Rejected, Reason: sidecar.InvalidInstall}, coreIssue(code)
}

const switchCore = "core-switch"

// A non-cancellable lifecycle reservation keeps Start, discovery, platform
// transactions and Exit out until the durable and in-memory choices agree.
func (s *Service) CoreSetActive(generation string, requestID uint64, version string) Result[CoreSelection] {
	s.mu.Lock()
	v := s.current()
	out := coreRequest[CoreSelection](s, v, generation, requestID)
	if out.Issue.Code == "" {
		switch {
		case !validCoreVersion(version):
			out.Issue = coreIssue(corestore.InvalidTag)
		case s.cores.download != nil:
			out.Issue = coreIssue(corestore.Busy)
		case !s.idle(v) || v.Phase == sidecar.Ready || v.Phase == sidecar.Degraded || v.CoreAlive ||
			s.hasProxy() || s.proxy.lost || s.proxy.expectRecord || s.recovery != nil:
			out.Issue = Issue{Code: "conflict", Hint: "请先停止核心，处理系统代理恢复并核对数据恢复提示。"}
		case s.ops.count != 0 || s.ops.exclusive || s.ops.archive || s.ops.applying ||
			s.business != nil || s.releasing || s.draining != nil || s.reverify != "":
			out.Issue = busy
		default:
			s.job = &job{name: switchCore}
		}
	}
	s.mu.Unlock()
	if out.Issue.Code != "" {
		return out
	}

	began := time.Now()
	d, selection, p := s.selectCore(version)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.job = nil
	out.Issue = p
	if selection != nil {
		s.install(d, "managed", began, Issue{})
		out.Data = selection
	}
	return out
}

func (s *Service) selectCore(version string) (sidecar.Discovery, *CoreSelection, Issue) {
	m := s.cores.manager
	items, p := m.Installed()
	// These two partial results still identify intact recovery choices.
	if p.Code != "" && p.Code != corestore.InvalidActive && p.Code != corestore.InvalidInstall {
		return sidecar.Discovery{}, nil, coreIssue(p.Code)
	}
	for _, item := range items {
		if item.Version != version {
			continue
		}
		d := s.checkCore(item)
		if d.State != sidecar.Found {
			return d, nil, coreIssue(corestore.InvalidInstall)
		}
		active, problem := m.SetActive(version)
		// SetActive may report a staging cleanup warning after the atomic
		// rename. Only a returned committed version authorizes replacement.
		if active != version || problem.Code != "" && problem.Code != corestore.CleanupFailed {
			if problem.Code == "" {
				problem.Code = corestore.InvalidActive
			}
			return d, nil, coreIssue(problem.Code)
		}
		return d, &CoreSelection{ActiveVersion: version, VerifiedBaseline: item.VerifiedBaseline}, coreIssue(problem.Code)
	}
	if p.Code == "" {
		p.Code = corestore.NotInstalled
	}
	return sidecar.Discovery{}, nil, coreIssue(p.Code)
}
