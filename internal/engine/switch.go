package engine

import (
	"context"
	"slices"
)

// VerifyListener rechecks a single expected listener without sending any
// traffic or changing the supervisor state. Optional statistics listeners
// must actually exist before use, even though readiness tolerates absence.
func (s *Supervisor) VerifyListener(ctx context.Context, generation string, want Listener) bool {
	s.mu.Lock()
	r := s.current
	if r == nil || r.generation != generation || !s.view.CanOperate() || !slices.Contains(r.listeners, want) || !r.child.owns() {
		s.mu.Unlock()
		return false
	}
	pid := r.child.id.pid
	s.mu.Unlock()

	rows, code := s.backend.sockets(ctx)
	if code != OK {
		return false
	}
	found := false
	for _, row := range rows {
		if row.port == want.Port {
			if found || row.pid != pid || row.ip != localIP {
				return false
			}
			found = true
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return found && ctx.Err() == nil && s.current == r && s.view.CanOperate() && s.view.Generation == generation && r.child.owns()
}

// CheckSwitchPorts is a read-only preview. Only listeners of this exact
// ready generation can be reused. Start still checks and reserves all ports.
func (s *Supervisor) CheckSwitchPorts(ctx context.Context, generation string, k Kind, ports Ports, observe bool) Problem {
	if generation == "" {
		return s.CheckPorts(ctx, k, ports, observe)
	}
	want, p := ports.Listeners(k, observe)
	if p.Code != OK {
		return p
	}
	s.mu.Lock()
	r := s.current
	if r == nil || r.generation != generation || !s.view.CanOperate() {
		s.mu.Unlock()
		return problem(StaleGeneration)
	}
	pid := r.child.id.pid
	s.mu.Unlock()

	rows, code := s.backend.sockets(ctx)
	if code != OK {
		return problem(code)
	}
	if !s.CanOperate(generation) {
		return problem(StaleGeneration)
	}
	reusable := make(map[uint16]Purpose)
	for _, l := range r.listeners {
		reusable[l.Port] = l.Purpose
	}
	for _, row := range rows {
		if row.pid == pid && row.ip == localIP && reusable[row.port] != "" {
			delete(reusable, row.port)
			continue
		}
		for _, l := range want {
			if row.port == l.Port {
				return l.problem(PortInUse)
			}
		}
	}
	for _, purpose := range reusable {
		// Match readiness: missing optional telemetry must not prevent
		// switching back to plain manual entries.
		if purpose != ClashAPI && purpose != Stats {
			return problem(MissingListener)
		}
	}
	return Problem{}
}

// Finished signals completion of shutdown, including failed cleanup. The
// caller must still check Idle before releasing any runtime files.
func (s *Supervisor) Finished(generation string) <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r := s.current; r != nil && r.generation == generation {
		return r.finished.done
	}
	done := make(chan struct{})
	close(done)
	return done
}
