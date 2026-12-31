package business

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/sidecar"
	throne "github.com/throneproj/Throne-api"
)

// Each fake is local to one test. Concurrent scripts synchronize through
// channels or testing/synctest before observing the fake's state.
type fake struct {
	m3Fake
	archiveFake
	view                                  sidecar.Snapshot
	allowed                               bool
	reset                                 bool
	groups                                []throne.Group
	profiles                              []throne.Profile
	status                                *throne.Status
	jobs                                  []throne.Job
	groupReads, profileReads, statusReads int
	selection                             throne.Selection
	groupsFn                              func() ([]throne.Group, error)
	statusFn                              func(context.Context) (*throne.Status, error)
	profileFn                             func(int) (*throne.Profile, error)
	add                                   func(throne.NewGroup) (*throne.GroupResult, error)
	update                                func(int) (*throne.GroupResult, error)
	updateAll                             func() (*throne.UpdateGroupsResult, error)
	importFn                              func(throne.ImportSource) (*throne.ImportResult, error)
	delGroup                              func(int) (*throne.Deletion, error)
	delProfiles                           func(throne.Selection) (*throne.Deletion, error)
	connect                               func(context.Context, int, ...throne.Option) (*throne.Status, error)
	disconnect                            func() (*throne.Status, error)
	start                                 func(throne.TestKind, throne.Selection) (*throne.Job, error)
	cancel                                func(int) (*throne.Job, error)
	job                                   func(int) (*throne.Job, error)
	live                                  func() (*throne.LiveStats, error)
	traffic                               func(throne.TrafficQuery) (*throne.TrafficStats, error)
	connections                           func() (*throne.Connections, error)
	events                                func(context.Context, throne.EventsQuery) (*throne.Events, error)
	logs                                  func(context.Context, throne.LogQuery) (*throne.Logs, error)
}

func (f *fake) Snapshot() sidecar.Snapshot { return f.view }
func (f *fake) CanOperate(g uint64) bool   { return f.allowed && f.view.Generation == g }
func (f *fake) Status(ctx context.Context) (*throne.Status, error) {
	f.statusReads++
	if f.statusFn != nil {
		return f.statusFn(ctx)
	}
	return f.status, nil
}
func (f *fake) Groups(context.Context) ([]throne.Group, error) {
	f.groupReads++
	if f.groupsFn != nil {
		return f.groupsFn()
	}
	return slices.Clone(f.groups), nil
}
func (f *fake) Profiles(_ context.Context, sel throne.Selection) ([]throne.Profile, error) {
	f.profileReads++
	f.selection = sel
	var out []throne.Profile
	for _, v := range f.profiles {
		if sel.Group != nil && *sel.Group != v.Group || sel.IDs != nil && !slices.Contains(sel.IDs, v.ID) {
			continue
		}
		out = append(out, v)
	}
	return out, nil
}
func (f *fake) Profile(_ context.Context, id int) (*throne.Profile, error) { return f.profileFn(id) }
func (f *fake) AddGroup(_ context.Context, v throne.NewGroup, _ ...throne.Option) (*throne.GroupResult, error) {
	return f.add(v)
}
func (f *fake) UpdateGroup(_ context.Context, id int, _ ...throne.Option) (*throne.GroupResult, error) {
	return f.update(id)
}
func (f *fake) UpdateGroups(context.Context, ...throne.Option) (*throne.UpdateGroupsResult, error) {
	return f.updateAll()
}
func (f *fake) Import(_ context.Context, v throne.ImportSource, _ ...throne.Option) (*throne.ImportResult, error) {
	return f.importFn(v)
}
func (f *fake) DeleteGroup(_ context.Context, id int, _ ...throne.Option) (*throne.Deletion, error) {
	return f.delGroup(id)
}
func (f *fake) DeleteProfiles(_ context.Context, v throne.Selection, _ ...throne.Option) (*throne.Deletion, error) {
	return f.delProfiles(v)
}
func (f *fake) Connect(ctx context.Context, id int, opts ...throne.Option) (*throne.Status, error) {
	return f.connect(ctx, id, opts...)
}
func (f *fake) Disconnect(context.Context, ...throne.Option) (*throne.Status, error) {
	return f.disconnect()
}
func (f *fake) StartTest(_ context.Context, k throne.TestKind, v throne.Selection) (*throne.Job, error) {
	return f.start(k, v)
}
func (f *fake) Jobs(context.Context) ([]throne.Job, error)               { return f.jobs, nil }
func (f *fake) Job(_ context.Context, id int) (*throne.Job, error)       { return f.job(id) }
func (f *fake) CancelJob(_ context.Context, id int) (*throne.Job, error) { return f.cancel(id) }
func (f *fake) LiveStats(context.Context) (*throne.LiveStats, error)     { return f.live() }
func (f *fake) Traffic(_ context.Context, q throne.TrafficQuery) (*throne.TrafficStats, error) {
	return f.traffic(q)
}
func (f *fake) Connections(context.Context) (*throne.Connections, error) { return f.connections() }
func (f *fake) Events(ctx context.Context, q throne.EventsQuery) (*throne.Events, error) {
	return f.events(ctx, q)
}
func (f *fake) Logs(ctx context.Context, q throne.LogQuery) (*throne.Logs, error) {
	return f.logs(ctx, q)
}

func idle() *throne.Status {
	return &throne.Status{Core: true, Version: sidecar.ThroneVersion, State: throne.StateIdle, KillSwitch: "off", Capabilities: throne.Capabilities{Headless: true}}
}
func running(id, group int) *throne.Status {
	v := idle()
	v.State = throne.StateRunning
	v.Profile = &throne.Profile{ID: id, Group: group, Running: true}
	return v
}
func setup(t *testing.T) (*Session, *fake) {
	t.Helper()
	f := &fake{allowed: true, status: idle(), groups: []throne.Group{{ID: 0, RouteID: -1, Name: "普通组"}},
		view: sidecar.Snapshot{Generation: 2, Phase: sidecar.Ready, CoreAlive: true, APIReachable: true, ProcessAlive: true, UpdatedAt: time.Now(),
			Capabilities: sidecar.Capabilities{Headless: true}, Preflight: sidecar.Check{Version: sidecar.ThroneVersion}}}
	life, cancel := context.WithCancel(context.Background())
	s := newSession(f, f.view.Generation, f, func() bool { return true }, life, func(changed bool) {
		if changed {
			f.reset = true
		}
		cancel()
	})
	s.pause = func(ctx context.Context, _ time.Duration) bool { return ctx.Err() == nil }
	t.Cleanup(s.Close)
	return s, f
}
func marker() string { return fmt.Sprintf("m%d", rand.Uint64()) }
func sourceURL(m string) string {
	v := url.URL{Scheme: "https", Host: m + ".invalid", Path: "/" + m}
	return v.String()
}
func private(t *testing.T, needle string, values ...any) {
	t.Helper()
	data, err := json.Marshal(values)
	if err != nil || bytes.Contains(data, []byte(needle)) {
		t.Fatal("unsafe or unserializable DTO")
	}
}
func check(t *testing.T, p Issue, want sidecar.Code) {
	t.Helper()
	if p.Code != want || want != "" && p.Hint == "" {
		t.Fatalf("unexpected issue, expected %s", want)
	}
}
func reject(code string, status int) error {
	return &throne.APIError{Code: code, Status: status, Message: marker()}
}
