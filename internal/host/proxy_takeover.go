package host

import (
	"context"
	"net"
	"slices"
	"strconv"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/business"
	"github.com/13266750/juejuncn_vpn/internal/platform/sysproxy"
	"github.com/13266750/juejuncn_vpn/internal/sidecar"
)

type proxyPreview struct {
	evidence business.ProxyEvidence
	observed time.Time
	apply    takeover
}

// Only probe a numeric loopback selected from authenticated Status evidence.
// Reachability is an extra check, never proof of listener ownership.
func loopbackListening(ctx context.Context, host string, port int) bool {
	hosts := []string{host}
	switch host {
	case "127.0.0.1", "::1":
	case "localhost":
		hosts = []string{"127.0.0.1", "::1"}
	default:
		return false
	}
	dial := net.Dialer{Timeout: time.Second}
	for _, ip := range hosts {
		conn, err := dial.DialContext(ctx, "tcp", net.JoinHostPort(ip, strconv.Itoa(port)))
		if err == nil {
			conn.Close()
			return true
		}
	}
	return false
}

func invalidTarget() Issue { return proxyIssue(sysproxy.Issue{Code: sysproxy.InvalidTarget}, false) }

func (s *Service) entryProblem(e business.ProxyEvidence) Issue {
	switch {
	case !e.Node.Running || !e.Node.HasProfile || e.Node.State != "running":
		return Issue{Code: "invalid_target", Hint: "请先连接节点并等待运行状态确认。"}
	case e.Node.TUN || e.Conflict:
		return Issue{Code: "tun_conflict", Hint: "请先核对隧道状态和占用，关闭隧道后再接管系统代理。"}
	case e.Node.RestartNeeded:
		return Issue{Code: "restart_required", Hint: "请先重启节点并核对实际入口。"}
	case !e.Enabled:
		return businessIssue(business.Issue{Code: "mixed_inbound_disabled"})
	case !s.validTarget(e.Host, e.Port):
		return invalidTarget()
	}
	return Issue{}
}

func (s *Service) checkEntry(ctx context.Context, b *businessRun, e business.ProxyEvidence, at time.Time) Issue {
	s.mu.Lock()
	defer s.mu.Unlock()
	v := s.current()
	age := time.Since(at)
	if !s.matches(b, v) || !s.canWrite(b.generation, v) || age < 0 || age > 30*time.Second {
		return outdated
	}
	if ctx.Err() != nil {
		return issue(sidecar.Normalize(ctx.Err()))
	}
	if s.proxy.warning.Code != "" {
		return s.proxy.warning
	}
	if b.problem.Code != "" {
		return b.problem
	}
	n := b.view.Node
	if !n.Running || !n.HasProfile || n.ProfileID != e.Node.ProfileID || n.GroupID != e.Node.GroupID ||
		n.RestartNeeded || n.TUN || s.proxy.lost {
		return superseded
	}
	return Issue{}
}

func (s *Service) services(selected []string) Issue {
	if len(selected) == 0 || len(selected) > 8 {
		return invalidTarget()
	}
	allowed, p := s.platform.proxy.Services()
	if p.Code != "" {
		return proxyIssue(p, false)
	}
	for i, name := range selected {
		if name == "" || !slices.Contains(allowed, name) || slices.Contains(selected[:i], name) {
			return invalidTarget()
		}
	}
	return Issue{}
}

// ProxyPreview is the default-scope flow. On macOS use ProxyPreviewServices.
func (s *Service) ProxyPreview(ctx context.Context, generation string, requestID uint64) Result[ProxyState] {
	return s.previewProxy(ctx, generation, requestID, nil)
}
func (s *Service) ProxyPreviewServices(ctx context.Context, generation string, requestID uint64, services []string) Result[ProxyState] {
	return s.previewProxy(ctx, generation, requestID, append([]string{}, services...))
}
func (s *Service) previewProxy(ctx context.Context, g string, q uint64, selected []string) Result[ProxyState] {
	return invokeHost(s, ctx, g, q, previewProxy, func(ctx context.Context, b *businessRun) (ProxyState, Issue) {
		s.mu.Lock()
		warning, state := s.proxy.warning, s.proxy.state
		s.mu.Unlock()
		if warning.Code != "" {
			return state, warning
		}
		if selected != nil {
			if p := s.services(selected); p.Code != "" {
				return ProxyState{}, p
			}
		}
		at := time.Now()
		e, p := b.api.ProxyEvidence(ctx)
		if p.Code != "" {
			return ProxyState{}, businessIssue(p)
		}
		if problem := s.entryProblem(e); problem.Code != "" {
			return ProxyState{}, problem
		}
		if !s.platform.listening(ctx, e.Host, e.Port) {
			return ProxyState{}, Issue{Code: "invalid_target", Hint: "无法确认混合入口正在监听，请检查节点和端口。"}
		}
		if problem := s.checkEntry(ctx, b, e, at); problem.Code != "" {
			return ProxyState{}, problem
		}
		raw, apply, i := s.platform.proxy.preview(sysproxy.Target{Host: e.Host, Port: e.Port, Services: selected})
		v := s.proxyView(raw)
		if problem := s.checkEntry(ctx, b, e, at); problem.Code != "" {
			return ProxyState{}, problem
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if !s.matches(b, s.current()) {
			return ProxyState{}, outdated
		}
		if v.Pending || i.ConfirmExit {
			return s.pendingProxy(v, i)
		}
		if i.Code != "" {
			v.Active, v.Reversible = false, false
			return v, proxyIssue(i, false)
		}
		if !v.Reversible || v.Host != e.Host || v.Port != e.Port || v.ServiceCount != len(selected) || apply == nil {
			return v, invalidTarget()
		}
		b.preview = &proxyPreview{evidence: e, observed: at, apply: apply}
		return v, Issue{}
	})
}

func (s *Service) ProxyTakeover(ctx context.Context, generation string, requestID uint64) Result[ProxyState] {
	return invokeHost(s, ctx, generation, requestID, takeProxy, func(ctx context.Context, b *businessRun) (ProxyState, Issue) {
		s.mu.Lock()
		plan := b.preview
		b.preview = nil
		warning, state := s.proxy.warning, s.proxy.state
		s.mu.Unlock()
		if warning.Code != "" {
			return state, warning
		}
		if plan == nil {
			return ProxyState{}, Issue{Code: string(business.Confirm), Hint: "请先预览并确认系统代理的作用范围。"}
		}
		e, p := b.api.ProxyEvidence(ctx)
		if p.Code != "" {
			return ProxyState{}, businessIssue(p)
		}
		if problem := s.entryProblem(e); problem.Code != "" {
			return ProxyState{}, problem
		}
		if e != plan.evidence || !s.platform.listening(ctx, e.Host, e.Port) {
			return ProxyState{}, invalidTarget()
		}
		if problem := s.checkEntry(ctx, b, e, plan.observed); problem.Code != "" {
			return ProxyState{}, problem
		}
		raw, i := plan.apply()
		v := s.proxyView(raw)
		// Even a late call may have changed the desktop. Keep recovery
		// responsibility while invokeHost discards any stale page result.
		s.mu.Lock()
		defer s.mu.Unlock()
		if v.Pending || i.ConfirmExit {
			return s.pendingProxy(v, i)
		}
		if i.Code != "" {
			v.Active, v.Reversible = false, false
			return v, proxyIssue(i, false)
		}
		if !v.Active || v.Host != e.Host || v.Port != e.Port {
			return s.pendingProxy(v, sysproxy.Issue{Code: sysproxy.ReadbackFailed})
		}
		s.proxy.state = v
		s.proxy.owner = generation
		s.checkProxyOwner(s.current())
		if !b.view.Node.Running || b.view.Node.TUN || b.view.Node.ProfileID != e.Node.ProfileID || b.view.Node.GroupID != e.Node.GroupID {
			s.invalidateProxyOwner()
		}
		if s.proxy.lost {
			// Do not light an active indicator if ownership changed during I/O.
			return ProxyState{}, outdated
		}
		return v, Issue{}
	})
}
