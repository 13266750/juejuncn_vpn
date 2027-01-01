package host

import (
	"context"
	"runtime"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/corestore"
	"github.com/13266750/juejuncn_vpn/internal/platform/autostart"
	"github.com/13266750/juejuncn_vpn/internal/platform/sysproxy"
	"github.com/13266750/juejuncn_vpn/internal/sidecar"
)

type loginManager interface {
	Status() (autostart.State, autostart.Issue)
	Enable() (autostart.State, autostart.Issue)
	Disable() (autostart.State, autostart.Issue)
}

type adapters struct {
	proxy     proxyManager
	login     loginManager
	listening func(context.Context, string, int) bool
	cores     func() (coreManager, corestore.Issue)
}

func nativeAdapters(state string) adapters {
	a := adapters{proxy: nativeProxy{sysproxy.New(state)}, login: autostart.New(), listening: loopbackListening}
	if runtime.GOOS == "windows" && runtime.GOARCH == "amd64" {
		a.cores = func() (coreManager, corestore.Issue) { return corestore.NewForExecutable() }
	}
	return a
}

// Business mutations keep the session's queue and adjacent-intent semantics.
// A platform transaction needs the whole interval from preflight to readback
// to itself. Conflicting commands get busy instead of replaying later.
// All admission accounting is protected by Service.mu, never held over I/O.
type operationGate struct {
	exclusive bool
	archive   bool
	probeDone <-chan struct{}
	applying  bool
	uploading *businessRun
	canceling bool
	count     int
	ctx       context.Context
	cancel    context.CancelFunc
	done      chan struct{}
}

// Only the explicit discard command may join its own exclusive upload.
// The two participants hold independent references until both return.
func (s *Service) admitCommand(op operation, b *businessRun) bool {
	if op == cancelRestore && s.ops.uploading == b && !s.ops.canceling && s.ops.ctx.Err() == nil {
		s.ops.canceling = true
		s.ops.count++
		return true
	}
	if !s.admit(op >= enableTun || s.hasProxy() && (op == connection || op == setRoute || op == deleteItems)) {
		return false
	}
	if op >= saveBackup {
		s.ops.archive = true
		s.ops.applying = op == applyRestore
		s.ops.probeDone = s.maintainArchive(s.ops.ctx, b)
	}
	return true
}

func (s *Service) admit(exclusive bool) bool {
	o := &s.ops
	if o.exclusive || o.count > 0 && (exclusive || o.ctx.Err() != nil) || s.closed || s.closing != "" {
		return false
	}
	if o.count == 0 {
		o.done = make(chan struct{})
		o.ctx, o.cancel = context.WithCancel(context.Background())
		o.exclusive = exclusive
	}
	o.count++
	return true
}

func (s *Service) finishOperation() {
	s.mu.Lock()
	defer s.mu.Unlock()
	// A picker handing off to an upload, and a simultaneous explicit
	// discard, share one probe loop. Join it before releasing the permit.
	if s.ops.count == 1 && s.ops.probeDone != nil {
		s.ops.cancel()
		done := s.ops.probeDone
		s.mu.Unlock()
		<-done
		s.mu.Lock()
	}
	s.ops.count--
	if s.ops.count == 0 {
		s.ops.cancel()
		close(s.ops.done)
		s.ops = operationGate{}
		s.scheduleRecovery()
	}
}

// Called with mu held and returns with mu held. The session stays attached
// when recovery fails, so the user can still inspect and repair the entry.
func (s *Service) prepareShutdown(confirm bool) Issue {
	if b := s.business; b != nil {
		b.preview = nil
	}
	if s.ops.count > 0 {
		done, failed := s.ops.done, s.proxy.failures
		s.ops.cancel()
		s.mu.Unlock()
		select {
		case <-done:
			s.mu.Lock()
		case <-time.After(12 * time.Second):
			s.mu.Lock()
			return issue(sidecar.Problem{Code: sidecar.ShutdownTimeout, Retryable: true})
		}
		// Do not automatically retry a just-failed restoration.
		if failed != s.proxy.failures {
			return s.proxy.warning
		}
	}
	if !confirm && s.hasProxy() {
		s.mu.Unlock()
		_, p := s.restoreProxy()
		s.mu.Lock()
		return p
	}
	return Issue{}
}

// Desktop settings and recovery remain available with no running sidecar.
// Generation checks still apply, including after a blocking platform call.
func platformCall[T any](s *Service, g string, q uint64, call func() (T, Issue)) Result[T] {
	s.mu.Lock()
	v := s.current()
	s.syncBusiness(v)
	out := Result[T]{Generation: s.generation(v), RequestID: q}
	if g != out.Generation || s.closed || s.closing != "" {
		out.Issue = outdated
	} else if s.job != nil && s.job.name != "refresh" || !s.admit(true) {
		out.Issue = busy
		out.Issue.Retryable = false
	}
	s.mu.Unlock()
	if out.Issue.Code != "" {
		return out
	}
	defer s.finishOperation()
	data, p := call()
	s.mu.Lock()
	defer s.mu.Unlock()
	v = s.current()
	s.syncBusiness(v)
	if g != s.generation(v) || s.closed || s.closing != "" {
		out.Issue = outdated
		return out
	}
	out.Data, out.Issue = &data, p
	return out
}

type AutostartState struct {
	Present bool `json:"present"`
	Enabled bool `json:"enabled"`
}

func loginView(v autostart.State, p autostart.Issue) (AutostartState, Issue) {
	state := AutostartState(v)
	if p.Code == "" {
		return state, Issue{}
	}
	switch p.Code {
	case autostart.InvalidExecutable, autostart.ReadFailed, autostart.RegisterFailed, autostart.UnregisterFailed,
		autostart.ExternalChange, autostart.ReadbackFailed, autostart.UnsupportedPlatform:
	default:
		p.Code = autostart.ReadFailed
	}
	return state, Issue{Code: string(p.Code), Hint: p.LocalHint(), OpenSettings: p.Code == autostart.ExternalChange}
}

func (s *Service) AutostartStatus(generation string, requestID uint64) Result[AutostartState] {
	return platformCall(s, generation, requestID, func() (AutostartState, Issue) {
		return loginView(s.platform.login.Status())
	})
}

func (s *Service) SetAutostart(generation string, requestID uint64, enabled bool) Result[AutostartState] {
	return platformCall(s, generation, requestID, func() (AutostartState, Issue) {
		s.mu.Lock()
		if s.restoreBlocked() {
			p := s.recovery.barrier()
			s.mu.Unlock()
			return AutostartState{}, p
		}
		s.mu.Unlock()
		if enabled {
			return loginView(s.platform.login.Enable())
		}
		return loginView(s.platform.login.Disable())
	})
}
