package engine

import (
	"context"
	"crypto/rand"
	"sync"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/corestore"
)

// Hooks run without the supervisor mutex. The host restores only its own
// proxy before shutdown and confirms platform cleanup after verified exit.
type Hooks struct {
	// BeforeTunResume runs only for the identified, still-suspended foreground
	// child. Version and configuration checks cannot open a creation window.
	BeforeTunResume func(context.Context, string) bool
	BeforeStop      func(context.Context, string) error
	AfterStop       func(context.Context, string) error
	// Called outside the mutex on the first failed monitor probe, even
	// when the process is allowed to recover before the next probe.
	EntryLost func(generation string)
}

type Supervisor struct {
	mu      sync.Mutex
	view    Snapshot
	current *run
	store   *corestore.Registry
	hooks   Hooks
	backend backend
	clock   clock
	prepare func(context.Context, Plan, *corestore.Program) (input, Code)
	log     eventLog
}

type completion struct {
	done   chan struct{}
	result Problem
}

type run struct {
	plan                 Plan
	generation           string
	driver               Driver
	listeners            []Listener
	ctx                  context.Context
	cancel               context.CancelFunc
	started              chan Problem
	wake                 chan struct{}
	refresh              *completion
	finished             *completion
	input                input
	child                *child
	foreground, restored bool
}

func New(store *corestore.Registry, hooks Hooks) *Supervisor {
	s := &Supervisor{store: store, hooks: hooks, backend: native{}, clock: wallClock{},
		view: Snapshot{Phase: Stopped, Stale: true, Generation: rand.Text()}}
	s.prepare = s.open
	return s
}

func (s *Supervisor) Snapshot() Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.view
}

func (s *Supervisor) CanOperate(generation string) bool {
	v := s.Snapshot()
	return v.CanOperate() && v.Generation == generation
}

func (s *Supervisor) Idle() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.current == nil && (s.view.Phase == Stopped || s.view.Phase == Failed)
}

func (s *Supervisor) setLocked(phase Phase, p Problem) {
	s.view.Phase = phase
	s.view.Problem = p
	s.view.Stale = phase != Ready || p.Code != ""
	if s.view.Stale {
		s.view.Evidence = EntryEvidence{}
	}
	s.log.append(Event{s.clock.now(), s.view.Kind, phase, p.Code, 0})
}

func (s *Supervisor) phase(r *run, phase Phase) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.current != r || r.ctx.Err() != nil {
		return false
	}
	s.setLocked(phase, Problem{})
	return true
}

// CheckPorts is a read-only preview. Actual exclusive binds are repeated
// immediately before the foreground launch.
func (s *Supervisor) CheckPorts(ctx context.Context, k Kind, ports Ports, observe bool) Problem {
	want, p := ports.Listeners(k, observe)
	if p.Code != "" {
		return p
	}
	rows, code := s.backend.sockets(ctx)
	if code != "" {
		return problem(code)
	}
	for _, row := range rows {
		for _, l := range want {
			if row.port == l.Port {
				return l.problem(PortInUse)
			}
		}
	}
	return Problem{}
}

func (s *Supervisor) Start(ctx context.Context, p Plan) Problem {
	if p.Revision == 0 || p.Revision > 1<<53-1 || s.hooks.BeforeStop == nil || s.hooks.AfterStop == nil {
		return problem(InvalidPlan)
	}
	return s.begin(ctx, p, nil)
}

// InspectVersion can be used directly in corestore.SelectionGate. It uses
// the very same slot and job isolation as a full launch.
func (s *Supervisor) InspectVersion(ctx context.Context, p corestore.Program) corestore.Issue {
	result := s.begin(ctx, Plan{Kind: p.Kind(), Version: p.Version()}, &p)
	var code corestore.Code
	switch result.Code {
	case OK:
		return corestore.Issue{}
	case Canceled:
		code = corestore.Canceled
	case Busy:
		code = corestore.Busy
	case StopTimeout, OwnerUnknown, CleanupPending, ProxyRecoveryRequired:
		code = corestore.RecoveryRequired
	default:
		code = corestore.InspectionFailed
	}
	i := corestore.Issue{Code: code, Retryable: code == corestore.Busy}
	i.Hint = i.LocalHint()
	return i
}

func (s *Supervisor) begin(ctx context.Context, plan Plan, candidate *corestore.Program) Problem {
	want, p := plan.Ports.Listeners(plan.Kind, plan.Observe)
	if p.Code != "" || !corestore.ValidVersion(plan.Version) {
		return problem(InvalidPlan)
	}
	if ctx.Err() != nil {
		return problem(Canceled)
	}
	s.mu.Lock()
	if s.current != nil {
		code := Busy
		if s.view.Phase == RecoveryRequired {
			code = s.view.Problem.Code
		}
		s.mu.Unlock()
		return problem(code)
	}
	lifetime, cancel := context.WithCancel(context.Background())
	r := &run{plan: plan, driver: driver(plan.Kind), generation: rand.Text(), listeners: want, ctx: lifetime, cancel: cancel,
		started: make(chan Problem, 1), wake: make(chan struct{}, 1), finished: &completion{done: make(chan struct{})}}
	s.current = r
	s.view = Snapshot{Generation: r.generation, Revision: plan.Revision, Kind: plan.Kind, Version: plan.Version}
	s.setLocked(Preparing, Problem{})
	s.mu.Unlock()
	go s.supervise(ctx, r, candidate)
	return <-r.started
}

// The run goroutine alone launches, probes and stops. A canceled Start can
// never orphan a process. The caller's context detaches once Ready commits.
func (s *Supervisor) supervise(parent context.Context, r *run, candidate *corestore.Program) {
	ctx, cancel := context.WithCancel(parent)
	unlink := context.AfterFunc(r.ctx, cancel)
	result := s.startup(ctx, r, candidate)
	if ctx.Err() != nil || r.ctx.Err() != nil {
		result = problem(Canceled)
	}
	ready := result.Code == OK && candidate == nil
	if ready {
		s.mu.Lock()
		switch {
		case ctx.Err() != nil || r.ctx.Err() != nil:
			result = problem(Canceled)
		case r.child.exited():
			result = problem(Exited)
		case !r.child.owns():
			result = problem(OwnerUnknown)
		default:
			s.readyLocked(r)
			r.started <- Problem{}
		}
		ready = result.Code == OK
		s.mu.Unlock()
	}
	unlink()
	cancel()
	if ready {
		result = s.monitor(r)
	}
	stopProblem := s.finish(r, result)
	if !ready {
		if stopProblem.Code != "" {
			result = stopProblem
		}
		r.started <- result
	}
}

func (s *Supervisor) readyLocked(r *run) {
	s.setLocked(Ready, Problem{})
	evidence := EntryEvidence{Generation: r.generation, Revision: r.plan.Revision, Kind: r.plan.Kind, Version: r.plan.Version, VerifiedAt: s.clock.now()}
	for _, l := range r.listeners {
		switch l.Purpose {
		case HTTP:
			evidence.HTTP = l.Port
		case SOCKS:
			evidence.SOCKS = l.Port
		case Mixed:
			evidence.HTTP = l.Port
			evidence.SOCKS = l.Port
		}
	}
	s.view.Evidence = evidence
}

func await(ctx context.Context, c *completion) Problem {
	select {
	case <-ctx.Done():
		return problem(Canceled)
	case <-c.done:
		return c.result
	}
}

// Concurrent manual refreshes share the monitor's in-flight observation.
func (s *Supervisor) Refresh(ctx context.Context, generation string) Problem {
	s.mu.Lock()
	r := s.current
	if r == nil || generation != r.generation || s.view.Phase != Ready || r.ctx.Err() != nil {
		s.mu.Unlock()
		return problem(StaleGeneration)
	}
	if r.refresh == nil {
		r.refresh = &completion{done: make(chan struct{})}
		r.wake <- struct{}{}
	}
	c := r.refresh
	s.mu.Unlock()
	return await(ctx, c)
}

func (s *Supervisor) completeRefreshLocked(r *run, p Problem) {
	if r.refresh != nil {
		r.refresh.result = p
		close(r.refresh.done)
		r.refresh = nil
	}
}

func (s *Supervisor) monitor(r *run) Problem {
	failures := 0
	for {
		select {
		case <-r.ctx.Done():
			return problem(Canceled)
		case <-r.child.done:
			return problem(Exited)
		case <-s.clock.after(5 * time.Second):
		case <-r.wake:
		}
		s.mu.Lock()
		if r.refresh == nil {
			r.refresh = &completion{done: make(chan struct{})}
		}
		// A timer and the first manual request may have become ready together.
		select {
		case <-r.wake:
		default:
		}
		s.mu.Unlock()
		p := s.probe(r.ctx, r)
		s.mu.Lock()
		switch {
		case r.ctx.Err() != nil:
			p = problem(Canceled)
		case r.child.exited():
			p = problem(Exited)
		case p.Code == OK:
			failures = 0
			s.readyLocked(r)
		default:
			failures++
			s.setLocked(Ready, p)
		}
		s.completeRefreshLocked(r, p)
		s.mu.Unlock()
		if failures == 1 && p.Code != OK && p.Code != Canceled && s.hooks.EntryLost != nil {
			s.hooks.EntryLost(r.generation)
		}
		if p.Code == Canceled || fatal(p.Code) || failures >= 3 {
			return p
		}
	}
}

// Stop cancels any pending startup or probe. Cancellation of the caller's
// wait does not cancel restoration or release the run's exclusive slot.
func (s *Supervisor) Stop(ctx context.Context) Problem {
	s.mu.Lock()
	r := s.current
	if r == nil {
		s.mu.Unlock()
		return Problem{}
	}
	if s.view.Phase == RecoveryRequired {
		r.finished = &completion{done: make(chan struct{})}
		s.setLocked(Stopping, Problem{})
		go s.finish(r, Problem{})
	} else if s.view.Phase != Stopping {
		r.cancel()
		s.view.Generation = rand.Text()
		s.setLocked(Stopping, Problem{})
	}
	c := r.finished
	s.mu.Unlock()
	return await(ctx, c)
}

func (s *Supervisor) finish(r *run, cause Problem) Problem {
	s.mu.Lock()
	r.cancel()
	if s.view.Generation == r.generation {
		s.view.Generation = rand.Text()
	}
	s.setLocked(Stopping, cause)
	s.completeRefreshLocked(r, problem(Canceled))
	s.mu.Unlock()
	p := s.shutdown(r)
	if p.Code == OK && r.input.release != nil {
		r.input.release()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if p.Code != OK {
		s.setLocked(RecoveryRequired, p)
	} else {
		s.current = nil
		if cause.Code == OK || cause.Code == Canceled {
			s.setLocked(Stopped, Problem{})
		} else {
			s.setLocked(Failed, cause)
		}
	}
	r.finished.result = p
	close(r.finished.done)
	return p
}
