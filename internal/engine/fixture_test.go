package engine

import (
	"bytes"
	"context"
	"errors"
	"net"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/corestore"
)

type fakeProcess struct {
	id                      identity
	exit                    chan struct{}
	once                    sync.Once
	result                  uint32
	waits                   atomic.Int32
	changed                 atomic.Bool
	ignoreBreak, ignoreKill bool
	order                   *[]string
}

func (p *fakeProcess) initialIdentity() identity { return p.id }

func (p *fakeProcess) identity() (identity, bool) {
	id := p.id
	if p.changed.Load() {
		id.created++
	}
	return id, true
}
func (p *fakeProcess) wait() (uint32, bool) {
	p.waits.Add(1)
	<-p.exit
	return p.result, true
}
func (p *fakeProcess) end() { p.once.Do(func() { close(p.exit) }) }
func (p *fakeProcess) interrupt() bool {
	*p.order = append(*p.order, "break")
	if !p.ignoreBreak {
		p.end()
	}
	return true
}
func (p *fakeProcess) terminateJob() bool {
	*p.order = append(*p.order, "job")
	if !p.ignoreKill {
		p.end()
	}
	return true
}
func (p *fakeProcess) close() { *p.order = append(*p.order, "close") }

type fakeBackend struct {
	t                                 *testing.T
	plan                              Plan
	calls                             [][]string
	processes                         []*fakeProcess
	active                            *fakeProcess
	listeners                         []Listener
	order                             []string
	times                             []time.Duration
	began                             time.Time
	dialMu                            sync.Mutex
	dials                             []string
	stuck, failStep                   int
	badVersion                        bool
	conflict                          bool
	jobFailure                        bool
	portsTaken, unauthorized, residue bool
	slowUntil                         time.Duration
	noResponse                        bool
	badHTTP, badSOCKS                 atomic.Bool
	dialBlock                         chan struct{}
	restored, cleared                 bool
	denyRestore, denyCleanup          bool
	denyCheck                         int
	checks                            int
}

func (b *fakeBackend) launch(ctx context.Context, cmd command) (process, Code) {
	for _, proc := range b.processes {
		select {
		case <-proc.exit:
		default:
			b.t.Error("concurrent children")
		}
	}
	if ctx.Err() != nil {
		b.t.Error("late launch")
	}
	b.calls = append(b.calls, cmd.args)
	n := len(b.calls)
	if b.jobFailure {
		return nil, JobFailed
	}
	p := &fakeProcess{id: identity{uint32(n + 20), uint64(n + 40), cmd.path}, exit: make(chan struct{}), order: &b.order}
	b.processes = append(b.processes, p)
	if n == b.failStep {
		p.result = 1
	}
	if len(cmd.args) == 1 {
		text := "sing-box version " + b.plan.Version
		if b.plan.Kind == Xray {
			text = "Xray " + b.plan.Version + " (fixture)"
		}
		if b.plan.Kind == Mihomo {
			text = "Mihomo Meta v" + b.plan.Version + " windows amd64 with fixture"
		}
		if b.badVersion {
			text = "version unknown"
		}
		cmd.stdout.Write([]byte(text + "\r\n"))
	}
	cmd.stderr.Write([]byte("synthetic-private-marker\n"))
	if len(cmd.args) == 3 && cmd.args[0] == "run" || len(cmd.args) == 4 && cmd.args[0] == "-d" {
		b.active = p
		b.began = time.Now()
	} else if n != b.stuck {
		p.end()
	}
	return p, OK
}

func (b *fakeBackend) reserve(_ context.Context, want []Listener) Problem {
	if b.conflict {
		return want[0].problem(PortInUse)
	}
	b.listeners = want
	return Problem{}
}
func (b *fakeBackend) sockets(ctx context.Context) ([]socket, Code) {
	p := b.active
	if p == nil {
		return nil, OK
	}
	select {
	case <-p.exit:
		if b.residue {
			return []socket{{p.id.pid, localIP, 2080}}, OK
		}
		return nil, OK
	default:
	}
	since := time.Since(b.began)
	if len(b.times) == 0 || b.times[len(b.times)-1] != since {
		b.times = append(b.times, since)
	}
	if since < b.slowUntil {
		return nil, OK
	}
	id := p.id.pid
	if b.portsTaken {
		id++
	}
	var rows []socket
	for _, l := range b.listeners {
		rows = append(rows, socket{id, localIP, l.Port})
	}
	if b.unauthorized {
		rows = append(rows, socket{id, localIP, 9999})
	}
	return rows, OK
}

type reply struct {
	net.Conn
	b      *fakeBackend
	buffer bytes.Buffer
}

func (c *reply) SetDeadline(time.Time) error   { return nil }
func (c *reply) Close() error                  { return nil }
func (c *reply) Read(data []byte) (int, error) { return c.buffer.Read(data) }
func (c *reply) Write(data []byte) (int, error) {
	switch string(data) {
	case httpProbe:
		if c.b.badHTTP.Load() {
			c.buffer.WriteString("HTTP/1.1 200 OK\r\n\r\n")
		} else {
			c.buffer.WriteString("HTTP/1.1 400 Bad Request\r\nConnection: close\r\n\r\n")
		}
	case "\x05\x01\x00":
		if c.b.badSOCKS.Load() {
			c.buffer.Write([]byte{5, 255})
		} else {
			c.buffer.Write([]byte{5, 0})
		}
	default:
		c.b.t.Error("unexpected probe target or protocol")
	}
	return len(data), nil
}

// The monitor keeps dialing after Start returns. Never expose the backing
// array to an assertion or hold the lock while waiting on a simulated dial.
func (b *fakeBackend) dialHistory() []string {
	b.dialMu.Lock()
	defer b.dialMu.Unlock()
	return slices.Clone(b.dials)
}

func (b *fakeBackend) dial(ctx context.Context, addr string) (net.Conn, error) {
	b.dialMu.Lock()
	b.dials = append(b.dials, addr)
	b.dialMu.Unlock()
	deadline, ok := ctx.Deadline()
	if !ok || time.Until(deadline) > 750*time.Millisecond {
		b.t.Error("probe deadline")
	}
	if b.noResponse || b.dialBlock != nil {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-b.dialBlock:
		}
	}
	return &reply{b: b}, nil
}

func harness(t *testing.T, k Kind) (*Supervisor, *fakeBackend) {
	t.Helper()
	b := &fakeBackend{t: t, plan: Plan{Kind: k, Version: "1.2.3", Revision: 7, Config: "fixture directory/config.json"}}
	s := New(nil, Hooks{
		BeforeStop: func(context.Context, string) error {
			b.order = append(b.order, "restore")
			if b.denyRestore {
				return errors.New("synthetic-private-marker")
			}
			b.restored = true
			return nil
		},
		AfterStop: func(context.Context, string) error {
			b.order = append(b.order, "cleanup")
			if b.denyCleanup {
				return errors.New("synthetic-private-marker")
			}
			b.cleared = true
			return nil
		},
	})
	s.backend = b
	s.prepare = func(context.Context, Plan, *corestore.Program) (input, Code) {
		return input{path: "fixture program", caps: corestore.Capabilities{Verified: true}, verify: func(context.Context) bool {
			b.checks++
			return b.denyCheck != b.checks
		}, release: func() { b.order = append(b.order, "release") }}, OK
	}
	return s, b
}

func check(t *testing.T, p Problem, want Code) {
	t.Helper()
	if p.Code != want || (p.Hint() == "") != (want == "") {
		t.Fatalf("problem %q, expected %q", p.Code, want)
	}
}
