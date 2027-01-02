package host

import (
	"strconv"
	"sync"

	"github.com/13266750/juejuncn_vpn/internal/catalog"
	"github.com/13266750/juejuncn_vpn/internal/corestore"
	"github.com/13266750/juejuncn_vpn/internal/platform/autostart"
	"github.com/13266750/juejuncn_vpn/internal/platform/sysproxy"
)

// ManagedService is the only managed type registered with Wails. The coordinator,
// platform adapters, offer identities and storage handles stay on the Go side.
type ManagedService struct {
	coordinator *ManagedCoordinator
	quit        func()
	cores       managedCoreJobs
}

// NewManagedService shares the desktop coordinator and its one-shot quit callback.
func NewManagedService(coordinator *ManagedCoordinator, quit func()) *ManagedService {
	if quit == nil {
		quit = func() {}
	}
	return &ManagedService{coordinator: coordinator, quit: sync.OnceFunc(quit)}
}

// CloseDesktop is the native window and application quit path. Keep it off
// the Wails method set: only Exit may accept an exit request from the UI.
func CloseDesktop(s *ManagedService) error {
	if err := s.coordinator.Close(); err != nil {
		return err
	}
	s.quit()
	return nil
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
// detail, hint, retry flags, or a backend's free-form error.
func publicIssue(p Issue) ManagedIssue {
	if p.Code == "" {
		return ManagedIssue{}
	}
	local := managedIssue(p.Code)
	switch p.Code {
	case "unavailable":
		local = Issue{Code: p.Code, Hint: "此功能尚不可用。"}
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
	if status := sourceStatus(p.Status); status.failed() && status.Error() == p.Code {
		out.Status = p.Status
		out.Hint += " · HTTP " + strconv.Itoa(p.Status)
	}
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
	m := s.coordinator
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
