package host

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/business"
	"github.com/13266750/juejuncn_vpn/internal/local"
	"github.com/13266750/juejuncn_vpn/internal/sidecar"
)

func TestLogVisibilityCursorAndClear(t *testing.T) {
	var active, runs, clears atomic.Int32
	begun := make(chan int, 5)
	b := &testSession{}
	// Cursor is deliberately separate from the fake local buffer.
	cursor := int64(0)
	b.logs = func(ctx context.Context, emit func(business.LogBuffer)) business.Issue {
		if active.Add(1) != 1 {
			t.Error("parallel log consumers")
		}
		defer active.Add(-1)
		n := int(runs.Add(1))
		if n == 1 {
			lines := make([]business.LogLine, 402)
			for i := range lines {
				lines[i] = business.LogLine{Seq: int64(i + 1), TimeSec: 20, Level: "info", Text: "连接记录"}
			}
			lines[3].Text, lines[3].Level = "untrusted", "untrusted"
			lines[4].Level = "warning"
			cursor = 402
			emit(business.LogBuffer{Lines: lines, Evicted: 8, Dropped: 5, More: true})
		} else {
			emit(business.LogBuffer{Lines: []business.LogLine{{Seq: cursor + 1, Text: "导入记录"}}})
			cursor++
		}
		begun <- n
		<-ctx.Done()
		// A callback already in flight during cancellation must be ignored.
		emit(business.LogBuffer{Dropped: 99})
		return business.Issue{Code: sidecar.Canceled}
	}
	b.clear = func() {
		if active.Load() != 0 {
			t.Error("clear raced append")
		}
		clears.Add(1)
	}
	s, g, _ := readySession(t, b)
	if r := s.GetLogs(g, 1); r.Data.Visible || len(r.Data.Lines) != 0 || runs.Load() != 0 {
		t.Fatal("implicit logging")
	}
	if r := s.SetLogsVisible(g, 2, true); r.Issue.Code != "" || !*r.Data {
		t.Fatal("show")
	}
	recv(t, begun)
	s.SetLogsVisible(g, 3, true)
	r := s.GetLogs(g, 4)
	if len(r.Data.Lines) != 400 || r.Data.Lines[0].Seq != 3 || !r.Data.More || r.Data.Dropped != 5 || r.Data.Evicted != 10 || runs.Load() != 1 {
		t.Fatal("log bound or counts")
	}
	assertSafe(t, r)
	if r.Data.Lines[1].Text != "日志内容已隐藏" || r.Data.Lines[2].Level != "warning" {
		t.Fatal("unexpected log projection")
	}
	r.Data.Lines[0].Text = ""
	if hide := s.SetLogsVisible(g, 5, false); *hide.Data || active.Load() != 0 {
		t.Fatal("log consumer did not join")
	}
	if r := s.GetLogs(g, 6); r.Data.Visible || r.Data.Dropped != 5 || r.Data.Lines[0].Text == "" {
		t.Fatal("late log callback or aliased lines")
	}
	s.ClearLogs(g, 7)
	if r := s.GetLogs(g, 8); r.Data.Visible || r.Data.Dropped != 0 || r.Data.Evicted != 0 || len(r.Data.Lines) != 0 || runs.Load() != 1 {
		t.Fatal("clear resumed hidden page")
	}
	s.SetLogsVisible(g, 9, true)
	recv(t, begun)
	if s.GetLogs(g, 10).Data.Lines[0].Seq != 403 {
		t.Fatal("cursor reset")
	}
	if r := s.ClearLogs(g, 11); r.Issue.Code != "" || !*r.Data {
		t.Fatal("visible clear")
	}
	recv(t, begun)
	if r := s.GetLogs(g, 12); !r.Data.Visible || r.Data.Lines[0].Seq != 404 || clears.Load() != 2 || runs.Load() != 3 {
		t.Fatal("resume after visible clear")
	}
	s.SetLogsVisible(g, 13, false)
	if b.closed.Load() != 0 || b.streams.Load() != 1 || !b.allow() {
		t.Fatal("page close retired lease")
	}
}

func TestSamplingFirstFrameSerialPauseResumeAndJob(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var reads, connections, details, profiles int
		var emit func(business.Event)
		b := &testSession{}
		b.events = func(ctx context.Context, send func(business.Event)) business.Issue {
			emit = send
			e := full(1)
			e.Jobs = []business.Job{{ID: 0, State: "running", ProfileIDs: []int{8}}}
			send(e)
			return cancelled(ctx)
		}
		b.live = func(context.Context) (business.LiveStats, business.Issue) {
			reads++
			if reads != connections+1 {
				t.Error("overlapping sample")
			}
			time.Sleep(20 * time.Millisecond)
			return business.LiveStats{Proxy: business.Rates{DownBytesPerSec: int64(reads)}}, business.Issue{}
		}
		b.connections = func(context.Context) (business.Connections, business.Issue) {
			connections++
			if reads != connections {
				t.Error("overlapping stats calls")
			}
			return business.Connections{Running: true, UpdatedAtMS: time.Now().UnixMilli(), Items: []business.Connection{{Protocol: "dns"}}}, business.Issue{}
		}
		b.readJob = func(_ context.Context, id int) (business.Job, business.Issue) {
			details++
			if id != 0 {
				t.Error("wrong job")
			}
			if details == 2 {
				return business.Job{ID: id, State: "done", Results: []business.Profile{{ID: 8}}}, business.Issue{}
			}
			return business.Job{ID: id, State: "running", ProfileIDs: []int{8}}, business.Issue{}
		}
		b.readProfiles = func(_ context.Context, in business.Filter) ([]business.Profile, business.Issue) {
			profiles++
			if len(in.IDs) != 1 || in.IDs[0] != 8 {
				t.Error("test sample broadened")
			}
			return []business.Profile{{ID: 8, LatencyMS: 15}}, business.Issue{}
		}
		s, g, _ := readySession(t, b)
		if reads != 0 || awaitFull(t, s, g).Sample != nil {
			t.Fatal("implicit sampling")
		}
		s.SetSamplingVisible(g, 2, true)
		s.SetSamplingVisible(g, 3, true)
		time.Sleep(50 * time.Millisecond)
		synctest.Wait()
		first := awaitFull(t, s, g)
		if !first.Sampling || !first.Sample.Stale || !first.Sample.Connections.MayBeStale || first.Sample.Profiles[0].LatencyMS != 15 || reads != 1 {
			t.Fatal("first frame")
		}
		first.Sample.Job.ProfileIDs[0] = 100
		first.Sample.Live.Proxy.DownBytesPerSec = 100
		first.Sample.Connections.Items[0].Protocol = ""
		again := awaitFull(t, s, g).Sample
		if again.Job.ProfileIDs[0] != 8 || again.Live.Proxy.DownBytesPerSec != 1 || again.Connections.Items[0].Protocol != "dns" {
			t.Fatal("mutable sample")
		}
		time.Sleep(time.Second)
		synctest.Wait()
		second := awaitFull(t, s, g)
		if second.Sample.Stale || second.Sample.Connections.MayBeStale || second.Jobs[0].State != "done" || second.Sample.Job.Results[0].ID != 8 ||
			len(second.Jobs[0].Results) != 0 || profiles != 1 || reads != 2 || details != 2 {
			t.Fatal("terminal job sample")
		}
		emit(business.Event{Generation: 1, Refresh: business.Refresh{Tests: true}, Jobs: []business.Job{}})
		if awaitFull(t, s, g).Sample.Job != nil {
			t.Fatal("old task detail survived a tests event")
		}
		s.SetSamplingVisible(g, 4, false)
		time.Sleep(3 * time.Second)
		if v := awaitFull(t, s, g); v.Sampling || !v.Sample.Stale || reads != 2 || b.closed.Load() != 0 {
			t.Fatal("sampling while hidden")
		}
		s.SetSamplingVisible(g, 5, true)
		time.Sleep(50 * time.Millisecond)
		synctest.Wait()
		if v := awaitFull(t, s, g); !v.Sampling || !v.Sample.Stale || v.Sample.Job != nil || reads != 3 || details != 2 {
			t.Fatal("resume")
		}
		s.SetSamplingVisible(g, 6, false)
	})
}

func TestStreamRetryAndPermissionBoundaries(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var watch, log, live, conn int
		b := &testSession{}
		b.events = func(ctx context.Context, emit func(business.Event)) business.Issue {
			watch++
			if watch == 1 {
				return business.Issue{Code: sidecar.Unreachable, Retryable: true}
			}
			emit(full(1))
			if watch == 2 {
				return business.Issue{Code: sidecar.Forbidden}
			}
			return cancelled(ctx)
		}
		b.logs = func(context.Context, func(business.LogBuffer)) business.Issue {
			log++
			if log == 1 {
				return business.Issue{Code: sidecar.TimedOut}
			}
			return business.Issue{Code: sidecar.Forbidden}
		}
		b.live = func(context.Context) (business.LiveStats, business.Issue) {
			live++
			return business.LiveStats{}, business.Issue{Code: "stats_disabled"}
		}
		b.connections = func(context.Context) (business.Connections, business.Issue) {
			conn++
			return business.Connections{}, business.Issue{Code: sidecar.Forbidden}
		}
		s, g, _ := readySession(t, b)
		s.SetLogsVisible(g, 2, true)
		s.SetSamplingVisible(g, 3, true)
		time.Sleep(5 * time.Second)
		synctest.Wait()
		v := s.GetBusinessSnapshot(g, 4)
		if watch != 2 || log != 2 || live != 1 || conn != 1 || v.Issue.Code != "forbidden" || !v.Data.Stale || v.Data.Sample.LiveIssue.Code != "stats_disabled" ||
			v.Data.Sample.ConnectionsIssue.Code != "forbidden" || s.GetLogs(g, 5).Issue.Code != "forbidden" {
			t.Fatal("permission failure retried or hidden")
		}
		if s.Refresh(g).Code != "" {
			t.Fatal("manual probe")
		}
		synctest.Wait()
		if watch != 3 || s.GetBusinessSnapshot(g, 6).Issue.Code != "" || b.closed.Load() != 0 {
			t.Fatal("explicit recovery failed")
		}
	})
}

func TestExitCancelsClosesAndDrainsBeforeShutdown(t *testing.T) {
	stream, logs, sample, read := make(chan context.Context, 1), make(chan context.Context, 1), make(chan context.Context, 1), make(chan context.Context, 1)
	release := make(chan struct{})
	closed := make(chan struct{})
	var drained, shut atomic.Bool
	b := &testSession{}
	b.events = func(ctx context.Context, emit func(business.Event)) business.Issue {
		stream <- ctx
		emit(full(1))
		return cancelled(ctx)
	}
	b.logs = func(ctx context.Context, _ func(business.LogBuffer)) business.Issue {
		logs <- ctx
		return cancelled(ctx)
	}
	b.live = func(ctx context.Context) (business.LiveStats, business.Issue) {
		sample <- ctx
		return business.LiveStats{}, cancelled(ctx)
	}
	b.readProfiles = func(ctx context.Context, _ business.Filter) ([]business.Profile, business.Issue) {
		read <- ctx
		<-release
		drained.Store(true)
		return []business.Profile{{ID: 8}}, business.Issue{}
	}
	f := &fakeSupervisor{}
	s, g, d := businessFixture(t, f, func(n uint64, allow func() bool) businessSession { b.number, b.allow = n, allow; return b })
	awaitFull(t, s, g)
	s.SetLogsVisible(g, 2, true)
	s.SetSamplingVisible(g, 3, true)
	response := make(chan Result[[]Profile], 1)
	go func() { response <- s.Profiles(t.Context(), g, 4, Filter{}) }()
	eventsCtx, logsCtx, sampleCtx, readCtx := recv(t, stream), recv(t, logs), recv(t, sample), recv(t, read)
	b.closeFn = func() {
		if b.allow() || s.GetSnapshot().Pending != "exit" || logsCtx.Err() == nil || sampleCtx.Err() == nil || eventsCtx.Err() == nil {
			t.Error("Close before closing gates and cancelling streams")
		}
		close(closed)
	}
	f.shutdown = func(context.Context) error {
		if b.closed.Load() != 1 || !drained.Load() {
			t.Error("shutdown before join")
		}
		l, err := local.Acquire(d.State)
		if l != nil {
			l.Close()
		}
		if !errors.Is(err, local.ErrLocked) {
			t.Error("early lock release")
		}
		shut.Store(true)
		f.change(func(v *sidecar.Snapshot) { v.ProcessAlive = false; v.Phase = sidecar.Stopped; v.Generation++ })
		return nil
	}
	done := make(chan Issue, 1)
	go func() { done <- s.Exit() }()
	recv(t, closed)
	recv(t, readCtx.Done())
	if shut.Load() || s.Connect(t.Context(), g, 5, 8, false).Issue.Code != "stale_generation" {
		t.Error("shutdown raced active call")
	}
	close(release)
	if r := recv(t, response); r.Data != nil || r.Issue.Code != "stale_generation" {
		t.Fatal("late response published")
	}
	if p := recv(t, done); p.Code != "" || !shut.Load() {
		t.Fatal("exit")
	}
	lock, err := local.Acquire(d.State)
	if err != nil {
		t.Fatal("still locked")
	}
	lock.Close()
}

func TestExitRacingBusinessOpen(t *testing.T) {
	opening, resume := make(chan struct{}), make(chan struct{})
	b := &testSession{}
	s, g, _ := businessFixture(t, &fakeSupervisor{}, func(n uint64, allow func() bool) businessSession {
		close(opening)
		<-resume
		if allow() {
			t.Error("late lease authorised")
		}
		return b
	})
	recv(t, opening)
	if s.GetLogs(g, 1).Issue.Code != "preparing" || s.GetSnapshot().CanRefresh {
		t.Fatal("open race")
	}
	done := make(chan Issue, 1)
	go func() { done <- s.Exit() }()
	eventually(t, func() bool { return s.GetSnapshot().Pending == "exit" })
	close(resume)
	if p := recv(t, done); p.Code != "" || b.closed.Load() != 1 || b.streams.Load() != 0 {
		t.Fatal("opener outlived exit")
	}
}
