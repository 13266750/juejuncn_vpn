package engine

import (
	"context"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/corestore"
)

func (s *Supervisor) launch(ctx context.Context, r *run, args []string, version, foreground bool) Problem {
	if ctx.Err() != nil || r.ctx.Err() != nil {
		return problem(Canceled)
	}
	out, errOut := &stream{}, &stream{}
	if version {
		out.kind = r.plan.Kind
		out.version = r.plan.Version
	}
	cmd := command{path: r.input.path, args: args, stdout: out, stderr: errOut}
	if foreground && r.plan.TUN {
		if s.hooks.BeforeTunResume == nil {
			return problem(OwnerUnknown)
		}
		cmd.beforeResume = func() bool { return s.hooks.BeforeTunResume(ctx, r.generation) }
	}
	p, code := s.backend.launch(ctx, cmd)
	if p == nil {
		if code == OK {
			code = LaunchFailed
		}
		return problem(code)
	}
	id := p.initialIdentity()
	gone, exit := context.WithCancel(context.Background())
	c := &child{process: p, id: id, done: make(chan struct{}), gone: gone, stdout: out, stderr: errOut}
	r.child = c
	r.foreground = foreground
	go func() {
		c.exit, c.waited = c.wait()
		var lines uint64
		if c.waited {
			c.stdout.flush()
			c.stderr.flush()
			lines = out.lines + errOut.lines
		}
		s.mu.Lock()
		close(c.done)
		exit()
		if foreground && s.current == r && s.view.Phase == Ready {
			s.setLocked(Stopping, problem(Exited))
		}
		s.log.append(Event{s.clock.now(), r.plan.Kind, s.view.Phase, code, lines})
		s.mu.Unlock()
	}()
	if id.image != r.input.path || id.pid == 0 || id.created == 0 {
		c.id = identity{}
		return problem(OwnerUnknown)
	}
	return problem(code)
}

func (s *Supervisor) shortCommand(parent context.Context, r *run, version bool) Problem {
	limit, timeout, failure := 10*time.Second, CheckTimeout, ConfigInvalid
	args := r.driver.Check(r.plan.Config)
	if version {
		limit, timeout, failure = 5*time.Second, VersionTimeout, VersionMismatch
		args = r.driver.InspectVersion()
	}
	ctx, cancel := s.clock.timeout(parent, limit)
	defer cancel()
	p := s.launch(ctx, r, args, version, false)
	if parent.Err() != nil || r.ctx.Err() != nil {
		return problem(Canceled)
	}
	if ctx.Err() != nil {
		return problem(timeout)
	}
	if p.Code != "" {
		return p
	}
	c := r.child
	select {
	case <-ctx.Done():
	case <-c.done:
	}
	if parent.Err() != nil || r.ctx.Err() != nil {
		return problem(Canceled)
	}
	if ctx.Err() != nil {
		return problem(timeout)
	}
	if !c.waited {
		return problem(OwnerUnknown)
	}
	c.close()
	r.child = nil
	if c.exit != 0 || version && !c.stdout.matched {
		return problem(failure)
	}
	return Problem{}
}

func (s *Supervisor) startup(ctx context.Context, r *run, candidate *corestore.Program) Problem {
	in, code := s.prepare(ctx, r.plan, candidate)
	r.input = in
	if ctx.Err() != nil || r.ctx.Err() != nil {
		return problem(Canceled)
	}
	if code != OK {
		return problem(code)
	}
	caps := r.driver.Capabilities(in.caps)
	if !caps.Verified || r.plan.Observe && !caps.ClashAPI && !caps.Stats || r.plan.TUN && !caps.TUN {
		return problem(Unsupported)
	}
	s.mu.Lock()
	s.view.Capabilities = caps
	s.mu.Unlock()
	if !s.phase(r, Checking) {
		return problem(Canceled)
	}
	if !in.verify(ctx) {
		return problem(IntegrityFailed)
	}
	if p := s.shortCommand(ctx, r, true); p.Code != "" {
		return p
	}
	if !in.verify(ctx) {
		return problem(IntegrityFailed)
	}
	if candidate != nil {
		return Problem{}
	}
	if p := s.shortCommand(ctx, r, false); p.Code != "" {
		return p
	}
	if !in.verify(ctx) {
		return problem(IntegrityFailed)
	}
	if !s.phase(r, Starting) {
		return problem(Canceled)
	}
	if p := s.CheckPorts(ctx, r.plan.Kind, r.plan.Ports, r.plan.Observe); p.Code != "" {
		return p
	}
	if p := s.backend.reserve(ctx, r.listeners); p.Code != "" {
		return p
	}
	if ctx.Err() != nil || r.ctx.Err() != nil {
		return problem(Canceled)
	}
	start, stop := s.clock.timeout(ctx, 20*time.Second)
	defer stop()
	if p := s.launch(start, r, r.driver.StartSpec(r.plan.Config), false, true); p.Code != "" {
		return p
	}
	if !s.phase(r, Probing) {
		return problem(Canceled)
	}
	// The first second is exclusively for process exit or cancellation.
	delay := time.Second
	backoff := 200 * time.Millisecond
	consecutive := 0
	for {
		select {
		case <-r.child.done:
			return problem(Exited)
		case <-start.Done():
			if ctx.Err() != nil {
				return problem(Canceled)
			}
			return problem(ProbeTimeout)
		case <-s.clock.after(delay):
		}
		p := s.probe(start, r)
		if ctx.Err() != nil || r.ctx.Err() != nil {
			return problem(Canceled)
		}
		if start.Err() != nil {
			return problem(ProbeTimeout)
		}
		if fatal(p.Code) {
			return p
		}
		if p.Code == OK {
			consecutive++
			if consecutive == 2 {
				return Problem{}
			}
		} else {
			consecutive = 0
		}
		delay = backoff
		backoff = min(2*backoff, time.Second)
	}
}

func (s *Supervisor) probe(parent context.Context, r *run) Problem {
	ctx, stop := s.clock.timeout(parent, 750*time.Millisecond)
	defer stop()
	unlink := context.AfterFunc(r.child.gone, stop)
	defer unlink()
	p := r.driver.Probe(ctx, s.backend, r.child, r.listeners)
	if r.child.exited() {
		return problem(Exited)
	}
	if parent.Err() != nil {
		return problem(Canceled)
	}
	if ctx.Err() != nil && !fatal(p.Code) {
		return problem(ProbeTimeout)
	}
	return p
}

func (s *Supervisor) wait(c *child, d time.Duration) bool {
	select {
	case <-c.done:
		return true
	case <-s.clock.after(d):
		return c.exited()
	}
}

// Never tear down the local service under a proxy the host failed to restore.
// On any uncertainty retain the handles and lease for an explicit Stop retry.
func (s *Supervisor) shutdown(r *run) Problem {
	if r.foreground && !r.restored {
		if s.hooks.BeforeStop(context.Background(), r.generation) != nil {
			return problem(ProxyRecoveryRequired)
		}
		r.restored = true
	}
	c := r.child
	if c == nil {
		return Problem{}
	}
	if !c.exited() && r.foreground {
		if !c.owns() && !c.exited() {
			return problem(OwnerUnknown)
		}
		if !c.exited() {
			r.driver.Stop(c.process)
			s.wait(c, 5*time.Second)
		}
	}
	if !c.exited() {
		if !c.owns() && !c.exited() {
			return problem(OwnerUnknown)
		}
		if !c.exited() && !c.terminateJob() && !c.exited() {
			return problem(OwnerUnknown)
		}
		if !s.wait(c, 3*time.Second) {
			return problem(StopTimeout)
		}
	}
	if !c.waited {
		return problem(OwnerUnknown)
	}
	if r.foreground {
		ctx, stop := s.clock.timeout(context.Background(), 3*time.Second)
		defer stop()
		rows, code := s.backend.sockets(ctx)
		if code != OK {
			return problem(OwnerUnknown)
		}
		for _, row := range rows {
			if row.pid == c.id.pid {
				return problem(CleanupPending)
			}
		}
		if s.hooks.AfterStop(ctx, r.generation) != nil || ctx.Err() != nil {
			return problem(CleanupPending)
		}
	}
	c.close()
	r.child = nil
	return Problem{}
}
