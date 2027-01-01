package host

import (
	"context"

	"github.com/13266750/juejuncn_vpn/internal/catalog"
	"github.com/13266750/juejuncn_vpn/internal/engine"
	"github.com/13266750/juejuncn_vpn/internal/observe"
	"github.com/13266750/juejuncn_vpn/internal/render"
)

// Retain only the minimum runtime inputs. Never re-resolve against a newer
// saved candidate or keep a copy of the catalog, node auth or config here.
func (m *ManagedCoordinator) runServices(s catalog.Snapshot, plan render.Plan, v engine.Snapshot) (engine.Listener, map[string]testEndpoint, observe.Source) {
	summary := plan.Summary()
	nodes := make(map[string]testEndpoint)
	for _, id := range plan.NodeIDs() {
		nodes[id] = testEndpoint{}
	}
	tags := make(map[string]int)
	for _, p := range s.Profiles {
		if p.ID != summary.ProfileID {
			continue
		}
		for i, n := range p.Nodes {
			if _, ok := nodes[n.ID]; !ok {
				continue
			}
			tags["out-"+n.ID] = i + 1
			nodes[n.ID] = testEndpoint{server: n.Server, port: n.Port, tcp: n.Transport != "udp" && n.Protocol != "hysteria2"}
		}
	}
	var entry engine.Listener
	var source observe.Source
	for _, listener := range summary.Listeners {
		switch listener.Purpose {
		case engine.HTTP, engine.Mixed:
			entry = listener
		case engine.ClashAPI:
			if summary.Observe && v.Kind == engine.SingBox && v.Capabilities.Verified && v.Capabilities.ClashAPI {
				source = observe.NewClash(listener.Port, plan.ClashSecret(), tags, func(ctx context.Context) bool {
					return m.engine.VerifyListener(ctx, v.Generation, listener)
				})
			}
		}
	}
	return entry, nodes, source
}

// Called with m.mu. A generation by itself is insufficient: a probe may
// have revoked entry evidence before the exit watcher rotates the cursor.
func (m *ManagedCoordinator) readyLocked(generation string) (*managedRun, Issue) {
	if generation != m.cursor.Generation {
		return nil, managedIssue("stale_generation")
	}
	if m.closed || m.drain != nil || m.job != nil && m.job.name == "apply" {
		return nil, managedIssue("busy")
	}
	if p := m.recoveryLocked(); p.Code != "" {
		return nil, p
	}
	r := m.live
	v := m.engine.Snapshot()
	if r == nil || r.generation == "" || r.generation != v.Generation || !matchesReady(v, r.target) ||
		!v.Capabilities.Verified || v.Evidence.HTTP != r.http.Port || v.Evidence.SOCKS != r.socks || v.Evidence.VerifiedAt.IsZero() {
		return nil, managedIssue("probe_timeout")
	}
	return r, Issue{}
}

func (m *ManagedCoordinator) samplerLocked(generation string) (*observe.Sampler, Issue) {
	r, p := m.readyLocked(generation)
	if p.Code != "" {
		if generation == m.cursor.Generation && m.sampler != nil {
			m.sampler.SetSamplingVisible(false)
		}
		return nil, p
	}
	if m.sampler == nil {
		m.sampler = observe.New(generation, r.target.Revision, r.target.Kind, r.source, m.opts.Now)
	}
	return m.sampler, Issue{}
}

func (m *ManagedCoordinator) SetSamplingVisible(generation string, visible bool) Issue {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, p := m.samplerLocked(generation)
	if p.Code != "" {
		return p
	}
	if visible && m.live.source == nil {
		return managedIssue("stats_unavailable")
	}
	s.SetSamplingVisible(visible)
	return Issue{}
}

func (m *ManagedCoordinator) Traffic(generation string) (observe.TrafficView, Issue) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, p := m.samplerLocked(generation)
	if p.Code != "" {
		return observe.TrafficView{Status: observe.Status{Stale: true, Code: p.Code}}, p
	}
	v := s.Traffic()
	return v, managedIssue(v.Code)
}

func (m *ManagedCoordinator) Connections(generation string, offset, limit int) (observe.ConnectionPage, Issue) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, p := m.samplerLocked(generation)
	if p.Code != "" {
		return observe.ConnectionPage{Status: observe.Status{Stale: true, Code: p.Code}}, p
	}
	v := s.Connections(offset, limit)
	return v, managedIssue(v.Code)
}
