package host

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/corestore"
	"github.com/13266750/juejuncn_vpn/internal/local"
	"github.com/13266750/juejuncn_vpn/internal/platform/sysproxy"
	"github.com/13266750/juejuncn_vpn/internal/sidecar"
)

// The test controls each blocking call with channels. No native adapter,
// process, network or user directory is involved.
type fakeCores struct {
	active                                  string
	items                                   []corestore.InstalledCore
	initCode, activeCode, listCode, setCode corestore.Code
	selected                                []string
	onSet                                   func()
	onList                                  func()
	available                               func(context.Context) ([]corestore.Release, corestore.Issue)
	install                                 func(context.Context, string, func(corestore.Progress)) (corestore.InstalledCore, corestore.Issue)
}

func (m *fakeCores) Active() (string, corestore.Issue) {
	if m.activeCode != "" {
		return "", corestore.Issue{Code: m.activeCode, Hint: "untrusted"}
	}
	return m.active, corestore.Issue{}
}

func (m *fakeCores) Installed() ([]corestore.InstalledCore, corestore.Issue) {
	if m.onList != nil {
		m.onList()
	}
	items := slices.Clone(m.items)
	for i := range items {
		items[i].Active = items[i].Version == m.active
	}
	return items, corestore.Issue{Code: m.listCode, Hint: "untrusted"}
}

func (m *fakeCores) Available(ctx context.Context) ([]corestore.Release, corestore.Issue) {
	return m.available(ctx)
}

func (m *fakeCores) Install(ctx context.Context, tag string, report func(corestore.Progress)) (corestore.InstalledCore, corestore.Issue) {
	return m.install(ctx, tag, report)
}

func (m *fakeCores) SetActive(v string) (string, corestore.Issue) {
	m.selected = append(m.selected, v)
	if m.onSet != nil {
		m.onSet()
	}
	if m.setCode != "" && m.setCode != corestore.CleanupFailed {
		return "", corestore.Issue{Code: m.setCode, Hint: "untrusted"}
	}
	m.active, m.activeCode = v, ""
	if m.listCode == corestore.InvalidActive {
		m.listCode = corestore.InvalidInstall
	}
	return v, corestore.Issue{Code: m.setCode}
}

type coreDesk struct {
	*Service
	dirs           local.Dirs
	store          *fakeCores
	proxy          *fakeProxy
	pick, standard string
	discovered     []string
	checked        func(string) sidecar.Discovery
	launches       []sidecar.Config
}

func coreFixture(t *testing.T) *coreDesk {
	t.Helper()
	base := t.TempDir()
	m := &fakeCores{}
	for _, v := range []string{"1.5.0", "1.4.1"} {
		m.items = append(m.items, corestore.InstalledCore{Tag: "v" + v, Version: v,
			Path:      filepath.Join(base, "private-core", v, "Throne.exe"),
			AssetName: "Throne-" + v + "-windows64.zip", Size: 500, Supported: true,
			VerifiedBaseline: v == "1.5.0", InstalledAt: time.Unix(42, 0)})
	}
	return &coreDesk{dirs: private(t), store: m, proxy: &fakeProxy{},
		pick: filepath.Join(base, "manual", "Throne.exe"), standard: filepath.Join(base, "standard", "Throne.exe")}
}

func (x *coreDesk) open(t *testing.T) string {
	t.Helper()
	s, err := openService(x.dirs, Desktop{Quit: func() {}, Pick: func() (string, error) { return x.pick, nil }},
		func(path, selected string) sidecar.Discovery {
			if selected != "" || x.proxy.recoveries == 0 {
				t.Error("wrong discovery inputs or recovery order")
			}
			x.discovered = append(x.discovered, path)
			if x.checked != nil {
				return x.checked(path)
			}
			if path == "" {
				path = x.standard
			}
			return candidate(path)
		}, func(c sidecar.Config) supervisor {
			x.launches = append(x.launches, c)
			return &fakeSupervisor{}
		}, func(string) adapters {
			a := fakeAdapters(x.proxy)
			if x.store != nil {
				a.cores = func() (coreManager, corestore.Issue) {
					assertLocked(t, x.dirs)
					if x.store.initCode != "" {
						return nil, corestore.Issue{Code: x.store.initCode, Hint: "untrusted"}
					}
					return x.store, corestore.Issue{}
				}
			}
			return a
		})
	if err != nil {
		t.Fatal("open failed")
	}
	t.Cleanup(func() { s.lock.Close() })
	x.Service = s
	return s.GetSnapshot().Generation
}

func TestCoreDiscoveryAndSwitchLifecycle(t *testing.T) {
	x := coreFixture(t)
	m := x.store
	first, second := m.items[0], m.items[1]
	m.active = first.Version
	g := x.open(t)
	v := x.GetSnapshot()
	if !slices.Equal(x.discovered, []string{first.Path}) || !v.CanStart || v.Phase != "stopped" ||
		v.Discovery != "found" || len(v.Candidates) != 1 || v.Candidates[0].Source != "已管理核心" || len(x.launches) != 0 {
		t.Fatal("startup ignored managed installation or auto-launched")
	}
	if p := x.Start(g); p.Code != "" || x.launches[0].Installation.Path != first.Path {
		t.Fatal("wrong first installation")
	}
	running := settled(t, x.Service)
	old := x.supervisor
	if p := x.CoreSetActive(running.Generation, 1, second.Version); p.Issue.Code != "conflict" || len(m.selected) != 0 {
		t.Fatal("changed a running installation")
	}
	if x.Stop(running.Generation).Code != "" {
		t.Fatal("stop failed")
	}
	g = x.GetSnapshot().Generation
	before := len(x.discovered)
	m.onSet = func() {
		if len(x.discovered) != before+1 || x.discovered[before] != second.Path {
			t.Error("store write before trust check")
		}
	}
	r := x.CoreSetActive(g, 2, second.Version)
	v = x.GetSnapshot()
	if r.Issue.Code != "" || r.Data == nil || r.Data.ActiveVersion != second.Version || r.Data.VerifiedBaseline || r.RequestID != 2 || r.Generation != g ||
		!slices.Equal(m.selected, []string{second.Version}) || v.Generation == g || v.Phase != "stopped" || v.Discovery != "found" ||
		!v.CanStart || v.Version != "" || x.supervisor != nil || x.installation.Candidates[0].Path != second.Path {
		t.Fatal("switch did not replace the stopped installation atomically")
	}
	if x.Start(g).Code != outdated.Code || x.Start(v.Generation).Code != "" || x.supervisor == old ||
		len(x.launches) != 2 || x.launches[1].Installation.Path != second.Path || x.launches[1].DataDir != x.dirs.Data {
		t.Fatal("reused old supervisor, epoch or data location")
	}
	settled(t, x.Service)
	if x.Exit().Code != "" {
		t.Fatal("exit failed")
	}
	x.open(t)
	if x.installation.Candidates[0].Path != second.Path || len(x.launches) != 2 {
		t.Fatal("restart did not honor saved selection")
	}
}

func TestCoreNoSelectionPreservesDiscoveryAndManualPick(t *testing.T) {
	x := coreFixture(t)
	g := x.open(t)
	if !slices.Equal(x.discovered, []string{""}) || x.installation.Candidates[0].Path != x.standard || x.SetInstallation(g).Code != "" {
		t.Fatal("no selection changed standard discovery or picker")
	}
	if x.Refresh(x.GetSnapshot().Generation).Code != "" || x.installation.Candidates[0].Path != x.pick || x.source != "manual" {
		t.Fatal("refresh forgot manual path")
	}
	x.store.active = x.store.items[0].Version
	if x.Rediscover(x.GetSnapshot().Generation).Code != "" || x.installation.Candidates[0].Path != x.store.items[0].Path {
		t.Fatal("rediscovery did not prioritize active")
	}
	if x.SetInstallation(x.GetSnapshot().Generation).Code != "" || x.source != "manual" || len(x.store.selected) != 0 ||
		x.Refresh(x.GetSnapshot().Generation).Code != "" || x.source != "managed" {
		t.Fatal("manual override persisted over managed choice")
	}
	x.store.active = ""
	if x.Refresh(x.GetSnapshot().Generation).Code != "" || x.installation.Candidates[0].Path != x.standard {
		t.Fatal("refresh kept a removed registration")
	}
}

func TestCoreBrokenSelectionNeverFallsBack(t *testing.T) {
	for _, tc := range []struct {
		name    string
		code    corestore.Code
		prepare func(*coreDesk)
	}{
		{"factory", corestore.UnsafePath, func(x *coreDesk) { x.store.initCode = corestore.UnsafePath }},
		{"state", corestore.InvalidState, func(x *coreDesk) {
			x.store.activeCode = corestore.InvalidState
			x.store.items = nil
			x.store.listCode = corestore.InvalidState
		}},
		{"active", corestore.InvalidActive, func(x *coreDesk) {
			x.store.activeCode = corestore.InvalidActive
			x.store.listCode = corestore.InvalidActive
			x.store.items = x.store.items[1:]
		}},
		{"missing", corestore.InvalidActive, func(x *coreDesk) { x.store.items = x.store.items[1:] }},
		{"empty path", corestore.InvalidActive, func(x *coreDesk) { x.store.items[0].Path = "" }},
		{"different path", corestore.InvalidActive, func(x *coreDesk) { x.checked = func(string) sidecar.Discovery { return candidate(x.standard) } }},
		{"rejected", corestore.InvalidActive, func(x *coreDesk) {
			x.checked = func(string) sidecar.Discovery {
				return sidecar.Discovery{State: sidecar.Rejected, Reason: sidecar.WrongBinary}
			}
		}},
		{"multiple", corestore.InvalidActive, func(x *coreDesk) {
			x.checked = func(string) sidecar.Discovery { return sidecar.Discovery{State: sidecar.Multiple} }
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			x := coreFixture(t)
			x.store.active = x.store.items[0].Version
			tc.prepare(x)
			g := x.open(t)
			v := x.GetSnapshot()
			if v.CanStart || v.Discovery != "rejected" || v.Phase != "error" || v.Problem.Code != string(tc.code) ||
				v.Problem.Hint == "" || v.Problem.Hint == "untrusted" || len(v.Diagnostics) != 1 || v.Diagnostics[0].Result != v.Problem ||
				x.Start(g) != v.Problem || x.Rediscover(g) != v.Problem || len(x.launches) != 0 || slices.Contains(x.discovered, "") {
				t.Fatal("broken active fell back or lost diagnostic")
			}
			g = x.GetSnapshot().Generation
			list := x.CoreList(g, 1)
			if list.Issue != v.Problem || list.Data == nil || !list.Data.Supported || list.Data.ActiveValid || list.Data.Issue != list.Issue {
				t.Fatal("list omitted broken selection")
			}
			if tc.code == corestore.InvalidActive {
				x.checked = nil
				if len(list.Data.Installed) == 0 || x.CoreSetActive(g, 2, "1.4.1").Issue.Code != "" || !x.GetSnapshot().CanStart ||
					x.GetSnapshot().Problem.Code != "" || x.store.active != "1.4.1" {
					t.Fatal("intact recovery choice unavailable")
				}
			} else if p := x.CoreSetActive(g, 2, "1.4.1"); p.Issue.Code != string(tc.code) || len(x.store.selected) != 0 {
				t.Fatal("invalid store was written")
			}
		})
	}
}

func TestCoreFactoryNotCalledBeforeLock(t *testing.T) {
	x := coreFixture(t)
	x.open(t)
	_, err := openService(x.dirs, Desktop{}, nil, nil, func(string) adapters {
		t.Fatal("adapter factory ran without lock")
		return adapters{}
	})
	if !errors.Is(err, local.ErrLocked) {
		t.Fatal("second opener did not fail")
	}
}

func TestCoreSwitchRecoveryGate(t *testing.T) {
	x := coreFixture(t)
	x.proxy.state = sysproxy.State{Pending: true}
	x.proxy.recoverIssue = restoreFailure()
	g := x.open(t)
	if x.CoreSetActive(g, 1, "1.5.0").Issue.Code != "conflict" || x.GetSnapshot().ProxyWarning == nil || x.proxy.restores != 0 {
		t.Fatal("switch bypassed or retried startup recovery")
	}
	if x.ProxyRestore(g, 2).Issue.Code != "" || x.CoreSetActive(g, 3, "1.5.0").Issue.Code != "" {
		t.Fatal("verified recovery did not unblock switch")
	}
}
