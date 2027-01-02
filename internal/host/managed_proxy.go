package host

import (
	"context"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/13266750/juejuncn_vpn/internal/engine"
	"github.com/13266750/juejuncn_vpn/internal/platform/sysproxy"
)

const managedLoopback = "127.0.0.1"

type ManagedProxyStatus struct {
	Scope                                string
	Services, Selected                   []string
	Active, External, Pending, HasBypass bool
	Host                                 string
	Port                                 uint16
	Warning                              Issue
}

type ManagedProxyPreview struct {
	ID          string
	ExpiresAt   time.Time
	Scope, Host string
	Port        uint16
	Services    []string
	HasBypass   bool
	Impact      string
}

type managedProxyEntry struct {
	generation, core string
	target           managedTarget
	listener         engine.Listener
	socks            uint16
	epoch            uint64
}

type managedProxyLease struct {
	entry    managedProxyEntry
	scope    string
	services []string
}

type managedProxyPlan struct {
	managedProxyLease
	allowed []string
	apply   checkedTakeover
}

func invalidTarget() Issue {
	return managedProxyIssue(sysproxy.Issue{Code: sysproxy.InvalidTarget})
}

func proxyScope(scope string) bool {
	return scope == "wininet_default" || scope == "network_service" || scope == "gnome_session"
}

func (l managedProxyLease) matches(v sysproxy.State) bool {
	return proxyScope(l.scope) && v.Scope == l.scope && (l.scope == "network_service") == (len(l.services) != 0) &&
		v.ServiceCount == len(l.services) && v.Host == managedLoopback && v.Port == int(l.entry.listener.Port) &&
		v.Reversible && v.PreserveBypass && !v.Pending
}

func validSelection(names, selected []string) bool {
	if len(selected) > 8 {
		return false
	}
	for i, s := range selected {
		if !slices.Contains(names, s) || slices.Contains(selected[:i], s) {
			return false
		}
	}
	return true
}

func (m *ManagedCoordinator) proxyServices() ([]string, Issue) {
	if m.platform.proxy == nil {
		return nil, managedProxyIssue(sysproxy.Issue{Code: sysproxy.UnsupportedPlatform})
	}
	names, i := m.platform.proxy.Services()
	if i.Code != "" {
		return nil, managedProxyIssue(i)
	}
	// Service labels are OS input. Do not surface paths, URLs, userinfo,
	// control characters or ambiguous names as selectable values.
	var safe []string
	for _, name := range names {
		if name == "" || len(name) > 255 || strings.TrimSpace(name) != name || strings.HasPrefix(name, "-") ||
			strings.IndexFunc(name, func(r rune) bool {
				return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune(" -_.()+", r)
			}) >= 0 || slices.Contains(safe, name) {
			continue
		}
		safe = append(safe, name)
	}
	return safe, Issue{}
}

// ProxyStatus is read-only. It can raise the recovery barrier but cannot
// acknowledge a missing journal or silently adopt a predecessor's target.
func (m *ManagedCoordinator) ProxyStatus(ctx context.Context, cursor ManagedCursor, services ...string) (out ManagedProxyStatus, issue Issue) {
	j, p := m.begin(ctx, cursor, "proxy_status")
	if p.Code != "" {
		return out, p
	}
	defer finishPlatform(m, j, &out, &issue)
	m.platformMu.Lock()
	defer m.platformMu.Unlock()
	m.mu.Lock()
	owner, warning := m.proxy.owner, m.proxy.warning
	m.mu.Unlock()
	names, p := m.proxyServices()
	if warning.Code != "" {
		return ManagedProxyStatus{Services: names, Pending: true, Warning: warning,
			External: warning.Cause == string(sysproxy.ExternalChange)}, warning
	}
	if p.Code != "" {
		m.mu.Lock()
		if m.preview != nil && m.preview.proxy != nil {
			m.invalidateLocked()
		}
		m.mu.Unlock()
		if owner != nil {
			out.Pending, out.Warning = true, m.proxyFailure(sysproxy.State{}, sysproxy.Issue{Code: sysproxy.Code(p.Code)})
			return out, out.Warning
		}
		return out, p
	}
	if owner != nil {
		services = owner.services
	} else if !validSelection(names, services) {
		return out, invalidTarget()
	}
	v, i := m.platform.proxy.Inspect(slices.Clone(services))
	out.Services, out.Selected = names, slices.Clone(services)
	if proxyScope(v.Scope) {
		out.Scope = v.Scope
	}
	out.HasBypass = v.HasBypass
	if owner != nil && i.Code == "" {
		switch {
		case !v.Active:
			i.Code = sysproxy.RecordFailed
		case !owner.matches(v) || v.Phase != "active" || !validSelection(names, services):
			i.Code = sysproxy.ExternalChange
		case !m.verifyProxyEntry(j.ctx, owner.entry):
			i.Code = sysproxy.InvalidTarget
		}
	}
	// Stop can revoke the cursor while VerifyListener is blocked. Do not
	// convert that intentional revocation into a failed recovery.
	m.mu.Lock()
	p = m.matchLocked(j)
	if plan := m.preview; p.Code == "" && plan != nil && plan.proxy != nil &&
		(i.Code != "" || v.Manual || !slices.Equal(plan.proxy.allowed, names)) {
		m.invalidateLocked()
	}
	m.mu.Unlock()
	if p.Code != "" {
		return ManagedProxyStatus{}, p
	}
	out.External = !v.Active && v.Manual || i.Code == sysproxy.ExternalChange || i.Code == sysproxy.PACConfigured
	if v.Pending || i.ConfirmExit || owner == nil && v.Active || owner != nil && i.Code != "" {
		out.Pending, out.Warning = true, m.proxyFailure(v, i)
		return out, out.Warning
	}
	if owner != nil {
		out.Active, out.Host, out.Port = true, managedLoopback, owner.entry.listener.Port
	}
	return out, managedProxyIssue(i)
}

// proxyEntryLocked binds identity and ports, not VerifiedAt, which advances
// on every successful probe. A loss of evidence advances epoch instead.
func (m *ManagedCoordinator) proxyEntryLocked(generation string) (managedProxyEntry, Issue) {
	r, p := m.readyLocked(generation)
	if p.Code != "" {
		return managedProxyEntry{}, p
	}
	if r.http.Port < 1024 || !((r.target.Kind == engine.SingBox || r.target.Kind == engine.Mihomo) && r.http.Purpose == engine.Mixed ||
		r.target.Kind == engine.Xray && r.http.Purpose == engine.HTTP) {
		return managedProxyEntry{}, invalidTarget()
	}
	return managedProxyEntry{generation, r.generation, r.target, r.http, r.socks, m.proxy.epoch}, Issue{}
}

// Never wait for a supervisor probe with platformMu held. A failed probe
// may itself be waiting to revoke this generation's proxy.
func (m *ManagedCoordinator) probeProxy(j *managedJob) (managedProxyEntry, Issue) {
	m.mu.Lock()
	e, p := m.proxyEntryLocked(j.cursor.Generation)
	owned := m.proxy.owner != nil
	m.mu.Unlock()
	if p.Code != "" {
		return e, p
	}
	if owned {
		return e, managedProxyIssue(sysproxy.Issue{Code: sysproxy.AlreadyOwned})
	}
	if problem := m.engine.Refresh(j.ctx, e.core); problem.Code != "" {
		return e, managedIssue(string(problem.Code))
	}
	if !m.verifyProxyEntry(j.ctx, e) {
		return e, managedIssue("listener_replaced")
	}
	return e, Issue{}
}

func (m *ManagedCoordinator) verifyProxyEntry(ctx context.Context, e managedProxyEntry) bool {
	if !m.engine.VerifyListener(ctx, e.core, e.listener) {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	current, p := m.proxyEntryLocked(e.generation)
	return p.Code == "" && current == e
}

// Only service names are accepted. The listener is supplied by the running
// plan and the supervisor verifies literal loopback and unique child ownership.
func (m *ManagedCoordinator) ProxyPreview(ctx context.Context, cursor ManagedCursor, services ...string) (out ManagedProxyPreview, issue Issue) {
	j, p := m.begin(ctx, cursor, "proxy_preview")
	if p.Code != "" {
		return out, p
	}
	defer finishPlatform(m, j, &out, &issue)
	e, p := m.probeProxy(j)
	if p.Code != "" {
		return out, p
	}
	m.platformMu.Lock()
	defer m.platformMu.Unlock()
	names, p := m.proxyServices()
	if p.Code != "" {
		return out, p
	}
	if !validSelection(names, services) {
		return out, invalidTarget()
	}
	t := sysproxy.Target{Host: managedLoopback, Port: int(e.listener.Port), Services: slices.Clone(services)}
	v, apply, i := m.platform.proxy.previewChecked(t)
	if v.Pending || v.Active || i.ConfirmExit {
		return out, m.proxyFailure(v, i)
	}
	if i.Code != "" {
		return out, managedProxyIssue(i)
	}
	if v.Manual {
		return out, managedIssue("external_proxy")
	}
	if !v.Reversible || !v.PreserveBypass {
		return out, managedProxyIssue(sysproxy.Issue{Code: sysproxy.Irreversible})
	}
	lease := managedProxyLease{e, v.Scope, slices.Clone(services)}
	if apply == nil || !lease.matches(v) {
		return out, invalidTarget()
	}
	if !m.verifyProxyEntry(j.ctx, e) {
		return out, managedIssue("listener_replaced")
	}
	expires := m.opts.Now().Add(time.Minute)
	plan := &managedProxyPlan{lease, names, apply}
	m.mu.Lock()
	defer m.mu.Unlock()
	if p = m.publishLocked(j, &managedPreview{proxy: plan, expires: expires}); p.Code != "" {
		return out, p
	}
	return ManagedProxyPreview{ID: j.id, ExpiresAt: expires, Scope: lease.scope, Host: managedLoopback,
		Port: e.listener.Port, Services: slices.Clone(services), HasBypass: v.HasBypass,
		Impact: "仅将当前用户所选范围的 HTTP 和 HTTPS 指向本机入口，保留绕过列表。停止或切换时恢复原设置，需重新确认接管。"}, Issue{}
}

func (m *ManagedCoordinator) ProxyTakeover(ctx context.Context, cursor ManagedCursor, id string) (issue Issue) {
	j, p := m.begin(ctx, cursor, "proxy_takeover")
	if p.Code != "" {
		return p
	}
	defer m.finish(j, &issue)
	preview, p := m.consume(j, id)
	if p.Code != "" {
		return p
	}
	plan := preview.proxy
	e, p := m.probeProxy(j)
	if p.Code != "" {
		return p
	}
	if e != plan.entry {
		return managedIssue("stale_generation")
	}
	m.platformMu.Lock()
	defer m.platformMu.Unlock()
	names, p := m.proxyServices()
	if p.Code != "" {
		return p
	}
	if !slices.Equal(plan.allowed, names) || !validSelection(names, plan.services) {
		return managedProxyIssue(sysproxy.Issue{Code: sysproxy.ExternalChange})
	}
	if !m.verifyProxyEntry(j.ctx, e) {
		return managedIssue("listener_replaced")
	}
	now := m.opts.Now()
	m.mu.Lock()
	p = m.checkLocked(j)
	if p.Code == "" && (!now.Before(preview.expires) || now.Before(preview.expires.Add(-time.Minute))) {
		p = managedIssue("preview_expired")
	}
	if p.Code == "" {
		j.sealed = true
	}
	m.mu.Unlock()
	if p.Code != "" {
		return p
	}
	check := func() bool { return m.verifyProxyEntry(context.Background(), e) }
	v, i := plan.apply(check)
	if v.Pending || i.ConfirmExit || i.Code != "" && v.Active {
		return m.proxyFailure(v, i)
	}
	if i.Code != "" {
		return managedProxyIssue(i) // manager already completed verified rollback
	}
	// From this point we owe a verified restore even if shutdown raced the
	// write, the response is malformed or the listener died during readback.
	m.mu.Lock()
	lease := plan.managedProxyLease
	m.proxy.owner = &lease
	m.mu.Unlock()
	if !v.Active || v.Phase != "active" || !plan.matches(v) {
		p = managedProxyIssue(sysproxy.Issue{Code: sysproxy.ReadbackFailed})
	} else if !check() {
		p = managedIssue("stale_generation")
	}
	if p.Code != "" {
		if recovery := m.restorePlatform(false); recovery.Code != "" {
			return recovery
		}
	}
	return p
}
