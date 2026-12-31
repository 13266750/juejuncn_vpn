package host

import (
	"context"
	"slices"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/business"
	"github.com/13266750/juejuncn_vpn/internal/sidecar"
)

type operation uint8

const (
	readGroups operation = iota
	readProfiles
	readProfile
	readJobs
	readJob
	readLive
	readTraffic
	readConnections
	readRoutes
	readRouteDetail
	readSettings
	readGeo
	readTun
	readRestoreStatus
	readRestoreProgress
	readCount
	waitJob
	change
	deleteItems
	connection
	test
	setRoute
	setSettings
	updateGeo
	disableTun
	// The remaining commands need exclusive access across multiple stages.
	enableTun
	disconnect
	previewProxy
	takeProxy
	saveBackup
	chooseRestore
	cancelRestore
	applyRestore
	pageControl
)

// Wails injects the cancellable call context. Never hold mu across a session
// call: the write queue calls allow while dispatching. Independent reads may
// overlap; only the latest of each kind is returned to the single window.
func invoke[T any](s *Service, parent context.Context, g string, id uint64, op operation,
	call func(context.Context, *businessRun) (T, business.Issue)) Result[T] {
	return invokeHost(s, parent, g, id, op, func(ctx context.Context, b *businessRun) (T, Issue) {
		data, p := call(ctx, b)
		return data, businessIssue(p)
	})
}

// Multi-step commands may also fail at a host or platform gate. Preserve the
// projected issue (including recovery actions) at the same publication barrier.
func invokeHost[T any](s *Service, parent context.Context, g string, id uint64, op operation,
	call func(context.Context, *businessRun) (T, Issue)) Result[T] {
	s.mu.Lock()
	v := s.current()
	s.syncBusiness(v)
	b := s.business
	out := Result[T]{Generation: s.generation(v), RequestID: id}
	write := op >= change && op < pageControl
	switch {
	case g != out.Generation || s.closed || s.closing != "":
		out.Issue = outdated
	case write && s.restoreBlocked():
		out.Issue = s.recovery.barrier()
	case op == readRestoreStatus && s.ops.applying:
		out.Issue = archiveIssue(sidecar.Busy)
	case write && !s.canWrite(g, v):
		out.Issue = outdated
	case b == nil || b.api == nil || op != pageControl && !b.view.Ready:
		out.Issue = preparing
		if b != nil && b.problem.Code != "" {
			out.Issue = b.problem
		}
	case write && op >= saveBackup && b.problem.Code != "":
		out.Issue = b.problem
		out.Issue.Retryable = false
	case write && !s.admitCommand(op, b):
		out.Issue = busy
		out.Issue.Retryable = false
	}
	if out.Issue.Code != "" {
		s.mu.Unlock()
		return out
	}
	b.sequence++
	serial := b.sequence
	if op < readCount {
		b.latest[op] = serial
	}
	if op == readRestoreStatus {
		b.inspection = nil
	}
	b.calls.Add(1)
	if write {
		defer s.finishOperation()
		if op == cancelRestore {
			defer func() {
				s.mu.Lock()
				s.ops.canceling = false
				s.mu.Unlock()
			}()
		}
		if op != takeProxy {
			b.preview = nil
		}
	}
	operations := s.ops.ctx
	s.mu.Unlock()
	defer b.calls.Done()

	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	stop := context.AfterFunc(b.ctx, cancel)
	defer stop()
	if write {
		// Shutdown cancels pending local waits before restoring the entry.
		defer context.AfterFunc(operations, cancel)()
		budget := 3 * time.Minute
		if op == updateGeo {
			budget = 6 * time.Minute
		} else if op == saveBackup || op == chooseRestore {
			budget = archiveBudget
		}
		var end context.CancelFunc
		ctx, end = context.WithTimeout(ctx, budget)
		defer end()
	}
	data, p := call(ctx, b)
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.current()
	if !s.matches(b, now) || s.closing != "" || p.Code == string(sidecar.StaleGeneration) {
		s.syncBusiness(now)
		out.Issue = outdated
	} else if op < readCount && (b.latest[op] != serial || b.newerEvidence(op, serial)) {
		out.Issue = superseded
	} else {
		out.Issue = p
		if write {
			out.Issue.Retryable = false
		}
		if p.Code == "" || write || op == waitJob || op == pageControl || p.Code != "superseded" && partialRead(data) {
			out.Data = &data
			b.publish(op, serial, data, sidecar.Code(p.Code))
		}
	}
	return out
}

func (b *businessRun) newerEvidence(op operation, start uint64) bool {
	switch op {
	case readGroups:
		return b.applied.Groups > start
	case readProfiles, readProfile:
		return b.applied.Profiles > start
	case readJobs, readJob:
		return b.applied.Tests > start
	case readRoutes, readRouteDetail:
		return max(b.applied.Routes, b.applied.RouteDetail, b.applied.Groups, b.applied.Status) > start
	case readTun:
		return max(b.applied.Status, b.applied.Settings) > start
	case readSettings:
		return b.applied.Settings > start
	}
	return false
}

// Order evidence by request start or event arrival. Two writes queued at
// the same visible revision can both finish: the later one must still win.
func (b *businessRun) publish(op operation, start uint64, data any, code sidecar.Code) {
	v := &b.view
	switch x := data.(type) {
	case RestoreInspection:
		if code == "" && x.Archive != nil {
			b.inspection = x.copy()
			if b.upload != nil {
				b.upload.issue, b.upload.readback = Issue{}, Issue{}
			}
		}
	case Change:
		if op == deleteItems && code == business.Confirm && x.Impact != nil {
			a := *x.Impact
			a.ProfileIDs = slices.Clone(a.ProfileIDs)
			b.pending = &a
		}
		c := x.Current
		if c == nil {
			return
		}
		v.Revision++
		if c.Groups != nil && b.applied.Groups <= start {
			b.applied.Groups = start
			v.Groups = slices.Clone(c.Groups)
			v.Changed.Groups = v.Revision
		}
		if c.Profiles != nil && b.applied.Profiles <= start {
			b.applied.Profiles = start
			v.Profiles = slices.Clone(c.Profiles)
			v.Changed.Profiles = v.Revision
		}
		if c.Node != nil && b.applied.Status <= start {
			b.applied.Status = start
			v.Node = *c.Node
			v.Changed.Status = v.Revision
		}
	case Node:
		b.publishNode(start, &x)
	case Job:
		if x.State != "" && b.applied.Tests <= start && op != readJob {
			b.applied.Tests = start
			v.rememberJob(x)
		}
	case RouteChange:
		b.latest[readRoutes], b.latest[readRouteDetail] = 0, 0
		if x.Current != nil {
			if b.applied.Routes <= start && x.Current.Routes != nil {
				v.Revision++
				v.Changed.Routes = v.Revision
				b.applied.Routes = start
				if b.applied.RouteDetail <= start {
					b.applied.RouteDetail = start
					v.Changed.RouteDetail = v.Revision
				}
			}
			b.publishNode(start, x.Current.Node)
		}
	case SettingsChange:
		b.latest[readSettings] = 0
		if b.applied.Settings <= start && (x.Current != nil || x.Changed != nil) {
			v.Revision++
			v.Changed.Settings = v.Revision
			b.applied.Settings = start
		}
		b.publishNode(start, x.Node)
	case TunChange:
		if x.Current != nil {
			b.publishNode(start, &x.Current.Node)
		}
	case GeoChange:
		b.latest[readGeo] = 0
	}
}

func (b *businessRun) publishNode(start uint64, n *Node) {
	if n != nil && n.State != "" && b.applied.Status <= start {
		b.applied.Status = start
		b.view.Revision++
		b.view.Node = *n
		b.view.Changed.Status = b.view.Revision
		b.latest[readTun] = 0
	}
}

func partialRead(data any) bool {
	switch x := data.(type) {
	case RestoreInspection, RestoreProgress:
		return true
	case []Route:
		return x != nil
	case TunStatus:
		return x.Node.State != ""
	}
	return false
}

func (v *BusinessSnapshot) rememberJob(j Job) {
	v.clearJobSample()
	j = copyJob(j)
	j.Results = nil
	i := slices.IndexFunc(v.Jobs, func(other Job) bool { return other.ID == j.ID })
	if i < 0 {
		v.Jobs = append([]Job{j}, v.Jobs[:min(len(v.Jobs), 31)]...)
	} else {
		v.Jobs[i] = j
	}
	v.Revision++
	v.Changed.Tests = v.Revision
}

func (v *BusinessSnapshot) clearJobSample() {
	if frame := v.Sample; frame != nil {
		frame.Job = nil
		frame.Profiles = []Profile{}
		frame.TestIssue = Issue{}
	}
}

func (s *Service) Groups(ctx context.Context, generation string, requestID uint64) Result[[]Group] {
	return invoke(s, ctx, generation, requestID, readGroups, func(ctx context.Context, b *businessRun) ([]Group, business.Issue) {
		v, p := b.api.Groups(ctx)
		return groups(v), p
	})
}
func (s *Service) Profiles(ctx context.Context, generation string, requestID uint64, filter Filter) Result[[]Profile] {
	return invoke(s, ctx, generation, requestID, readProfiles, func(ctx context.Context, b *businessRun) ([]Profile, business.Issue) {
		v, p := b.api.Profiles(ctx, business.Filter(filter))
		return profiles(v), p
	})
}
func (s *Service) Profile(ctx context.Context, generation string, requestID uint64, id int) Result[Profile] {
	return invoke(s, ctx, generation, requestID, readProfile, func(ctx context.Context, b *businessRun) (Profile, business.Issue) {
		v, p := b.api.Profile(ctx, id)
		return Profile(v), p
	})
}
func (s *Service) Jobs(ctx context.Context, generation string, requestID uint64) Result[[]Job] {
	return invoke(s, ctx, generation, requestID, readJobs, func(ctx context.Context, b *businessRun) ([]Job, business.Issue) {
		v, p := b.api.Jobs(ctx)
		return mapped(v, jobView), p
	})
}
func (s *Service) Job(ctx context.Context, generation string, requestID uint64, id int) Result[Job] {
	return invoke(s, ctx, generation, requestID, readJob, func(ctx context.Context, b *businessRun) (Job, business.Issue) {
		v, p := b.api.Job(ctx, id)
		return jobView(v), p
	})
}
func (s *Service) LiveStats(ctx context.Context, generation string, requestID uint64) Result[LiveStats] {
	return invoke(s, ctx, generation, requestID, readLive, func(ctx context.Context, b *businessRun) (LiveStats, business.Issue) {
		v, p := b.api.LiveStats(ctx)
		return liveView(v), p
	})
}
func (s *Service) Traffic(ctx context.Context, generation string, requestID uint64) Result[Traffic] {
	return invoke(s, ctx, generation, requestID, readTraffic, func(ctx context.Context, b *businessRun) (Traffic, business.Issue) {
		v, p := b.api.Traffic(ctx)
		return Traffic{FromSec: v.FromSec, ToSec: v.ToSec, Items: mapped(v.Items, func(u business.Usage) Usage { return Usage(u) })}, p
	})
}
func (s *Service) Connections(ctx context.Context, generation string, requestID uint64) Result[Connections] {
	return invoke(s, ctx, generation, requestID, readConnections, func(ctx context.Context, b *businessRun) (Connections, business.Issue) {
		v, p := b.api.Connections(ctx)
		return connectionsView(v), p
	})
}

// Anonymous input shapes remain inline in the generated TypeScript. Neither
// the submitted text nor the business input type is part of an output model.
func (s *Service) AddGroup(ctx context.Context, generation string, requestID uint64, input struct {
	Name        string `json:"name"`
	URL         string `json:"url,omitempty"`
	AutoUpdate  *bool  `json:"autoUpdate,omitempty"`
	Update      *bool  `json:"update,omitempty"`
	RouteID     *int   `json:"routeId,omitempty"`
	ImportRoute bool   `json:"importRoute,omitempty"`
}) Result[Change] {
	return invoke(s, ctx, generation, requestID, change, func(ctx context.Context, b *businessRun) (Change, business.Issue) {
		v, p := b.api.AddGroup(ctx, business.NewGroup{
			Name: input.Name, URL: input.URL, AutoUpdate: input.AutoUpdate,
			Update: input.Update, RouteID: input.RouteID, ImportRoute: input.ImportRoute,
		})
		return changeView(generation, v), p
	})
}
func (s *Service) ImportProfiles(ctx context.Context, generation string, requestID uint64, input struct {
	GroupID *int   `json:"groupId"`
	Text    string `json:"text,omitempty"`
	URL     string `json:"url,omitempty"`
}) Result[Change] {
	return invoke(s, ctx, generation, requestID, change, func(ctx context.Context, b *businessRun) (Change, business.Issue) {
		if input.GroupID == nil || (input.Text == "") == (input.URL == "") {
			return Change{}, business.Issue{Code: "bad_request", Hint: "请选择普通组，并仅填写一种导入来源。"}
		}
		v, p := b.api.Import(ctx, business.ImportSource{GroupID: *input.GroupID, Text: input.Text, URL: input.URL})
		return changeView(generation, v), p
	})
}
func (s *Service) UpdateGroup(ctx context.Context, generation string, requestID uint64, id int) Result[Change] {
	return invoke(s, ctx, generation, requestID, change, func(ctx context.Context, b *businessRun) (Change, business.Issue) {
		v, p := b.api.UpdateGroup(ctx, id)
		return changeView(generation, v), p
	})
}
func (s *Service) UpdateGroups(ctx context.Context, generation string, requestID uint64) Result[Change] {
	return invoke(s, ctx, generation, requestID, change, func(ctx context.Context, b *businessRun) (Change, business.Issue) {
		v, p := b.api.UpdateGroups(ctx)
		return changeView(generation, v), p
	})
}

// A confirmation is single-use and must have been shown by this window in
// this installation epoch. Session independently re-reads the entire scope.
func (s *Service) confirmation(b *businessRun, a *Impact) *business.Impact {
	s.mu.Lock()
	defer s.mu.Unlock()
	old := b.pending
	b.pending = nil
	if old == nil || a == nil || a.Generation != b.generation || old.DeleteGroup != a.DeleteGroup ||
		old.GroupID != a.GroupID || old.RouteID != a.RouteID || old.ImportRoute != a.ImportRoute ||
		old.RunningID != a.RunningID || old.StopsRunning != a.StopsRunning ||
		old.MayAffectRoutes != a.MayAffectRoutes || !slices.Equal(old.ProfileIDs, a.ProfileIDs) {
		return nil
	}
	return &business.Impact{Generation: b.number, DeleteGroup: old.DeleteGroup, GroupID: old.GroupID, ProfileIDs: old.ProfileIDs,
		RouteID: old.RouteID, ImportRoute: old.ImportRoute, RunningID: old.RunningID, StopsRunning: old.StopsRunning, MayAffectRoutes: old.MayAffectRoutes}
}
func (s *Service) DeleteGroup(ctx context.Context, generation string, requestID uint64, id int, impact *Impact) Result[Change] {
	return invokeHost(s, ctx, generation, requestID, deleteItems, func(ctx context.Context, b *businessRun) (Change, Issue) {
		a := s.confirmation(b, impact)
		if a != nil && a.DeleteGroup && a.GroupID == id && a.StopsRunning {
			if p := s.releaseEntry(ctx, b); p.Code != "" {
				return Change{}, p
			}
		}
		v, p := b.api.DeleteGroup(ctx, id, a)
		return changeView(generation, v), businessIssue(p)
	})
}
func (s *Service) DeleteProfiles(ctx context.Context, generation string, requestID uint64, filter Filter, impact *Impact) Result[Change] {
	return invokeHost(s, ctx, generation, requestID, deleteItems, func(ctx context.Context, b *businessRun) (Change, Issue) {
		a := s.confirmation(b, impact)
		if a != nil && !a.DeleteGroup && a.StopsRunning {
			if p := s.releaseEntry(ctx, b); p.Code != "" {
				return Change{}, p
			}
		}
		v, p := b.api.DeleteProfiles(ctx, business.Filter(filter), a)
		return changeView(generation, v), businessIssue(p)
	})
}
func (s *Service) Connect(ctx context.Context, generation string, requestID uint64, profileID int, restart bool) Result[Node] {
	return invokeHost(s, ctx, generation, requestID, connection, func(ctx context.Context, b *businessRun) (Node, Issue) {
		if profileID >= 0 && s.ownsEntry() {
			if !restart {
				// Preserve a working proxy on the existing connection's no-op.
				e, p := b.api.ProxyEvidence(ctx)
				if p.Code != "" {
					return Node{}, businessIssue(p)
				}
				if e.Node.Running && e.Node.ProfileID == profileID {
					return Node(e.Node), s.checkWrite(ctx, b)
				}
			}
			if p := s.releaseEntry(ctx, b); p.Code != "" {
				return Node{}, p
			}
		}
		v, p := b.api.Connect(ctx, profileID, restart)
		return Node(v), businessIssue(p)
	})
}
func (s *Service) Disconnect(ctx context.Context, generation string, requestID uint64) Result[Node] {
	return invokeHost(s, ctx, generation, requestID, disconnect, func(ctx context.Context, b *businessRun) (Node, Issue) {
		if p := s.releaseEntry(ctx, b); p.Code != "" {
			return Node{}, p
		}
		v, p := b.api.Disconnect(ctx)
		return Node(v), businessIssue(p)
	})
}
func (s *Service) StartTest(ctx context.Context, generation string, requestID uint64, filter Filter) Result[Job] {
	return invoke(s, ctx, generation, requestID, test, func(ctx context.Context, b *businessRun) (Job, business.Issue) {
		v, p := b.api.StartTest(ctx, business.Filter(filter))
		return jobView(v), p
	})
}
func (s *Service) CancelJob(ctx context.Context, generation string, requestID uint64, id int) Result[Job] {
	return invoke(s, ctx, generation, requestID, test, func(ctx context.Context, b *businessRun) (Job, business.Issue) {
		v, p := b.api.CancelJob(ctx, id)
		return jobView(v), p
	})
}

// WaitJob is cancellable via the generated promise. It never calls CancelJob.
func (s *Service) WaitJob(ctx context.Context, generation string, requestID uint64, id int) Result[Job] {
	return invoke(s, ctx, generation, requestID, waitJob, func(ctx context.Context, b *businessRun) (Job, business.Issue) {
		v, p := b.api.WaitJob(ctx, id)
		return jobView(v), p
	})
}
