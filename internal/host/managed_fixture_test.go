package host

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/catalog"
	"github.com/13266750/juejuncn_vpn/internal/corestore"
	"github.com/13266750/juejuncn_vpn/internal/engine"
	"github.com/13266750/juejuncn_vpn/internal/importer"
	"github.com/13266750/juejuncn_vpn/internal/local"
	"github.com/13266750/juejuncn_vpn/internal/render"
)

const syntheticMarker = "private-synthetic-value"

func managedLink(host, alias string) []byte {
	return []byte("trojan://" + syntheticMarker + "@" + host + ".example:443?security=tls#" + alias)
}

func managedInput(name string) ManagedInput {
	return ManagedInput{Options: importer.Options{Format: catalog.Links, Name: name,
		Subscription: "https://" + name + ".example/" + syntheticMarker}, Data: managedLink(name, "same")}
}

type memoryCatalog struct {
	mu        sync.Mutex
	rev       uint64
	graphs    map[uint64]catalog.Snapshot
	onSave    func()
	uncertain bool
}

func (s *memoryCatalog) Load() (catalog.Snapshot, error) { return s.Revision(0) }
func (s *memoryCatalog) Restore(g catalog.Snapshot, beforeCommit func() error) (catalog.Commit, error) {
	if err := beforeCommit(); err != nil {
		return catalog.Commit{}, err
	}
	return s.Save(g)
}
func (s *memoryCatalog) Revision(rev uint64) (catalog.Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if rev == 0 {
		rev = s.rev
	}
	g, ok := s.graphs[rev]
	if !ok {
		return catalog.Snapshot{}, catalog.ErrConflict
	}
	return g.Clone(), nil
}
func (s *memoryCatalog) Save(g catalog.Snapshot) (catalog.Commit, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if g.Revision != s.rev+1 {
		return catalog.Commit{}, catalog.ErrConflict
	}
	if e := g.Validate(); e != nil {
		return catalog.Commit{}, e
	}
	if s.onSave != nil {
		s.onSave()
	}
	s.rev = g.Revision
	s.graphs[s.rev] = g.Clone()
	if s.uncertain {
		return catalog.Commit{}, catalog.ErrUncertain
	}
	return catalog.Commit{Revision: s.rev}, nil
}
func (*memoryCatalog) Close() error { return nil }

type managedVersions map[engine.Kind]string

func (r managedVersions) Installed(ctx context.Context, k engine.Kind) (corestore.Snapshot, corestore.Issue) {
	v := r[k]
	if v == "" {
		return corestore.Snapshot{}, corestore.Issue{}
	}
	return corestore.Snapshot{Selected: v, Installed: []corestore.Installation{{Version: v, Capabilities: corestore.Capabilities{Verified: true}}}}, corestore.Issue{}
}

type fakeManagedEngine struct {
	mu                                   sync.Mutex
	view                                 engine.Snapshot
	done                                 chan struct{}
	starts                               []engine.Plan
	events                               []string
	start                                func(context.Context, int) engine.Code
	restore                              func() engine.Code
	refresh                              func() engine.Code
	check                                func(string) engine.Code
	verify                               func(string, engine.Listener) bool
	allowObservation                     bool
	observationConflict                  bool
	overlap, unsafeConfig, wrongEvidence bool
}

func (f *fakeManagedEngine) Refresh(context.Context, string) engine.Problem {
	if f.refresh != nil {
		return engine.Problem{Code: f.refresh()}
	}
	return engine.Problem{}
}
func (f *fakeManagedEngine) Snapshot() engine.Snapshot {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.view
}
func (f *fakeManagedEngine) Idle() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.done == nil
}
func (f *fakeManagedEngine) Finished(gen string) <-chan struct{} {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.done != nil && f.view.Generation == gen {
		return f.done
	}
	ch := make(chan struct{})
	close(ch)
	return ch
}
func (f *fakeManagedEngine) CheckSwitchPorts(_ context.Context, gen string, _ engine.Kind, _ engine.Ports, observe bool) engine.Problem {
	if observe && f.observationConflict {
		return engine.Problem{Code: engine.PortInUse, Purpose: engine.ClashAPI}
	}
	if f.check != nil {
		return engine.Problem{Code: f.check(gen)}
	}
	return engine.Problem{}
}
func (f *fakeManagedEngine) VerifyListener(ctx context.Context, gen string, l engine.Listener) bool {
	v := f.Snapshot()
	if ctx.Err() != nil || !v.CanOperate() || v.Generation != gen {
		return false
	}
	if f.verify != nil {
		return f.verify(gen, l)
	}
	return l.Port == v.Evidence.HTTP && (l.Purpose == engine.Mixed || l.Purpose == engine.HTTP)
}
func (f *fakeManagedEngine) Start(ctx context.Context, p engine.Plan) engine.Problem {
	f.mu.Lock()
	if f.done != nil {
		f.overlap = true
		f.mu.Unlock()
		return engine.Problem{Code: engine.Busy}
	}
	b, err := os.ReadFile(p.Config)
	if err != nil || !json.Valid(b) || sha256.Sum256(b) != p.ConfigDigest || p.Observe && !f.allowObservation ||
		filepath.Base(p.Config) != "config.json" || local.CheckPrivate(p.Config, false) != nil ||
		local.CheckPrivate(filepath.Dir(p.Config), true) != nil {
		f.unsafeConfig = true
	}
	f.done = make(chan struct{})
	f.events = append(f.events, "start")
	f.starts = append(f.starts, p)
	n := len(f.starts)
	f.view = engine.Snapshot{Phase: engine.Starting, Generation: catalog.NewID(), Kind: p.Kind, Version: p.Version, Revision: p.Revision}
	f.mu.Unlock()
	var result engine.Code
	if f.start != nil {
		result = f.start(ctx, n)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	// Deliberately leave failed launches live: the coordinator must reclaim
	// them before considering a rollback.
	if result != engine.OK {
		return engine.Problem{Code: result}
	}
	f.view.Phase = engine.Ready
	f.view.Capabilities = engine.Capabilities{Verified: true, Mixed: p.Kind == engine.SingBox || p.Kind == engine.Mihomo, ClashAPI: p.Observe && p.Kind == engine.SingBox}
	http, socks := p.Ports.HTTP, p.Ports.SOCKS
	if p.Kind == engine.Mihomo {
		http, socks = engine.MihomoPort, engine.MihomoPort
	}
	if p.Kind == engine.SingBox {
		socks = p.Ports.HTTP
	}
	f.view.Evidence = engine.EntryEvidence{Generation: f.view.Generation, Revision: p.Revision, Kind: p.Kind, Version: p.Version,
		HTTP: uint16(http), SOCKS: uint16(socks), VerifiedAt: time.Unix(1, 0)}
	if f.wrongEvidence {
		f.view.Evidence.HTTP++
	}
	return engine.Problem{}
}
func (f *fakeManagedEngine) Stop(context.Context) engine.Problem {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.done == nil {
		return engine.Problem{}
	}
	f.events = append(f.events, "restore")
	if f.restore != nil {
		f.mu.Unlock()
		code := f.restore()
		f.mu.Lock()
		if code != engine.OK {
			f.view.Phase = engine.RecoveryRequired
			f.view.Problem = engine.Problem{Code: code}
			return f.view.Problem
		}
	}
	f.events = append(f.events, "stop", "verified")
	f.view = engine.Snapshot{Phase: engine.Stopped, Generation: catalog.NewID(), Stale: true}
	close(f.done)
	f.done = nil
	return engine.Problem{}
}
func (f *fakeManagedEngine) crash() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.view = engine.Snapshot{Phase: engine.Failed, Generation: catalog.NewID(), Stale: true, Problem: engine.Problem{Code: engine.Exited}}
	close(f.done)
	f.done = nil
}

type managedHarness struct {
	*ManagedCoordinator
	t     *testing.T
	store *memoryCatalog
	reg   managedVersions
	core  *fakeManagedEngine
	now   time.Time
	base  string
}

func newManagedHarness(t *testing.T) *managedHarness {
	t.Helper()
	h := &managedHarness{t: t, base: filepath.Join(t.TempDir(), "v1"), now: time.Unix(10, 0),
		store: &memoryCatalog{graphs: map[uint64]catalog.Snapshot{0: catalog.Empty()}},
		reg:   managedVersions{engine.SingBox: "1.2.3", engine.Xray: "2.3.4"},
		core:  &fakeManagedEngine{view: engine.Snapshot{Phase: engine.Stopped, Generation: catalog.NewID()}}}
	m, p := newManaged(h.base, h.store, h.reg, h.core, ManagedOptions{Now: func() time.Time { return h.now },
		UDPAvailable: true, Features: func(engine.Kind, string) render.Features { return ^render.Features(0) }})
	assertManaged(t, p, "")
	h.ManagedCoordinator = m
	t.Cleanup(func() {
		if h.Close() != nil {
			t.Error("could not close managed fixture")
		}
		if h.core.overlap || h.core.unsafeConfig {
			t.Error("overlapping process or unsafe runtime input")
		}
	})
	return h
}

func (h *managedHarness) current() ManagedCursor { return h.Snapshot().ManagedCursor }
func (h *managedHarness) save(inputs ...ManagedInput) catalog.ProfileView {
	h.t.Helper()
	if len(inputs) == 0 {
		inputs = []ManagedInput{{Options: importer.Options{Format: catalog.Links}, Data: managedLink("one", "one")}}
	}
	c := h.current()
	out, p := h.PreviewImport(h.t.Context(), c, inputs...)
	assertManaged(h.t, p, "")
	assertManaged(h.t, h.CommitImport(h.t.Context(), c, out.ID), "")
	return out.Profile
}
func (h *managedHarness) preview(kind string) ManagedPlanPreview {
	h.t.Helper()
	out, p := h.PreviewApply(h.t.Context(), h.current(), kind)
	assertManaged(h.t, p, "")
	return out
}
func (h *managedHarness) start() catalog.ProfileView {
	h.t.Helper()
	v := h.save()
	out := h.preview("")
	assertManaged(h.t, h.Start(h.t.Context(), h.current(), out.ID), "")
	return v
}
func (h *managedHarness) switchTo(kind string) Issue {
	h.t.Helper()
	out := h.preview(kind)
	return h.ApplyPlan(h.t.Context(), h.current(), out.ID)
}
func assertManaged(t *testing.T, p Issue, want string) {
	t.Helper()
	if p.Code != want || (want == "") != (p.Hint == "") {
		t.Fatalf("unexpected managed result, expected %q, got %q", want, p.Code)
	}
}
func checkManagedSafe(t *testing.T, v any) {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal("could not encode managed view")
	}
	for _, marker := range []string{syntheticMarker, ".example", "config.json", "https://", "trojan://", "outbounds", "runtime/", "runtime\\"} {
		if strings.Contains(string(b), marker) {
			t.Fatal("sensitive field present in managed view")
		}
	}
}

func awaitManaged[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for managed operation")
	}
	var zero T
	return zero
}

type faultJournal struct {
	managedJournal
	fail, after string
	uncertain   bool
	onWrite     func(managedRecord)
	stages      []string
}

func (j *faultJournal) write(r managedRecord) error {
	j.stages = append(j.stages, r.Stage)
	if j.onWrite != nil {
		j.onWrite(r)
	}
	if r.Stage == j.fail {
		return errors.New(syntheticMarker)
	}
	if err := j.managedJournal.write(r); err != nil {
		return err
	}
	if r.Stage == j.after {
		return errors.New(syntheticMarker)
	}
	return nil
}
func (j *faultJournal) read() (managedRecord, error) {
	if j.uncertain && len(j.stages) != 0 && j.stages[len(j.stages)-1] == committed {
		return managedRecord{}, errors.New(syntheticMarker)
	}
	return j.managedJournal.read()
}
