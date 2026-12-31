// Package business coordinates operations on one authenticated sidecar run.
// Only projected data and local issues are suitable for desktop bindings.
package business

import (
	"context"
	"hash/maphash"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/sidecar"
	throne "github.com/throneproj/Throne-api"
)

type supervisor interface {
	Snapshot() sidecar.Snapshot
	CanOperate(uint64) bool
}

type Session struct {
	owner      supervisor
	api        sidecar.BusinessClient
	generation uint64
	allow      func() bool
	life       context.Context
	release    func(bool)
	seed       maphash.Seed
	now        func() time.Time
	pause      func(context.Context, time.Duration) bool
	revision   atomic.Uint64

	mu                sync.Mutex
	queue             []*turn
	instance          string
	watching, logging bool
	logs              logState
	restore           restoreRecord
}

// Open must be called once per ready supervisor generation. allow must check
// the host epoch and closing state under its own lock at write dispatch time.
func Open(owner *sidecar.Supervisor, generation uint64, allow func() bool) (*Session, Issue) {
	if owner == nil || allow == nil {
		return nil, issue(throne.CodeBadRequest)
	}
	a, p := owner.AcquireBusiness(generation)
	if p.Code != "" {
		return nil, problem(p)
	}
	return newSession(owner, generation, a, allow, a.Context, a.Release), Issue{}
}

func newSession(owner supervisor, generation uint64, api sidecar.BusinessClient, allow func() bool, life context.Context, release func(bool)) *Session {
	s := &Session{owner: owner, api: api, generation: generation, allow: allow, life: life, release: release, seed: maphash.MakeSeed(), now: time.Now, pause: pause}
	context.AfterFunc(life, func() {
		s.mu.Lock()
		s.instance = ""
		s.logs = logState{}
		s.restore = restoreRecord{}
		s.mu.Unlock()
	})
	return s
}

// Close stops local waits and streams. It never cancels a remote test.
func (s *Session) Close() { s.release(false) }

func pause(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

func (s *Session) valid() bool {
	return s.life.Err() == nil && s.owner.Snapshot().Generation == s.generation
}

func (s *Session) writable(ctx context.Context) Issue {
	if ctx.Err() != nil {
		return localIssue(ctx)
	}
	if !s.valid() || !s.allow() {
		return issue(sidecar.StaleGeneration)
	}
	v := s.owner.Snapshot()
	age := s.now().Sub(v.UpdatedAt)
	if v.Generation != s.generation || !v.CanOperate() || age < 0 || age > 30*time.Second || !s.owner.CanOperate(s.generation) || s.life.Err() != nil {
		return issue(sidecar.StaleGeneration)
	}
	// Once a restore may have replaced data, queued intents refer to the old
	// data set. The host must establish a new lease and snapshot first.
	if p := s.restoreBarrier(); p.Code != "" {
		return p
	}
	return localIssue(ctx)
}

func (s *Session) scope(parent context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(parent)
	stop := context.AfterFunc(s.life, cancel)
	return ctx, func() { stop(); cancel() }
}

// Read retries only transient transport/startup errors, never a business error.
// A completed write invalidates reads already in flight.
func read[T any](s *Session, parent context.Context, call func(context.Context) (T, error)) (T, Issue) {
	var zero T
	rev := s.revision.Load()
	ctx, cancel := s.scope(parent)
	defer cancel()
	for attempt := 0; ; attempt++ {
		if !s.valid() {
			return zero, issue(sidecar.StaleGeneration)
		}
		if ctx.Err() != nil {
			return zero, localIssue(ctx)
		}
		bounded, stop := context.WithTimeout(ctx, 10*time.Second)
		value, err := call(bounded)
		if bounded.Err() != nil {
			err = bounded.Err()
		}
		stop()
		if !s.valid() {
			return zero, issue(sidecar.StaleGeneration)
		}
		if rev != s.revision.Load() {
			return zero, issue(throne.CodeSuperseded)
		}
		p := normalize(err)
		if p.Code == "" {
			return value, p
		}
		if attempt != 0 || !p.Retryable || !s.pause(ctx, 100*time.Millisecond) {
			return zero, p
		}
	}
}

// A turn waits without holding a mutex across I/O. Only adjacent equal
// connection intents share a result: A -> B -> A must retain the last A.
type intent struct {
	op      string
	id      int
	restart bool
	enabled bool
}
type turn struct {
	key         intent
	ready, done chan struct{}
	node        sidecar.Node
	issue       Issue
}

func (s *Session) enqueue(key intent) (*turn, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if n := len(s.queue); n > 0 {
		if last := s.queue[n-1]; (key.op == "connect" || key.op == "disconnect") && last.key == key {
			return last, true
		}
		// These operations may trigger a download or a node restart. Don't
		// replay an adjacent duplicate after an ambiguous first response.
		if (key.op == "route" || key.op == "tun") && s.queue[n-1].key == key {
			return nil, false
		}
		switch key.op {
		case "add", "import", "geo", "backup", "inspectRestore", "applyRestore", "cancelRestore":
			for _, t := range s.queue {
				if t.key.op == key.op {
					return nil, false
				}
			}
		}
		if n >= 32 {
			return nil, false
		}
	}
	t := &turn{key: key, ready: make(chan struct{}), done: make(chan struct{})}
	s.queue = append(s.queue, t)
	if len(s.queue) == 1 {
		close(t.ready)
	}
	return t, false
}

func (s *Session) finish(t *turn) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.Index(s.queue, t)
	s.queue = slices.Delete(s.queue, i, i+1)
	close(t.done)
	if i == 0 && len(s.queue) > 0 {
		close(s.queue[0].ready)
	}
}

func write[T any](s *Session, parent context.Context, key intent, run func(context.Context) (T, Issue)) (value T, p Issue) {
	var zero T
	ctx, cancel := s.scope(parent)
	defer cancel()
	if !s.valid() {
		return zero, issue(sidecar.StaleGeneration)
	}
	if ctx.Err() != nil {
		return zero, localIssue(ctx)
	}
	t, share := s.enqueue(key)
	if t == nil {
		return zero, issue(sidecar.Busy)
	}
	if share {
		select {
		case <-ctx.Done():
			if !s.valid() {
				return zero, issue(sidecar.StaleGeneration)
			}
			return zero, localIssue(ctx)
		case <-t.done:
			if !s.valid() {
				return zero, issue(sidecar.StaleGeneration)
			}
			if node, ok := any(t.node).(T); ok {
				return node, t.issue
			}
			return zero, issue(InvalidResponse)
		}
	}
	defer func() {
		if !s.valid() || p.Code == sidecar.StaleGeneration {
			value, p = zero, issue(sidecar.StaleGeneration)
		}
		// A readback error should never invite the host to repeat the write.
		p.Retryable = false
		t.node, _ = any(value).(sidecar.Node)
		t.issue = p
		s.finish(t)
	}()
	select {
	case <-ctx.Done():
		return zero, localIssue(ctx)
	case <-t.ready:
	}
	if p = s.writable(ctx); p.Code != "" {
		return zero, p
	}
	value, p = run(ctx)
	if ctx.Err() != nil {
		p = localIssue(ctx)
	}
	return value, p
}

// submit is the only dispatch point for mutations. The queue may have waited
// for earlier writes and preflight reads, so check permission again here.
// Never replay a write. A transport failure may have happened after commit.
func submit[T any](s *Session, ctx context.Context, call func(context.Context) (*T, error)) (*T, Issue) {
	if p := s.writable(ctx); p.Code != "" {
		return nil, p
	}
	v, err := call(ctx)
	s.revision.Add(1)
	p := normalize(err)
	if err == nil && v == nil {
		p = issue(InvalidResponse)
	}
	return v, p
}

// Reconcile even if the caller has stopped waiting, within the current lease.
func (s *Session) verification() (context.Context, context.CancelFunc) {
	return context.WithTimeout(s.life, 8*time.Second)
}
