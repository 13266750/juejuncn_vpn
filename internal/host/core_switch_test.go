package host

import (
	"testing"

	"github.com/13266750/juejuncn_vpn/internal/corestore"
	"github.com/13266750/juejuncn_vpn/internal/sidecar"
)

func TestCoreSwitchBusyAndConflict(t *testing.T) {
	x := coreFixture(t)
	x.store.active = "1.5.0"
	x.open(t)
	for _, tc := range []struct {
		name   string
		change func(*Service)
	}{
		{"starting", func(s *Service) { s.supervisor = &fakeSupervisor{v: sidecar.Snapshot{Phase: sidecar.Starting}} }},
		{"stopping", func(s *Service) { s.supervisor = &fakeSupervisor{v: sidecar.Snapshot{Phase: sidecar.Stopping}} }},
		{"failure with live process", func(s *Service) {
			s.supervisor = &fakeSupervisor{v: sidecar.Snapshot{Phase: sidecar.Failed, ProcessAlive: true}}
		}},
		{"start reserved", func(s *Service) { s.job = &job{name: "start"} }},
		{"shutdown", func(s *Service) { s.closing = "stop" }},
		{"queued write", func(s *Service) { s.ops.count = 1 }},
		{"exclusive", func(s *Service) { s.ops.exclusive = true }},
		{"backup", func(s *Service) { s.ops.archive = true }},
		{"applying", func(s *Service) { s.ops.applying = true }},
		{"lease retirement", func(s *Service) { s.releasing = true }},
		{"waiting on old call", func(s *Service) { s.draining = make(chan struct{}) }},
		{"proxy warning", func(s *Service) { s.proxy.warning = Issue{Code: "restore_failed"} }},
		{"proxy active", func(s *Service) { s.proxy.state.Active = true }},
		{"proxy pending", func(s *Service) { s.proxy.state.Pending = true }},
		{"proxy record", func(s *Service) { s.proxy.expectRecord = true }},
		{"recovery", func(s *Service) { s.recovery = &restoreRecovery{view: RestoreRecovery{WriteBlocked: true}} }},
		{"verify", func(s *Service) {
			s.recovery = &restoreRecovery{view: RestoreRecovery{State: "verify", NeedsVerification: true}}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := x.Service
			tc.change(s)
			g := s.generation(s.current())
			r := s.CoreSetActive(g, 1, "1.4.1")
			if (r.Issue.Code != "busy" && r.Issue.Code != "conflict") || r.Issue.Hint == "" || r.Data != nil ||
				len(x.store.selected) != 0 || len(x.discovered) != 1 || x.store.active != "1.5.0" || s.generation(s.current()) != g {
				t.Fatal("unsafe switch admitted")
			}
			s.supervisor, s.job, s.draining, s.recovery = nil, nil, nil, nil
			s.closing, s.releasing, s.ops, s.proxy = "", false, operationGate{}, proxyRuntime{}
		})
	}
}

func TestCoreSwitchFailureRetainsCandidate(t *testing.T) {
	x := coreFixture(t)
	m := x.store
	m.active = "1.5.0"
	g := x.open(t)
	assertRejected := func(version, code string) {
		t.Helper()
		r := x.CoreSetActive(g, 5, version)
		v := x.GetSnapshot()
		if r.Issue.Code != code || r.Issue.Hint == "" || r.Data != nil || v.Generation != g || !v.CanStart ||
			m.active != "1.5.0" || x.installation.Candidates[0].Path != m.items[0].Path || v.Pending != "" {
			t.Fatal("switch error changed current selection or left gate closed")
		}
	}
	for _, invalid := range []string{"", "../1.5.0", "v1.4.1", "1.4.1-rc", "1.04.1"} {
		assertRejected(invalid, "invalid_tag")
	}
	assertRejected("1.6.0", "not_installed")
	m.listCode = corestore.InvalidInstall
	assertRejected("1.6.0", "install_invalid")
	m.listCode = ""
	x.checked = func(string) sidecar.Discovery { return candidate(x.standard) }
	assertRejected("1.4.1", "install_invalid")
	x.checked = func(string) sidecar.Discovery {
		return sidecar.Discovery{State: sidecar.Rejected, Reason: sidecar.UnsafeInstall}
	}
	assertRejected("1.4.1", "install_invalid")
	if len(m.selected) != 0 {
		t.Fatal("wrote before preflight")
	}
	x.checked = nil
	m.setCode = corestore.AccessDenied
	assertRejected("1.4.1", "access_denied")
	m.setCode = corestore.CleanupFailed
	r := x.CoreSetActive(g, 6, "1.4.1")
	if len(m.selected) != 2 || r.Issue.Code != "cleanup_failed" || r.Data == nil || r.Data.ActiveVersion != "1.4.1" ||
		x.installation.Candidates[0].Path != m.items[1].Path || x.GetSnapshot().Generation == g {
		t.Fatal("committed selection lost on cleanup warning")
	}
}

func TestCoreSwitchReservesLifecycleWithoutBlockingReads(t *testing.T) {
	x := coreFixture(t)
	g := x.open(t)
	entered, resume := make(chan struct{}), make(chan struct{})
	x.store.onSet = func() { close(entered); <-resume }
	result := make(chan Result[CoreSelection], 1)
	go func() { result <- x.CoreSetActive(g, 1, "1.5.0") }()
	recv(t, entered)
	checked := make(chan bool, 1)
	go func() {
		v := x.GetSnapshot()
		list := x.CoreList(g, 6)
		checked <- v.Pending == switchCore && !v.CanStart && !v.CanChoose &&
			list.Issue.Code == "busy" && list.Data == nil &&
			x.Start(g).Code == "busy" && x.Rediscover(g).Code == "busy" && x.Exit().Code == "busy" &&
			x.CoreSetActive(g, 2, "1.4.1").Issue.Code == "conflict" && x.CoreDownload(g, 3, "1.4.1").Issue.Code == "busy" &&
			x.ProxyRestore(g, 4).Issue.Code == "busy" && x.CoreProgress(g, 5).Data.Phase == "idle"
	}()
	ok := recv(t, checked)
	close(resume)
	if r := recv(t, result); !ok || r.Issue.Code != "" || !r.Data.VerifiedBaseline || x.GetSnapshot().Pending != "" {
		t.Fatal("switch held host lock or allowed conflicting operation")
	}
}

func TestCoreListDiscardedAfterSwitch(t *testing.T) {
	x := coreFixture(t)
	g := x.open(t)
	entered, resume := make(chan struct{}), make(chan struct{})
	x.store.onList = func() { close(entered); <-resume }
	result := make(chan Result[CoreSnapshot], 1)
	go func() { result <- x.CoreList(g, 1) }()
	recv(t, entered)
	x.store.onList = nil
	if x.CoreSetActive(g, 2, "1.5.0").Issue.Code != "" {
		t.Fatal("slow list blocked switch")
	}
	close(resume)
	if r := recv(t, result); r.Issue != outdated || r.Data != nil {
		t.Fatal("late old inventory published")
	}
}
