package host

import (
	"context"
	"os"
	"path/filepath"

	"github.com/13266750/juejuncn_vpn/internal/platform/tun"
	"github.com/13266750/juejuncn_vpn/internal/render"
)

const tunJournal = "tun-transaction.json"

// The durable intent precedes process creation. Only the second record,
// written after supervised readback, can authorize removal of a residual.
type tunRecord struct {
	Schema    int
	Operation string
	Baseline  tun.Baseline
	Owned     tun.Objects
	Runtime   string `json:",omitempty"`
	Identity  string `json:",omitempty"`
}

func (r tunRecord) valid() bool {
	return r.Schema == 1 && managedID.MatchString(r.Operation) && r.Baseline.Valid() &&
		(r.Owned == (tun.Objects{}) || r.Owned.Complete()) &&
		(r.Runtime == "" && r.Identity == "" || managedID.MatchString(r.Runtime) && len(r.Identity) == 64)
}

// Never infer ownership of a predecessor's plaintext from its directory
// name. Reuse the normal removal path with the exact pair verified on disk.
func (m *ManagedCoordinator) recoverTunConfig(r tunRecord) bool {
	dir := filepath.Join(m.runtime, r.Runtime)
	if !managedID.MatchString(r.Runtime) || r.Identity == "" {
		return false
	}
	owner, err := os.Lstat(dir)
	if os.IsNotExist(err) {
		return true
	}
	if err != nil {
		return false
	}
	file, err := os.Lstat(filepath.Join(dir, "config.json"))
	if err != nil {
		return false
	}
	c := &managedConfig{dir: dir, owner: owner, file: file}
	return tunConfigIdentity(c) == r.Identity && c.remove()
}

func (r tunRecord) target() tun.Target {
	return tun.Target{Operation: r.Operation, Name: render.TunName(r.Operation), Recorded: r.Owned}
}

func (m *ManagedCoordinator) tunPending() Issue {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tunWarning = managedIssue("tun_cleanup_pending")
	m.invalidateLocked()
	return m.tunWarning
}

// platformMu spans all journal and network comparisons. A missing known
// record or an unexpected new record cannot silently transfer ownership.
func (m *ManagedCoordinator) readTun() (tunRecord, os.FileInfo, Issue) {
	r, fi, err := readManagedRecord[tunRecord](m.tunDir, tunJournal)
	if err != nil || r != m.tunExpected {
		return tunRecord{}, nil, m.tunPending()
	}
	return r, fi, Issue{}
}

func (m *ManagedCoordinator) saveTun(r tunRecord) Issue {
	if _, _, p := m.readTun(); p.Code != "" {
		return p
	}
	err := writeManagedRecord(m.tunDir, tunJournal, r)
	got, _, readErr := readManagedRecord[tunRecord](m.tunDir, tunJournal)
	if readErr == nil && got == r {
		m.tunExpected = r
		return Issue{}
	}
	if err != nil && readErr == nil && got == m.tunExpected {
		return managedStorageIssue(err)
	}
	return m.tunPending()
}

func (m *ManagedCoordinator) armTun(j *managedJob, plan *managedTunPlan) Issue {
	if p := m.checkTunVersion(j.ctx, plan); p.Code != "" {
		return p
	}
	m.platformMu.Lock()
	defer m.platformMu.Unlock()
	v, proxy, p := m.tunPlatform(j.ctx, plan.target, true)
	if p.Code != "" {
		return p
	}
	if v != plan.network || proxy != plan.proxy || !plan.fresh(m.opts.Now()) {
		return managedIssue("preview_expired")
	}
	if j.ctx.Err() != nil {
		return managedIssue("canceled")
	}
	return m.saveTun(tunRecord{Schema: 1, Operation: plan.target.Operation, Baseline: v.Baseline})
}

func (m *ManagedCoordinator) verifyTun(j *managedJob, plan *managedTunPlan) Issue {
	if p := m.checkTunVersion(j.ctx, plan); p.Code != "" {
		return p
	}
	v := m.engine.Snapshot()
	if !matchesReady(v, plan.entry.target) || !v.Capabilities.Verified || !v.Capabilities.Mixed || !v.Capabilities.TUN ||
		!m.engine.VerifyListener(j.ctx, v.Generation, plan.entry.listener) {
		return managedIssue("tun_unverified")
	}
	m.platformMu.Lock()
	defer m.platformMu.Unlock()
	r, _, p := m.readTun()
	if p.Code != "" {
		return p
	}
	net, err := m.platform.tun.Inspect(j.ctx, plan.target, v.Generation)
	if err != nil || !net.ProvesCreation(r.Operation, v.Generation) ||
		!m.engine.VerifyListener(j.ctx, v.Generation, plan.entry.listener) {
		return managedIssue("tun_owner_unknown")
	}
	if r.target() != plan.target || net.Baseline != r.Baseline {
		return managedIssue("tun_conflict")
	}
	r.Owned = net.Present
	if p = m.saveTun(r); p.Code != "" {
		return p
	}
	// A late platform change invalidates this activation, even if the core
	// itself is ready. Leave the durable proof in place for stop/cleanup.
	proxy, i := m.platform.proxy.Inspect(nil)
	if proxy.Active || proxy.Pending || proxy.Phase != "" || i.ConfirmExit {
		return m.proxyFailure(proxy, i)
	}
	if i.Code != "" || proxy != plan.proxy {
		return managedIssue("preview_expired")
	}
	if p = tunRequirements(net); p.Code != "" {
		return p
	}
	// Keep the independently verified object record for rollback even if
	// the data path is missing, one-sided, or from another generation.
	if !net.Traffic.Valid(v.Generation, r.Owned) {
		return managedIssue("tun_unverified")
	}
	return Issue{}
}

// Startup and explicit repair may inspect a predecessor. Routine stops and
// concurrent shutdown requests must never replay a failed removal.
func (m *ManagedCoordinator) cleanTun(run *managedRun, explicit bool) Issue {
	m.platformMu.Lock()
	defer m.platformMu.Unlock()
	m.mu.Lock()
	stale, warning, proxy := m.live != run, m.tunWarning, m.proxy.warning
	m.mu.Unlock()
	if stale {
		return Issue{}
	}
	if !explicit && warning.Code != "" {
		return warning
	}
	if explicit && m.tunExpected == (tunRecord{}) {
		r, _, err := readManagedRecord[tunRecord](m.tunDir, tunJournal)
		if err != nil || r == (tunRecord{}) && warning.Code != "" {
			return m.tunPending()
		}
		if r == (tunRecord{}) {
			return Issue{}
		}
		m.tunExpected = r
	}
	r, fi, p := m.readTun()
	if p.Code != "" || fi == nil {
		return p
	}
	if !m.engine.Idle() || proxy.Code != "" || m.platform.tun == nil {
		return m.tunPending()
	}
	ctx := context.Background()
	adapter := m.platform.tun
	v, err := adapter.Inspect(ctx, r.target(), "")
	// Live generation evidence after stop contradicts the idle check.
	// Do not touch an interface until the platform can reconcile it.
	if err != nil || !v.OwnershipReady || v.Baseline != r.Baseline || v.Conflict() ||
		v.CreatorGeneration != "" || v.Traffic != (tun.TrafficProof{}) {
		return m.tunPending()
	}
	if v.Present != (tun.Objects{}) {
		if !v.Elevated || !v.Protected || !v.Proves(r.Operation, r.Owned) {
			return m.tunPending()
		}
		if _, current, p := m.readTun(); p.Code != "" || current == nil || !os.SameFile(fi, current) ||
			adapter.RemoveOwned(ctx, r.target(), v) != nil {
			return m.tunPending()
		}
		v, err = adapter.Inspect(ctx, r.target(), "")
	}
	if err != nil || !v.OwnershipReady || v.Baseline != r.Baseline || v.Conflict() ||
		v.Present != (tun.Objects{}) || v.Proven != (tun.Objects{}) || v.Owner != "" ||
		v.CreatorGeneration != "" || v.Traffic != (tun.TrafficProof{}) {
		return m.tunPending()
	}
	if _, _, p = m.readTun(); p.Code != "" {
		return p
	}
	if run == nil && r.Runtime != "" && (!v.Protected || !m.recoverTunConfig(r)) {
		return m.tunPending()
	}
	root, err := os.OpenRoot(m.tunDir)
	if err != nil {
		return m.tunPending()
	}
	defer root.Close()
	if !removeManagedFile(root, tunJournal, fi) {
		return m.tunPending()
	}
	m.tunExpected = tunRecord{}
	m.mu.Lock()
	m.tunWarning = Issue{}
	if m.problem.Code == "tun_cleanup_pending" {
		m.problem = Issue{}
	}
	m.mu.Unlock()
	return Issue{}
}

// CleanupTun only retries after the supervisor proves the child has gone.
// There is no force-delete or ignore-differences option.
func (m *ManagedCoordinator) CleanupTun(ctx context.Context, cursor ManagedCursor) (issue Issue) {
	j, p := m.begin(ctx, cursor, "tun_cleanup")
	if p.Code != "" {
		return p
	}
	defer m.finish(j, &issue)
	m.mu.Lock()
	r := m.live
	p = m.matchLocked(j)
	if p.Code == "" {
		switch {
		case m.proxy.warning.Code != "":
			p = m.proxy.warning
		case !m.engine.Idle():
			p = managedIssue("busy")
		default:
			j.sealed = true
			m.invalidateLocked()
		}
	}
	m.mu.Unlock()
	if p.Code != "" {
		return p
	}
	return m.finishStopped(r, true)
}
