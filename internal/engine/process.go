package engine

import (
	"context"
	"crypto/sha256"
	"io"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/corestore"
	"github.com/13266750/juejuncn_vpn/internal/local"
)

type identity struct {
	pid     uint32
	created uint64
	image   string
}

type process interface {
	initialIdentity() identity
	identity() (identity, bool)
	wait() (uint32, bool)
	interrupt() bool
	terminateJob() bool
	close()
}

type command struct {
	path           string
	args           []string
	stdout, stderr io.Writer
	beforeResume   func() bool
}

type backend interface {
	launch(context.Context, command) (process, Code)
	reserve(context.Context, []Listener) Problem
	sockets(context.Context) ([]socket, Code)
	dial(context.Context, string) (net.Conn, error)
}

type clock interface {
	now() time.Time
	after(time.Duration) <-chan time.Time
	timeout(context.Context, time.Duration) (context.Context, context.CancelFunc)
}

type wallClock struct{}

func (wallClock) now() time.Time                         { return time.Now() }
func (wallClock) after(d time.Duration) <-chan time.Time { return time.After(d) }
func (wallClock) timeout(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, d)
}

type native struct{}

func (native) dial(ctx context.Context, address string) (net.Conn, error) {
	return (&net.Dialer{}).DialContext(ctx, "tcp4", address)
}

// Exactly one goroutine reaps a child. Exit status and captured counters are
// read only after done closes. Handle ownership stays with the supervisor.
type child struct {
	process
	id             identity
	done           chan struct{}
	gone           context.Context
	exit           uint32
	waited         bool
	stdout, stderr *stream
}

func (c *child) exited() bool {
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}
func (c *child) owns() bool {
	if c.exited() {
		return false
	}
	now, ok := c.identity()
	return ok && c.id == now && c.id.pid != 0 && c.id.created != 0 && c.id.image != ""
}

type input struct {
	path    string
	caps    corestore.Capabilities
	verify  func(context.Context) bool
	release func()
}

func immutableConfig(plan Plan, f *os.File) bool {
	info, err := f.Stat()
	if err != nil || info.Size() <= 0 || info.Size() > 32<<20 {
		return false
	}
	now, err := os.Lstat(plan.Config)
	if err != nil || !os.SameFile(info, now) || local.CheckPrivate(plan.Config, false) != nil ||
		local.CheckPrivate(filepath.Dir(plan.Config), true) != nil {
		return false
	}
	h := sha256.New()
	if _, err = io.Copy(h, io.NewSectionReader(f, 0, info.Size())); err != nil {
		return false
	}
	return [32]byte(h.Sum(nil)) == plan.ConfigDigest
}

func (s *Supervisor) open(ctx context.Context, plan Plan, candidate *corestore.Program) (input, Code) {
	var program corestore.Program
	if candidate != nil {
		program = *candidate
	} else {
		if s.store == nil {
			return input{}, Unsupported
		}
		var i corestore.Issue
		program, i = s.store.Active(ctx, plan.Kind, plan.Version)
		if i.Code == corestore.Unverified {
			return input{}, Unsupported
		}
		if i.Code != "" {
			return input{}, IntegrityFailed
		}
	}
	if program.Kind() != plan.Kind || program.Version() != plan.Version || !program.Capabilities().Verified {
		return input{}, Unsupported
	}
	lease, i := program.Pin(ctx)
	if i.Code != "" {
		return input{}, IntegrityFailed
	}
	in := input{path: lease.Path(), caps: program.Capabilities(), verify: lease.Recheck, release: lease.Close}
	if candidate != nil {
		return in, OK
	}
	if !filepath.IsAbs(plan.Config) || filepath.Clean(plan.Config) != plan.Config || filepath.Base(plan.Config) != "config.json" ||
		local.CheckPrivate(filepath.Dir(plan.Config), true) != nil || local.CheckPrivate(plan.Config, false) != nil {
		lease.Close()
		return input{}, InvalidPlan
	}
	f, err := local.OpenArchive(plan.Config)
	if err != nil {
		lease.Close()
		return input{}, IntegrityFailed
	}
	in.release = func() { f.Close(); lease.Close() }
	in.verify = func(ctx context.Context) bool { return lease.Recheck(ctx) && immutableConfig(plan, f) }
	if !immutableConfig(plan, f) {
		in.release()
		return input{}, IntegrityFailed
	}
	return in, OK
}
