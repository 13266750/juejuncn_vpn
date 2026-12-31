package business

import (
	"context"
	"regexp"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/sidecar"
	throne "github.com/throneproj/Throne-api"
)

// Refresh indicates resources invalidated by event topics. Route, WARP and
// settings are notifications for future consumers, not SDK objects.
type Refresh struct {
	Status      bool `json:"status"`
	Groups      bool `json:"groups"`
	Profiles    bool `json:"profiles"`
	Tests       bool `json:"tests"`
	Routes      bool `json:"routes"`
	RouteDetail bool `json:"routeDetail"`
	Warp        bool `json:"warp"`
	Settings    bool `json:"settings"`
}

type Event struct {
	Generation uint64        `json:"generation"`
	Full       bool          `json:"full"`
	Refresh    Refresh       `json:"refresh"`
	Node       *sidecar.Node `json:"node,omitempty"`
	Groups     []Group       `json:"groups"`
	Profiles   []Profile     `json:"profiles"`
	Jobs       []Job         `json:"jobs"`
}

func (r *Refresh) add(topics []string) {
	for _, topic := range topics {
		switch topic {
		case throne.TopicStatus:
			r.Status, r.Routes, r.RouteDetail, r.Warp = true, true, true, true
		case throne.TopicGroups:
			r.Groups = true
		case throne.TopicProfiles:
			r.Profiles = true
		case throne.TopicTests:
			r.Tests = true
		case throne.TopicSettings:
			r.Settings, r.Warp = true, true
		}
	}
}

const longWait = 25 * time.Second

var instanceFormat = regexp.MustCompile("^[0-9a-f]{16}$")

// Separate cursor streams share a run identity. Neither can roll the other
// back to an old run. After a change the host must refresh and start a fresh
// Session, which begins with empty cursors and no job references.
func (s *Session) observe(instance string) Issue {
	if !instanceFormat.MatchString(instance) {
		return issue(InvalidResponse)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.life.Err() != nil {
		return issue(sidecar.StaleGeneration)
	}
	if s.instance != "" && s.instance != instance {
		s.instance = ""
		s.logs = logState{}
		s.release(true)
		return issue(sidecar.StaleGeneration)
	}
	s.instance = instance
	return Issue{}
}

func (s *Session) startStream(active *bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if *active {
		return false
	}
	*active = true
	return true
}
func (s *Session) endStream(active *bool) {
	s.mu.Lock()
	*active = false
	s.mu.Unlock()
}

func poll[T any](s *Session, parent context.Context, call func(context.Context) (*T, error)) (*T, Issue) {
	if !s.valid() {
		return nil, issue(sidecar.StaleGeneration)
	}
	if parent.Err() != nil {
		return nil, localIssue(parent)
	}
	ctx, cancel := context.WithTimeout(parent, longWait+10*time.Second)
	defer cancel()
	v, err := call(ctx)
	if !s.valid() {
		return nil, issue(sidecar.StaleGeneration)
	}
	if ctx.Err() != nil {
		return nil, localIssue(ctx)
	}
	if err != nil {
		return nil, normalize(err)
	}
	if v == nil {
		return nil, issue(InvalidResponse)
	}
	return v, Issue{}
}

func (s *Session) eventsPage(ctx context.Context, q *throne.EventsQuery) (Refresh, Issue) {
	v, p := poll(s, ctx, func(ctx context.Context) (*throne.Events, error) { return s.api.Events(ctx, *q) })
	if p.Code != "" {
		return Refresh{}, p
	}
	if p = s.observe(v.Instance); p.Code != "" {
		return Refresh{}, p
	}
	if v.Cursor < q.After {
		return Refresh{}, issue(InvalidResponse)
	}
	var r Refresh
	if q.Instance == "" {
		r.add([]string{throne.TopicStatus, throne.TopicGroups, throne.TopicProfiles, throne.TopicTests, throne.TopicSettings})
	} else {
		r.add(v.Changes)
	}
	q.Instance, q.After = v.Instance, v.Cursor
	return r, Issue{}
}

func (s *Session) load(ctx context.Context, e *Event, r Refresh) Issue {
	if r.Status {
		n, p := s.Status(ctx)
		if p.Code != "" {
			return p
		}
		e.Node = &n
	}
	var p Issue
	if r.Groups {
		if e.Groups, p = s.Groups(ctx); p.Code != "" {
			return p
		}
	}
	if r.Profiles {
		if e.Profiles, p = s.Profiles(ctx, Filter{}); p.Code != "" {
			return p
		}
	}
	if r.Tests {
		if e.Jobs, p = s.Jobs(ctx); p.Code != "" {
			return p
		}
	}
	return Issue{}
}

// Events blocks until cancellation or a failure. Only one loop can run.
// Acquire the cursor before reading, then catch up without a wait before
// publishing the first snapshot. A restart of this loop always resnapshots.
func (s *Session) Events(parent context.Context, emit func(Event)) Issue {
	if emit == nil {
		return issue(throne.CodeBadRequest)
	}
	if !s.startStream(&s.watching) {
		return issue(sidecar.Busy)
	}
	defer s.endStream(&s.watching)
	ctx, cancel := s.scope(parent)
	defer cancel()
	var q throne.EventsQuery
	for {
		full := q.Instance == ""
		r, p := s.eventsPage(ctx, &q)
		if p.Code != "" {
			return p
		}
		if r == (Refresh{}) {
			continue
		}
		rev := s.revision.Load()
		event := Event{Generation: s.generation, Full: full, Refresh: r}
		p = s.load(ctx, &event, r)
		if p.Code == "" && full {
			r, p = s.eventsPage(ctx, &q)
			if p.Code == "" {
				p = s.load(ctx, &event, r)
			}
		}
		if rev != s.revision.Load() && (p.Code == "" || p.Code == throne.CodeSuperseded) {
			q = throne.EventsQuery{}
			continue
		}
		if p.Code != "" {
			return p
		}
		if !s.valid() {
			return issue(sidecar.StaleGeneration)
		}
		if ctx.Err() != nil {
			return localIssue(ctx)
		}
		emit(event)
		q.Wait = longWait
	}
}
