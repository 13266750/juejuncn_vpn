package host

import (
	"context"
	"crypto/sha256"
	"io"
	"slices"
	"sync"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/business"
	"github.com/13266750/juejuncn_vpn/internal/sidecar"
)

// Private seam for offline tests. Only the supervisor can supply a real lease.
type sessionFactory func(supervisor, uint64, func() bool) (businessSession, business.Issue)

type businessSession interface {
	Events(context.Context, func(business.Event)) business.Issue
	Logs(context.Context, func(business.LogBuffer)) business.Issue
	ClearLogs()
	Close()
	Groups(context.Context) ([]business.Group, business.Issue)
	Profiles(context.Context, business.Filter) ([]business.Profile, business.Issue)
	Profile(context.Context, int) (business.Profile, business.Issue)
	Jobs(context.Context) ([]business.Job, business.Issue)
	Job(context.Context, int) (business.Job, business.Issue)
	LiveStats(context.Context) (business.LiveStats, business.Issue)
	Traffic(context.Context) (business.Traffic, business.Issue)
	Connections(context.Context) (business.Connections, business.Issue)
	AddGroup(context.Context, business.NewGroup) (business.Change, business.Issue)
	Import(context.Context, business.ImportSource) (business.Change, business.Issue)
	UpdateGroup(context.Context, int) (business.Change, business.Issue)
	UpdateGroups(context.Context) (business.Change, business.Issue)
	DeleteGroup(context.Context, int, *business.Impact) (business.Change, business.Issue)
	DeleteProfiles(context.Context, business.Filter, *business.Impact) (business.Change, business.Issue)
	Connect(context.Context, int, bool) (sidecar.Node, business.Issue)
	Disconnect(context.Context) (sidecar.Node, business.Issue)
	StartTest(context.Context, business.Filter) (business.Job, business.Issue)
	CancelJob(context.Context, int) (business.Job, business.Issue)
	WaitJob(context.Context, int) (business.Job, business.Issue)
	Routes(context.Context) ([]business.Route, business.Issue)
	RouteDetail(context.Context, int) (business.RouteDetail, business.Issue)
	SetRoute(context.Context, int) (business.RouteChange, business.Issue)
	Settings(context.Context) ([]business.Setting, business.Issue)
	SetSettings(context.Context, map[string]any) (business.SettingsChange, business.Issue)
	GeoAssets(context.Context) ([]business.GeoAsset, business.Issue)
	UpdateGeoAssets(context.Context, bool) (business.GeoChange, business.Issue)
	TunStatus(context.Context) (business.TunStatus, business.Issue)
	SetTun(context.Context, bool) (business.TunChange, business.Issue)
	ProxyEvidence(context.Context) (business.ProxyEvidence, business.Issue)
	CreateBackup(context.Context, io.Writer, []string) (business.BackupResult, business.Issue)
	InspectRestore(context.Context, io.Reader, int64, [sha256.Size]byte) (business.RestoreInspection, business.Issue)
	RestoreProgress() (business.RestoreProgress, business.Issue)
	RestoreStatus(context.Context, string) (business.RestoreInspection, business.Issue)
	ApplyRestore(context.Context, string, []string, bool) (business.RestoreChange, business.Issue)
	CancelRestore(context.Context, string) (business.RestoreCancellation, business.Issue)
}

// Mutable state is protected by Service.mu. The API is installed at most
// once. Context cancellation and retirement never wait under that mutex.
type businessRun struct {
	owner               supervisor
	generation          string
	number              uint64
	ctx                 context.Context
	cancel              context.CancelFunc
	calls               sync.WaitGroup
	api                 businessSession
	problem             Issue
	watching            bool
	ready               chan struct{}
	view                BusinessSnapshot
	logs                Logs
	logProblem          Issue
	logPage, samplePage page
	pending             *Impact
	preview             *proxyPreview
	upload              *restoreUpload
	inspection          *RestoreInspection
	sequence            uint64
	applied             Revisions
	latest              [readCount]uint64
}

func (s *Service) matches(b *businessRun, v sidecar.Snapshot) bool {
	return s.business == b && b.owner == s.supervisor && b.generation == s.generation(v) &&
		!s.closed && b.ctx.Err() == nil
}

// Called with mu held on M1 transitions, snapshot reads and stream endings.
// M2-A advances Generation when a borrowed client is lost or a stream sees
// another instance. Only the new generation may trigger one recovery probe.
func (s *Service) syncBusiness(v sidecar.Snapshot) {
	g := s.generation(v)
	s.checkProxyOwner(v)
	s.checkRecovery(v)
	if b := s.business; b != nil && !s.matches(b, v) {
		if s.supervisor == b.owner && v.Generation != b.number && v.ProcessAlive && v.Phase == sidecar.Failed {
			s.reverify = g
		}
		s.retireBusiness()
	}
	if s.closed || s.closing != "" || s.job != nil || s.releasing || s.business != nil || s.supervisor == nil {
		return
	}
	if s.reverify != "" {
		check := s.reverify == g && s.canRefresh(v) && !v.CanOperate()
		s.reverify = ""
		if check {
			s.begin("refresh", s.supervisor.Refresh)
			return
		}
	}
	if !s.canOpen(g, v) || s.lastOpen == g {
		return
	}
	factory := s.openBusiness
	if factory == nil {
		owner, ok := s.supervisor.(*sidecar.Supervisor)
		if !ok {
			return
		}
		factory = func(_ supervisor, n uint64, allow func() bool) (businessSession, business.Issue) {
			api, p := business.Open(owner, n, allow)
			if p.Code != "" {
				return nil, p
			}
			return api, p
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	b := &businessRun{owner: s.supervisor, generation: g, number: v.Generation, ctx: ctx, cancel: cancel, ready: make(chan struct{})}
	s.business = b
	s.lastOpen = g
	allow := func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		current := s.current()
		return s.matches(b, current) && s.canWrite(g, current) && (!s.ops.archive || b.problem.Code == "" && s.ops.ctx.Err() == nil)
	}
	b.calls.Go(func() {
		if ctx.Err() != nil {
			return
		}
		api, p := factory(b.owner, b.number, allow)
		s.mu.Lock()
		now := s.current()
		if !s.matches(b, now) {
			s.syncBusiness(now)
			s.mu.Unlock()
			if api != nil {
				api.Close()
			}
			return
		}
		b.problem = businessIssue(p)
		if api == nil && b.problem.Code == "" {
			b.problem = outdated
		}
		b.api = api
		s.watchEvents(b)
		s.mu.Unlock()
	})
}

// Removing the pointer closes admission before cancellation. No WaitGroup
// Add is possible afterwards. Join the opener too if exit raced Open.
func (s *Service) retireBusiness() {
	b := s.business
	if b == nil {
		return
	}
	s.business = nil
	b.cancel()
	b.view = BusinessSnapshot{}
	b.pending = nil
	b.preview = nil
	b.inspection = nil
	b.upload = nil
	b.logs = Logs{}
	// Re-authentication may proceed as soon as Close releases the old
	// lease. A late local call cannot block the replacement, but shutdown
	// must still join it, even after multiple generation changes.
	s.releasing = true
	previous, done := s.draining, make(chan struct{})
	s.draining = done
	go func() {
		if b.api != nil {
			b.api.Close()
		} else {
			b.calls.Wait() // An opener racing retirement closes its own lease.
		}
		s.mu.Lock()
		s.releasing = false
		s.syncBusiness(s.current())
		s.mu.Unlock()

		b.calls.Wait()
		if previous != nil {
			<-previous
		}
		s.mu.Lock()
		if s.draining == done {
			s.draining = nil
		}
		close(done)
		s.mu.Unlock()
	}()
}

// An event already contains the resources re-read by Session.Events. Track
// each topic's last revision so a slow UI poll cannot miss an invalidation.
type Revisions struct {
	Status      uint64 `json:"status"`
	Groups      uint64 `json:"groups"`
	Profiles    uint64 `json:"profiles"`
	Tests       uint64 `json:"tests"`
	Routes      uint64 `json:"routes"`
	RouteDetail uint64 `json:"routeDetail"`
	Warp        uint64 `json:"warp"`
	Settings    uint64 `json:"settings"`
}
type BusinessSnapshot struct {
	Ready    bool      `json:"ready"`
	Stale    bool      `json:"stale"`
	Revision uint64    `json:"revision"`
	Changed  Revisions `json:"changed"`
	Node     Node      `json:"node"`
	Groups   []Group   `json:"groups"`
	Profiles []Profile `json:"profiles"`
	Jobs     []Job     `json:"jobs"`
	Sampling bool      `json:"sampling"`
	Sample   *Sample   `json:"sample"`
}

func (s *Service) receive(b *businessRun, e business.Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e.Generation != b.number || !s.matches(b, s.current()) {
		return
	}
	v := &b.view
	if e.Full {
		if e.Node == nil || e.Groups == nil || e.Profiles == nil || e.Jobs == nil {
			b.problem = Issue{Code: "invalid_response", Hint: "业务快照不完整，请重新核对。"}
			return
		}
		if !v.Ready {
			close(b.ready)
		}
		v.Ready = true
	}
	if !v.Ready {
		return
	}
	b.problem = Issue{}
	b.sequence++
	v.Revision++
	r, n := e.Refresh, v.Revision
	if (e.Full || r.Status) && e.Node != nil {
		v.Node = Node(*e.Node)
		if b.preview != nil && b.preview.evidence.Node != *e.Node {
			b.preview = nil
		}
		if !v.Node.Running || v.Node.TUN {
			s.invalidateProxyOwner()
		}
		b.applied.Status = b.sequence
		v.Changed.Status = n
	}
	if (e.Full || r.Groups) && e.Groups != nil {
		v.Groups = groups(e.Groups)
		b.applied.Groups = b.sequence
		v.Changed.Groups = n
	}
	if (e.Full || r.Profiles) && e.Profiles != nil {
		v.Profiles = profiles(e.Profiles)
		b.applied.Profiles = b.sequence
		v.Changed.Profiles = n
	}
	if (e.Full || r.Tests) && e.Jobs != nil {
		v.Jobs = mapped(e.Jobs, jobView)
		v.clearJobSample()
		b.applied.Tests = b.sequence
		v.Changed.Tests = n
	}
	if r.Routes {
		b.applied.Routes = b.sequence
		v.Changed.Routes = n
	}
	if r.RouteDetail {
		b.applied.RouteDetail = b.sequence
		v.Changed.RouteDetail = n
	}
	if r.Warp {
		v.Changed.Warp = n
	}
	if r.Settings {
		b.applied.Settings = b.sequence
		v.Changed.Settings = n
	}
	if e.Full {
		s.checkRecovery(s.current())
	}
}

func retryStream(ctx context.Context, delay time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(delay):
		return true
	}
}
func transient(p business.Issue) bool {
	return p.Retryable || p.Code == sidecar.TimedOut || p.Code == "superseded"
}

// One Events loop per lease. Re-entering after a transient read fault
// rebuilds Full on the same lease. A permission error needs an explicit probe.
func (s *Service) watchEvents(b *businessRun) {
	if b.api == nil || b.watching || b.ctx.Err() != nil {
		return
	}
	b.watching = true
	b.calls.Go(func() {
		delay := time.Second
		for b.ctx.Err() == nil {
			p := b.api.Events(b.ctx, func(e business.Event) { s.receive(b, e); delay = time.Second })
			s.mu.Lock()
			v := s.current()
			s.syncBusiness(v)
			if !s.matches(b, v) {
				s.mu.Unlock()
				return
			}
			b.problem = businessIssue(p)
			if p.Code == sidecar.CoreDown {
				s.invalidateProxyOwner()
			}
			if !transient(p) {
				b.watching = false
				s.mu.Unlock()
				return
			}
			s.mu.Unlock()
			if !retryStream(b.ctx, delay) {
				return
			}
			delay = min(30*time.Second, delay*2)
		}
	})
}

func copyJob(j Job) Job {
	j.ProfileIDs = slices.Clone(j.ProfileIDs)
	j.Results = slices.Clone(j.Results)
	return j
}

func (s *Service) GetBusinessSnapshot(generation string, requestID uint64) Result[BusinessSnapshot] {
	s.mu.Lock()
	defer s.mu.Unlock()
	v := s.current()
	s.syncBusiness(v)
	out := Result[BusinessSnapshot]{Generation: s.generation(v), RequestID: requestID}
	b := s.business
	if generation != out.Generation || s.closed || s.closing != "" {
		out.Issue = outdated
	} else if b == nil || !b.view.Ready {
		out.Issue = preparing
		if b != nil && b.problem.Code != "" {
			out.Issue = b.problem
		}
	} else {
		view := b.view
		view.Stale = b.problem.Code != "" || !s.canWrite(generation, v)
		view.Groups = slices.Clone(view.Groups)
		view.Profiles = slices.Clone(view.Profiles)
		view.Jobs = mapped(view.Jobs, copyJob)
		view.Sample = copySample(view.Sample)
		if !s.matches(b, s.current()) {
			out.Issue = outdated
			return out
		}
		out.Data = &view
		out.Issue = b.problem
	}
	return out
}
