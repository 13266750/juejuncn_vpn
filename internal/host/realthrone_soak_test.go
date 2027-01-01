//go:build windows && amd64 && throneacceptance

package host

import (
	"context"
	"os"
	"runtime"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/business"
	"github.com/13266750/juejuncn_vpn/internal/sidecar"
	throne "github.com/throneproj/Throne-api"
)

func TestRealThroneSoak(t *testing.T) {
	raw := os.Getenv("THRONE_SOAK_MINUTES")
	if raw == "" || os.Getenv("THRONE_ACCEPTANCE_EXE") == "" {
		t.Skip("requires THRONE_ACCEPTANCE_EXE and THRONE_SOAK_MINUTES")
	}
	minutes, err := strconv.Atoi(raw)
	if err != nil || minutes < 1 || minutes > 60 {
		t.Fatal("THRONE_SOAK_MINUTES must be an integer from 1 to 60")
	}
	duration := time.Duration(minutes) * time.Minute
	ctx, cancel := context.WithTimeout(t.Context(), duration+2*time.Minute)
	defer cancel()
	f := startRealThrone(t, ctx, throneReadOnly)
	start := time.Now()
	t.Logf("soak start=%s duration=%s generation=%d", start.UTC().Format(time.RFC3339), duration, f.generation)
	var reads soakReads
	var memory soakMemory
	var streams soakStreams
	sample := func() {
		memory.sample(t, time.Since(start), &reads, &streams)
	}
	sample()

	streamCtx, stop := context.WithCancel(ctx)
	done := make(chan struct{}, 2)
	go streams.watch(streamCtx, done, &streams.events, func() business.Issue {
		return f.api.Events(streamCtx, func(e business.Event) { streams.event(e, f.generation) })
	})
	go streams.watch(streamCtx, done, &streams.logs, func() business.Issue {
		return f.api.Logs(streamCtx, streams.logPage)
	})
	defer func() {
		stop()
		// Each long poll also has a business-layer deadline. Ensure that a
		// broken cancellation path cannot hold up supervisor cleanup forever.
		drain, end := context.WithTimeout(context.Background(), 40*time.Second)
		defer end()
		for range 2 {
			select {
			case <-done:
			case <-drain.Done():
				f.api.Close()
				t.Error("stream cancellation timed out")
				return
			}
		}
		sample()
		memory.summary(t)
		streams.summary(t)
		reads.summary(t)
		t.Logf("soak end=%s elapsed=%s streamsStopped=true", time.Now().UTC().Format(time.RFC3339), time.Since(start).Round(time.Millisecond))
	}()

	ticks := time.NewTicker(5 * time.Second)
	defer ticks.Stop()
	samples := time.NewTicker(30 * time.Second)
	defer samples.Stop()
	end := time.NewTimer(duration)
	defer end.Stop()
	reads.poll(t, ctx, f)
	for {
		select {
		case <-ctx.Done():
			t.Fatal("soak budget exhausted")
		case <-end.C:
			// A final bounded read catches failures after the last tick.
			reads.poll(t, ctx, f)
			return
		case <-samples.C:
			sample()
		case <-ticks.C:
			if time.Since(start) < duration {
				reads.poll(t, ctx, f)
			}
		}
	}
}

type soakReads struct {
	rounds, statusErrors, tunErrors, liveErrors, trafficErrors int
	liveDisabled, trafficDisabled                              int
	lastOK                                                     bool
}

func (r *soakReads) poll(t *testing.T, parent context.Context, f *realThroneFixture) {
	t.Helper()
	r.rounds++
	ctx, cancel := context.WithTimeout(parent, 12*time.Second)
	defer cancel()
	if time.Since(f.owner.Snapshot().UpdatedAt) >= 15*time.Second {
		if f.owner.RefreshLease(ctx, f.generation) != nil {
			t.Fatalf("soak lease refresh failed: code=%s", f.owner.Snapshot().Problem.Code)
		}
	}
	node, status := f.api.Status(ctx)
	st, tun := f.api.TunStatus(ctx)
	_, live := f.api.LiveStats(ctx)
	_, traffic := f.api.Traffic(ctx)
	if status.Code != sidecar.OK {
		r.statusErrors++
	}
	if tun.Code != sidecar.OK {
		r.tunErrors++
	}
	if live.Code == throne.CodeStatsDisabled {
		r.liveDisabled++
	} else if live.Code != sidecar.OK {
		r.liveErrors++
	}
	if traffic.Code == throne.CodeStatsDisabled {
		r.trafficDisabled++
	} else if traffic.Code != sidecar.OK {
		r.trafficErrors++
	}
	r.lastOK = status.Code == sidecar.OK && tun.Code == sidecar.OK &&
		(live.Code == sidecar.OK || live.Code == throne.CodeStatsDisabled) &&
		(traffic.Code == sidecar.OK || traffic.Code == throne.CodeStatsDisabled)
	if !r.lastOK {
		t.Logf("read round=%d status=%s tun=%s live=%s traffic=%s", r.rounds, status.Code, tun.Code, live.Code, traffic.Code)
	}
	if !f.owner.CanOperate(f.generation) || node.Running || node.TUN || node.SystemProxy || st.Active || st.Node.TUN || st.Node.SystemProxy {
		t.Fatal("soak lost original readiness or observed unexpected network activity")
	}
}

func (r *soakReads) summary(t *testing.T) {
	t.Logf("reads: rounds=%d statusErrors=%d tunErrors=%d liveErrors=%d trafficErrors=%d liveDisabled=%d trafficDisabled=%d finalOK=%t",
		r.rounds, r.statusErrors, r.tunErrors, r.liveErrors, r.trafficErrors, r.liveDisabled, r.trafficDisabled, r.lastOK)
	if !r.lastOK || r.statusErrors != 0 || r.rounds < 2 {
		t.Error("missing reads, Status failure or unresolved read error")
	}
}

// Idle long polls do not emit empty heartbeats. After a stream error, only
// a new callback (including an empty initial log page) proves recovery.
type soakStream struct {
	callbacks, errors, reconnects int
	lastError                     sidecar.Code
	ready                         bool
}

type soakStreams struct {
	mu                      sync.Mutex
	events, logs            soakStream
	full                    int
	topics                  [8]int
	lines, dropped, evicted int64
	invalid                 bool
}

func (s *soakStreams) watch(ctx context.Context, done chan<- struct{}, stream *soakStream, run func() business.Issue) {
	defer func() { done <- struct{}{} }()
	for ctx.Err() == nil {
		p := run()
		if ctx.Err() != nil && (p.Code == sidecar.Canceled || p.Code == sidecar.TimedOut) {
			return
		}
		s.mu.Lock()
		stream.ready = false
		stream.errors++
		stream.lastError = p.Code
		s.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
			s.mu.Lock()
			stream.reconnects++
			s.mu.Unlock()
		}
	}
}

func (s *soakStreams) event(e business.Event, generation uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e.Generation != generation || !s.events.ready && !e.Full ||
		e.Full && (e.Node == nil || e.Groups == nil || e.Profiles == nil || e.Jobs == nil) {
		s.invalid = true
	}
	s.events.callbacks++
	s.events.ready = true
	if e.Full {
		s.full++
	}
	r := e.Refresh
	for i, changed := range [...]bool{r.Status, r.Groups, r.Profiles, r.Tests, r.Routes, r.RouteDetail, r.Warp, r.Settings} {
		if changed {
			s.topics[i]++
		}
	}
}

func (s *soakStreams) logPage(b business.LogBuffer) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Logs returns a rolling buffer and cumulative counters, not a delta.
	lines := int64(len(b.Lines)) + b.Evicted
	if len(b.Lines) > 400 || b.Dropped < s.dropped || b.Evicted < s.evicted || lines < s.lines {
		s.invalid = true
	}
	s.logs.callbacks++
	s.logs.ready = true
	s.lines, s.dropped, s.evicted = lines, b.Dropped, b.Evicted
}

func (s *soakStreams) summary(t *testing.T) {
	t.Logf("Events: callbacks=%d full=%d errors=%d reconnects=%d lastError=%s ready=%t topics(status groups profiles tests routes routeDetail warp settings)=%v",
		s.events.callbacks, s.full, s.events.errors, s.events.reconnects, s.events.lastError, s.events.ready, s.topics)
	t.Logf("Logs: callbacks=%d lines=%d dropped=%d evicted=%d errors=%d reconnects=%d lastError=%s ready=%t",
		s.logs.callbacks, s.lines, s.dropped, s.evicted, s.logs.errors, s.logs.reconnects, s.logs.lastError, s.logs.ready)
	if s.invalid || s.full == 0 || !s.events.ready || !s.logs.ready {
		t.Error("missing, inconsistent or unrecovered event/log stream")
	}
}

type soakRange struct {
	first, low, high, last uint64
}

func (r *soakRange) add(value uint64, first bool) {
	if first {
		r.first, r.low, r.high = value, value, value
	}
	r.low, r.high, r.last = min(r.low, value), max(r.high, value), value
}

type soakMemory struct {
	samples                       int
	inuse, alloc, sys, goroutines soakRange
}

func (m *soakMemory) sample(t *testing.T, elapsed time.Duration, r *soakReads, s *soakStreams) {
	var stats runtime.MemStats
	runtime.ReadMemStats(&stats)
	m.inuse.add(stats.HeapInuse, m.samples == 0)
	m.alloc.add(stats.HeapAlloc, m.samples == 0)
	m.sys.add(stats.Sys, m.samples == 0)
	m.goroutines.add(uint64(runtime.NumGoroutine()), m.samples == 0)
	m.samples++
	s.mu.Lock()
	events, logs, lines := s.events, s.logs, s.lines
	s.mu.Unlock()
	t.Logf("sample=%d elapsed=%s HeapInuse=%d HeapAlloc=%d Sys=%d goroutines=%d rounds=%d readErrors=%d events=%d eventErrors=%d logLines=%d logErrors=%d",
		m.samples, elapsed.Round(time.Millisecond), m.inuse.last, m.alloc.last, m.sys.last, m.goroutines.last,
		r.rounds, r.statusErrors+r.tunErrors+r.liveErrors+r.trafficErrors, events.callbacks, events.errors, lines, logs.errors)
}

func (m *soakMemory) summary(t *testing.T) {
	for i, r := range [...]soakRange{m.inuse, m.alloc, m.sys, m.goroutines} {
		name := [...]string{"HeapInuse", "HeapAlloc", "Sys", "goroutines"}[i]
		t.Logf("%s: samples=%d first=%d min=%d max=%d final=%d", name, m.samples, r.first, r.low, r.high, r.last)
	}
}
