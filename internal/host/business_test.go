package host

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/business"
	"github.com/13266750/juejuncn_vpn/internal/local"
	"github.com/13266750/juejuncn_vpn/internal/sidecar"
)

// Unexpected operations panic via the nil embedded interface. Tests install
// only the operations they expect; no process, client or network is needed.
type testSession struct {
	businessSession
	number       uint64
	allow        func() bool
	closed       atomic.Int32
	streams      atomic.Int32
	events       func(context.Context, func(business.Event)) business.Issue
	logs         func(context.Context, func(business.LogBuffer)) business.Issue
	clear        func()
	closeFn      func()
	readProfiles func(context.Context, business.Filter) ([]business.Profile, business.Issue)
	live         func(context.Context) (business.LiveStats, business.Issue)
	connections  func(context.Context) (business.Connections, business.Issue)
	readJob      func(context.Context, int) (business.Job, business.Issue)
	wait         func(context.Context, int) (business.Job, business.Issue)
	connect      func(context.Context, int, bool) (sidecar.Node, business.Issue)
}

func full(n uint64) business.Event {
	return business.Event{Generation: n, Full: true, Node: &sidecar.Node{State: "idle", RouteID: -1},
		Groups: []business.Group{{ID: 0, Name: "普通组"}}, Profiles: []business.Profile{{ID: 8, Name: "配置"}},
		Jobs: []business.Job{}, Refresh: business.Refresh{Status: true, Groups: true, Profiles: true, Tests: true, Routes: true, RouteDetail: true, Warp: true, Settings: true}}
}
func (f *testSession) Events(ctx context.Context, emit func(business.Event)) business.Issue {
	f.streams.Add(1)
	if f.events != nil {
		return f.events(ctx, emit)
	}
	emit(full(f.number))
	return cancelled(ctx)
}
func (f *testSession) Logs(ctx context.Context, emit func(business.LogBuffer)) business.Issue {
	return f.logs(ctx, emit)
}
func (f *testSession) ClearLogs() { f.clear() }
func (f *testSession) Close() {
	f.closed.Add(1)
	if f.closeFn != nil {
		f.closeFn()
	}
}
func (f *testSession) Profiles(ctx context.Context, in business.Filter) ([]business.Profile, business.Issue) {
	return f.readProfiles(ctx, in)
}
func (f *testSession) Connect(ctx context.Context, id int, restart bool) (sidecar.Node, business.Issue) {
	return f.connect(ctx, id, restart)
}
func (f *testSession) LiveStats(ctx context.Context) (business.LiveStats, business.Issue) {
	return f.live(ctx)
}
func (f *testSession) Connections(ctx context.Context) (business.Connections, business.Issue) {
	return f.connections(ctx)
}
func (f *testSession) Job(ctx context.Context, id int) (business.Job, business.Issue) {
	return f.readJob(ctx, id)
}
func (f *testSession) WaitJob(ctx context.Context, id int) (business.Job, business.Issue) {
	return f.wait(ctx, id)
}

func cancelled(ctx context.Context) business.Issue {
	<-ctx.Done()
	return business.Issue{Code: sidecar.Canceled}
}
func recv[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case x := <-ch:
		return x
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for test signal")
	}
	var zero T
	return zero
}
func eventually(t *testing.T, check func() bool) {
	t.Helper()
	until := time.Now().Add(4 * time.Second)
	for time.Now().Before(until) {
		if check() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("condition did not become true")
}

func businessFixture(t *testing.T, f *fakeSupervisor, makeSession func(uint64, func() bool) businessSession) (*Service, string, local.Dirs) {
	t.Helper()
	s, d, _ := fixture(t, f)
	s.openBusiness = func(owner supervisor, n uint64, allow func() bool) (businessSession, business.Issue) {
		if owner != f || n != f.Snapshot().Generation {
			t.Error("wrong owner or generation")
		}
		return makeSession(n, allow), business.Issue{}
	}
	t.Cleanup(func() {
		if p := s.Exit(); p.Code != "" {
			t.Error("cleanup failed", p.Code)
		}
	})
	if p := s.Start(s.GetSnapshot().Generation); p.Code != "" {
		t.Fatal("start", p.Code)
	}
	return s, settled(t, s).Generation, d
}
func awaitFull(t *testing.T, s *Service, g string) *BusinessSnapshot {
	t.Helper()
	var v *BusinessSnapshot
	eventually(t, func() bool { v = s.GetBusinessSnapshot(g, 1).Data; return v != nil && v.Ready })
	return v
}
func readySession(t *testing.T, b *testSession) (*Service, string, *fakeSupervisor) {
	t.Helper()
	f := &fakeSupervisor{}
	s, g, _ := businessFixture(t, f, func(n uint64, allow func() bool) businessSession {
		b.number, b.allow = n, allow
		return b
	})
	awaitFull(t, s, g)
	return s, g, f
}

func TestOnlyOneOpenAndFullGatesCatalog(t *testing.T) {
	f := &fakeSupervisor{}
	f.start = func(ctx context.Context) error {
		f.change(func(v *sidecar.Snapshot) { v.Generation = 4; v.Phase = sidecar.Degraded; v.ProcessAlive = true })
		return nil
	}
	f.refresh = func(context.Context) error {
		f.change(func(v *sidecar.Snapshot) {
			v.Phase = sidecar.Ready
			v.UpdatedAt = time.Now()
			v.APIReachable = true
			v.CoreAlive = true
			v.Capabilities.Headless = true
		})
		return nil
	}
	emits := make(chan func(business.Event), 1)
	b := &testSession{events: func(ctx context.Context, emit func(business.Event)) business.Issue {
		emits <- emit
		return cancelled(ctx)
	}}
	var opened atomic.Int32
	s, g, _ := businessFixture(t, f, func(n uint64, allow func() bool) businessSession {
		opened.Add(1)
		if !allow() {
			t.Error("dispatch gate blocked at reservation")
		}
		b.number, b.allow = n, allow
		return b
	})
	if g != "1.4" || opened.Load() != 0 || s.GetSnapshot().CanOperate {
		t.Fatal("open before ready")
	}
	if p := s.Refresh(g); p.Code != "" {
		t.Fatal(p.Code)
	}
	emit := recv(t, emits)
	emit(business.Event{Generation: 4, Refresh: business.Refresh{Groups: true}, Groups: []business.Group{{ID: 9}}})
	emit(full(5))
	if r := s.GetBusinessSnapshot(g, 51); r.Issue.Code != "preparing" || r.Data != nil || r.Generation != g || r.RequestID != 51 {
		t.Fatal("premature snapshot")
	}
	if r := s.Groups(t.Context(), g, 52); r.Issue.Code != "preparing" || r.Data != nil {
		t.Fatal("premature list")
	}
	if r := s.Connect(t.Context(), g, 53, 0, false); r.Issue.Code != "preparing" {
		t.Fatal("premature write")
	}
	emit(full(4))
	initial := awaitFull(t, s, g)
	initial.Groups[0].ID = 99
	initial.Profiles[0].ID = 99
	emit(business.Event{Generation: 4, Refresh: business.Refresh{Profiles: true}, Profiles: []business.Profile{}})
	emit(business.Event{Generation: 4, Refresh: business.Refresh{Settings: true, Warp: true}})
	emit(business.Event{Generation: 4, Refresh: business.Refresh{Tests: true}, Jobs: []business.Job{{ID: 0, State: "running", ProfileIDs: []int{8}}}})
	v := awaitFull(t, s, g)
	if v.Revision != 4 || v.Changed.Profiles != 2 || v.Changed.Settings != 3 || v.Changed.Warp != 3 || v.Changed.Groups != 1 ||
		v.Changed.Tests != 4 || v.Groups[0].ID != 0 || v.Profiles == nil || len(v.Profiles) != 0 || v.Jobs[0].ProfileIDs[0] != 8 {
		t.Fatal("incorrect incremental merge")
	}
	v.Jobs[0].ProfileIDs[0] = 0
	if awaitFull(t, s, g).Jobs[0].ProfileIDs[0] != 8 {
		t.Fatal("shared nested slice")
	}
	emit(business.Event{Generation: 4, Refresh: business.Refresh{Status: true, Routes: true, RouteDetail: true, Warp: true}, Node: &sidecar.Node{State: "running", Running: true, HasProfile: true, ProfileID: 0}})
	if v := awaitFull(t, s, g); !v.Node.Running || v.Changed.RouteDetail != 5 || v.Changed.Status != 5 {
		t.Fatal("status event missed")
	}
	for range 3 {
		if s.Refresh(g).Code != "" {
			t.Fatal("refresh")
		}
		settled(t, s)
	}
	if opened.Load() != 1 || b.streams.Load() != 1 || !b.allow() {
		t.Fatal("lease duplicated or lost")
	}
	f.change(func(v *sidecar.Snapshot) { v.UpdatedAt = time.Now().Add(-time.Minute) })
	if b.allow() || s.Connect(t.Context(), g, 54, 0, false).Issue.Code != "stale_generation" ||
		!awaitFull(t, s, g).Stale {
		t.Fatal("old readiness accepted")
	}
	if s.Refresh(g).Code != "" {
		t.Fatal("refresh")
	}
	settled(t, s)
	f.deny = true
	if b.allow() || s.Connect(t.Context(), g, 55, 1, false).Issue.Code != "stale_generation" {
		t.Fatal("owner veto ignored")
	}
	f.deny = false
	if p := s.Stop(g); p.Code != "" || b.allow() || b.closed.Load() != 1 {
		t.Fatal("stop left a write gate")
	}
	if s.GetBusinessSnapshot(g, 56).Issue.Code != "stale_generation" {
		t.Fatal("retired snapshot")
	}
}

func TestWriteRevokedDuringDispatchAndLateRead(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	b := &testSession{}
	b.connect = func(ctx context.Context, id int, restart bool) (sidecar.Node, business.Issue) {
		if !b.allow() || !restart || id != 8 {
			t.Error("initial intent")
		}
		close(entered)
		select {
		case <-release:
		case <-ctx.Done():
		}
		if !b.allow() {
			return sidecar.Node{}, business.Issue{Code: sidecar.StaleGeneration}
		}
		t.Error("unapproved submission")
		return sidecar.Node{}, business.Issue{}
	}
	first, finish := make(chan struct{}), make(chan struct{})
	b.readProfiles = func(ctx context.Context, in business.Filter) ([]business.Profile, business.Issue) {
		if in.IDs == nil {
			close(first)
			select {
			case <-finish:
			case <-ctx.Done():
			}
			return []business.Profile{{ID: 8}}, business.Issue{}
		}
		return []business.Profile{}, business.Issue{}
	}
	s, g, f := readySession(t, b)
	result := make(chan Result[Node], 1)
	go func() { result <- s.Connect(t.Context(), g, 7, 8, true) }()
	recv(t, entered)
	f.change(func(v *sidecar.Snapshot) { v.Stale = true })
	close(release)
	if r := recv(t, result); r.Issue.Code != "stale_generation" || r.Data != nil {
		t.Fatal("late write accepted")
	}
	f.change(func(v *sidecar.Snapshot) { v.Stale = false })
	reads := make(chan Result[[]Profile], 1)
	go func() { reads <- s.Profiles(t.Context(), g, 8, Filter{}) }()
	recv(t, first)
	if r := s.Profiles(t.Context(), g, 9, Filter{IDs: []int{}}); r.Data == nil || len(*r.Data) != 0 || r.RequestID != 9 {
		t.Fatal("explicit empty selection")
	}
	close(finish)
	if r := recv(t, reads); r.Data != nil || r.Issue.Code != "superseded" || r.RequestID != 8 {
		t.Fatal("late filter survived")
	}
}

func TestRevokeReverifyAndResubscribe(t *testing.T) {
	for _, source := range []string{"events", "logs", "client"} {
		t.Run(source, func(t *testing.T) {
			f := &fakeSupervisor{}
			var refreshes, opened atomic.Int32
			lose := func() {
				f.change(func(v *sidecar.Snapshot) {
					v.Generation++
					v.Phase = sidecar.Failed
					v.APIReachable = false
					v.Stale = true
				})
			}
			recovery := make(chan struct{}, 1)
			resume := make(chan struct{})
			f.refresh = func(ctx context.Context) error {
				if refreshes.Add(1) == 1 && source == "client" {
					lose()
					return sidecar.Problem{Code: sidecar.Unreachable}
				}
				recovery <- struct{}{}
				select {
				case <-resume:
				case <-ctx.Done():
					return ctx.Err()
				}
				f.change(func(v *sidecar.Snapshot) {
					v.Phase = sidecar.Ready
					v.APIReachable = true
					v.Stale = false
					v.UpdatedAt = time.Now()
				})
				return nil
			}
			trigger := make(chan struct{})
			oldEmit := make(chan func(business.Event), 1)
			logEmit := make(chan func(business.LogBuffer), 1)
			watch := func(ctx context.Context, stream string) business.Issue {
				if source != stream {
					return cancelled(ctx)
				}
				select {
				case <-trigger:
				case <-ctx.Done():
					return business.Issue{Code: sidecar.Canceled}
				}
				// The real streams advance the supervisor *before* returning.
				lose()
				return business.Issue{Code: sidecar.StaleGeneration}
			}
			first := &testSession{events: func(ctx context.Context, emit func(business.Event)) business.Issue {
				e := full(1)
				e.Jobs = []business.Job{{ID: 42, State: "running"}}
				emit(e)
				oldEmit <- emit
				return watch(ctx, "events")
			}, logs: func(ctx context.Context, emit func(business.LogBuffer)) business.Issue {
				emit(business.LogBuffer{Dropped: 2, Lines: []business.LogLine{{Seq: 1}}})
				logEmit <- emit
				return watch(ctx, "logs")
			}}
			second := &testSession{}
			s, g, _ := businessFixture(t, f, func(n uint64, allow func() bool) businessSession {
				opened.Add(1)
				if n == 1 {
					first.number, first.allow = n, allow
					return first
				}
				second.number, second.allow = n, allow
				return second
			})
			if v := awaitFull(t, s, g); len(v.Jobs) != 1 {
				t.Fatal("initial job absent")
			}
			emit := recv(t, oldEmit)
			if s.SetLogsVisible(g, 3, true).Issue.Code != "" {
				t.Fatal("log start")
			}
			lateLog := recv(t, logEmit)
			if s.GetLogs(g, 4).Data.Dropped != 2 {
				t.Fatal("log missing")
			}
			s.mu.Lock()
			old := s.business
			old.pending = &Impact{Generation: g}
			s.mu.Unlock()
			if source == "client" {
				if s.Refresh(g).Code != "" {
					t.Fatal("probe")
				}
			} else {
				close(trigger)
			}
			recv(t, recovery)
			next := s.GetSnapshot().Generation
			if next == g || first.closed.Load() != 1 || first.allow() || old.pending != nil || old.view.Ready || len(old.logs.Lines) != 0 {
				t.Fatal("old state retained")
			}
			if s.GetLogs(g, 5).Issue.Code != "stale_generation" || s.GetBusinessSnapshot(next, 6).Data != nil || s.Connect(t.Context(), g, 7, 8, false).Data != nil {
				t.Fatal("old data exposed")
			}
			close(resume)
			awaitFull(t, s, next)
			emit(full(1))
			lateLog(business.LogBuffer{Dropped: 100})
			logs := s.GetLogs(next, 8)
			if v := awaitFull(t, s, next); len(v.Jobs) != 0 || v.Revision != 1 || logs.Data.Visible || logs.Data.Dropped != 0 || len(logs.Data.Lines) != 0 {
				t.Fatal("old callback crossed generations")
			}
			want := int32(1)
			if source == "client" {
				want++
			}
			if !second.allow() || opened.Load() != 2 || refreshes.Load() != want || second.streams.Load() != 1 {
				t.Fatal("wrong recovery count")
			}
		})
	}
}

func TestRecoveryDoesNotWaitForOldReadButExitDoes(t *testing.T) {
	f := &fakeSupervisor{}
	var probes, stops atomic.Int32
	f.refresh = func(context.Context) error {
		probes.Add(1)
		f.change(func(v *sidecar.Snapshot) {
			v.Phase = sidecar.Ready
			v.Stale = false
			v.APIReachable = true
			v.UpdatedAt = time.Now()
		})
		return nil
	}
	f.shutdown = func(context.Context) error {
		stops.Add(1)
		f.change(func(v *sidecar.Snapshot) { v.ProcessAlive = false; v.Phase = sidecar.Stopped })
		return nil
	}
	started, release := make(chan struct{}), make(chan struct{})
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	trigger := make(chan struct{})
	old := &testSession{}
	old.readProfiles = func(context.Context, business.Filter) ([]business.Profile, business.Issue) {
		close(started)
		<-release // Deliberately ignore local cancellation.
		return []business.Profile{{ID: 99}}, business.Issue{}
	}
	old.events = func(ctx context.Context, emit func(business.Event)) business.Issue {
		emit(full(1))
		select {
		case <-trigger:
		case <-ctx.Done():
			return business.Issue{Code: sidecar.Canceled}
		}
		f.change(func(v *sidecar.Snapshot) {
			v.Generation++
			v.Stale = true
			v.APIReachable = false
			v.Phase = sidecar.Failed
		})
		return business.Issue{Code: sidecar.StaleGeneration}
	}
	replacement := &testSession{}
	s, g, _ := businessFixture(t, f, func(n uint64, allow func() bool) businessSession {
		if n == 1 {
			old.number, old.allow = n, allow
			return old
		}
		if old.closed.Load() != 1 {
			t.Error("reacquired before Close")
		}
		replacement.number, replacement.allow = n, allow
		return replacement
	})
	awaitFull(t, s, g)
	read := make(chan Result[[]Profile], 1)
	go func() { read <- s.Profiles(t.Context(), g, 7, Filter{}) }()
	recv(t, started)
	close(trigger)
	next := awaitFull(t, s, "1.2")
	if probes.Load() != 1 || next.Profiles[0].ID != 8 || old.allow() || !replacement.allow() {
		t.Fatal("replacement blocked by retired caller")
	}
	done := make(chan Issue, 1)
	go func() { done <- s.Exit() }()
	eventually(t, func() bool { return replacement.closed.Load() == 1 })
	if stops.Load() != 0 {
		t.Fatal("shutdown skipped prior generation")
	}
	close(release)
	if r := recv(t, read); r.Issue.Code != "stale_generation" || r.Data != nil {
		t.Fatal("old generation visible")
	}
	if recv(t, done).Code != "" || stops.Load() != 1 {
		t.Fatal("wrong shutdown count")
	}
}

func TestEventSupersedesReadAndQueuedWritesPublishInOrder(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	emits := make(chan func(business.Event), 1)
	b := &testSession{
		events: func(ctx context.Context, emit func(business.Event)) business.Issue {
			emit(full(1))
			emits <- emit
			return cancelled(ctx)
		},
		readProfiles: func(ctx context.Context, _ business.Filter) ([]business.Profile, business.Issue) {
			close(entered)
			select {
			case <-release:
			case <-ctx.Done():
			}
			return []business.Profile{{ID: 1}}, business.Issue{}
		},
	}
	s, g, _ := readySession(t, b)
	emit := recv(t, emits)
	reads := make(chan Result[[]Profile], 1)
	go func() { reads <- s.Profiles(t.Context(), g, 1, Filter{}) }()
	recv(t, entered)
	emit(business.Event{Generation: 1, Refresh: business.Refresh{Profiles: true}, Profiles: []business.Profile{{ID: 2}}})
	close(release)
	if r := recv(t, reads); r.Data != nil || r.Issue.Code != "superseded" || awaitFull(t, s, g).Profiles[0].ID != 2 {
		t.Fatal("old list survived a newer event")
	}

	starts := make(chan int, 2)
	finish := []chan struct{}{make(chan struct{}), make(chan struct{})}
	b.connect = func(ctx context.Context, id int, _ bool) (sidecar.Node, business.Issue) {
		starts <- id
		select {
		case <-finish[id]:
		case <-ctx.Done():
		}
		return sidecar.Node{State: "running", HasProfile: true, ProfileID: id, Running: true}, business.Issue{}
	}
	results := make(chan Result[Node], 2)
	for i := range 2 {
		go func() { results <- s.Connect(t.Context(), g, uint64(i+2), i, false) }()
		if recv(t, starts) != i {
			t.Fatal("unexpected start order")
		}
	}
	for i := range 2 {
		close(finish[i])
		result := recv(t, results)
		if result.Issue.Code != "" || result.Data.ProfileID != i || awaitFull(t, s, g).Node.ProfileID != i {
			t.Fatal("newer readback skipped")
		}
	}
}

func TestOpenFailureAndFailedRecoveryDoNotSpin(t *testing.T) {
	f := &fakeSupervisor{}
	s, _, _ := fixture(t, f)
	var opens atomic.Int32
	s.openBusiness = func(supervisor, uint64, func() bool) (businessSession, business.Issue) {
		opens.Add(1)
		return nil, business.Issue{Code: sidecar.Unsupported}
	}
	if s.Start(s.GetSnapshot().Generation).Code != "" {
		t.Fatal("start")
	}
	g := settled(t, s).Generation
	eventually(t, func() bool { return s.GetBusinessSnapshot(g, 1).Issue.Code == "unsupported_version" })
	for range 5 {
		if s.GetLogs(g, 2).Issue.Code != "unsupported_version" || s.Groups(t.Context(), g, 3).Issue.Code != "unsupported_version" {
			t.Fatal("missing Open failure")
		}
		s.GetSnapshot()
	}
	if opens.Load() != 1 || s.Exit().Code != "" {
		t.Fatal("open retry")
	}

	probe := &fakeSupervisor{}
	var checks atomic.Int32
	probe.refresh = func(context.Context) error {
		checks.Add(1)
		probe.change(func(v *sidecar.Snapshot) {
			if v.Phase == sidecar.Ready {
				v.Generation++
			}
			v.Phase = sidecar.Failed
			v.Stale = true
			v.APIReachable = false
			v.Problem = sidecar.Problem{Code: sidecar.Refused}
		})
		return sidecar.Problem{Code: sidecar.Refused}
	}
	s, g, _ = businessFixture(t, probe, func(n uint64, allow func() bool) businessSession { return &testSession{number: n, allow: allow} })
	awaitFull(t, s, g)
	if s.Refresh(g).Code != "" {
		t.Fatal("refresh")
	}
	eventually(t, func() bool { return checks.Load() == 2 })
	if v := settled(t, s); v.Problem.Code != "rejected" || v.CanOperate || v.Generation == g {
		t.Fatal("lost failed probe")
	}
	for range 10 {
		s.GetSnapshot()
	}
	if checks.Load() != 2 {
		t.Fatal("dense retries on authentication failure")
	}
}
