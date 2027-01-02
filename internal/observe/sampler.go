// Package observe exposes only read-only, in-memory views of one running plan.
package observe

import (
	"context"
	"errors"
	"math/bits"
	"strconv"
	"sync"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/engine"
)

const (
	MaxPage        = 100
	MaxConnections = 1000
	interval       = time.Second
	maxAge         = 3 * interval
)

var errUnavailable = errors.New("stats_unavailable")

type Status struct {
	Generation       string
	Revision         uint64
	Source           engine.Kind
	At               time.Time
	Available, Stale bool
	Code, Reason     string
}

// Empty decimal fields mean unknown. An observed zero is the string "0".
type TrafficView struct {
	Status
	UploadTotal, DownloadTotal string
	UploadBPS, DownloadBPS     string
}

type Connection struct {
	Protocol, Outbound string
	DurationMS         string
	Upload, Download   string
}

type ConnectionPage struct {
	Status
	Offset, Total int
	Truncated     bool
	Items         []Connection
}

type Counters struct{ Upload, Download uint64 }

// Record contains no remote identifiers. Outbound is a local node number,
// or zero for an unknown path. A missing Started leaves the duration unknown.
type Record struct {
	Protocol string
	Outbound int
	Started  time.Time
	Bytes    Counters
}

type Sample struct {
	Totals    *Counters
	Rows      []Record // nil = unavailable, empty non-nil = verified empty list
	Truncated bool
}

// Source implementations honor cancellation. A rate stream, if present,
// is independent of the one-at-a-time snapshot poll.
type Source interface {
	Snapshot(context.Context) (Sample, error)
}

type rateStream interface {
	Stream(context.Context, func(Counters)) error
}

type point struct {
	at    time.Time
	value Counters
}

type session struct {
	cancel                 context.CancelFunc
	total, derived, stream point
	rows                   []Record
	listAt                 time.Time
	truncated              bool
}

// A sampler never changes plan. Each visibility interval also gets a new
// session so a canceled request cannot publish after a hide/show cycle.
type Sampler struct {
	mu      sync.Mutex
	base    Status
	source  Source
	now     func() time.Time
	current *session
}

func New(generation string, revision uint64, kind engine.Kind, source Source, now func() time.Time) *Sampler {
	if now == nil {
		now = time.Now
	}
	if generation == "" || revision == 0 || (kind != engine.SingBox && kind != engine.Xray && kind != engine.Mihomo) {
		source = nil
	}
	return &Sampler{base: Status{Generation: generation, Revision: revision, Source: kind}, source: source, now: now}
}

func (s *Sampler) SetSamplingVisible(visible bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !visible || s.source == nil {
		if s.current != nil {
			s.current.cancel()
			s.current = nil
		}
		return
	}
	if s.current != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	run := &session{cancel: cancel}
	s.current = run
	go s.poll(ctx, run)
	if src, ok := s.source.(rateStream); ok && s.base.Source == engine.SingBox {
		go s.listen(ctx, run, src)
	}
}

func (s *Sampler) poll(ctx context.Context, run *session) {
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for ctx.Err() == nil {
		request, stop := context.WithTimeout(ctx, interval)
		sample, err := s.source.Snapshot(request)
		if err != nil || request.Err() != nil {
			sample = Sample{}
		}
		stop()
		s.accept(run, sample, s.now())
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (s *Sampler) listen(ctx context.Context, run *session, src rateStream) {
	for ctx.Err() == nil {
		src.Stream(ctx, func(c Counters) {
			at := s.now()
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.current == run {
				run.stream = point{at, c}
			}
		})
		s.mu.Lock()
		// Reset after losing a live stream. A release that never serves
		// /traffic may still provide trustworthy snapshot deltas.
		if !run.stream.at.IsZero() {
			run.stream, run.total, run.derived = point{}, point{}, point{}
		}
		s.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-time.After(interval):
		}
	}
}

func (s *Sampler) accept(run *session, sample Sample, at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.current != run {
		return
	}
	prev := run.total
	run.derived, run.total = point{}, point{}
	if sample.Totals != nil {
		c := *sample.Totals
		run.total = point{at, c}
		d := at.Sub(prev.at)
		if !prev.at.IsZero() && (d <= 0 || d > maxAge || c.Upload < prev.value.Upload || c.Download < prev.value.Download) {
			run.stream = point{}
		} else if !prev.at.IsZero() {
			up, okUp := perSecond(c.Upload-prev.value.Upload, d)
			down, okDown := perSecond(c.Download-prev.value.Download, d)
			if okUp && okDown {
				run.derived = point{at, Counters{up, down}}
			}
		}
	}
	run.rows = nil
	if s.base.Source == engine.SingBox && sample.Rows != nil {
		run.listAt = at
		run.truncated = sample.Truncated || len(sample.Rows) > MaxConnections
		run.rows = make([]Record, min(len(sample.Rows), MaxConnections))
		copy(run.rows, sample.Rows)
	}
}

// Use a double-width product. Multiplying a large byte delta by 1e9
// directly can overflow even when the final rate fits in uint64.
func perSecond(delta uint64, d time.Duration) (uint64, bool) {
	hi, lo := bits.Mul64(delta, uint64(time.Second))
	if hi >= uint64(d) {
		return 0, false
	}
	rate, _ := bits.Div64(hi, lo, uint64(d))
	return rate, true
}

func (s *Sampler) unavailable() Status {
	v := s.base
	v.Stale, v.Code, v.Reason = true, "stats_unavailable", "no_sample"
	switch {
	case s.source == nil && s.base.Source == engine.Xray:
		v.Reason = "xray_unverified"
	case s.source == nil:
		v.Reason = "disabled"
	case s.current == nil:
		v.Reason = "hidden"
	}
	return v
}

func fresh(now, at time.Time) bool {
	return !at.IsZero() && !now.Before(at) && now.Sub(at) <= maxAge
}

func decimal(v uint64) string { return strconv.FormatUint(v, 10) }

func (s *Sampler) Traffic() TrafficView {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	v := TrafficView{Status: s.unavailable()}
	r := s.current
	if r == nil {
		return v
	}
	if fresh(now, r.total.at) {
		v.At = r.total.at
		v.UploadTotal, v.DownloadTotal = decimal(r.total.value.Upload), decimal(r.total.value.Download)
	}
	rate := r.derived
	if !fresh(now, rate.at) {
		rate = r.stream
	}
	if fresh(now, rate.at) {
		if rate.at.After(v.At) {
			v.At = rate.at
		}
		v.UploadBPS, v.DownloadBPS = decimal(rate.value.Upload), decimal(rate.value.Download)
	}
	if !v.At.IsZero() {
		v.Available, v.Stale, v.Code, v.Reason = true, false, "", ""
	}
	return v
}

func (s *Sampler) Connections(offset, limit int) ConnectionPage {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	v := ConnectionPage{Status: s.unavailable()}
	if s.base.Source == engine.Xray {
		v.Reason = "connections_unsupported"
		return v
	}
	r := s.current
	if r == nil || r.rows == nil || !fresh(now, r.listAt) {
		return v
	}
	v.Status = s.base
	v.At, v.Available, v.Total, v.Truncated = r.listAt, true, len(r.rows), r.truncated
	v.Offset = min(max(0, offset), v.Total)
	if limit <= 0 || limit > MaxPage {
		limit = MaxPage
	}
	rows := r.rows[v.Offset:min(v.Total, v.Offset+limit)]
	v.Items = make([]Connection, len(rows))
	for i, row := range rows {
		c := Connection{Protocol: "unknown", Upload: decimal(row.Bytes.Upload), Download: decimal(row.Bytes.Download)}
		if row.Protocol == "tcp" || row.Protocol == "udp" {
			c.Protocol = row.Protocol
		}
		if row.Outbound > 0 {
			c.Outbound = "节点 " + strconv.Itoa(row.Outbound)
		}
		if !row.Started.IsZero() && !row.Started.After(v.At) {
			c.DurationMS = strconv.FormatInt(v.At.Sub(row.Started).Milliseconds(), 10)
		}
		v.Items[i] = c
	}
	return v
}
