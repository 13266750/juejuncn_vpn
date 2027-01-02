package host

import (
	"context"
	"slices"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/catalog"
	"github.com/13266750/juejuncn_vpn/internal/corestore"
	"github.com/13266750/juejuncn_vpn/internal/engine"
	"github.com/13266750/juejuncn_vpn/internal/local"
	"github.com/13266750/juejuncn_vpn/internal/render"
)

type ManagedPlanPreview struct {
	ID          string
	ExpiresAt   time.Time
	Summary     render.Summary
	Disconnect  bool
	Impact      string
	Observation Issue
}

// The approval and installed asset check precede this exact-version feature
// matrix. Earlier releases retain their original scope (docs/71, 72, 81, 82).
func productionFeatures(kind engine.Kind, version string) render.Features {
	const basic = render.Trojan | render.TLS | render.Routing | render.Reject
	const common = basic | render.VMess | render.VLESS | render.Shadowsocks | render.WebSocket
	const extended = common | render.GRPC | render.TLSFingerprint
	const quic = render.Hysteria2 | render.TUIC | render.Hysteria
	switch kind {
	case engine.SingBox:
		switch version {
		case "1.14.13":
			return extended | render.HTTPUpgrade | render.Shadowsocks2022 | quic | render.AnyTLS
		case "1.14.12":
			return basic
		}
	case engine.Xray:
		switch version {
		case "26.12.31":
			return extended | render.HTTPUpgrade | render.XHTTP | render.Vision | render.Reality
		case "26.12.22":
			return basic
		}
	case engine.Mihomo:
		switch version {
		case "1.19.36":
			return extended | render.Vision | render.Shadowsocks2022 | quic | render.AnyTLS | render.WireGuard
		case "1.19.35":
			return common | render.Vision | render.Hysteria2
		}
	}
	return 0
}

func (m *ManagedCoordinator) selected(ctx context.Context, kind engine.Kind) (render.Version, Issue) {
	if m.registry == nil {
		return render.Version{}, managedIssue("version_unverified")
	}
	s, i := m.registry.Installed(ctx, kind)
	if ctx.Err() != nil {
		return render.Version{}, managedIssue("canceled")
	}
	switch i.Code {
	case corestore.NotInstalled, corestore.Unverified:
		return render.Version{}, Issue{}
	case "":
	default:
		return render.Version{}, managedIssue("integrity_failed")
	}
	for _, entry := range s.Installed {
		if entry.Version == s.Selected && corestore.ValidVersion(s.Selected) && entry.Capabilities.Verified {
			v := render.Version{Number: s.Selected, Capabilities: engine.Capabilities{Verified: true, Mixed: kind == engine.SingBox || kind == engine.Mihomo}}
			v.Capabilities.TUN = kind == engine.SingBox && entry.Capabilities.TUN
			if m.opts.Features != nil {
				v.Features = m.opts.Features(kind, s.Selected)
			} else {
				v.Features = productionFeatures(kind, s.Selected)
			}
			if kind == engine.SingBox && entry.Capabilities.Observation && m.opts.ControlIsolated != nil {
				v.Capabilities.ClashAPI = true
				v.ControlIsolated = m.opts.ControlIsolated(kind, s.Selected)
			}
			return v, Issue{}
		}
	}
	return render.Version{}, Issue{}
}

func (m *ManagedCoordinator) resolve(ctx context.Context, s catalog.Snapshot, kind string, reusable string) (render.Plan, render.Summary, Issue) {
	if err := local.CheckPrivate(m.runtime, true); err != nil {
		return render.Plan{}, render.Summary{}, managedStorageIssue(err)
	}
	o := render.Options{Mode: render.Manual, Kind: kind, UDPAvailable: m.opts.UDPAvailable}
	for _, candidate := range []struct {
		kind    engine.Kind
		version *render.Version
	}{{engine.SingBox, &o.SingBox}, {engine.Xray, &o.Xray}, {engine.Mihomo, &o.Mihomo}} {
		if kind != "" && kind != catalog.Auto && kind != string(candidate.kind) {
			continue
		}
		v, p := m.selected(ctx, candidate.kind)
		if p.Code != "" {
			return render.Plan{}, render.Summary{}, p
		}
		*candidate.version = v
	}
	// Resolve the mandatory plan first. Optional telemetry must never
	// influence core selection or make an otherwise usable plan fail.
	requested := s.Settings.Observe
	s.Settings.Observe = false
	summary, e := render.Recommend(s, o)
	if e != nil {
		return render.Plan{}, summary, managedIssue(e.Code)
	}
	if requested && m.opts.ConfirmObservation && summary.Kind == catalog.SingBox && o.SingBox.ControlIsolated {
		optional, opt := s, o
		optional.Settings.Observe, opt.ConfirmObservation, opt.Kind = true, true, summary.Kind
		if plan, err := render.Build(optional, opt); err == nil {
			if problem := m.engine.CheckSwitchPorts(ctx, reusable, engine.SingBox, s.Settings.Ports, true); problem.Code == "" {
				return plan, plan.Summary(), Issue{}
			}
		}
	}
	if problem := m.engine.CheckSwitchPorts(ctx, reusable, engine.Kind(summary.Kind), s.Settings.Ports, false); problem.Code != "" {
		return render.Plan{}, summary, managedIssue(string(problem.Code))
	}
	plan, e := render.Build(s, o)
	if e != nil {
		return render.Plan{}, summary, managedIssue(e.Code)
	}
	return plan, summary, Issue{}
}

func (m *ManagedCoordinator) PreviewApply(ctx context.Context, cursor ManagedCursor, kind string) (out ManagedPlanPreview, issue Issue) {
	j, p := m.begin(ctx, cursor, "preview")
	if p.Code != "" {
		return out, p
	}
	defer m.finish(j, &issue)
	s, p := m.loadManaged(j)
	if p.Code != "" {
		return out, p
	}
	var reuse string
	m.mu.Lock()
	if m.live != nil {
		reuse = m.live.generation
		out.Disconnect = true
		out.Impact = "切换会中断连接，期间可能恢复原网络路径。只恢复本地入口，不自动接管系统代理。"
	}
	m.mu.Unlock()
	_, out.Summary, p = m.resolve(j.ctx, s, kind, reuse)
	if p.Code != "" {
		return out, p
	}
	if s.Settings.Observe && !out.Summary.Observe {
		out.Observation = managedIssue("stats_unavailable")
	}
	out.ID, out.ExpiresAt = j.id, m.opts.Now().Add(time.Minute)
	bound := out
	bound.Summary.Listeners = slices.Clone(out.Summary.Listeners)
	return out, m.publish(j, &managedPreview{expires: out.ExpiresAt, plan: &bound})
}

func (m *ManagedCoordinator) Start(ctx context.Context, cursor ManagedCursor, preview string) Issue {
	return m.applyManaged(ctx, cursor, preview, true)
}

func (m *ManagedCoordinator) ApplyPlan(ctx context.Context, cursor ManagedCursor, preview string) Issue {
	return m.applyManaged(ctx, cursor, preview, false)
}

func (m *ManagedCoordinator) applyManaged(ctx context.Context, cursor ManagedCursor, id string, startOnly bool) (issue Issue) {
	j, p := m.begin(ctx, cursor, "confirm")
	if p.Code != "" {
		return p
	}
	defer m.finish(j, &issue)
	preview, p := m.consume(j, id)
	if p.Code != "" {
		return p
	}
	m.mu.Lock()
	prior, good := m.live, m.lastGood
	if startOnly && prior != nil || preview.plan.Disconnect != (prior != nil) {
		m.mu.Unlock()
		return managedIssue("busy")
	}
	if p = m.checkLocked(j); p.Code != "" {
		m.mu.Unlock()
		return p
	}
	// Rejected or replayed confirmations must not overwrite the actual
	// attempt's result, even if submitted with a freshly read cursor.
	j.name = "apply"
	// A rejected preflight must not orphan a live, confirmed proxy. Keep
	// that generation intact until prepared is durable and we commit to stop.
	keepOwner := m.proxy.owner != nil
	if !keepOwner {
		m.rotateLocked()
		j.cursor = m.cursor
	}
	m.problem, m.rollback, m.rolledBack = Issue{}, Issue{}, false
	m.mu.Unlock()

	s, p := m.loadManaged(j)
	if p.Code != "" {
		return p
	}
	reuse := ""
	if prior != nil {
		reuse = prior.generation
	}
	plan, summary, p := m.resolve(j.ctx, s, preview.plan.Summary.Kind, reuse)
	if p.Code != "" {
		return p
	}
	target := targetOf(summary)
	if target != targetOf(preview.plan.Summary) || !slices.Equal(summary.Listeners, preview.plan.Summary.Listeners) ||
		prior != nil && prior.target.Kind == target.Kind && prior.target.Version != target.Version {
		return managedIssue("revision_conflict")
	}
	if j.ctx.Err() != nil {
		return managedIssue("canceled")
	}
	record := managedRecord{Schema: 1, Operation: j.id, Old: good, Target: target}
	return m.replaceManaged(j, record, prior, s, plan, keepOwner, nil)
}

// A mode change keeps the running revision even if an unapplied candidate
// exists. It crosses the same stop, commit and one-shot rollback boundaries.
func (m *ManagedCoordinator) replaceManaged(j *managedJob, record managedRecord, prior *managedRun, s catalog.Snapshot, plan render.Plan, keepOwner bool, change *managedTunPlan) Issue {
	var p Issue
	if p = m.persist(record, prepared); p.Code != "" {
		return p
	}
	if j.ctx.Err() != nil {
		m.persist(record, aborted)
		return managedIssue("canceled")
	}
	if keepOwner {
		if change != nil {
			if p = m.recheckTun(j, change); p.Code != "" {
				m.persist(record, aborted)
				return p
			}
		}
		m.mu.Lock()
		p = m.checkLocked(j)
		if p.Code == "" && change != nil {
			if entry, e := m.proxyEntryLocked(j.cursor.Generation); e.Code != "" || entry != change.entry {
				p = managedIssue("stale_generation")
			}
		}
		if p.Code == "" {
			j.name = "apply"
			m.problem, m.rollback, m.rolledBack = Issue{}, Issue{}, false
			m.rotateLocked()
			j.cursor = m.cursor
		}
		m.mu.Unlock()
		if p.Code != "" {
			m.persist(record, aborted)
			return p
		}
	}
	// TUN changes already proved there is no owned proxy. Never adopt or
	// restore a newly appearing transaction on this path.
	if change == nil {
		p = m.stopRun()
	} else {
		p = m.stopCore()
	}
	if p.Code != "" {
		return p
	}
	p = m.persist(record, oldStopped)
	if p.Code == "" && change != nil && change.enable {
		p = m.armTun(j, change)
	}
	if p.Code == "" {
		p = m.launchManaged(j.ctx, s, plan)
	}
	if p.Code == "" && change != nil && change.enable {
		p = m.verifyTun(j, change)
	}
	if p.Code == "" {
		p = m.persist(record, newReady)
	}
	if p.Code == "" {
		p = m.commitManaged(j, record)
	}
	if p.Code == "" {
		return Issue{}
	}
	m.recoverManaged(j, record, prior != nil && !prior.tun, p)
	m.mu.Lock()
	warning := m.tunWarning
	m.mu.Unlock()
	if warning.Code != "" {
		warning.Cause = p.Code
		return warning
	}
	return p
}

// A failed write can mean the rename already succeeded. Read the actual
// commit point exactly once, never replay a write whose result is unknown.
func (m *ManagedCoordinator) persist(record managedRecord, stage string) Issue {
	record.Stage = stage
	before, err := m.journal.read()
	if err == nil && before == m.record {
		writeErr := m.journal.write(record)
		actual, readErr := m.journal.read()
		switch {
		case readErr == nil && actual == record:
			m.record = record
			return Issue{}
		case readErr == nil && actual == before && writeErr != nil:
			return managedStorageIssue(writeErr)
		}
	}
	p := managedIssue("commit_unconfirmed")
	m.block(p, true)
	return p
}

func matchesReady(v engine.Snapshot, t managedTarget) bool {
	e := v.Evidence
	return v.CanOperate() && v.Kind == t.Kind && v.Version == t.Version && v.Revision == t.Revision &&
		e.Kind == t.Kind && e.Version == t.Version && e.Revision == t.Revision && e.HTTP != 0 && e.SOCKS != 0
}

func (m *ManagedCoordinator) launchManaged(ctx context.Context, s catalog.Snapshot, plan render.Plan) Issue {
	if ctx.Err() != nil {
		return managedIssue("canceled")
	}
	if !m.engine.Idle() {
		return managedIssue("busy")
	}
	target := targetOf(plan.Summary())
	if p := m.engine.CheckSwitchPorts(ctx, "", target.Kind, s.Settings.Ports, plan.Summary().Observe); p.Code != "" {
		return managedIssue(string(p.Code))
	}
	config, input, err := prepareManagedConfig(m.runtime, plan, s.Settings.Ports)
	if config != nil {
		m.mu.Lock()
		m.live = &managedRun{target: target, config: config, tun: plan.Summary().Mode == render.TUN}
		m.mu.Unlock()
	}
	if err != nil {
		return managedStorageIssue(err)
	}
	if ctx.Err() != nil {
		return managedIssue("canceled")
	}
	p := m.engine.Start(ctx, input)
	v := m.engine.Snapshot()
	if v.Phase == engine.RecoveryRequired {
		recovery := managedIssue(string(v.Problem.Code))
		m.block(recovery, false)
		return recovery
	}
	if p.Code != "" {
		return managedIssue(string(p.Code))
	}
	var httpPort, socksPort uint16
	for _, listener := range plan.Summary().Listeners {
		switch listener.Purpose {
		case engine.Mixed:
			httpPort, socksPort = listener.Port, listener.Port
		case engine.HTTP:
			httpPort = listener.Port
		case engine.SOCKS:
			socksPort = listener.Port
		}
	}
	if !matchesReady(v, target) || v.Evidence.HTTP != httpPort || v.Evidence.SOCKS != socksPort {
		return managedIssue("probe_timeout")
	}
	http, nodes, source := m.runServices(s, plan, v)
	m.mu.Lock()
	m.live.generation, m.live.http, m.live.nodes, m.live.source = v.Generation, http, nodes, source
	m.live.socks = v.Evidence.SOCKS
	m.mu.Unlock()
	return Issue{}
}

func (m *ManagedCoordinator) commitManaged(j *managedJob, record managedRecord) Issue {
	s, p := m.loadManaged(j)
	if p.Code != "" {
		return p
	}
	m.mu.Lock()
	if p = m.checkLocked(j); p.Code == "" {
		v := m.engine.Snapshot()
		if (s.Revision == record.Target.Revision && s.Active.ProfileID != record.Target.ProfileID) ||
			!matchesReady(v, record.Target) || v.Generation != m.live.generation || m.live.tun && !v.Capabilities.TUN {
			p = managedIssue("stale_generation")
		} else {
			j.sealed = true
		}
	}
	m.mu.Unlock()
	if p.Code != "" {
		return p
	}
	if p = m.persist(record, committed); p.Code != "" {
		return p
	}
	m.mu.Lock()
	m.lastGood = record.Target
	r := m.live
	m.mu.Unlock()
	go m.watchManaged(r)
	return Issue{}
}

func (m *ManagedCoordinator) stopRun() Issue {
	if p := m.releaseProxy(); p.Code != "" {
		return p
	}
	return m.stopCore()
}

func (m *ManagedCoordinator) stopCore() Issue {
	m.mu.Lock()
	r := m.live
	m.mu.Unlock()
	if !m.engine.Idle() {
		if p := m.engine.Stop(context.Background()); p.Code != "" {
			issue := managedIssue(string(p.Code))
			m.block(issue, false)
			return issue
		}
	}
	if !m.engine.Idle() {
		p := managedIssue("owner_unknown")
		m.block(p, false)
		return p
	}
	// The caller already rotated the host generation. A failed cleanup
	// retains this run for explicit recovery, not a second exit notification.
	if r != nil {
		m.mu.Lock()
		r.stopped = true
		m.mu.Unlock()
	}
	return m.finishStopped(r, false)
}

func (m *ManagedCoordinator) finishStopped(r *managedRun, explicit bool) Issue {
	if p := m.cleanTun(r, explicit); p.Code != "" {
		return p
	}
	if r != nil {
		if !r.config.remove() {
			p := managedIssue("cleanup_pending")
			m.block(p, false)
			return p
		}
		m.mu.Lock()
		if m.live == r {
			m.live = nil
		}
		m.mu.Unlock()
	}
	return Issue{}
}

// Autonomous exits revoke the cursor and clean only the finished run. A
// concurrent explicit stop/switch owns the same cleanup through stopRun.
func (m *ManagedCoordinator) watchManaged(r *managedRun) {
	<-m.engine.Finished(r.generation)
	for {
		m.mu.Lock()
		if m.live != r || r.stopped || m.drain != nil {
			m.mu.Unlock()
			return
		}
		if j := m.job; j != nil && j.name == "apply" {
			m.mu.Unlock()
			<-j.done
			continue
		}
		m.rotateLocked()
		v := m.engine.Snapshot()
		if !m.engine.Idle() {
			m.recovery = managedIssue(string(v.Problem.Code))
			m.mu.Unlock()
			return
		}
		m.mu.Unlock()
		m.entryLost(r.generation)
		if p := m.cleanTun(r, false); p.Code != "" {
			return
		}
		ok := r.config.remove()
		m.mu.Lock()
		if m.live == r {
			if ok {
				m.live = nil
				m.problem = managedIssue(string(v.Problem.Code))
			} else {
				m.recovery = managedIssue("cleanup_pending")
			}
		}
		m.mu.Unlock()
		return
	}
}

func (m *ManagedCoordinator) recoverManaged(j *managedJob, record managedRecord, wasRunning bool, cause Issue) {
	m.mu.Lock()
	blocked := m.recoveryLocked().Code != ""
	uncommittedTun := m.live != nil && m.live.tun
	m.mu.Unlock()
	if blocked && m.engine.Snapshot().Phase == engine.RecoveryRequired {
		return
	}
	// An uncommitted tunnel must stop even if a foreign proxy transaction
	// appeared meanwhile. Its network journal survives the proxy barrier.
	stop := m.stopRun
	if uncommittedTun {
		stop = m.stopCore
	}
	if stop().Code != "" || blocked {
		return
	}
	if !wasRunning || cause.Code == "canceled" || j.ctx.Err() != nil {
		m.persist(record, aborted)
		return
	}
	m.mu.Lock()
	if m.drain != nil || j.ctx.Err() != nil {
		m.mu.Unlock()
		return
	}
	m.rotateLocked()
	j.cursor = m.cursor
	j.sealed = false // a known failed commit may still be canceled during rollback
	m.mu.Unlock()
	p := m.rollbackManaged(j.ctx, record.Old)
	if p.Code == "" {
		m.mu.Lock()
		p = m.checkLocked(j)
		if p.Code == "" {
			j.sealed = true
			m.rolledBack = true
		}
		m.mu.Unlock()
	}
	if p.Code != "" {
		if m.engine.Snapshot().Phase != engine.RecoveryRequired {
			m.stopRun()
		}
		if j.ctx.Err() == nil && p.Code != "canceled" {
			m.mu.Lock()
			m.rollback = p
			if m.recovery.Code == "" {
				m.recovery = managedIssue("rollback_failed")
			}
			m.mu.Unlock()
		} else if m.engine.Idle() {
			m.persist(record, aborted)
		}
		return
	}
	m.mu.Lock()
	r := m.live
	m.mu.Unlock()
	go m.watchManaged(r)
	m.persist(record, aborted)
}

func (m *ManagedCoordinator) rollbackManaged(ctx context.Context, old managedTarget) Issue {
	s, err := m.store.Revision(old.Revision)
	if err != nil || old.Revision == 0 || s.Active.ProfileID != old.ProfileID {
		return managedIssue("revision_conflict")
	}
	// A rollback only restores the old manual entry, never a controller
	// that was not part of the newly confirmed preview.
	s.Settings.Observe = false
	plan, summary, p := m.resolve(ctx, s, string(old.Kind), "")
	if p.Code != "" {
		return p
	}
	if targetOf(summary) != old {
		return managedIssue("revision_conflict")
	}
	return m.launchManaged(ctx, s, plan)
}
