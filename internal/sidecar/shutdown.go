package sidecar

import (
	"context"
	"time"
)

// Shutdown disables restarts before requesting a stop. Concurrent callers
// share the request. After acceptance callers only wait for the child, even if
// a previous wait timed out. There is deliberately no force-kill fallback.
func (s *Supervisor) Shutdown(parent context.Context) error {
	began := time.Now()
	ctx, cancel := context.WithTimeout(parent, s.shutdown)
	defer cancel()
	s.mu.Lock()
	r := s.current
	if r == nil {
		s.mu.Unlock()
		return nil
	}
	if r.child == nil {
		s.retireLocked(r)
		record(&s.view, "shutdown", began, Problem{})
		s.mu.Unlock()
		return nil
	}
	if pending := r.stop; pending != nil {
		s.mu.Unlock()
		select {
		case <-pending.done:
			return pending.err
		case <-ctx.Done():
			return stopProblem(ctx)
		}
	}
	call := &stopCall{done: make(chan struct{}), cancel: cancel}
	r.stop = call
	if !r.stopping {
		r.stopStarted = began
	}
	r.stopping = true
	r.cancel()
	s.view.Phase = Stopping
	s.view.Stale = true
	record(&s.view, "shutdown", began, Problem{})
	v, api, accepted := s.view, r.api, r.accepted
	s.mu.Unlock()

	var p Problem
	if !accepted {
		p = s.requestStop(ctx, r, &v, api)
		accepted = p.Code == OK
	}
	if accepted {
		select {
		case <-r.done:
		case <-ctx.Done():
		}
	}
	if ctx.Err() != nil {
		p = stopProblem(ctx)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.current != r {
		// The wait handle is authoritative if the connection was closed by exit.
		call.err = nil
	} else {
		r.accepted = accepted
		r.api = nil
		r.stop = nil
		s.view.Phase = Failed
		s.view.APIReachable = false
		call.err = p
		record(&s.view, "shutdown", began, p)
	}
	close(call.done)
	return call.err
}

// A stop during startup may race the first listener. Retry only read-only
// observations within the stop budget. Never replay an uncertain write.
func (s *Supervisor) requestStop(ctx context.Context, r *run, v *Snapshot, api client) Problem {
	if api != nil {
		if code := s.verifyOwner(ctx, r.child.PID(), v.Preflight.Version); code != OK {
			return Problem{Code: code}
		}
	}
	for delay := 500 * time.Millisecond; api == nil; delay = nextDelay(delay) {
		var p Problem
		api, p = s.observe(ctx, v, r.child.PID(), nil)
		if api != nil {
			break
		}
		if !p.Retryable {
			return p
		}
		if !s.wait(ctx, delay) {
			return stopProblem(ctx)
		}
	}
	if ctx.Err() != nil {
		return stopProblem(ctx)
	}
	p := Normalize(api.Shutdown(ctx))
	if p.Code == Exiting {
		return Problem{}
	}
	return p
}

func stopProblem(ctx context.Context) Problem {
	if ctx.Err() == context.Canceled {
		return Problem{Code: Canceled}
	}
	return Problem{Code: ShutdownTimeout, Retryable: true}
}
