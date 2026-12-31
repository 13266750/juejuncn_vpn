package business

import (
	"context"
	"sync"

	"github.com/13266750/juejuncn_vpn/internal/sidecar"
	throne "github.com/throneproj/Throne-api"
)

// Preserve the evidence for diagnostics without treating degraded status as
// permission to operate. The supervisor alone controls the lifecycle gate.
func (s *Session) runtime(ctx context.Context) (*sidecar.RuntimeStatus, Issue) {
	st, p := read(s, ctx, s.api.Status)
	if p.Code != "" {
		return nil, p
	}
	return s.projectRuntime(st)
}

func (s *Session) projectRuntime(st *throne.Status) (*sidecar.RuntimeStatus, Issue) {
	v := s.owner.Snapshot()
	if v.Generation != s.generation || s.life.Err() != nil {
		return nil, issue(sidecar.StaleGeneration)
	}
	r, problemCode := sidecar.ProjectRuntime(v, st)
	if r.Node.State == "" {
		return nil, problem(problemCode)
	}
	if problemCode.Code == sidecar.DegradedState {
		switch {
		case r.Node.KillSwitch == "failed" || r.Degraded == string(KillSwitchFailed):
			return &r, issue(KillSwitchFailed)
		case r.Degraded == string(TunUnavailable):
			return &r, issue(TunUnavailable)
		}
	}
	return &r, problem(problemCode)
}

// ProxyEvidence is private to Go. Use one authenticated Status read so the
// listener, profile and mode always describe the same observation.
type ProxyEvidence struct {
	Node     sidecar.Node `json:"-"`
	Conflict bool         `json:"-"`
	Enabled  bool         `json:"-"`
	Host     string       `json:"-"`
	Port     int          `json:"-"`
}

func (s *Session) ProxyEvidence(ctx context.Context) (ProxyEvidence, Issue) {
	st, p := read(s, ctx, s.api.Status)
	if p.Code != "" {
		return ProxyEvidence{}, p
	}
	r, p := s.projectRuntime(st)
	if p.Code != "" {
		return ProxyEvidence{}, p
	}
	e := ProxyEvidence{Node: r.Node, Conflict: r.TunConflict, Enabled: st.Inbound.Enabled, Port: st.Inbound.Port}
	switch st.Inbound.Address {
	case "127.0.0.1", "::1", "localhost":
		e.Host = st.Inbound.Address
	}
	return e, Issue{}
}

// The SDK client allows concurrent reads. Keep whichever independent
// evidence arrived, even when the other endpoint exhausted the budget.
func withRuntime[T any](s *Session, ctx context.Context, load func(context.Context) (T, Issue)) (T, *sidecar.RuntimeStatus, Issue) {
	var value T
	var p Issue
	var wg sync.WaitGroup
	wg.Go(func() { value, p = load(ctx) })
	status, statusIssue := s.runtime(ctx)
	wg.Wait()
	if statusIssue.Code != "" {
		return value, status, statusIssue
	}
	return value, status, p
}

// A successful submission without independent evidence cannot be confirmed.
// Never discard a submission error just because the desired state is visible.
func verified(p, readback Issue) Issue {
	if p.Code != "" || readback.Code == "" {
		return p
	}
	u := issue(Unconfirmed)
	u.Detail = readback.Code
	return u
}

// A mode or route restart must not silently lose or switch a running profile.
func sameProfile(before, after sidecar.Node) bool {
	return before.Running == after.Running && (!before.Running ||
		before.ProfileID == after.ProfileID && before.GroupID == after.GroupID)
}
