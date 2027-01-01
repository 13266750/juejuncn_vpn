package sidecar

import (
	"context"
	"sync"
	"time"
)

// Throne 1.5.0 can expose its local socket before it can service --health.
const startupHealthGrace = time.Second

// Supervisor controls at most one user-mode child. It never adopts a process.
// The caller keeps the UI instance lock until Shutdown has confirmed exit.
type Supervisor struct {
	mu                sync.Mutex
	view              Snapshot
	current           *run
	retries           retries
	backend           backend
	addr              string
	startup, shutdown time.Duration
	wait              func(context.Context, time.Duration) bool
}

// Each launch, including a pending delayed restart, has a distinct identity.
// A delayed read may only publish into its own run while it is still current.
type run struct {
	ctx         context.Context
	cancel      context.CancelFunc
	child       process
	healthAfter time.Time
	api         client
	access      *BusinessAccess
	querying    bool
	stopping    bool
	stopStarted time.Time
	accepted    bool
	stop        *stopCall
	done        chan struct{}
}

type stopCall struct {
	done   chan struct{}
	err    error
	cancel context.CancelFunc
}

func New(c Config) *Supervisor {
	if c.StartupTimeout <= 0 {
		c.StartupTimeout = 45 * time.Second
	}
	if c.ShutdownTimeout <= 0 {
		c.ShutdownTimeout = 10 * time.Second
	}
	cmd := newCommands(c)
	v := Snapshot{Phase: Stopped, Stale: true, UpdatedAt: time.Now()}
	if c.Installation.Path == "" {
		v.Phase = Uninstalled
		v.Problem = Problem{Code: NotInstalled}
	}
	return &Supervisor{backend: cmd, addr: cmd.addr, startup: c.StartupTimeout, shutdown: c.ShutdownTimeout, view: v, wait: wait}
}

func wait(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func (s *Supervisor) Snapshot() Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.view
}

// CanOperate rejects stale UI intents, even when a replacement is already ready.
func (s *Supervisor) CanOperate(generation uint64) bool {
	v := s.Snapshot()
	return v.Generation == generation && v.CanOperate()
}

func record(v *Snapshot, op string, began time.Time, p Problem) {
	v.UpdatedAt = time.Now()
	v.Problem = p
	v.Diagnostic = Diagnostic{At: v.UpdatedAt, Operation: op, ElapsedMS: v.UpdatedAt.Sub(began).Milliseconds(), Version: v.Version, Code: p.Code}
}

func (s *Supervisor) beginLocked() *run {
	ctx, cancel := context.WithCancel(context.Background())
	r := &run{ctx: ctx, cancel: cancel, done: make(chan struct{}), querying: true}
	s.current = r
	s.view = Snapshot{Phase: Starting, Stale: true, Generation: s.view.Generation + 1, UpdatedAt: time.Now()}
	return r
}

func (s *Supervisor) retireLocked(r *run) {
	r.cancel()
	if r.stop != nil {
		r.stop.cancel()
	}
	r.api = nil
	s.current = nil
	s.view = Snapshot{Phase: Stopped, Generation: s.view.Generation + 1, Stale: true, UpdatedAt: time.Now()}
	close(r.done)
}

// Start waits for the first launch's readiness check. A caller deadline stops
// waiting but does not terminate an already started process. After an early
// child exit, Snapshot reports the independent restart decision.
func (s *Supervisor) Start(ctx context.Context) error {
	s.mu.Lock()
	if s.current != nil {
		ready := s.view.CanOperate()
		s.mu.Unlock()
		if ready {
			return nil
		}
		return Problem{Code: Busy}
	}
	s.retries = retries{}
	r := s.beginLocked()
	s.mu.Unlock()
	return s.launch(ctx, r)
}

func (s *Supervisor) check(ctx context.Context) Check {
	out, exit, code := s.backend.probe(ctx, checkMode)
	if code != OK {
		return Check{Exit: exit, Code: code}
	}
	return ParseCheck(out, exit)
}

func (s *Supervisor) readinessContext(parent context.Context, r *run) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(parent, s.startup)
	stop := context.AfterFunc(r.ctx, cancel)
	return ctx, func() {
		stop()
		cancel()
	}
}

func (s *Supervisor) launch(parent context.Context, r *run) error {
	began := time.Now()
	ctx, cancel := s.readinessContext(parent, r)
	defer cancel()
	pre := s.check(ctx)
	code := pre.Code
	if ctx.Err() != nil {
		code = contextCode(ctx.Err())
	}
	if code == OK {
		switch {
		case pre.Instance == "unknown":
			code = OwnerUnknown
		case pre.Instance != "free":
			code = InstanceConflict
		case !SupportedVersion(pre.Version):
			code = Unsupported
		}
	}

	s.mu.Lock()
	if r != s.current {
		s.mu.Unlock()
		return Problem{Code: Canceled}
	}
	s.view.Preflight = pre
	s.view.Version, s.view.CoreVersion = pre.Version, pre.CoreVersion
	op := "check"
	if code == OK {
		op = "launch"
		r.child, code = s.backend.launch()
	}
	if code != OK {
		p := Problem{Code: code}
		s.current = nil
		r.cancel()
		close(r.done)
		s.view.Phase = Failed
		if code == NotInstalled {
			s.view.Phase = Uninstalled
		}
		record(&s.view, op, began, p)
		s.mu.Unlock()
		return p
	}
	// Use one deadline per child, even if Start is canceled and Refresh or
	// Shutdown takes over the first observation.
	r.healthAfter = time.Now().Add(startupHealthGrace)
	s.view.ProcessAlive = true
	record(&s.view, op, began, Problem{})
	s.mu.Unlock()
	go s.monitor(r)
	return s.poll(ctx, r, true)
}

func (s *Supervisor) monitor(r *run) {
	exit := r.child.Wait()
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.retireLocked(r)
	if r.stopping {
		_, code := ClassifyExit(exit)
		record(&s.view, "shutdown", r.stopStarted, Problem{Code: code})
		return
	}
	delay, p := s.retries.plan(exit, now)
	if delay > 0 {
		next := s.beginLocked()
		go func() {
			if s.wait(next.ctx, delay) {
				_ = s.launch(next.ctx, next)
			}
		}()
	} else if p.Code != OK && p.Code != InstanceConflict {
		s.view.Phase = Failed
	}
	record(&s.view, "exit", now, p)
}

// Refresh rechecks the same child once, e.g. after resume or a startup timeout.
// Calling it while another probe is in flight does not queue an obsolete read.
func (s *Supervisor) Refresh(ctx context.Context) error {
	return s.refresh(ctx, nil)
}

// RefreshLease probes during long archive transfers. Keep the last good
// reading usable only until its ordinary freshness limit. A failed probe
// still revokes the lease in poll, exactly as for an explicit Refresh.
func (s *Supervisor) RefreshLease(ctx context.Context, generation uint64) error {
	return s.refresh(ctx, &generation)
}

func (s *Supervisor) refresh(parent context.Context, lease *uint64) error {
	s.mu.Lock()
	r := s.current
	if r == nil || r.child == nil {
		s.mu.Unlock()
		return Problem{Code: Inactive}
	}
	if r.stopping || r.querying {
		s.mu.Unlock()
		return Problem{Code: Busy}
	}
	if lease != nil && (r.access == nil || s.view.Generation != *lease || !s.view.CanOperate()) {
		s.mu.Unlock()
		return Problem{Code: StaleGeneration}
	}
	r.querying = true
	if lease == nil {
		s.view.Stale = true
	}
	s.mu.Unlock()
	ctx, cancel := s.readinessContext(parent, r)
	defer cancel()
	return s.poll(ctx, r, false)
}

func (s *Supervisor) poll(ctx context.Context, r *run, retry bool) error {
	delay := 500 * time.Millisecond
	var last Code
	for {
		began := time.Now()
		s.mu.Lock()
		if s.current != r || r.stopping {
			s.mu.Unlock()
			return Problem{Code: ChildExited}
		}
		v, api := s.view, r.api
		s.mu.Unlock()

		api, p := s.observe(ctx, &v, r, api)
		if ctx.Err() != nil {
			if p.Code != TimedOut && p.Code != Canceled {
				last = p.Code
			}
			p = Problem{Code: contextCode(ctx.Err()), Detail: last}
			if p.Code == TimedOut && retry {
				p.Code = StartupTimeout
			}
		}
		again := p.Retryable && retry
		v.Stale = true
		switch {
		case p.Code == OK:
			v.Phase = Ready
			v.Stale = false
		case p.Code == DegradedState || p.Code == CoreDown && api != nil:
			v.Phase = Degraded
			v.Stale = false
		case again:
			v.Phase = Starting
		default:
			v.Phase = Failed
		}
		record(&v, "readiness", began, p)
		s.mu.Lock()
		if s.current != r || r.stopping {
			s.mu.Unlock()
			return Problem{Code: ChildExited}
		}
		// A stream can invalidate the client while Refresh is reading it.
		if s.view.Generation != v.Generation {
			r.querying = false
			s.mu.Unlock()
			return Problem{Code: StaleGeneration}
		}
		if api == nil && r.access != nil {
			r.access.cancel()
			r.access = nil
			// There is no longer a client to compare stream instances with.
			// Invalidate the host's old job IDs before the next authentication.
			v.Generation++
		}
		s.view = v
		r.api = api
		r.querying = again
		s.mu.Unlock()
		if !again {
			if v.Phase == Failed {
				return p
			}
			return nil
		}
		last = p.Code
		s.wait(ctx, delay)
		delay = nextDelay(delay)
	}
}

func (s *Supervisor) observe(ctx context.Context, v *Snapshot, r *run, api client) (client, Problem) {
	v.APIReachable = false
	v.Degraded = ""
	if remaining := time.Until(r.healthAfter); remaining > 0 {
		s.wait(ctx, remaining)
	}
	if ctx.Err() != nil {
		return api, Problem{Code: contextCode(ctx.Err())}
	}
	out, exit, code := s.backend.probe(ctx, healthMode)
	if code != OK {
		return nil, Problem{Code: code}
	}
	h := ParseHealth(out, exit)
	v.Health = h
	v.Degraded = h.Degraded
	switch h.Code {
	case OK, Unhealthy: // A ready but unhealthy instance may still support safe shutdown.
	case NoAnswer, HealthStarting, ListenRetrying, AddressMissing:
		return nil, Problem{Code: h.Code, Retryable: true}
	default:
		return nil, Problem{Code: h.Code}
	}
	if api == nil {
		// A competing process can win the data-dir lock after preflight.
		// Cross-check the post-launch owner and listener before authentication.
		if code := s.verifyOwner(ctx, r.child.PID(), v.Preflight.Version); code != OK {
			return nil, Problem{Code: code}
		}
		api, code = s.backend.connect()
		if code != OK {
			return nil, Problem{Code: code, Retryable: code == KeyMissing}
		}
	}
	status, err := api.Status(ctx)
	if err != nil {
		p := Normalize(err)
		v.APIReachable = p.Status != 0
		return nil, p
	}
	p := project(v, status)
	switch p.Code {
	case OK, DegradedState, CoreDown, Unhealthy:
		return api, p
	default:
		return nil, p
	}
}

func (s *Supervisor) verifyOwner(ctx context.Context, pid int, preflightVersion string) Code {
	check := s.check(ctx)
	if check.Code != OK {
		return check.Code
	}
	if !SupportedVersion(check.Version) || check.Version != preflightVersion {
		return Unsupported
	}
	if check.Instance != "running" || check.pid != pid || pid <= 0 || check.listener != s.addr {
		return OwnerUnknown
	}
	return OK
}
