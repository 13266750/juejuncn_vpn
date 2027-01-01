package host

import (
	"context"

	"github.com/13266750/juejuncn_vpn/internal/platform/sysproxy"
)

// Access under mu. The platform mutex serializes the entire interval from
// platform preflight through publication, including autonomous shutdown.
type managedProxyRuntime struct {
	owner        *managedProxyLease
	warning      Issue
	expectRecord bool
	epoch        uint64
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

func managedProxyIssue(p sysproxy.Issue) Issue {
	if p.Code == "" {
		return Issue{}
	}
	if !knownProxyCode(p.Code) {
		p.Code = sysproxy.ReadFailed
	}
	if !knownProxyCode(p.Cause) {
		p.Cause = ""
	}
	// Never forward the platform's exit override to the desktop.
	return Issue{Code: string(p.Code), Hint: p.LocalHint(), Cause: string(p.Cause),
		Retryable: p.Retry, OpenSettings: p.OpenSettings}
}

func (m *ManagedCoordinator) proxyFailure(v sysproxy.State, i sysproxy.Issue) Issue {
	p := managedIssue("proxy_recovery_required")
	if i.Code == "" {
		i.Code = sysproxy.RecoveryRequired
	}
	detail := managedProxyIssue(i)
	p.Cause, p.Detail, p.OpenSettings = detail.Code, detail.Cause, true
	p.Hint = detail.Hint + " 请先恢复系统代理。"
	m.mu.Lock()
	defer m.mu.Unlock()
	m.proxy.expectRecord = m.proxy.expectRecord || m.proxy.owner != nil || v.Active || v.Phase != ""
	m.proxy.warning = p
	m.invalidateLocked()
	return p
}

// Called under platformMu or during exclusive startup. Only a verified undo
// can retire a known transaction. Absence of the journal is insufficient.
func (m *ManagedCoordinator) restorePlatform(startup bool) Issue {
	var v sysproxy.State
	var i sysproxy.Issue
	if startup {
		v, i = m.platform.proxy.RecoverOnStartup()
	} else {
		v, i = m.platform.proxy.Restore()
	}
	if i.Code != "" || i.ConfirmExit || i.OpenSettings || v.Pending || v.Active || v.Phase != "" {
		return m.proxyFailure(v, i)
	}
	m.mu.Lock()
	owner := m.proxy.owner
	if (m.proxy.expectRecord || owner != nil) && (!proxyScope(v.Scope) || owner != nil && v.Scope != owner.scope) {
		m.mu.Unlock()
		return m.proxyFailure(v, sysproxy.Issue{Code: sysproxy.RecordFailed})
	}
	m.proxy = managedProxyRuntime{epoch: m.proxy.epoch + 1}
	if m.problem.Code == "proxy_recovery_required" {
		m.problem = Issue{}
	}
	m.mu.Unlock()
	return Issue{}
}

// Called before any launch or explicit stop, even when no core was started.
// Never replay an unsuccessful recovery just because a shutdown was queued.
func (m *ManagedCoordinator) releaseProxy() Issue {
	m.platformMu.Lock()
	defer m.platformMu.Unlock()
	m.mu.Lock()
	warning := m.proxy.warning
	m.mu.Unlock()
	if warning.Code != "" || m.platform.proxy == nil {
		return warning
	}
	return m.restorePlatform(false)
}

// A failed probe revokes the evidence even if the same listener later
// recovers. The generation check also fences a late Finished notification.
func (m *ManagedCoordinator) entryLost(generation string) Issue {
	m.platformMu.Lock()
	defer m.platformMu.Unlock()
	m.mu.Lock()
	if m.live == nil || m.live.generation != generation || m.closed {
		m.mu.Unlock()
		return Issue{}
	}
	m.proxy.epoch++
	if m.preview != nil && (m.preview.proxy != nil || m.preview.tun != nil) {
		m.invalidateLocked()
	}
	owner, warning := m.proxy.owner, m.proxy.warning
	m.mu.Unlock()
	// Status may have observed the stale listener just before the monitor
	// notified us. That observation has not attempted an undo yet.
	if owner == nil || owner.entry.core != generation || warning.Code != "" && warning.Cause != string(sysproxy.InvalidTarget) {
		return warning
	}
	return m.restorePlatform(false)
}

// ProxyRestore is deliberately independent of readiness, catalog integrity
// and other recovery barriers. Once admitted it finishes even on cancellation.
func (m *ManagedCoordinator) ProxyRestore(ctx context.Context, cursor ManagedCursor) (issue Issue) {
	j, p := m.begin(ctx, cursor, "proxy_restore")
	if p.Code != "" {
		return p
	}
	defer m.finish(j, &issue)
	m.platformMu.Lock()
	defer m.platformMu.Unlock()
	m.mu.Lock()
	p = m.matchLocked(j)
	if p.Code == "" {
		m.invalidateLocked()
		j.sealed = true
	}
	m.mu.Unlock()
	if p.Code != "" {
		return p
	}
	if m.platform.proxy == nil {
		return managedProxyIssue(sysproxy.Issue{Code: sysproxy.UnsupportedPlatform})
	}
	return m.restorePlatform(false)
}
