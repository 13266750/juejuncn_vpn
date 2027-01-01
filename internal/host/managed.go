package host

import (
	"context"
	"errors"
	"io"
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

// ManagedOptions is a trusted Go dependency bundle, never a binding. Fetch
// receives only a stored source and must enforce the HTTPS transport policy.
// Features must come from acceptance evidence for the exact selected release.
type ManagedOptions struct {
	Fetch        func(context.Context, catalog.Source) ([]byte, error)
	Features     func(engine.Kind, string) render.Features
	UDPAvailable bool
	Hooks        engine.Hooks
	Now          func() time.Time
	// Require opt-in, verified release capability and separate evidence
	// that this exact controller is isolated from local proxy clients.
	ConfirmObservation bool
	ControlIsolated    func(engine.Kind, string) bool
}

type managedCatalog interface {
	Load() (catalog.Snapshot, error)
	Revision(uint64) (catalog.Snapshot, error)
	Save(catalog.Snapshot) (catalog.Commit, error)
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
	generation string
	config     *managedConfig
	http       engine.Listener
	socks      uint16
	nodes      map[string]testEndpoint
	source     observe.Source
}

type managedPreview struct {
	id        string
	cursor    ManagedCursor
	expires   time.Time
	candidate *catalog.Snapshot
	plan      *ManagedPlanPreview
	test      *TestPreview
	timer     *time.Timer
}

// ManagedCoordinator owns a single writer slot, one preview and one process
// slot. No disk, fetch, launch or restore callback runs under mu.
type ManagedCoordinator struct {
	mu       sync.Mutex
	store    managedCatalog
	registry managedRegistry
	engine   managedEngine
	opts     ManagedOptions
	lock     io.Closer
	journal  managedJournal
	record   managedRecord
	runtime  string

	cursor                      ManagedCursor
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

// OpenManaged takes the same instance lock as the desktop host without
// creating or inspecting legacy data. M4 supplies platform hooks, M5 wires it.
func OpenManaged(dirs local.Dirs, registry *corestore.Registry, opts ManagedOptions) (*ManagedCoordinator, Issue) {
	if registry == nil || !filepath.IsAbs(dirs.Data) || filepath.Clean(dirs.Data) != dirs.Data ||
		!filepath.IsAbs(dirs.State) || filepath.Clean(dirs.State) != dirs.State {
		return nil, managedIssue("config_invalid")
	}
	app := filepath.Dir(dirs.Data)
	if filepath.Dir(app) == app || app == dirs.State || dirs.State == dirs.Data {
		return nil, managedIssue("unsafe_path")
	}
	for _, dir := range []string{app, dirs.State} {
		if err := local.EnsurePrivateDir(dir); err != nil {
			return nil, managedStorageIssue(err)
		}
	}
	lock, err := local.Acquire(dirs.State)
	if err != nil {
		return nil, managedStorageIssue(err)
	}
	store, err := catalog.Open(app)
	if err != nil {
		lock.Close()
		return nil, managedStorageIssue(err)
	}
	noop := func(context.Context, string) error { return nil }
	if opts.Hooks.BeforeStop == nil {
		opts.Hooks.BeforeStop = noop
	}
	if opts.Hooks.AfterStop == nil {
		opts.Hooks.AfterStop = noop
	}
	m, p := newManaged(filepath.Join(app, "managed", "v1"), store, registry, engine.New(registry, opts.Hooks), opts)
	if p.Code != "" {
		store.Close()
		lock.Close()
		return nil, p
	}
	m.lock = lock
	return m, Issue{}
}

func newManaged(base string, store managedCatalog, reg managedRegistry, supervisor managedEngine, opts ManagedOptions) (*ManagedCoordinator, Issue) {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	dir := filepath.Join(base, "transactions")
	runDir := filepath.Join(base, "runtime")
	for _, path := range []string{base, dir, runDir} {
		if err := local.EnsurePrivateDir(path); err != nil {
			return nil, managedStorageIssue(err)
		}
	}
	s, err := store.Load()
	if err != nil {
		return nil, managedStorageIssue(err)
	}
	m := &ManagedCoordinator{store: store, registry: reg, engine: supervisor, opts: opts, runtime: runDir,
		probeSlots: make(chan struct{}, testConcurrency),
		journal:    diskJournal{dir}, cursor: ManagedCursor{catalog.NewID(), s.Revision}}
	record, err := m.journal.read()
	m.record = record
	good := record.lastGood()
	if err != nil || record.Target.Revision > s.Revision || good.Revision < s.Active.LastGoodRevision {
		m.block(managedIssue("commit_unconfirmed"), true)
	} else if good.Revision != 0 {
		previous, err := store.Revision(good.Revision)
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
	if entries, err := os.ReadDir(runDir); err != nil || len(entries) != 0 || !supervisor.Idle() {
		m.block(managedIssue("cleanup_pending"), true)
	}
	return m, Issue{}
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
	v := m.engine.Snapshot()
	out := ManagedSnapshot{ManagedCursor: m.cursor, LastGoodRevision: m.lastGood.Revision, Closed: m.closed,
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
	if out.Recovery.Code != "" {
		out.Phase = engine.RecoveryRequired
	} else if v.Problem.Code != "" && out.Problem.Code == "" {
		out.Problem = managedIssue(string(v.Problem.Code))
	}
	if r := m.live; r != nil && r.generation != "" && v.Generation == r.generation && v.Phase == engine.Ready && out.Phase == engine.Ready {
		out.RunningRevision, out.Kind, out.Version = r.target.Revision, r.target.Kind, r.target.Version
		out.RunningProfileID, out.Mode = r.target.ProfileID, render.Manual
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
		m.recovery.Code != "" || m.job != nil && m.job.name == "apply" {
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
	if m.recovery.Code != "" {
		return nil, m.recovery
	}
	if ctx.Err() != nil {
		return nil, managedIssue("canceled")
	}
	v := m.engine.Snapshot()
	if v.Phase == engine.RecoveryRequired {
		return nil, managedIssue(string(v.Problem.Code))
	}
	if m.live == nil && !m.engine.Idle() || m.live != nil && (m.live.generation != v.Generation || !matchesReady(v, m.live.target)) {
		return nil, managedIssue("busy")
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
	if !j.sealed && j.ctx.Err() != nil && m.recovery.Code == "" {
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
	if m.job != j || m.cursor.Generation != j.cursor.Generation {
		return managedIssue("stale_generation")
	}
	if m.cursor.Revision != j.cursor.Revision {
		return managedIssue("revision_conflict")
	}
	if j.ctx.Err() != nil {
		return managedIssue("canceled")
	}
	if m.recovery.Code != "" {
		return m.recovery
	}
	return Issue{}
}

func (m *ManagedCoordinator) publish(j *managedJob, preview *managedPreview) Issue {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p := m.checkLocked(j); p.Code != "" {
		return p
	}
	m.invalidateLocked()
	preview.id, preview.cursor = j.id, j.cursor
	preview.timer = time.AfterFunc(time.Minute, func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.preview == preview {
			m.preview = nil
		}
	})
	m.preview = preview
	return Issue{}
}

func (m *ManagedCoordinator) consume(j *managedJob, id string) (*managedPreview, Issue) {
	now := m.opts.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.preview
	if p == nil || p.id != id || p.cursor != j.cursor ||
		!((j.name == "confirm" && p.plan != nil) || (j.name == "save" && p.candidate != nil) || (j.name == "test" && p.test != nil)) {
		return nil, managedIssue("preview_expired")
	}
	m.invalidateLocked()
	if !now.Before(p.expires) {
		return nil, managedIssue("preview_expired")
	}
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

func (m *ManagedCoordinator) Close() error {
	if p := m.shutdownManaged(context.Background(), "", true); p.Code != "" {
		return errors.New(p.Code)
	}
	return nil
}

func (m *ManagedCoordinator) shutdownManaged(ctx context.Context, generation string, closing bool) Issue {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return Issue{}
	}
	if !closing && generation != m.cursor.Generation {
		m.mu.Unlock()
		return managedIssue("stale_generation")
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
		if err := m.store.Close(); err != nil {
			p = managedStorageIssue(err)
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
