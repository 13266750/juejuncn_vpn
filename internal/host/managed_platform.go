package host

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/13266750/juejuncn_vpn/internal/corestore"
	"github.com/13266750/juejuncn_vpn/internal/engine"
	"github.com/13266750/juejuncn_vpn/internal/local"
	"github.com/13266750/juejuncn_vpn/internal/platform/autostart"
	"github.com/13266750/juejuncn_vpn/internal/platform/sysproxy"
	"github.com/13266750/juejuncn_vpn/internal/platform/tun"
)

type loginManager interface {
	Status() (autostart.State, autostart.Issue)
	Enable() (autostart.State, autostart.Issue)
	Disable() (autostart.State, autostart.Issue)
}

type AutostartState struct {
	Present bool `json:"present"`
	Enabled bool `json:"enabled"`
}

func loginView(v autostart.State, p autostart.Issue) (AutostartState, Issue) {
	state := AutostartState(v)
	if p.Code == "" {
		return state, Issue{}
	}
	switch p.Code {
	case autostart.InvalidExecutable, autostart.ReadFailed, autostart.RegisterFailed, autostart.UnregisterFailed,
		autostart.ExternalChange, autostart.ReadbackFailed, autostart.UnsupportedPlatform:
	default:
		p.Code = autostart.ReadFailed
	}
	return state, Issue{Code: string(p.Code), Hint: p.LocalHint(), OpenSettings: p.Code == autostart.ExternalChange}
}

type nativeProxy struct{ *sysproxy.Manager }

// Keep the opaque plan and its platform snapshot entirely inside Go.
type checkedTakeover func(func() bool) (sysproxy.State, sysproxy.Issue)

type managedProxyAdapter interface {
	Services() ([]string, sysproxy.Issue)
	Inspect([]string) (sysproxy.State, sysproxy.Issue)
	previewChecked(sysproxy.Target) (sysproxy.State, checkedTakeover, sysproxy.Issue)
	RecoverOnStartup() (sysproxy.State, sysproxy.Issue)
	Restore() (sysproxy.State, sysproxy.Issue)
}

type managedPlatform struct {
	proxy managedProxyAdapter
	login loginManager
	tun   tun.Adapter
}

func nativeManagedPlatform(dirs local.Dirs, registry *corestore.Registry) managedPlatform {
	native := tun.Native{ManagedRoot: filepath.Join(filepath.Dir(dirs.Data), "managed", "v1"), StateRoot: dirs.State}
	native.CheckCore = func(ctx context.Context, check func(string) bool) bool {
		if registry == nil {
			return false
		}
		s, i := registry.Installed(ctx, corestore.SingBox)
		if i.Code != "" || s.Selected == "" {
			return false
		}
		program, i := registry.Active(ctx, corestore.SingBox, s.Selected)
		if i.Code != "" || !program.Capabilities().TUN {
			return false
		}
		lease, i := program.Pin(ctx)
		if i.Code != "" {
			return false
		}
		defer lease.Close()
		return lease.CheckFiles(check)
	}
	return managedPlatform{proxy: nativeProxy{sysproxy.New(dirs.State)}, login: autostart.New(), tun: &native}
}

func (m nativeProxy) previewChecked(t sysproxy.Target) (sysproxy.State, checkedTakeover, sysproxy.Issue) {
	plan, issue := m.Preview(t)
	return plan.State(), func(check func() bool) (sysproxy.State, sysproxy.Issue) {
		return m.TakeoverChecked(plan, check)
	}, issue
}

func (m *ManagedCoordinator) platformHooks(h engine.Hooks) engine.Hooks {
	h.BeforeTunResume = func(ctx context.Context, generation string) bool {
		m.platformMu.Lock()
		defer m.platformMu.Unlock()
		native, ok := m.platform.tun.(interface {
			Capture(context.Context, tun.Target, tun.Baseline, string) bool
		})
		r, fi, p := m.readTun()
		if !ok || p.Code != "" || fi == nil || r.Owned != (tun.Objects{}) || generation == "" {
			return false
		}
		m.mu.Lock()
		run := m.live
		m.mu.Unlock()
		if run == nil || !run.tun || run.config == nil {
			return false
		}
		r.Runtime, r.Identity = filepath.Base(run.config.dir), tunConfigIdentity(run.config)
		return r.Identity != "" && m.saveTun(r).Code == "" && native.Capture(ctx, r.target(), r.Baseline, generation)
	}
	before, lost := h.BeforeStop, h.EntryLost
	h.BeforeStop = func(ctx context.Context, gen string) error {
		if p := m.entryLost(gen); p.Code != "" {
			return errors.New(p.Code)
		}
		if before != nil {
			return before(ctx, gen)
		}
		return nil
	}
	h.EntryLost = func(gen string) {
		m.entryLost(gen)
		if lost != nil {
			lost(gen)
		}
	}
	if h.AfterStop == nil {
		h.AfterStop = func(context.Context, string) error { return nil }
	}
	return h
}

// Publish a platform view only while the requesting cursor still owns
// the writer slot. A canceled read returns no stale indicators.
func finishPlatform[T any](m *ManagedCoordinator, j *managedJob, out *T, issue *Issue) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if j.cursor != m.cursor || !j.sealed && j.ctx.Err() != nil {
		var zero T
		*out = zero
		*issue = managedIssue("stale_generation")
		if !j.sealed && j.ctx.Err() != nil {
			*issue = managedIssue("canceled")
		}
	}
	m.finishLocked(j, issue)
}

// The manager verifies the registration against os.Executable. The host
// accepts only a boolean intent.
func (m *ManagedCoordinator) AutostartStatus(ctx context.Context, cursor ManagedCursor) (AutostartState, Issue) {
	return m.autostart(ctx, cursor, nil)
}

func (m *ManagedCoordinator) SetAutostart(ctx context.Context, cursor ManagedCursor, enable bool) (AutostartState, Issue) {
	return m.autostart(ctx, cursor, &enable)
}

func (m *ManagedCoordinator) autostart(ctx context.Context, cursor ManagedCursor, enable *bool) (out AutostartState, issue Issue) {
	name := "autostart_status"
	if enable != nil {
		name = "autostart_set"
	}
	j, p := m.begin(ctx, cursor, name)
	if p.Code != "" {
		return out, p
	}
	defer finishPlatform(m, j, &out, &issue)
	m.platformMu.Lock()
	defer m.platformMu.Unlock()
	login := m.platform.login
	if login == nil {
		return loginView(autostart.State{}, autostart.Issue{Code: autostart.UnsupportedPlatform})
	}
	v, i := login.Status()
	m.mu.Lock()
	p = m.matchLocked(j)
	if p.Code == "" && enable != nil {
		p = m.recoveryLocked()
	}
	if p.Code == "" && enable != nil && i.Code == "" && v.Present == v.Enabled && v.Enabled != *enable {
		j.sealed = true
	}
	m.mu.Unlock()
	if p.Code != "" {
		return out, p
	}
	if i.Code == "" && v.Present != v.Enabled {
		i.Code = autostart.ExternalChange
	}
	if !j.sealed {
		return loginView(v, i)
	}
	// Even a failed removal can leave the entry enabled. Report the actual
	// readback, not an optimistic write receipt or an assumed empty state.
	var write autostart.Issue
	if *enable {
		_, write = login.Enable()
	} else {
		_, write = login.Disable()
	}
	v, i = login.Status()
	if i.Code == "" {
		i = write
		if i.Code == "" && (v.Enabled != *enable || v.Present != *enable) {
			i.Code = autostart.ReadbackFailed
		}
	}
	return loginView(v, i)
}
