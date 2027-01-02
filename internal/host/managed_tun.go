package host

import (
	"context"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/catalog"
	"github.com/13266750/juejuncn_vpn/internal/engine"
	"github.com/13266750/juejuncn_vpn/internal/local"
	"github.com/13266750/juejuncn_vpn/internal/platform/sysproxy"
	"github.com/13266750/juejuncn_vpn/internal/platform/tun"
	"github.com/13266750/juejuncn_vpn/internal/render"
)

type ManagedTunStatus struct {
	Enabled, Available, Pending        bool
	Approved, Elevated, ResourcesReady bool
	Kind                               engine.Kind
	Version                            string
	Warning                            Issue
}

type ManagedTunPreview struct {
	ID                 string
	ExpiresAt          time.Time
	Enable, Disconnect bool
	RunningRevision    uint64
	Kind               engine.Kind
	Version, Impact    string
}

type managedTunPlan struct {
	observing bool
	enable    bool
	entry     managedProxyEntry
	running   engine.Capabilities
	version   render.Version
	target    tun.Target
	network   tun.Snapshot
	proxy     sysproxy.State
	expires   time.Time
}

func (p managedTunPlan) fresh(now time.Time) bool {
	return now.Before(p.expires) && !now.Before(p.expires.Add(-time.Minute))
}

func tunRequirements(s tun.Snapshot) Issue {
	switch {
	case !s.Elevated:
		return managedIssue("tun_permission")
	case s.Driver != tun.DriverRunning:
		return managedIssue("tun_driver_missing")
	case !s.Protected:
		return managedIssue("tun_unprotected")
	case !s.Baseline.Valid():
		return managedIssue("tun_baseline_unknown")
	case s.Conflict():
		return managedIssue("tun_conflict")
	case !s.OwnershipReady:
		return managedIssue("tun_owner_unknown")
	}
	return Issue{}
}

// Caller holds platformMu. Do not infer that an absent in-memory proxy
// lease means the platform has no outstanding recovery transaction.
func (m *ManagedCoordinator) tunPlatform(ctx context.Context, target tun.Target, enable bool) (tun.Snapshot, sysproxy.State, Issue) {
	var s tun.Snapshot
	var proxy sysproxy.State
	r, _, p := m.readTun()
	if p.Code != "" {
		return s, proxy, p
	}
	if enable && r != (tunRecord{}) || !enable && (r.target() != target || !r.Owned.Complete()) {
		return s, proxy, m.tunPending()
	}
	if m.platform.proxy == nil || m.platform.tun == nil {
		return s, proxy, managedIssue("tun_unavailable")
	}
	proxy, i := m.platform.proxy.Inspect(nil)
	if proxy.Active || proxy.Pending || proxy.Phase != "" || i.ConfirmExit {
		return s, proxy, m.proxyFailure(proxy, i)
	}
	if i.Code != "" {
		return s, proxy, managedProxyIssue(i)
	}
	s, err := m.platform.tun.Inspect(ctx, target, "")
	if err != nil {
		if ctx.Err() != nil {
			return s, proxy, managedIssue("canceled")
		}
		return s, proxy, managedIssue("tun_baseline_unknown")
	}
	if enable {
		if p = tunRequirements(s); p.Code == "" && (s.Present != (tun.Objects{}) || s.Proven != (tun.Objects{}) ||
			s.Owner != "" || s.CreatorGeneration != "" || s.Traffic != (tun.TrafficProof{})) {
			p = managedIssue("tun_conflict")
		}
	}
	return s, proxy, p
}

func (m *ManagedCoordinator) checkTunVersion(ctx context.Context, plan *managedTunPlan) Issue {
	v, p := m.selected(ctx, engine.SingBox)
	if p.Code != "" {
		return p
	}
	if v != plan.version || v.Number != plan.entry.target.Version || plan.enable && !render.SupportsTun(v) {
		return managedIssue("tun_unverified")
	}
	return Issue{}
}

// The shared entry evidence includes the core generation and loss epoch.
// Refresh is deliberately outside platformMu; the supervisor may revoke
// evidence from its own probe while the host is waiting.
func (m *ManagedCoordinator) inspectTun(j *managedJob, enable bool, op string, refresh bool) (managedTunPlan, Issue) {
	var plan managedTunPlan
	m.mu.Lock()
	if p := m.checkLocked(j); p.Code != "" {
		m.mu.Unlock()
		return plan, p
	}
	if m.live == nil || m.live.target.Kind != engine.SingBox {
		m.mu.Unlock()
		return plan, managedIssue("tun_unavailable")
	}
	if m.live.tun == enable {
		m.mu.Unlock()
		return plan, managedIssue("stale_generation")
	}
	if m.proxy.owner != nil || m.proxy.expectRecord {
		m.mu.Unlock()
		return plan, managedIssue("tun_proxy_active")
	}
	entry, p := m.proxyEntryLocked(j.cursor.Generation)
	observing := m.live.source != nil
	m.mu.Unlock()
	if p.Code != "" {
		return plan, p
	}
	if refresh {
		if err := m.engine.Refresh(j.ctx, entry.core); err.Code != "" {
			return plan, managedIssue(string(err.Code))
		}
	}
	if !m.verifyProxyEntry(j.ctx, entry) {
		return plan, managedIssue("listener_replaced")
	}
	v, p := m.selected(j.ctx, engine.SingBox)
	if p.Code != "" {
		return plan, p
	}
	caps := m.engine.Snapshot().Capabilities
	plan = managedTunPlan{enable: enable, entry: entry, running: caps, version: v, observing: observing}
	if v.Number != entry.target.Version || !caps.Verified || !caps.Mixed ||
		enable && (!render.SupportsTun(v) || !caps.TUN) {
		return plan, managedIssue("tun_unverified")
	}
	m.platformMu.Lock()
	defer m.platformMu.Unlock()
	plan.target = tun.Target{Operation: op, Name: render.TunName(op)}
	if !enable {
		plan.target = m.tunExpected.target()
	}
	plan.network, plan.proxy, p = m.tunPlatform(j.ctx, plan.target, enable)
	// Surface drift while still allowing an explicit stop to hand recovery
	// to the post-exit comparison. Never remove an active interface here.
	if !enable && !refresh && p.Code == "" {
		v, r := plan.network, m.tunExpected
		if v.Baseline != r.Baseline || v.Present != r.Owned || v.Conflict() {
			p = managedIssue("tun_conflict")
		} else if !v.Proves(r.Operation, r.Owned) {
			p = managedIssue("tun_owner_unknown")
		}
	}
	return plan, p
}

// TunStatus retains the M4-A signature. InspectTun additionally reports the
// capability, recovery state and safe reason for the current cursor.
func (m *ManagedCoordinator) TunStatus() (bool, Issue) {
	v, p := m.InspectTun(context.Background(), m.Snapshot().ManagedCursor)
	return v.Enabled, p
}

func (m *ManagedCoordinator) InspectTun(ctx context.Context, cursor ManagedCursor) (out ManagedTunStatus, issue Issue) {
	j, p := m.begin(ctx, cursor, "tun_status")
	if p.Code != "" {
		return out, p
	}
	defer finishPlatform(m, j, &out, &issue)
	m.mu.Lock()
	if r := m.live; r != nil {
		out.Kind, out.Version = r.target.Kind, r.target.Version
		out.Enabled = r.tun && !m.engine.Idle()
	}
	out.Pending = m.tunWarning.Code != ""
	m.mu.Unlock()
	plan, p := m.inspectTun(j, !out.Enabled, j.id, false)
	out.Approved = render.SupportsTun(plan.version) && plan.version.Number == out.Version && plan.running.TUN
	out.Elevated = plan.network.Elevated
	out.ResourcesReady = plan.network.Protected && plan.network.Driver == tun.DriverRunning
	out.Available, out.Warning = p.Code == "", p
	out.Pending = out.Pending || p.Code == "tun_cleanup_pending"
	return out, p
}

// A mode-only restart never implicitly applies a newly saved candidate.
func (m *ManagedCoordinator) buildTun(j *managedJob, change managedTunPlan) (catalog.Snapshot, render.Plan, Issue) {
	var empty render.Plan
	if err := local.CheckPrivate(m.runtime, true); err != nil {
		return catalog.Snapshot{}, empty, managedStorageIssue(err)
	}
	if _, p := m.loadManaged(j); p.Code != "" {
		return catalog.Snapshot{}, empty, p
	}
	t := change.entry.target
	s, err := m.store.Revision(t.Revision)
	if err != nil || s.Revision != t.Revision || s.Active.ProfileID != t.ProfileID {
		return s, empty, managedIssue("revision_conflict")
	}
	o := render.Options{Mode: render.Manual, Kind: catalog.SingBox, SingBox: change.version,
		UDPAvailable: m.opts.UDPAvailable, ConfirmObservation: m.opts.ConfirmObservation}
	if change.enable {
		o.Mode, o.TunOperation = render.TUN, change.target.Operation
	}
	// A mode change does not grant new observation rights.
	s.Settings.Observe = s.Settings.Observe && change.observing && change.running.ClashAPI && o.ConfirmObservation && change.version.ControlIsolated
	plan, e := render.Build(s, o)
	if e != nil {
		return s, empty, managedIssue(e.Code)
	}
	if targetOf(plan.Summary()) != t {
		return s, empty, managedIssue("revision_conflict")
	}
	if p := m.engine.CheckSwitchPorts(j.ctx, change.entry.core, t.Kind, s.Settings.Ports, s.Settings.Observe); p.Code != "" {
		return s, empty, managedIssue(string(p.Code))
	}
	return s, plan, Issue{}
}

func (m *ManagedCoordinator) PreviewTun(ctx context.Context, cursor ManagedCursor, enable bool) (out ManagedTunPreview, issue Issue) {
	j, p := m.begin(ctx, cursor, "tun_preview")
	if p.Code != "" {
		return out, p
	}
	defer finishPlatform(m, j, &out, &issue)
	change, p := m.inspectTun(j, enable, j.id, true)
	if p.Code != "" {
		return out, p
	}
	if _, _, p = m.buildTun(j, change); p.Code != "" {
		return out, p
	}
	change.expires = m.opts.Now().Add(time.Minute)
	m.mu.Lock()
	defer m.mu.Unlock()
	if e, p := m.proxyEntryLocked(j.cursor.Generation); p.Code != "" || e != change.entry {
		return out, managedIssue("stale_generation")
	}
	if p = m.publishLocked(j, &managedPreview{expires: change.expires, tun: &change}); p.Code != "" {
		return out, p
	}
	impact := "关闭将中断连接，先检查并清理自有网卡、路由和 DNS，再恢复本地入口。未确认清理时保持停止。"
	if enable {
		impact = "需要管理员权限。重启会中断连接，可能短暂直连。IPv4、IPv6 和 DNS 将经隧道处理，解析使用本地上游。失败清理后最多恢复一次本地入口，不接管系统代理，不提供断网保护。"
	}
	t := change.entry.target
	return ManagedTunPreview{ID: j.id, ExpiresAt: change.expires, Enable: enable, Disconnect: true,
		RunningRevision: t.Revision, Kind: t.Kind, Version: t.Version, Impact: impact}, Issue{}
}

func (m *ManagedCoordinator) recheckTun(j *managedJob, plan *managedTunPlan) Issue {
	fresh, p := m.inspectTun(j, plan.enable, plan.target.Operation, true)
	if p.Code != "" {
		return p
	}
	fresh.expires = plan.expires
	if fresh != *plan || !plan.fresh(m.opts.Now()) {
		return managedIssue("preview_expired")
	}
	return Issue{}
}

func (m *ManagedCoordinator) SetTun(ctx context.Context, cursor ManagedCursor, id string) (issue Issue) {
	j, p := m.begin(ctx, cursor, "tun_confirm")
	if p.Code != "" {
		return p
	}
	defer m.finish(j, &issue)
	preview, p := m.consume(j, id)
	if p.Code != "" {
		return p
	}
	change := preview.tun
	if p = m.recheckTun(j, change); p.Code != "" {
		return p
	}
	s, plan, p := m.buildTun(j, *change)
	if p.Code != "" {
		return p
	}
	m.mu.Lock()
	prior, good := m.live, m.lastGood
	m.mu.Unlock()
	if prior == nil || good != change.entry.target || prior.generation != change.entry.core {
		return managedIssue("stale_generation")
	}
	record := managedRecord{Schema: 1, Operation: j.id, Old: good, Target: good}
	return m.replaceManaged(j, record, prior, s, plan, true, change)
}
