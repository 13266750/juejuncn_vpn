// Package host coordinates one desktop session. Only Service is bound to Wails.
package host

import (
	"context"
	"errors"
	"io"
	"sync"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/local"
	"github.com/13266750/juejuncn_vpn/internal/sidecar"
)

type supervisor interface {
	Snapshot() sidecar.Snapshot
	Start(context.Context) error
	Refresh(context.Context) error
	RefreshLease(context.Context, uint64) error
	CanOperate(uint64) bool
	Shutdown(context.Context) error
}

// Desktop callbacks live on the native side of the binding boundary.
type Desktop struct {
	Pick           func() (string, error)
	SaveBackup     func() (string, error)
	OpenRestore    func() (string, error)
	Quit           func()
	ManagementPort uint16
}

type Service struct {
	mu                sync.Mutex
	desktop           Desktop
	lock              io.Closer
	dirs              local.Dirs
	discover          func(string, string) sidecar.Discovery
	create            func(sidecar.Config) supervisor
	installation      sidecar.Discovery
	source            string
	epoch             uint64
	supervisor        supervisor
	job               *job
	closing           string
	closed            bool
	notice            Issue
	noticeGeneration  string
	history           []Entry
	historyGeneration string
	discoveredAt      time.Time
	discoveryMS       int64
	openBusiness      sessionFactory
	lastOpen          string
	business          *businessRun
	releasing         bool
	draining          chan struct{}
	reverify          string
	platform          adapters
	cores             coreRuntime
	ops               operationGate
	proxy             proxyRuntime
	backupWarning     Issue
	recovery          *restoreRecovery
}

type job struct {
	name   string
	cancel context.CancelFunc
	done   chan struct{}
}

func Open(dirs local.Dirs, desktop Desktop) (*Service, error) {
	return openService(dirs, desktop, sidecar.Discover, func(c sidecar.Config) supervisor { return sidecar.New(c) }, nativeAdapters)
}

func openService(dirs local.Dirs, desktop Desktop, discover func(string, string) sidecar.Discovery, create func(sidecar.Config) supervisor, makeAdapters func(string) adapters) (*Service, error) {
	if err := dirs.Ensure(); err != nil {
		return nil, err
	}
	lock, err := local.Acquire(dirs.State)
	if err != nil {
		return nil, err
	}
	s := &Service{lock: lock, dirs: dirs, desktop: desktop, discover: discover, create: create, platform: makeAdapters(dirs.State)}
	s.recovered(s.platform.proxy.RecoverOnStartup())
	began := time.Now()
	s.initCores()
	d, source, p := s.discoverPreferred("", "standard")
	s.install(d, source, began, p)
	return s, nil
}

// An installation is never replaced while a child or scheduled restart exists.
// Keep the original checked file identities through user confirmation and launch.
func (s *Service) install(d sidecar.Discovery, source string, began time.Time, problem Issue) {
	s.retireBusiness()
	s.reverify = ""
	if d.State == sidecar.Found && len(d.Candidates) != 1 {
		d = sidecar.Discovery{State: sidecar.Rejected, Reason: sidecar.InvalidInstall}
	}
	s.epoch++
	s.supervisor = nil
	s.cores.problem = problem
	s.notice = Issue{}
	s.installation, s.source, s.discoveredAt = d, source, time.Now()
	s.discoveryMS = s.discoveredAt.Sub(began).Milliseconds()
}

func (s *Service) idle(v sidecar.Snapshot) bool {
	return !s.closed && s.closing == "" && s.job == nil && !v.ProcessAlive && v.Phase != sidecar.Starting && v.Phase != sidecar.Stopping
}

func (s *Service) guard(generation string, v sidecar.Snapshot) Issue {
	if generation != s.generation(v) {
		return outdated
	}
	if s.closed || s.closing != "" || s.job != nil {
		return busy
	}
	return Issue{}
}

func (s *Service) ChooseCandidate(generation string, index int) Issue {
	s.mu.Lock()
	defer s.mu.Unlock()
	v := s.current()
	if p := s.guard(generation, v); p.Code != "" {
		return p
	}
	d := s.installation
	if s.ops.exclusive || !s.idle(v) || d.State != sidecar.Multiple || index < 0 || index >= len(d.Candidates) {
		return outdated
	}
	s.install(sidecar.Discovery{State: sidecar.Found, Candidates: []sidecar.Installation{d.Candidates[index]}}, "standard", time.Now(), Issue{})
	return Issue{}
}

// Both discovery and the native file dialog may block. A close request is
// refused while the dialog owns the window, without blocking snapshot reads.
func (s *Service) discoverInstallation(generation string, mode string) Issue {
	s.mu.Lock()
	v := s.current()
	if p := s.guard(generation, v); p.Code != "" {
		s.mu.Unlock()
		return p
	}
	if s.ops.exclusive || !s.idle(v) {
		s.mu.Unlock()
		return busy
	}
	var selected string
	var err error
	source := "standard"
	if mode == "refresh" && s.installation.State == sidecar.Found && s.source != "managed" {
		selected = s.installation.Candidates[0].Path
		source = s.source
	}
	s.job = &job{name: "discover"}
	s.mu.Unlock()
	if mode == "pick" {
		source = "manual"
		selected, err = s.desktop.Pick()
	}
	began := time.Now()
	var result sidecar.Discovery
	var p Issue
	if mode != "pick" {
		result, source, p = s.discoverPreferred(selected, source)
	} else if selected != "" && err == nil {
		result = s.discoverExact(selected)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.job = nil
	if err != nil {
		return Issue{Code: "picker_failed", Hint: "无法打开选择窗口，请重试。"}
	}
	if mode != "pick" || selected != "" {
		s.install(result, source, began, p)
	}
	return p
}

func (s *Service) SetInstallation(generation string) Issue {
	return s.discoverInstallation(generation, "pick")
}

func (s *Service) Rediscover(generation string) Issue {
	return s.discoverInstallation(generation, "scan")
}

// Start is explicit confirmation of the sole candidate. No launch on discovery.
func (s *Service) Start(generation string) Issue {
	s.mu.Lock()
	defer s.mu.Unlock()
	v := s.current()
	if p := s.guard(generation, v); p.Code != "" {
		return p
	}
	if s.ops.exclusive || !s.idle(v) {
		return busy
	}
	d := s.installation
	if d.State != sidecar.Found || len(d.Candidates) != 1 {
		if s.cores.problem.Code != "" {
			return s.cores.problem
		}
		return issue(sidecar.Problem{Code: d.Reason})
	}
	if s.supervisor == nil {
		s.supervisor = s.create(sidecar.Config{Installation: d.Candidates[0], DataDir: s.dirs.Data, Port: s.desktop.ManagementPort})
	}
	s.begin("start", s.supervisor.Start)
	return Issue{}
}

func (s *Service) Refresh(generation string) Issue {
	s.mu.Lock()
	v := s.current()
	if s.idle(v) {
		s.mu.Unlock()
		return s.discoverInstallation(generation, "refresh")
	}
	defer s.mu.Unlock()
	if p := s.guard(generation, v); p.Code != "" {
		return p
	}
	if !s.canRefresh(v) {
		return issue(sidecar.Problem{Code: sidecar.Inactive})
	}
	if s.ops.exclusive {
		return busy
	}
	s.begin("refresh", s.supervisor.Refresh)
	return Issue{}
}

func (s *Service) canRefresh(v sidecar.Snapshot) bool {
	if b := s.business; b != nil && b.api == nil && b.problem.Code == "" {
		return false // Do not invalidate readiness between reservation and Open.
	}
	return v.ProcessAlive && v.Phase != sidecar.Starting && v.Phase != sidecar.Stopping && v.Diagnostic.Operation != "shutdown"
}

func (s *Service) begin(name string, run func(context.Context) error) {
	ctx, cancel := context.WithCancel(context.Background())
	j := &job{name: name, cancel: cancel, done: make(chan struct{})}
	s.notice = Issue{}
	s.job = j
	go func() {
		defer cancel()
		// The supervisor publishes authoritative failure/restart information.
		// Never turn an early exit from the old run into an error in the new one.
		err := run(ctx)
		s.mu.Lock()
		defer s.mu.Unlock()
		s.job = nil
		close(j.done)
		v := s.current()
		var p sidecar.Problem
		if s.closing == "" && errors.As(err, &p) && p.Code == sidecar.Busy && v.Phase != sidecar.Starting {
			s.remember(v, issue(p))
		}
		s.syncBusiness(v)
		if name == "refresh" && err == nil && v.CanOperate() && s.business != nil {
			s.watchEvents(s.business)
		}
	}()
}

// Cancels local readiness checks only. The supervisor retains the child.
func (s *Service) CancelWait(generation string) Issue {
	s.mu.Lock()
	defer s.mu.Unlock()
	v := s.current()
	if generation != s.generation(v) {
		return outdated
	}
	if s.job == nil || s.job.name != "start" || !v.ProcessAlive || s.closing != "" {
		return busy
	}
	s.job.cancel()
	return Issue{}
}

func (s *Service) Stop(generation string) Issue { return s.shutdown(false, generation, false) }
func (s *Service) Exit() Issue                  { return s.shutdown(true, "", false) }

func (s *Service) shutdown(exit bool, generation string, confirm bool) Issue {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return Issue{}
	}
	v := s.current()
	if confirm && (generation != s.generation(v) || !exit || !s.proxy.warning.ConfirmExit || s.ops.count != 0) {
		s.mu.Unlock()
		return outdated
	}
	if !exit && (generation != s.generation(v) || v.CanOperate() && !s.supervisor.CanOperate(v.Generation)) {
		s.mu.Unlock()
		return outdated
	}
	if s.closing != "" || s.job != nil && s.job.cancel == nil {
		s.mu.Unlock()
		return busy
	}
	if !exit && s.idle(v) && !s.hasProxy() {
		s.mu.Unlock()
		return issue(sidecar.Problem{Code: sidecar.Inactive})
	}
	s.closing = "stop"
	if exit {
		s.closing = "exit"
	}
	s.notice = Issue{}
	// Revoke admission first, then join any in-flight mode transaction.
	// Keep the lease, streams and child alive until recovery is confirmed.
	errIssue := s.prepareShutdown(confirm)
	if errIssue.Code != "" {
		s.closing = ""
		s.remember(s.current(), errIssue)
		s.syncBusiness(s.current())
		s.mu.Unlock()
		return errIssue
	}
	j, sup := s.job, s.supervisor
	// Stop leaves the independent download running. On exit, cancel only
	// after proxy recovery and join cleanup before releasing the instance lock.
	var download *job
	if exit && s.cores.download != nil {
		download = s.cores.download
		download.cancel()
	}
	if s.restoreBlocked() {
		s.recovery.view.State = "verification_pending"
	}
	s.recovery.stopWaiting()
	s.reverify = ""
	s.retireBusiness()
	drained := s.draining
	s.mu.Unlock()

	// Join even a not-yet-scheduled Start before Shutdown. Otherwise a late
	// Start could create a child after a successful no-op Shutdown.
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	var err error
	if j != nil {
		j.cancel()
		select {
		case <-j.done:
		case <-ctx.Done():
			err = sidecar.Problem{Code: sidecar.ShutdownTimeout, Retryable: true}
		}
	}
	if err == nil && drained != nil {
		select {
		case <-drained:
		case <-ctx.Done():
			err = sidecar.Problem{Code: sidecar.ShutdownTimeout, Retryable: true}
		}
	}
	if err == nil && sup != nil {
		err = sup.Shutdown(ctx)
		if err == nil {
			after := sup.Snapshot()
			if after.ProcessAlive || after.Phase == sidecar.Starting || after.Phase == sidecar.Stopping {
				err = sidecar.Problem{Code: sidecar.OwnerUnknown}
			}
		}
	}
	if err == nil && download != nil {
		select {
		case <-download.done:
		case <-ctx.Done():
			err = sidecar.Problem{Code: sidecar.ShutdownTimeout, Retryable: true}
		}
	}

	s.mu.Lock()
	s.closing = ""
	if err != nil {
		var p sidecar.Problem
		if !errors.As(err, &p) || p.Code == sidecar.OK {
			p = sidecar.Problem{Code: sidecar.OwnerUnknown}
		}
		result := issue(p)
		s.remember(s.current(), result)
		s.mu.Unlock()
		return result
	}
	if !exit {
		s.mu.Unlock()
		return Issue{}
	}
	// Surface a cleanup failure from this exit's cancellation before the
	// window disappears. A later explicit exit need not cancel it again.
	if p := s.cores.progress.Issue; download != nil && p.Code == "cleanup_failed" {
		s.remember(s.current(), p)
		s.mu.Unlock()
		return p
	}
	if s.lock.Close() != nil {
		result := Issue{Code: "lock_release_failed", Hint: "无法确认实例锁已释放，请检查本地状态目录。"}
		s.remember(s.current(), result)
		s.mu.Unlock()
		return result
	}
	s.closed = true
	s.mu.Unlock()
	s.desktop.Quit()
	return Issue{}
}
