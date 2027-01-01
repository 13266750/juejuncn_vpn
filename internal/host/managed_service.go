package host

import (
	"context"
	"io"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/catalog"
	"github.com/13266750/juejuncn_vpn/internal/corestore"
	"github.com/13266750/juejuncn_vpn/internal/engine"
	"github.com/13266750/juejuncn_vpn/internal/platform/autostart"
	"github.com/13266750/juejuncn_vpn/internal/platform/sysproxy"
	"github.com/13266750/juejuncn_vpn/internal/platform/tun"
)

// ManagedService is the only managed type registered with Wails. The coordinator,
// platform adapters, offer identities and storage handles stay on the Go side.
type ManagedService struct {
	legacy  *Service
	options ManagedOptions
	active  atomic.Pointer[ManagedCoordinator]
	cores   managedCoreJobs
}

// NewManagedService is inert until the managed UI makes its first read.
// The legacy UI does not open a second store or repeat platform recovery.
func NewManagedService(desktop *Service, options ManagedOptions) *ManagedService {
	return &ManagedService{legacy: desktop, options: options}
}

// The native quit hook, window close, and both services' Exit calls all
// eventually close this same lease. Keep the real lock on failed recovery.
// Nothing below this point may acquire the legacy service mutex.
type managedDesktopLock struct {
	io.Closer
	owner *ManagedService
	load  func() *ManagedCoordinator
}

func (l *managedDesktopLock) Close() error {
	if err := l.load().Close(); err != nil {
		return err
	}
	return l.Closer.Close()
}

// Transfer the idle desktop's exclusive platform slot once, for the rest
// of this process. Never run two supervisors against the same proxy journal.
// Opening storage happens outside the legacy mutex. A concurrent close joins
// the exact same initialization before releasing the instance lock.
func (s *ManagedService) activate() (*ManagedCoordinator, Issue) {
	if m := s.active.Load(); m != nil {
		return m, Issue{}
	}
	d := s.legacy
	if d == nil {
		return nil, managedIssue("storage_unavailable")
	}
	d.mu.Lock()
	if m := s.active.Load(); m != nil {
		d.mu.Unlock()
		return m, Issue{}
	}
	if l, ok := d.lock.(*managedDesktopLock); ok {
		d.mu.Unlock()
		if l.owner != s {
			return nil, managedIssue("busy")
		}
		return l.load(), Issue{}
	}
	v := d.current()
	if d.lock == nil || !d.idle(v) || v.CoreAlive || v.CanOperate() || d.business != nil || d.releasing || d.draining != nil ||
		d.ops.count != 0 || d.ops.exclusive || d.cores.download != nil || d.recovery != nil || d.proxy.state.Active {
		d.mu.Unlock()
		return nil, managedIssue("busy")
	}
	platform := managedPlatform{login: d.platform.login, tun: tun.Native{}}
	platform.proxy, _ = d.platform.proxy.(managedProxyAdapter)
	if platform.proxy == nil {
		d.mu.Unlock()
		return nil, managedIssue("storage_unavailable")
	}
	manager, _ := d.cores.manager.(*corestore.Manager)
	dirs := d.dirs
	proxy := managedProxyRuntime{}
	if d.hasProxy() || d.proxy.expectRecord {
		proxy.warning = managedIssue("proxy_recovery_required")
		proxy.warning.Cause = d.proxy.warning.Code
		proxy.expectRecord = d.proxy.expectRecord
		d.proxy = proxyRuntime{}
	}
	d.ops.exclusive = true
	load := sync.OnceValue(func() *ManagedCoordinator {
		m := &ManagedCoordinator{cursor: ManagedCursor{Generation: catalog.NewID()}, opts: s.options, platform: platform, proxy: proxy, tunDir: dirs.State}
		if m.opts.Now == nil {
			m.opts.Now = time.Now
		}
		var registry *corestore.Registry
		if manager != nil {
			registry = manager.Managed()
			m.registry = registry
		}
		m.engine = engine.New(registry, m.platformHooks(m.opts.Hooks))
		// The legacy opener already attempted proxy recovery. Detect residual
		// TUN records read-only and require explicit CleanupTun in this bridge.
		m.readTun()
		if registry != nil {
			if p := registry.Recover(context.Background()); p.Code != "" {
				m.block(managedIssue("commit_unconfirmed"), true)
			}
		}
		m.openCatalog(filepath.Dir(dirs.Data))
		s.active.Store(m)
		return m
	})
	d.lock = &managedDesktopLock{d.lock, s, load}
	d.mu.Unlock()
	return load(), Issue{}
}

type ManagedRequest struct {
	Generation       string `json:"generation"`
	RequestID        uint64 `json:"requestId"`
	ExpectedRevision uint64 `json:"expectedRevision"`
}

func (r ManagedRequest) cursor() ManagedCursor {
	return ManagedCursor{r.Generation, r.ExpectedRevision}
}

type ManagedIssue struct {
	Code      string `json:"code"`
	Detail    string `json:"detail"`
	Status    int    `json:"status"`
	Retryable bool   `json:"retryable"`
	Hint      string `json:"hint"`
}
type ManagedResult[T any] struct {
	Generation string       `json:"generation"`
	RequestID  uint64       `json:"requestId"`
	Data       *T           `json:"data"`
	Issue      ManagedIssue `json:"issue"`
}

// Rebuild even nested issues from local tables. Never trust caller-supplied
// detail, hint, status, retry flags, or a backend's free-form error.
func publicIssue(p Issue) ManagedIssue {
	if p.Code == "" {
		return ManagedIssue{}
	}
	local := managedIssue(p.Code)
	switch p.Code {
	case "unavailable":
		local = Issue{Code: p.Code, Hint: "此功能尚不可用。"}
	case "source_unavailable":
		local.Hint = "无法获取订阅，请粘贴各来源的最新正文后重新预览。"
	default:
		if local.Code != p.Code {
			if i := (corestore.Issue{Code: corestore.Code(p.Code)}); i.LocalHint() != "" {
				local = Issue{Code: p.Code, Hint: i.LocalHint(), Retryable: i.Code == corestore.TimedOut || i.Code == corestore.RateLimited || i.Code == corestore.Unavailable || i.Code == corestore.InUse}
			} else if knownProxyCode(sysproxy.Code(p.Code)) {
				local = managedProxyIssue(sysproxy.Issue{Code: sysproxy.Code(p.Code)})
			} else if hint := (autostart.Issue{Code: autostart.Code(p.Code)}).LocalHint(); hint != "" {
				local = Issue{Code: p.Code, Hint: hint}
			}
		}
	}
	out := ManagedIssue{Code: local.Code, Hint: local.Hint, Retryable: local.Retryable}
	if knownProxyCode(sysproxy.Code(p.Cause)) {
		out.Detail = p.Cause
	}
	return out
}

func managedReply[T any](r ManagedRequest, data *T, p Issue) ManagedResult[T] {
	// Do not echo arbitrary generation input, even on admission failure.
	if !managedID.MatchString(r.Generation) {
		r.Generation = ""
	}
	if r.RequestID > catalog.MaxRevision {
		r.RequestID = 0
	}
	return ManagedResult[T]{r.Generation, r.RequestID, data, publicIssue(p)}
}

func managedCall[T any](s *ManagedService, r ManagedRequest, call func(*ManagedCoordinator) (T, Issue)) ManagedResult[T] {
	m := s.active.Load()
	if m == nil {
		return managedReply[T](r, nil, managedIssue("stale_generation"))
	}
	m.mu.Lock()
	cursor, closed := m.cursor, m.closed
	m.mu.Unlock()
	switch {
	case r.RequestID > catalog.MaxRevision || r.ExpectedRevision > catalog.MaxRevision:
		return managedReply[T](r, nil, managedIssue("input_limit"))
	case r.Generation != cursor.Generation || closed:
		return managedReply[T](r, nil, managedIssue("stale_generation"))
	case r.ExpectedRevision != cursor.Revision:
		return managedReply[T](r, nil, managedIssue("revision_conflict"))
	}
	v, p := call(m)
	if p.Code == "stale_generation" || p.Code == "revision_conflict" {
		return managedReply[T](r, nil, p)
	}
	return managedReply(r, &v, p)
}

// Reads without a coordinator job may overlap a stop, selection or save.
// A write, in contrast, can legitimately advance its own cursor.
func managedRead[T any](s *ManagedService, r ManagedRequest, read func(*ManagedCoordinator) (T, Issue)) ManagedResult[T] {
	return managedCall(s, r, func(m *ManagedCoordinator) (T, Issue) {
		v, p := read(m)
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.cursor.Generation != r.Generation || m.closed {
			return v, managedIssue("stale_generation")
		}
		if m.cursor.Revision != r.ExpectedRevision {
			return v, managedIssue("revision_conflict")
		}
		return v, p
	})
}

func managedChange(s *ManagedService, r ManagedRequest, call func(*ManagedCoordinator) Issue) ManagedResult[bool] {
	return managedCall(s, r, func(m *ManagedCoordinator) (bool, Issue) {
		p := call(m)
		return p.Code == "", p
	})
}
