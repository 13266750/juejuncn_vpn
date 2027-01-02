package host

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/catalog"
	"github.com/13266750/juejuncn_vpn/internal/corestore"
	"github.com/13266750/juejuncn_vpn/internal/engine"
	"github.com/13266750/juejuncn_vpn/internal/local"
	"github.com/13266750/juejuncn_vpn/internal/observe"
	"github.com/13266750/juejuncn_vpn/internal/render"
)

// LocalUDPAvailable checks local datagram support without sending a packet.
// It makes no claim about remote reachability.
func LocalUDPAvailable() bool {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	return err == nil && conn.Close() == nil
}

// ManagedOptions is a trusted Go dependency bundle, never a binding. Fetch
// receives only a stored source and must enforce the HTTPS transport policy.
// Features must come from acceptance evidence for the exact selected release.
type ManagedOptions struct {
	// ChooseArchive is a native user gesture. No path crosses the bridge.
	ChooseArchive func(context.Context, string) (string, error)
	Fetch         func(context.Context, catalog.Source) ([]byte, error)
	Features      func(engine.Kind, string) render.Features
	UDPAvailable  bool
	Hooks         engine.Hooks
	Now           func() time.Time
	// Require opt-in, verified release capability and separate evidence
	// that this exact controller is isolated from local proxy clients.
	ConfirmObservation bool
	ControlIsolated    func(engine.Kind, string) bool
}

type managedCatalog interface {
	Load() (catalog.Snapshot, error)
	Revision(uint64) (catalog.Snapshot, error)
	Save(catalog.Snapshot) (catalog.Commit, error)
	Restore(catalog.Snapshot, func() error) (catalog.Commit, error)
	Close() error
}

type managedRegistry interface {
	Installed(context.Context, engine.Kind) (corestore.Snapshot, corestore.Issue)
}

type managedEngine interface {
	Snapshot() engine.Snapshot
	Idle() bool
	CheckSwitchPorts(context.Context, string, engine.Kind, engine.Ports, bool) engine.Problem
	VerifyListener(context.Context, string, engine.Listener) bool
	Start(context.Context, engine.Plan) engine.Problem
	Stop(context.Context) engine.Problem
	Refresh(context.Context, string) engine.Problem
	Finished(string) <-chan struct{}
}

type ManagedCursor struct {
	Generation string
	Revision   uint64
}

type ManagedSnapshot struct {
	ManagedCursor
	LastGoodRevision, RunningRevision uint64
	Phase                             engine.Phase
	Kind                              engine.Kind
	Version                           string
	RunningProfileID, Mode, Host      string
	HTTP, SOCKS                       uint16
	Capabilities                      engine.Capabilities
	Stale, Closed, RolledBack         bool
	ObservationEnabled                bool
	Operation, OperationID            string
	Problem, Recovery, Rollback       Issue
	ProxyActive                       bool
	ProxyWarning, TunWarning          Issue
}

type managedJob struct {
	id, name string
	cursor   ManagedCursor
	ctx      context.Context
	cancel   context.CancelFunc
	done     chan struct{}
	sealed   bool
	result   Issue
}

type managedRun struct {
	target     managedTarget
	tun        bool
	stopped    bool // mu: explicit stop confirmed, cleanup may still be pending
	generation string
	config     *managedConfig
	http       engine.Listener
	socks      uint16
	nodes      map[string]testEndpoint
	source     observe.Source
}

type managedPreview struct {
	restore       *restoreFile
	id            string
	cursor        ManagedCursor
	expires       time.Time
	candidate     *catalog.Snapshot
	importProfile string
	action        string
	plan          *ManagedPlanPreview
	test          *TestPreview
	proxy         *managedProxyPlan
	tun           *managedTunPlan
	timer         *time.Timer
}

// ManagedCoordinator owns a single writer slot, one preview and one process
// slot. No disk, fetch, launch or restore callback runs under mu.
type ManagedCoordinator struct {
	mu sync.Mutex
	// The engine can autonomously lose readiness during a platform call.
	// Never acquire platformMu while holding mu or waiting for the engine.
	platformMu  sync.Mutex
	platform    managedPlatform
	proxy       managedProxyRuntime
	tunDir      string
	tunExpected tunRecord // platformMu, including the write-ahead interval
	tunWarning  Issue     // mu, independent of proxy and storage recovery
	store       managedCatalog
	registry    managedRegistry
	engine      managedEngine
	opts        ManagedOptions
	lock        io.Closer
	journal     managedJournal
	record      managedRecord
	runtime     string

	cursor                      ManagedCursor
	restoredRevision            uint64
	selection                   ManagedSelection
	lastGood                    managedTarget
	live                        *managedRun
	preview                     *managedPreview
	job, drain                  *managedJob
	sampler                     *observe.Sampler
	test                        *TestJob
	network                     probeNetwork
	probeSlots                  chan struct{}
	closed, frozen, rolledBack  bool
	problem, recovery, rollback Issue
}

// OpenManaged takes the desktop instance lock and recovers the shared proxy
// journal first. Once locked, even a damaged catalog leaves a recovery handle.
func OpenManaged(dirs local.Dirs, registry *corestore.Registry, opts ManagedOptions) (*ManagedCoordinator, Issue) {
	return openManaged(dirs, registry, opts, nativeManagedPlatform(dirs, registry))
}

func openManaged(dirs local.Dirs, registry *corestore.Registry, opts ManagedOptions, platform managedPlatform) (*ManagedCoordinator, Issue) {
	if !filepath.IsAbs(dirs.State) || filepath.Clean(dirs.State) != dirs.State || dirs.State == dirs.Data || platform.proxy == nil {
		return nil, managedIssue("config_invalid")
	}
	app := filepath.Dir(dirs.Data)
	if app == dirs.State {
		return nil, managedIssue("unsafe_path")
	}
	// Create a shared parent with the private ACL before making state.
	if filepath.Dir(dirs.State) == app {
		if err := local.EnsurePrivateDir(app); err != nil {
			return nil, managedStorageIssue(err)
		}
	}
	if err := local.EnsurePrivateDir(dirs.State); err != nil {
		return nil, managedStorageIssue(err)
	}
	lock, err := local.Acquire(dirs.State)
	if err != nil {
		return nil, managedStorageIssue(err)
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	m := &ManagedCoordinator{lock: lock, platform: platform, opts: opts,
		cursor: ManagedCursor{Generation: catalog.NewID()}}
	m.engine = engine.New(registry, m.platformHooks(opts.Hooks))
	m.restorePlatform(true)
	m.tunDir = dirs.State
	m.runtime = filepath.Join(app, "managed", "v1", "runtime")
	m.cleanTun(nil, true)
	switch {
	case !filepath.IsAbs(dirs.Data) || filepath.Clean(dirs.Data) != dirs.Data || filepath.Dir(app) == app:
		m.block(managedIssue("unsafe_path"), true)
	case registry == nil:
		m.block(managedIssue("version_unverified"), true)
	default:
		m.registry = registry
		// Recover both core manifests under the desktop lock, after platform
		// recovery. An uncertain commit blocks writes, not recovery controls.
		if p := registry.Recover(context.Background()); p.Code != "" {
			m.block(managedIssue("commit_unconfirmed"), true)
		}
		m.openCatalog(app)
	}
	return m, Issue{}
}

func (m *ManagedCoordinator) openCatalog(app string) {
	store, err := catalog.Open(app)
	if err != nil {
		m.block(managedStorageIssue(err), true)
		return
	}
	m.store = store
	if p := m.initManaged(filepath.Join(app, "managed", "v1")); p.Code != "" {
		m.block(p, true)
	}
}

func newManaged(base string, store managedCatalog, reg managedRegistry, supervisor managedEngine, opts ManagedOptions) (*ManagedCoordinator, Issue) {
	m := &ManagedCoordinator{store: store, registry: reg, engine: supervisor, opts: opts}
	if p := m.initManaged(base); p.Code != "" {
		return nil, p
	}
	return m, Issue{}
}

func (m *ManagedCoordinator) initManaged(base string) Issue {
	if m.opts.Now == nil {
		m.opts.Now = time.Now
	}
	dir := filepath.Join(base, "transactions")
	runDir := filepath.Join(base, "runtime")
	for _, path := range []string{base, dir, runDir} {
		if err := local.EnsurePrivateDir(path); err != nil {
			return managedStorageIssue(err)
		}
	}
	s, err := m.store.Load()
	if err != nil {
		return managedStorageIssue(err)
	}
	m.runtime, m.journal = runDir, diskJournal{dir}
	if m.tunDir == "" {
		m.tunDir = dir
		m.cleanTun(nil, true)
	}
	m.probeSlots = make(chan struct{}, testConcurrency)
	m.cursor = ManagedCursor{catalog.NewID(), s.Revision}
	m.selection = selectionOf(s)
	record, err := m.journal.read()
	m.record = record
	good := record.lastGood()
	if err != nil || record.Target.Revision > s.Revision || good.Revision < s.Active.LastGoodRevision {
		m.block(managedIssue("commit_unconfirmed"), true)
	} else if good.Revision != 0 {
		previous, err := m.store.Revision(good.Revision)
		if err != nil || previous.Active.ProfileID != good.ProfileID {
			m.block(managedIssue("commit_unconfirmed"), true)
		} else {
			m.lastGood = good
		}
	}
	switch record.Stage {
	case prepared, oldStopped, newReady:
		m.problem = managedIssue("apply_interrupted")
	}
	// No process handles survive a restart. Never infer ownership from a
	// directory name, or silently discard a plaintext predecessor.
	if entries, err := os.ReadDir(runDir); err != nil || len(entries) != 0 || !m.engine.Idle() {
		m.block(managedIssue("cleanup_pending"), true)
	}
	return Issue{}
}

func (m *ManagedCoordinator) block(p Issue, frozen bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.frozen {
		m.recovery, m.frozen = p, frozen
	}
}

func (m *ManagedCoordinator) invalidateLocked() {
	if m.preview != nil {
		m.preview.timer.Stop()
		if m.preview.restore != nil {
			m.preview.restore.file.Close()
		}
		m.preview = nil
	}
}

func (m *ManagedCoordinator) rotateLocked() {
	m.invalidateLocked()
	if m.sampler != nil {
		m.sampler.SetSamplingVisible(false)
		m.sampler = nil
	}
	if m.job != nil && m.job.name == "test" {
		m.job.cancel()
	}
	m.test = nil
	m.cursor.Generation = catalog.NewID()
}

func (m *ManagedCoordinator) Snapshot() ManagedSnapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.snapshotLocked()
}

func (m *ManagedCoordinator) snapshotLocked() ManagedSnapshot {
	v := m.engine.Snapshot()
	out := ManagedSnapshot{ManagedCursor: m.cursor, LastGoodRevision: m.lastGood.Revision, Closed: m.closed,
		ProxyActive: m.proxy.owner != nil && m.proxy.warning.Code == "", ProxyWarning: m.proxy.warning, TunWarning: m.tunWarning,
		Phase: v.Phase, Problem: m.problem, Recovery: m.recovery, Rollback: m.rollback, RolledBack: m.rolledBack, Stale: true}
	if m.job != nil {
		out.Operation, out.OperationID = m.job.name, m.job.id
		if m.job.name == "apply" && (v.Phase == engine.Stopped || v.Phase == engine.Ready || v.Phase == engine.Failed) {
			out.Phase = engine.Preparing
		}
	}
	if m.drain != nil {
		out.Operation, out.OperationID, out.Phase = m.drain.name, m.drain.id, engine.Stopping
	}
	if v.Phase == engine.RecoveryRequired {
		out.Recovery = managedIssue(string(v.Problem.Code))
	}
	if m.tunWarning.Code != "" {
		out.Recovery = m.tunWarning
	}
	if m.proxy.warning.Code != "" {
		out.Recovery = m.proxy.warning
	}
	if out.Recovery.Code != "" {
		out.Phase = engine.RecoveryRequired
	} else if v.Problem.Code != "" && out.Problem.Code == "" {
		out.Problem = managedIssue(string(v.Problem.Code))
	}
	if r := m.live; r != nil && r.generation != "" && v.Generation == r.generation && v.Phase == engine.Ready && out.Phase == engine.Ready {
		out.RunningRevision, out.Kind, out.Version = r.target.Revision, r.target.Kind, r.target.Version
		out.RunningProfileID, out.Mode = r.target.ProfileID, render.Manual
		if r.tun {
			out.Mode = render.TUN
		}
		out.Capabilities = v.Capabilities
		out.ObservationEnabled = r.source != nil
		if matchesReady(v, r.target) {
			out.Host = "127.0.0.1"
			out.Stale, out.HTTP, out.SOCKS = false, v.Evidence.HTTP, v.Evidence.SOCKS
		}
	}
	return out
}

// Refresh shares the supervisor's probe, never the write slot. The response
// is a fresh host view. A superseded probe cannot publish a notice or entries.
func (m *ManagedCoordinator) Refresh(ctx context.Context, generation string) (ManagedSnapshot, Issue) {
	m.mu.Lock()
	r := m.live
	if generation != m.cursor.Generation || r == nil || r.generation == "" || m.drain != nil ||
		m.recoveryLocked().Code != "" || m.job != nil && m.job.name == "apply" {
		m.mu.Unlock()
		return m.Snapshot(), managedIssue("stale_generation")
	}
	m.mu.Unlock()
	p := m.engine.Refresh(ctx, r.generation)
	s := m.Snapshot()
	if s.Generation != generation {
		return s, managedIssue("stale_generation")
	}
	return s, managedIssue(string(p.Code))
}

func (m *ManagedCoordinator) begin(ctx context.Context, cursor ManagedCursor, name string) (*managedJob, Issue) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || m.job != nil || m.drain != nil {
		return nil, managedIssue("busy")
	}
	if cursor.Generation != m.cursor.Generation {
		return nil, managedIssue("stale_generation")
	}
	if cursor.Revision != m.cursor.Revision {
		return nil, managedIssue("revision_conflict")
	}
	if ctx.Err() != nil {
		return nil, managedIssue("canceled")
	}
	switch name {
	case "proxy_status", "proxy_restore", "autostart_status", "tun_status", "tun_cleanup":
		// These operations must remain usable without a catalog or ready core.
	case "proxy_preview", "proxy_takeover", "tun_preview", "tun_confirm":
		// Check readiness after revoking or consuming the previous preview.
		// Even transient evidence loss must not leave it available for replay.
		if p := m.recoveryLocked(); p.Code != "" {
			return nil, p
		}
		if (name == "proxy_preview" || name == "proxy_takeover") && m.live != nil && m.live.tun {
			return nil, managedIssue("tun_active")
		}
		if name == "tun_preview" {
			m.invalidateLocked()
		}
		if name == "proxy_preview" && m.preview != nil && m.preview.proxy != nil {
			m.invalidateLocked()
		}
	default:
		if p := m.recoveryLocked(); p.Code != "" {
			return nil, p
		}
		if (name == "preview" || name == "confirm") && m.live != nil && m.live.tun {
			return nil, managedIssue("tun_active")
		}
		v := m.engine.Snapshot()
		if v.Phase == engine.RecoveryRequired {
			return nil, managedIssue(string(v.Problem.Code))
		}
		if m.live == nil && !m.engine.Idle() || m.live != nil && (m.live.generation != v.Generation || !matchesReady(v, m.live.target)) {
			return nil, managedIssue("busy")
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	j := &managedJob{id: catalog.NewID(), name: name, cursor: cursor, ctx: ctx, cancel: cancel, done: make(chan struct{})}
	m.job = j
	return j, Issue{}
}

func (m *ManagedCoordinator) finish(j *managedJob, result *Issue) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.finishLocked(j, result)
}

func (m *ManagedCoordinator) finishLocked(j *managedJob, result *Issue) {
	if !j.sealed && j.ctx.Err() != nil && m.recoveryLocked().Code == "" {
		*result = managedIssue("canceled")
		if m.preview != nil && m.preview.id == j.id {
			m.invalidateLocked()
		}
	}
	if j.name == "apply" && j.cursor == m.cursor {
		m.problem = *result
	}
	m.job = nil
	j.cancel()
	j.result = *result
	close(j.done)
}

// checkLocked is the final authority for publishing a preview or crossing
// a commit boundary. Once sealed, cancellation only affects the local wait.
func (m *ManagedCoordinator) checkLocked(j *managedJob) Issue {
	if p := m.matchLocked(j); p.Code != "" {
		return p
	}
	return m.recoveryLocked()
}

func (m *ManagedCoordinator) matchLocked(j *managedJob) Issue {
	if m.job != j || m.cursor.Generation != j.cursor.Generation {
		return managedIssue("stale_generation")
	}
	if m.cursor.Revision != j.cursor.Revision {
		return managedIssue("revision_conflict")
	}
	if j.ctx.Err() != nil {
		return managedIssue("canceled")
	}
	return Issue{}
}

func (m *ManagedCoordinator) recoveryLocked() Issue {
	if m.proxy.warning.Code != "" {
		return m.proxy.warning
	}
	if m.tunWarning.Code != "" {
		return m.tunWarning
	}
	return m.recovery
}

func (m *ManagedCoordinator) publish(j *managedJob, preview *managedPreview) Issue {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.publishLocked(j, preview)
}

func (m *ManagedCoordinator) publishLocked(j *managedJob, preview *managedPreview) Issue {
	if p := m.checkLocked(j); p.Code != "" {
		return p
	}
	m.invalidateLocked()
	preview.id, preview.cursor = j.id, j.cursor
	preview.timer = time.AfterFunc(time.Minute, func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.preview == preview {
			m.invalidateLocked()
		}
	})
	m.preview = preview
	return Issue{}
}

func (p *managedPreview) accepts(action string) bool {
	switch action {
	case "restore":
		return p.restore != nil && p.candidate != nil
	case "confirm":
		return p.plan != nil
	case "tun_confirm":
		return p.tun != nil
	case "test":
		return p.test != nil
	case "proxy_takeover":
		return p.proxy != nil
	case "save":
		// M3's internal CommitImport handles both new and refreshed sources.
		return p.candidate != nil && (p.action == "import" || p.action == "update")
	case "import", "update", "routes":
		return p.candidate != nil && p.action == action
	}
	return false
}

func (m *ManagedCoordinator) consume(j *managedJob, id string) (*managedPreview, Issue) {
	now := m.opts.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.preview
	if p == nil || p.id != id || p.cursor != j.cursor || !p.accepts(j.name) {
		return nil, managedIssue("preview_expired")
	}
	if !now.Before(p.expires) || now.Before(p.expires.Add(-time.Minute)) {
		m.invalidateLocked()
		return nil, managedIssue("preview_expired")
	}
	// Transfer ownership (including any open file) to the consumer.
	p.timer.Stop()
	m.preview = nil
	return p, Issue{}
}

func (m *ManagedCoordinator) CancelPreview(id string) Issue {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.preview == nil || m.preview.id != id {
		return managedIssue("preview_expired")
	}
	m.invalidateLocked()
	return Issue{}
}

func waitManaged(ctx context.Context, j *managedJob) Issue {
	select {
	case <-j.done:
		return j.result
	case <-ctx.Done():
		select {
		case <-j.done:
			return j.result
		default:
			return managedIssue("canceled")
		}
	}
}

// CancelWait targets an exact operation, never the next one. Stop and
// post-commit work continue even when the caller stops waiting.
func (m *ManagedCoordinator) CancelWait(ctx context.Context, id string) (ManagedSnapshot, Issue) {
	m.mu.Lock()
	j := m.job
	if m.drain != nil && m.drain.id == id {
		j = m.drain
	}
	if j == nil || j.id != id {
		m.mu.Unlock()
		return m.Snapshot(), managedIssue("stale_generation")
	}
	if !j.sealed {
		j.cancel()
	}
	m.mu.Unlock()
	p := waitManaged(ctx, j)
	return m.Snapshot(), p
}

func (m *ManagedCoordinator) Stop(ctx context.Context, generation string) Issue {
	return m.shutdownManaged(ctx, generation, false)
}

func (m *ManagedCoordinator) Exit(ctx context.Context, generation string) Issue {
	if generation == "" {
		return managedIssue("stale_generation")
	}
	return m.shutdownManaged(ctx, generation, true)
}

func (m *ManagedCoordinator) Close() error {
	if p := m.shutdownManaged(context.Background(), "", true); p.Code != "" {
		return errors.New(p.Code)
	}
	return nil
}

func (m *ManagedCoordinator) shutdownManaged(ctx context.Context, generation string, closing bool) Issue {
	return m.shutdownAt(ctx, generation, closing, nil)
}

func (m *ManagedCoordinator) shutdownAt(ctx context.Context, generation string, closing bool, revision *uint64) Issue {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return Issue{}
	}
	if (!closing || generation != "") && generation != m.cursor.Generation {
		m.mu.Unlock()
		return managedIssue("stale_generation")
	}
	if revision != nil && *revision != m.cursor.Revision {
		m.mu.Unlock()
		return managedIssue("revision_conflict")
	}
	if prev := m.drain; prev != nil {
		m.mu.Unlock()
		p := waitManaged(ctx, prev)
		if closing && prev.name == "stop" && p.Code == "" {
			return m.shutdownManaged(ctx, "", true)
		}
		return p
	}
	if ctx.Err() != nil {
		m.mu.Unlock()
		return managedIssue("canceled")
	}
	d := &managedJob{id: catalog.NewID(), name: "stop", sealed: true, done: make(chan struct{})}
	if closing {
		d.name = "close"
	}
	m.drain = d
	m.rotateLocked()
	active := m.job
	if active != nil && !active.sealed {
		active.cancel()
	}
	m.mu.Unlock()
	go m.completeShutdown(d, active, closing)
	return waitManaged(ctx, d)
}

func (m *ManagedCoordinator) completeShutdown(d, active *managedJob, closing bool) {
	var p Issue
	if active != nil {
		<-active.done
		// Do not automatically replay a failed restoration/stop merely
		// because the user also requested shutdown during the switch.
		if active.name == "apply" && m.engine.Snapshot().Phase == engine.RecoveryRequired {
			p = managedIssue(string(m.engine.Snapshot().Problem.Code))
		}
	}
	if p.Code == "" {
		p = m.stopRun()
	}
	closed := closing && p.Code == ""
	if closed {
		if m.store != nil {
			if err := m.store.Close(); err != nil {
				p = managedStorageIssue(err)
			}
		}
		if m.lock != nil {
			if err := m.lock.Close(); err != nil {
				p = managedStorageIssue(err)
			}
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if p.Code == "" && !m.frozen {
		m.recovery, m.problem, m.rollback, m.rolledBack = Issue{}, Issue{}, Issue{}, false
	}
	m.closed, m.drain = closed, nil
	d.result = p
	close(d.done)
}
