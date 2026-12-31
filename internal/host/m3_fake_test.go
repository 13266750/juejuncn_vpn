package host

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/13266750/juejuncn_vpn/internal/business"
	"github.com/13266750/juejuncn_vpn/internal/local"
	"github.com/13266750/juejuncn_vpn/internal/platform/sysproxy"
	"github.com/13266750/juejuncn_vpn/internal/sidecar"
)

type m3Session struct {
	*testSession
	onCall                                    func(string)
	evidence                                  business.ProxyEvidence
	evidenceProblem                           business.Issue
	routeProblem, settingsProblem, tunProblem business.Issue
	routes                                    []business.Route
	tun                                       business.TunStatus
	tunChanges                                []bool
	settings                                  []business.Setting
	submitted                                 map[string]any
	geoFlags                                  []bool
	disconnected                              int
}

func (b *m3Session) note(op string) {
	if b.onCall != nil {
		b.onCall(op)
	}
}

func (b *m3Session) ProxyEvidence(context.Context) (business.ProxyEvidence, business.Issue) {
	b.note("evidence")
	return b.evidence, b.evidenceProblem
}
func (b *m3Session) Routes(context.Context) ([]business.Route, business.Issue) {
	b.note("routes")
	return b.routes, b.routeProblem
}
func (b *m3Session) RouteDetail(_ context.Context, id int) (business.RouteDetail, business.Issue) {
	b.note("detail")
	return business.RouteDetail{Route: business.Route{ID: id, Kind: "rules"}, RuleCount: 4, DisabledRules: 1,
		CustomRules: 1, SimpleRules: 2, EndpointRules: 1, HasRaw: true, CustomDNS: true, PreventModifications: true,
		AutoUpdate: true, RemoteUpdatedAtSec: 25, DNS: &business.RouteDNS{HasRemote: true, Final: "direct", Routing: true}}, business.Issue{}
}
func (b *m3Session) SetRoute(_ context.Context, id int) (business.RouteChange, business.Issue) {
	b.note("setRoute")
	n := b.evidence.Node
	n.RouteID = id
	return business.RouteChange{Current: &business.RouteState{Routes: b.routes, Node: &n, Source: "group",
			GroupRouteID: &id, RouteKnown: true}, Readback: business.Issue{Code: "invalid_route", Detail: "untrusted", Hint: "untrusted"}},
		business.Issue{Code: business.Unconfirmed, Detail: "invalid_route", Retryable: true}
}
func (b *m3Session) Settings(context.Context) ([]business.Setting, business.Issue) {
	b.note("settings")
	return b.settings, b.settingsProblem
}
func (b *m3Session) SetSettings(_ context.Context, changes map[string]any) (business.SettingsChange, business.Issue) {
	b.note("setSettings")
	b.submitted = changes
	if len(changes) != 1 || changes[business.SettingTestTimeoutMS] != float64(0) {
		return business.SettingsChange{}, business.Issue{Code: "bad_request"}
	}
	n := b.evidence.Node
	n.RestartNeeded = true
	return business.SettingsChange{Changed: []string{business.SettingTestTimeoutMS}, Current: b.settings, RestartNeeded: true,
		Node: &n, Readback: business.Issue{Code: sidecar.Unreachable, Hint: "untrusted"}}, business.Issue{Code: sidecar.TimedOut, Retryable: true}
}
func (b *m3Session) GeoAssets(context.Context) ([]business.GeoAsset, business.Issue) {
	b.note("geo")
	return []business.GeoAsset{{Name: "geoip.dat", Present: true, SizeBytes: 17, UpdatedAtSec: 100}, {Name: "geosite.dat"}}, business.Issue{}
}
func (b *m3Session) UpdateGeoAssets(_ context.Context, onlyMissing bool) (business.GeoChange, business.Issue) {
	b.note("updateGeo")
	b.geoFlags = append(b.geoFlags, onlyMissing)
	if !onlyMissing {
		return business.GeoChange{Downloading: true, Current: []business.GeoAsset{}}, business.Issue{Code: business.Pending}
	}
	return business.GeoChange{Files: []business.GeoFileResult{{Name: "geoip.dat", State: "skipped"},
			{Name: "geosite.dat", State: "failed", Issue: business.Issue{Code: "fetch_failed", Detail: "untrusted", Hint: "untrusted"}}},
			Current: []business.GeoAsset{{Name: "geoip.dat", Present: true}}, Readback: business.Issue{Code: "untrusted", Hint: "untrusted"}},
		business.Issue{Code: business.Partial, Retryable: true}
}
func (b *m3Session) TunStatus(context.Context) (business.TunStatus, business.Issue) {
	b.note("tunStatus")
	return b.tun, b.tunProblem
}
func (b *m3Session) SetTun(_ context.Context, enabled bool) (business.TunChange, business.Issue) {
	b.note("setTun")
	b.tunChanges = append(b.tunChanges, enabled)
	after := b.tun
	if b.tunProblem.Code == "" {
		after.Node.TUN, after.Active = enabled, enabled
	}
	return business.TunChange{Current: &after, Readback: b.tunProblem}, b.tunProblem
}
func (b *m3Session) Disconnect(context.Context) (sidecar.Node, business.Issue) {
	b.note("disconnect")
	b.disconnected++
	return sidecar.Node{State: "idle"}, business.Issue{}
}

type m3Desktop struct {
	*Service
	g     string
	f     *fakeSupervisor
	b     *m3Session
	p     *fakeProxy
	d     local.Dirs
	quits atomic.Int32
	emit  func(business.Event)
}

func newM3(t *testing.T, p *fakeProxy) *m3Desktop {
	t.Helper()
	if p == nil {
		p = &fakeProxy{}
	}
	n := sidecar.Node{State: "running", Running: true, HasProfile: true, ProfileID: 8, GroupID: 0, KillSwitch: "off"}
	b := &m3Session{testSession: &testSession{}, evidence: business.ProxyEvidence{Node: n, Enabled: true, Host: "127.0.0.1", Port: 23456},
		tun:    business.TunStatus{Headless: true, Core: true, Capability: "available", Node: n},
		routes: []business.Route{{ID: 0, Kind: "rules", GroupIDs: []int{1}, SourceGroupID: -1}, {ID: 1, Kind: "remote", Active: true, SubscriptionManaged: true}},
		settings: []business.Setting{{Key: business.SettingTestTimeoutMS, Kind: "integer", Editable: true, Min: 0, Max: 60000, Valid: true, AllowZero: true, Number: new(int)},
			{Key: business.SettingSubRespectInterval, Kind: "boolean", Editable: true, Valid: true, Bool: new(bool)}}}
	x := &m3Desktop{d: private(t), b: b, f: &fakeSupervisor{}, p: p}
	emitted := make(chan func(business.Event), 1)
	b.events = func(ctx context.Context, emit func(business.Event)) business.Issue {
		e := full(1)
		e.Node = &n
		emit(e)
		emitted <- emit
		return cancelled(ctx)
	}
	s, err := openService(x.d, Desktop{Quit: func() { x.quits.Add(1) }, ManagementPort: 24567},
		func(string, string) sidecar.Discovery {
			if p.recoveries != 1 {
				t.Error("discovery before startup recovery")
			}
			return candidate(x.d.UI)
		}, func(c sidecar.Config) supervisor {
			if c.Port != 24567 {
				t.Error("management port mismatch")
			}
			return x.f
		}, func(path string) adapters {
			assertLocked(t, x.d)
			if path != x.d.State {
				t.Error("wrong recovery root")
			}
			return fakeAdapters(p)
		})
	if err != nil {
		t.Fatal("open")
	}
	x.Service = s
	t.Cleanup(func() {
		p.restoreIssue = sysproxy.Issue{}
		if r := s.Exit(); r.Code != "" {
			t.Error("cleanup", r.Code)
		}
		s.lock.Close()
	})
	s.openBusiness = func(_ supervisor, n uint64, allow func() bool) (businessSession, business.Issue) {
		if n != 1 {
			return &testSession{number: n, allow: allow}, business.Issue{}
		}
		b.number, b.allow = n, allow
		return b, business.Issue{}
	}
	if s.Start(s.GetSnapshot().Generation).Code != "" {
		t.Fatal("start")
	}
	x.g = settled(t, s).Generation
	x.emit = recv(t, emitted)
	awaitFull(t, s, x.g)
	return x
}

func (x *m3Desktop) take(t *testing.T) {
	t.Helper()
	pre := x.ProxyPreview(t.Context(), x.g, 1)
	if pre.Issue.Code != "" || pre.Data == nil || !pre.Data.Reversible {
		t.Fatal("preview", pre.Issue.Code)
	}
	r := x.ProxyTakeover(t.Context(), x.g, 2)
	if r.Issue.Code != "" || r.Data == nil || !r.Data.Active {
		t.Fatal("takeover", r.Issue.Code)
	}
}
