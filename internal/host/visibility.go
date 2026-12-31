package host

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/business"
	"github.com/13266750/juejuncn_vpn/internal/sidecar"
)

// Serialize hide/show/clear within one page only. Wait outside Service.mu
// for the old consumer, including its last callback, before reusing a cursor.
type page struct {
	mu     sync.Mutex
	cancel context.CancelFunc
	done   chan struct{}
}

func (p *page) active() bool {
	if p.done == nil {
		return false
	}
	select {
	case <-p.done:
		return false
	default:
		return true
	}
}

func (p *page) stop() {
	if p.cancel != nil {
		p.cancel()
		<-p.done
		p.cancel = nil
		p.done = nil
	}
}

// Caller owns page.mu and Service.mu and has rechecked the lease.
func (p *page) start(b *businessRun, work func(context.Context)) {
	ctx, cancel := context.WithCancel(b.ctx)
	done := make(chan struct{})
	p.done, p.cancel = done, cancel
	b.calls.Go(func() {
		defer close(done)
		defer cancel()
		work(ctx)
	})
}

type Logs struct {
	Visible bool      `json:"visible"`
	Lines   []LogLine `json:"lines"`
	Dropped int64     `json:"dropped"`
	Evicted int64     `json:"evicted"`
	More    bool      `json:"more"`
}
type LogLine struct {
	Seq     int64  `json:"seq"`
	TimeSec int64  `json:"timeSec"`
	Level   string `json:"level"`
	Text    string `json:"text"`
}

// The business layer produces local categories. Do not accidentally expose
// a future free-form log field if that projection ever changes.
func logView(l business.LogLine) LogLine {
	line := LogLine{Seq: l.Seq, TimeSec: l.TimeSec, Level: "info", Text: "日志内容已隐藏"}
	switch l.Level {
	case "error", "warning", "debug":
		line.Level = l.Level
	}
	switch l.Text {
	case "操作超时", "订阅记录", "导入记录", "连接记录", "域名解析记录", "路由记录", "核心记录":
		line.Text = l.Text
	}
	return line
}

func (s *Service) GetLogs(generation string, requestID uint64) Result[Logs] {
	s.mu.Lock()
	defer s.mu.Unlock()
	v := s.current()
	s.syncBusiness(v)
	b := s.business
	out := Result[Logs]{RequestID: requestID, Generation: s.generation(v)}
	switch {
	case generation != out.Generation || s.closed || s.closing != "":
		out.Issue = outdated
	case b == nil || b.api == nil:
		out.Issue = preparing
		if b != nil && b.problem.Code != "" {
			out.Issue = b.problem
		}
	default:
		logs := b.logs
		logs.Lines = append([]LogLine{}, logs.Lines...)
		if !s.matches(b, s.current()) {
			out.Issue = outdated
			return out
		}
		out.Data = &logs
		out.Issue = b.logProblem
	}
	return out
}

func (s *Service) SetLogsVisible(generation string, requestID uint64, visible bool) Result[bool] {
	return s.controlLogs(generation, requestID, visible, false)
}
func (s *Service) ClearLogs(generation string, requestID uint64) Result[bool] {
	return s.controlLogs(generation, requestID, false, true)
}

func (s *Service) controlLogs(g string, id uint64, visible, clear bool) Result[bool] {
	return invoke(s, context.Background(), g, id, pageControl, func(_ context.Context, b *businessRun) (bool, business.Issue) {
		page := &b.logPage
		page.mu.Lock()
		defer page.mu.Unlock()
		if !clear && visible && page.active() {
			return true, business.Issue{}
		}
		if clear {
			visible = page.active()
		}
		page.stop()
		if clear && b.ctx.Err() == nil {
			b.api.ClearLogs()
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if !s.matches(b, s.current()) {
			return false, business.Issue{Code: sidecar.StaleGeneration}
		}
		if clear {
			b.logs = Logs{}
		}
		b.logs.Visible = visible
		if visible {
			b.logProblem = Issue{}
			page.start(b, func(ctx context.Context) { s.followLogs(ctx, b) })
		}
		return visible, business.Issue{}
	})
}

func (s *Service) followLogs(ctx context.Context, b *businessRun) {
	delay := time.Second
	for ctx.Err() == nil {
		p := b.api.Logs(ctx, func(buf business.LogBuffer) {
			s.mu.Lock()
			defer s.mu.Unlock()
			if ctx.Err() != nil || !s.matches(b, s.current()) {
				return
			}
			delay = time.Second
			extra := max(0, len(buf.Lines)-400)
			b.logs = Logs{Visible: true, Lines: mapped(buf.Lines[extra:], logView),
				Dropped: buf.Dropped, Evicted: buf.Evicted + int64(extra), More: buf.More}
			b.logProblem = Issue{}
		})
		s.mu.Lock()
		v := s.current()
		s.syncBusiness(v)
		if ctx.Err() != nil || !s.matches(b, v) {
			s.mu.Unlock()
			return
		}
		b.logProblem = businessIssue(p)
		if !transient(p) {
			b.logs.Visible = false
			s.mu.Unlock()
			return
		}
		s.mu.Unlock()
		if !retryStream(ctx, delay) {
			return
		}
		delay = min(30*time.Second, delay*2)
	}
}

type Sample struct {
	AtSec            int64        `json:"atSec"`
	Stale            bool         `json:"stale"`
	Live             *LiveStats   `json:"live"`
	LiveIssue        Issue        `json:"liveIssue"`
	Connections      *Connections `json:"connections"`
	ConnectionsIssue Issue        `json:"connectionsIssue"`
	Job              *Job         `json:"job"`
	Profiles         []Profile    `json:"profiles"`
	TestIssue        Issue        `json:"testIssue"`
}

func copySample(prev *Sample) *Sample {
	if prev == nil {
		return nil
	}
	out := *prev
	if time.Now().Unix()-out.AtSec > 2 {
		out.Stale = true
	}
	if prev.Live != nil {
		l := *prev.Live
		out.Live = &l
	}
	if prev.Connections != nil {
		c := *prev.Connections
		c.Items = slices.Clone(c.Items)
		out.Connections = &c
	}
	if prev.Job != nil {
		j := copyJob(*prev.Job)
		out.Job = &j
	}
	out.Profiles = slices.Clone(prev.Profiles)
	return &out
}

func (s *Service) SetSamplingVisible(generation string, requestID uint64, visible bool) Result[bool] {
	return invoke(s, context.Background(), generation, requestID, pageControl, func(_ context.Context, b *businessRun) (bool, business.Issue) {
		page := &b.samplePage
		page.mu.Lock()
		defer page.mu.Unlock()
		if visible && page.active() {
			return true, business.Issue{}
		}
		page.stop()
		s.mu.Lock()
		defer s.mu.Unlock()
		if !s.matches(b, s.current()) {
			return false, business.Issue{Code: sidecar.StaleGeneration}
		}
		b.view.Sampling = visible
		if b.view.Sample != nil {
			b.view.Sample.Stale = true
		}
		if visible {
			page.start(b, func(ctx context.Context) { s.sample(ctx, b) })
		}
		return visible, business.Issue{}
	})
}

func paused(p Issue) bool {
	switch p.Code {
	case "stats_disabled", "forbidden", "rejected", "endpoint_unavailable", "not_found":
		return true
	}
	return false
}

// Each visible interval owns one serial loop. No queued ticks or catch-up
// bursts. Permission and disabled-statistics failures wait for a new interval.
func (s *Service) sample(ctx context.Context, b *businessRun) {
	select {
	case <-ctx.Done():
		return
	case <-b.ready:
	}
	var liveErr, connErr, testErr Issue
	var lastJob = -1
	for first := true; ctx.Err() == nil; first = false {
		started := time.Now()
		s.mu.Lock()
		if !s.matches(b, s.current()) {
			s.mu.Unlock()
			return
		}
		rev := b.view.Changed.Tests
		running := -1
		for _, j := range b.view.Jobs {
			if j.State == "running" {
				running = j.ID
				break
			}
		}
		s.mu.Unlock()
		frame := &Sample{Stale: first, Profiles: []Profile{}}
		if !paused(liveErr) {
			v, p := b.api.LiveStats(ctx)
			liveErr = businessIssue(p)
			if p.Code == "" {
				l := liveView(v)
				frame.Live = &l
			}
		}
		if ctx.Err() != nil {
			return
		}
		if !paused(connErr) {
			v, p := b.api.Connections(ctx)
			connErr = businessIssue(p)
			if p.Code == "" {
				c := connectionsView(v)
				c.MayBeStale = c.MayBeStale || first
				frame.Connections = &c
			}
		}
		frame.LiveIssue, frame.ConnectionsIssue = liveErr, connErr
		if running != lastJob {
			testErr = Issue{}
			lastJob = running
		}
		if running >= 0 && ctx.Err() == nil && !paused(testErr) {
			j, p := b.api.Job(ctx, running)
			if p.Code == "" {
				job := jobView(j)
				frame.Job = &job
				if job.State == "running" && len(j.ProfileIDs) > 0 && ctx.Err() == nil {
					var items []business.Profile
					items, p = b.api.Profiles(ctx, business.Filter{IDs: j.ProfileIDs})
					frame.Profiles = profiles(items)
				}
			}
			testErr = businessIssue(p)
		}
		frame.TestIssue = testErr
		frame.AtSec = started.Unix()
		s.mu.Lock()
		if ctx.Err() != nil || !s.matches(b, s.current()) {
			s.mu.Unlock()
			return
		}
		if rev != b.view.Changed.Tests {
			frame.Job, frame.Profiles, frame.TestIssue = nil, []Profile{}, Issue{}
		} else if frame.Job != nil && frame.Job.State != "running" {
			b.sequence++
			b.applied.Tests = b.sequence
			b.view.rememberJob(*frame.Job)
		}
		b.view.Sample = frame
		s.mu.Unlock()
		if !retryStream(ctx, max(0, time.Second-time.Since(started))) {
			return
		}
	}
}
