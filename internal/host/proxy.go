package host

import (
	"context"

	"github.com/13266750/juejuncn_vpn/internal/platform/sysproxy"
	"github.com/13266750/juejuncn_vpn/internal/sidecar"
)

// Capture the original plan and its manager in a single-use Go closure.
// No plan constructor, raw record, or platform object reaches a binding.
type takeover func() (sysproxy.State, sysproxy.Issue)
type proxyManager interface {
	RecoverOnStartup() (sysproxy.State, sysproxy.Issue)
	Services() ([]string, sysproxy.Issue)
	preview(sysproxy.Target) (sysproxy.State, takeover, sysproxy.Issue)
	Status() (sysproxy.State, sysproxy.Issue)
	Restore() (sysproxy.State, sysproxy.Issue)
}
type nativeProxy struct{ *sysproxy.Manager }

func (m nativeProxy) preview(t sysproxy.Target) (sysproxy.State, takeover, sysproxy.Issue) {
	p, i := m.Preview(t)
	return p.State(), func() (sysproxy.State, sysproxy.Issue) { return m.Takeover(p) }, i
}

type ProxyState struct {
	Scope          string `json:"scope"`
	ServiceCount   int    `json:"serviceCount"`
	Manual         bool   `json:"manual"`
	HasBypass      bool   `json:"hasBypass"`
	PreserveBypass bool   `json:"preserveBypass"`
	Reversible     bool   `json:"reversible"`
	Host           string `json:"host,omitempty"`
	Port           int    `json:"port,omitempty"`
	Active         bool   `json:"active"`
	Pending        bool   `json:"pending"`
	Phase          string `json:"phase,omitempty"`
	Completed      int    `json:"completed"`
}

type proxyRuntime struct {
	state        ProxyState
	warning      Issue
	owner        string
	lost         bool
	failures     uint64
	expectRecord bool
}

func (s *Service) managementPort() int {
	if s.desktop.ManagementPort != 0 {
		return int(s.desktop.ManagementPort)
	}
	return sidecar.DefaultPort
}

func (s *Service) validTarget(host string, port int) bool {
	return (host == "127.0.0.1" || host == "::1" || host == "localhost") && port > 0 && port <= 65535 &&
		port != sidecar.DefaultPort && port != s.managementPort()
}

func (s *Service) proxyView(in sysproxy.State) ProxyState {
	v := ProxyState(in)
	switch v.Scope {
	case "wininet_default", "network_service", "gnome_session":
	default:
		v.Scope = ""
	}
	switch v.Phase {
	case "prepared", "applying", "active", "restoring", "conflict":
	default:
		v.Phase = ""
	}
	if !s.validTarget(v.Host, v.Port) {
		v.Host, v.Port = "", 0
	}
	return v
}

func knownProxyCode(c sysproxy.Code) bool {
	switch c {
	case sysproxy.InvalidTarget, sysproxy.AlreadyOwned, sysproxy.PolicyLocked, sysproxy.PACConfigured,
		sysproxy.UnsupportedAutoAuth, sysproxy.Irreversible, sysproxy.NoSession, sysproxy.UnsupportedPlatform,
		sysproxy.Busy, sysproxy.RecoveryRequired, sysproxy.ReadFailed, sysproxy.WriteFailed, sysproxy.ReadbackFailed,
		sysproxy.RestoreFailed, sysproxy.ExternalChange, sysproxy.RecordFailed, sysproxy.RecordCorrupt:
		return true
	}
	return false
}
func proxyIssue(p sysproxy.Issue, pending bool) Issue {
	if p.Code == "" {
		if !pending {
			return Issue{}
		}
		p.Code = sysproxy.RecoveryRequired
	}
	if !knownProxyCode(p.Code) {
		p.Code = sysproxy.ReadFailed
	}
	if !knownProxyCode(p.Cause) {
		p.Cause = ""
	}
	return Issue{Code: string(p.Code), Hint: p.LocalHint(), Cause: string(p.Cause), Retry: p.Retry || pending,
		OpenSettings: p.OpenSettings || pending, ConfirmExit: p.ConfirmExit || pending}
}

// Protected by mu. A failed restore is sticky across status polls, refreshes,
// installation changes and lease retirement. Only verified recovery clears it.
func (s *Service) hasProxy() bool {
	return s.proxy.state.Active || s.proxy.state.Pending || s.proxy.warning.Code != ""
}
func (s *Service) ownsEntry() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hasProxy()
}
func (s *Service) pendingProxy(v ProxyState, p sysproxy.Issue) (ProxyState, Issue) {
	s.proxy.failures++
	s.proxy.expectRecord = s.proxy.expectRecord || s.proxy.state.Active || v.Phase != ""
	if s.notice == s.proxy.warning {
		s.notice = Issue{}
	}
	v.Pending, v.Active, v.Reversible = true, false, false
	s.proxy.state = v
	s.proxy.warning = proxyIssue(p, true)
	s.proxy.owner, s.proxy.lost = "", false
	if b := s.business; b != nil {
		b.preview = nil
	}
	return v, s.proxy.warning
}

func (s *Service) recovered(raw sysproxy.State, p sysproxy.Issue) (ProxyState, Issue) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v := s.proxyView(raw)
	if p.Code != "" || p.ConfirmExit || p.OpenSettings || v.Pending || v.Active {
		return s.pendingProxy(v, p)
	}
	// Manager.Restore reports the verified scope after restoring a journal.
	// A zero state means there was no journal to check. This is normal at
	// startup, but cannot attest to undoing a change we previously observed.
	if (s.proxy.state.Active || s.proxy.expectRecord) && v.Scope == "" {
		return s.pendingProxy(s.proxy.state, sysproxy.Issue{Code: sysproxy.RecordFailed})
	}
	if s.notice == s.proxy.warning {
		s.notice = Issue{}
	}
	s.proxy = proxyRuntime{state: v, failures: s.proxy.failures}
	return v, Issue{}
}

func (s *Service) restoreProxy() (ProxyState, Issue) {
	s.mu.Lock()
	if b := s.business; b != nil {
		b.preview = nil
	}
	s.mu.Unlock()
	// Restore itself verifies the complete original state before clearing
	// the journal. A residual active/pending flag is never success.
	return s.recovered(s.platform.proxy.Restore())
}

func (s *Service) releaseEntry(ctx context.Context, b *businessRun) Issue {
	if p := s.checkWrite(ctx, b); p.Code != "" {
		return p
	}
	if s.ownsEntry() {
		if _, p := s.restoreProxy(); p.Code != "" {
			return p
		}
	}
	return s.checkWrite(ctx, b)
}

func (s *Service) checkWrite(ctx context.Context, b *businessRun) Issue {
	s.mu.Lock()
	defer s.mu.Unlock()
	v := s.current()
	if !s.matches(b, v) || !s.canWrite(b.generation, v) {
		return outdated
	}
	if s.ops.archive && b.problem.Code != "" {
		return b.problem
	}
	if s.ops.archive && s.ops.ctx.Err() != nil {
		return outdated
	}
	if ctx.Err() != nil {
		return issue(sidecar.Normalize(ctx.Err()))
	}
	return Issue{}
}

// A lost core or generation must not leave a confirmed proxy pointing at a
// dead entry. Coalesce signals and attempt recovery once, outside mu.
func (s *Service) checkProxyOwner(v sidecar.Snapshot) {
	if s.proxy.state.Active && (s.proxy.owner != s.generation(v) || !v.ProcessAlive || !v.CoreAlive || v.Phase == sidecar.Failed) {
		s.invalidateProxyOwner()
	}
}
func (s *Service) invalidateProxyOwner() {
	if s.proxy.state.Active {
		s.proxy.lost = true
		if s.ops.count > 0 && (!s.ops.exclusive || s.ops.archive) {
			s.ops.cancel()
		}
		s.scheduleRecovery()
	}
}
func (s *Service) scheduleRecovery() {
	if !s.proxy.lost || !s.admit(true) {
		return
	}
	s.proxy.lost = false
	go func() {
		defer s.finishOperation()
		s.restoreProxy()
	}()
}

func (s *Service) ProxyStatus(generation string, requestID uint64) Result[ProxyState] {
	return platformCall(s, generation, requestID, func() (ProxyState, Issue) {
		raw, p := s.platform.proxy.Status()
		s.mu.Lock()
		defer s.mu.Unlock()
		v := s.proxyView(raw)
		if s.proxy.warning.Code != "" {
			return s.proxy.state, s.proxy.warning
		}
		if v.Pending || p.ConfirmExit || p.Code != "" && (s.hasProxy() || v.Active) {
			return s.pendingProxy(v, p)
		}
		if v.Active && v.Host == "" {
			return s.pendingProxy(v, sysproxy.Issue{Code: sysproxy.InvalidTarget})
		}
		if s.proxy.state.Active && !v.Active {
			// A vanished record is not evidence of a verified rollback.
			return s.pendingProxy(s.proxy.state, sysproxy.Issue{Code: sysproxy.RecordFailed})
		}
		if p.Code == "" {
			s.proxy.state = v
			if v.Active && s.proxy.owner == "" {
				s.proxy.owner = generation
			}
		}
		return v, proxyIssue(p, false)
	})
}

func (s *Service) ProxyServices(generation string, requestID uint64) Result[[]string] {
	return platformCall(s, generation, requestID, func() ([]string, Issue) {
		names, p := s.platform.proxy.Services()
		if p.Code != "" {
			return nil, proxyIssue(p, false)
		}
		return append([]string{}, names...), Issue{}
	})
}

func (s *Service) ProxyRestore(generation string, requestID uint64) Result[ProxyState] {
	return platformCall(s, generation, requestID, s.restoreProxy)
}

func (s *Service) ProxyConfirmExit(generation string, requestID uint64) Result[bool] {
	p := s.shutdown(true, generation, true)
	out := Result[bool]{Generation: generation, RequestID: requestID, Issue: p}
	if p.Code == "" {
		done := true
		out.Data = &done
	}
	return out
}
