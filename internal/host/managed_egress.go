package host

import (
	"context"
	"net/http"
	"net/netip"
	"strings"

	"github.com/13266750/juejuncn_vpn/internal/render"
)

// The isolated VM acceptance runner is the only caller. This is not a
// ManagedService method or a new target available to desktop test jobs.
const egressCheckURL = "https://api64.ipify.org/"

// A single rendered outbound, with no rules, makes the verified HTTPS
// exchange evidence for that outbound. A local CONNECT alone cannot.
func (m *ManagedCoordinator) observeExit(ctx context.Context, plan render.Summary, nodeID string) netip.Addr {
	if plan.Mode != render.Manual || plan.Observe || plan.Rules != 0 || plan.Nodes != 1 {
		return netip.Addr{}
	}
	m.mu.Lock()
	r, p := m.readyLocked(m.cursor.Generation)
	m.mu.Unlock()
	if p.Code != "" || r.target != targetOf(plan) || len(r.nodes) != 1 {
		return netip.Addr{}
	}
	if _, ok := r.nodes[nodeID]; !ok {
		return netip.Addr{}
	}
	var result TestResult
	status, body := m.proxyResponse(ctx, r, egressCheckURL, &result)
	if result.Code != "" || !result.ViaProxy || status != http.StatusOK {
		return netip.Addr{}
	}
	ip, err := netip.ParseAddr(strings.TrimSpace(string(body)))
	if err != nil || ip.Zone() != "" {
		return netip.Addr{}
	}
	return ip.Unmap()
}

// Compare numeric addresses in memory. An incomplete pair cannot pass.
func differentExits(a, b netip.Addr) bool {
	return a.IsValid() && b.IsValid() && a.Unmap() != b.Unmap()
}
