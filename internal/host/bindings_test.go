package host

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/13266750/juejuncn_vpn/internal/business"
	"github.com/13266750/juejuncn_vpn/internal/sidecar"
)

type operationsSession struct {
	*testSession
	t                                            *testing.T
	added, updated, imported, deleted, cancelled int
	targets                                      []int
}

func operations(t *testing.T) (*Service, string, *operationsSession) {
	t.Helper()
	b := &operationsSession{testSession: &testSession{}, t: t, targets: []int{8}}
	s, g, _ := businessFixture(t, &fakeSupervisor{}, func(n uint64, allow func() bool) businessSession {
		b.number, b.allow = n, allow
		return b
	})
	awaitFull(t, s, g)
	return s, g, b
}

func (o *operationsSession) AddGroup(ctx context.Context, in business.NewGroup) (business.Change, business.Issue) {
	if !o.allow() || in.Name != "新组" || in.URL == "" || in.AutoUpdate == nil || *in.AutoUpdate || in.Update != nil || in.RouteID == nil || *in.RouteID != -1 || !in.ImportRoute {
		o.t.Error("lost add options")
	}
	if encoded, err := json.Marshal(in); err != nil || string(encoded) != "{}" {
		o.t.Error("business input is serializable")
	}
	if _, ok := ctx.Deadline(); !ok {
		o.t.Error("unbounded mutation")
	}
	o.added++
	group := business.Group{ID: 7, Name: "新组", Subscription: true}
	return business.Change{Created: true, Group: &group,
			Updates: []business.Update{{GroupID: 7, State: "failed", Issue: business.Issue{Code: business.UpdateFailed, Hint: "未能更新。"}}},
			Current: &business.Catalog{Groups: []business.Group{group}, Profiles: nil}, Readback: business.Issue{Code: sidecar.TimedOut, Hint: "untrusted detail"}},
		business.Issue{Code: business.FirstUpdateFailed, Hint: "分组已创建，首次更新失败。", Retryable: true}
}
func (o *operationsSession) UpdateGroup(_ context.Context, id int) (business.Change, business.Issue) {
	if !o.allow() || id != 7 {
		o.t.Error("wrong retry id")
	}
	o.updated++
	return business.Change{Updates: []business.Update{{GroupID: 7, State: "updated", Added: 9, Removed: 2, Updated: 3, Kept: 1}},
		Current: &business.Catalog{Profiles: []business.Profile{}, Node: &sidecar.Node{State: "idle", RestartNeeded: true}}}, business.Issue{}
}
func (o *operationsSession) UpdateGroups(context.Context) (business.Change, business.Issue) {
	return business.Change{Updates: []business.Update{{GroupID: 7, State: "unchanged", Kept: 3}, {GroupID: 8, State: "queued", Issue: business.Issue{Code: business.Pending}},
		{GroupID: 9, State: "failed", Issue: business.Issue{Code: "fetch_failed", Status: 503, Hint: "untrusted detail"}}}}, business.Issue{Code: business.Partial}
}
func (o *operationsSession) Import(_ context.Context, in business.ImportSource) (business.Change, business.Issue) {
	if !o.allow() || in.GroupID != 0 || (in.Text == "") == (in.URL == "") {
		o.t.Error("wrong import arguments")
	}
	if encoded, err := json.Marshal(in); err != nil || string(encoded) != "{}" {
		o.t.Error("import source is serializable")
	}
	o.imported++
	return business.Change{Import: &business.ImportReport{GroupID: 0, Queued: in.URL != "", Imported: 4, Warned: 2, Failed: 1}}, business.Issue{Code: business.Partial}
}

func input[I any](t *testing.T, call func(context.Context, string, uint64, I) Result[Change], g string, id uint64, raw string) Result[Change] {
	t.Helper()
	var in I
	if json.Unmarshal([]byte(raw), &in) != nil {
		t.Fatal("argument shape")
	}
	return call(t.Context(), g, id, in)
}

func assertSafe(t *testing.T, result any) {
	t.Helper()
	data, err := json.Marshal(result)
	if err != nil {
		t.Fatal("response encoding")
	}
	lower := strings.ToLower(string(data))
	for _, needle := range []string{"discarded_input", "untrusted", "url", "address", "instance", "cursor", "rawerror", "authorization", "password", "credential", "filepath", "secret", "://"} {
		if strings.Contains(lower, needle) {
			t.Fatal("forbidden output field or value")
		}
	}
}

func TestInputBoundaryFailureEvidenceAndRetry(t *testing.T) {
	s, g, o := operations(t)
	// Non-address sentinels are consumed only by this offline substitute.
	r := input(t, s.AddGroup, g, 1, `{"name":"新组","url":"discarded_input","autoUpdate":false,"routeId":-1,"importRoute":true}`)
	if r.Issue.Code != "first_update_failed" || r.Issue.Retryable || !r.Data.Created || r.Data.Group.ID != 7 ||
		r.Data.Readback.Code != "timeout" || r.Data.Updates[0].Issue.Code != "update_failed" || r.Data.Current.Profiles != nil {
		t.Fatal("lost independent failure evidence")
	}
	assertSafe(t, r)
	r.Data.Current.Groups[0].ID = 10
	if v := awaitFull(t, s, g); v.Groups[0].ID != 7 || len(v.Profiles) != 1 {
		t.Fatal("unreliable read replaced catalog")
	}
	retry := s.UpdateGroup(t.Context(), g, 2, r.Data.Group.ID)
	u := retry.Data.Updates[0]
	if retry.Issue.Code != "" || u.Added != 9 || u.Updated != 3 || u.Removed != 2 || u.Kept != 1 || o.added != 1 || o.updated != 1 {
		t.Fatal("retry recreated a group or lost counts")
	}
	if v := awaitFull(t, s, g); v.Profiles == nil || len(v.Profiles) != 0 || !v.Node.RestartNeeded {
		t.Fatal("authoritative empty readback missing")
	}
	raw, _ := json.Marshal(retry)
	if !strings.Contains(string(raw), `"profiles":[]`) || !strings.Contains(string(raw), `"groups":null`) {
		t.Fatal("null and empty conflated")
	}
	batch := s.UpdateGroups(t.Context(), g, 3)
	if batch.Issue.Code != "partial" || len(batch.Data.Updates) != 3 || batch.Data.Updates[1].Issue.Code != "pending" ||
		batch.Data.Updates[2].Issue.Status != 503 || batch.Data.Updates[0].Kept != 3 {
		t.Fatal("lost per-group results")
	}
	assertSafe(t, batch)
	for _, bad := range []string{`{"text":"discarded_input"}`, `{"groupId":0}`, `{"groupId":0,"text":"discarded_input","url":"discarded_input"}`} {
		if r := input(t, s.ImportProfiles, g, 4, bad); r.Issue.Code != "bad_request" {
			t.Fatal("invalid import accepted")
		}
	}
	for i, source := range []string{`{"groupId":0,"text":"discarded_input"}`, `{"groupId":0,"url":"discarded_input"}`} {
		result := input(t, s.ImportProfiles, g, 5, source)
		report := result.Data.Import
		if result.Issue.Code != "partial" || report.Imported != 4 || report.Failed != 1 || report.Warned != 2 || report.Queued != (i == 1) {
			t.Fatal("import counts")
		}
		assertSafe(t, result)
	}
	if o.imported != 2 {
		t.Fatal("unexpected import retry")
	}
	assertSafe(t, s.GetBusinessSnapshot(g, 6))
	assertSafe(t, s.GetLogs(g, 7))
	if p := businessIssue(business.Issue{Code: "untrusted", Detail: "untrusted", Hint: "untrusted", Status: 999}); p.Code != "api_error" || p.Detail != "" || p.Status != 0 {
		t.Fatal("arbitrary code")
	}
	p := businessIssue(business.Issue{Code: "not_found", Detail: "object_missing", Hint: "最新列表已没有此项。", Status: 404})
	if p.Hint != "最新列表已没有此项。" || p.Detail != "object_missing" || p.Status != 404 {
		t.Fatal("safe problem lost")
	}
	assertSafe(t, businessIssue(business.Issue{Code: "not_found", Detail: "untrusted", Hint: "untrusted", Status: 999}))
}

func (o *operationsSession) remove(whole bool, id int, a *business.Impact) (business.Change, business.Issue) {
	want := &business.Impact{Generation: o.number, DeleteGroup: whole, GroupID: id, ProfileIDs: slices.Clone(o.targets), RouteID: 3, ImportRoute: true, RunningID: 8, StopsRunning: true, MayAffectRoutes: true}
	change := business.Change{Impact: want}
	// Recompute on every call, as the real Session does.
	if a == nil || a.Generation != o.number || a.GroupID != id || a.DeleteGroup != whole || a.RunningID != 8 ||
		!a.StopsRunning || !a.ImportRoute || a.RouteID != 3 || !a.MayAffectRoutes || !slices.Equal(a.ProfileIDs, o.targets) {
		return change, business.Issue{Code: business.Confirm}
	}
	o.deleted++
	change.RemovedIDs = []int{8}
	change.Current = &business.Catalog{Profiles: []business.Profile{{ID: 9}}}
	return change, business.Issue{Code: business.Partial, Detail: "internal"}
}
func (o *operationsSession) DeleteGroup(_ context.Context, id int, a *business.Impact) (business.Change, business.Issue) {
	return o.remove(true, id, a)
}
func (o *operationsSession) DeleteProfiles(_ context.Context, f business.Filter, a *business.Impact) (business.Change, business.Issue) {
	if f.GroupID == nil || *f.GroupID != 0 {
		o.t.Error("lost group filter")
	}
	return o.remove(false, *f.GroupID, a)
}

func TestDeleteRequiresOriginalCurrentImpact(t *testing.T) {
	for _, whole := range []bool{false, true} {
		s, g, o := operations(t)
		id := 0
		remove := func(a *Impact) Result[Change] {
			if whole {
				return s.DeleteGroup(t.Context(), g, 1, id, a)
			}
			return s.DeleteProfiles(t.Context(), g, 1, Filter{GroupID: &id}, a)
		}
		ask := remove(nil)
		a := ask.Data.Impact
		if ask.Issue.Code != "confirmation_required" || a.Generation != g || !a.StopsRunning || a.DeleteGroup != whole || !a.MayAffectRoutes || o.deleted != 0 {
			t.Fatal("no preview")
		}
		a.Generation = "0.1"
		check := remove(a)
		if check.Issue.Code != "confirmation_required" || o.deleted != 0 {
			t.Fatal("accepted previous installation")
		}
		o.targets = []int{8, 9}
		check = remove(check.Data.Impact)
		if check.Issue.Code != "confirmation_required" || len(check.Data.Impact.ProfileIDs) != 2 || o.deleted != 0 {
			t.Fatal("scope change not detected")
		}
		check.Data.Impact.ProfileIDs[0] = 7
		check = remove(check.Data.Impact)
		if check.Issue.Code != "confirmation_required" || o.deleted != 0 {
			t.Fatal("accepted modified evidence")
		}
		result := remove(check.Data.Impact)
		if result.Issue.Code != "partial" || result.Issue.Detail != "internal" || result.Data.RemovedIDs[0] != 8 || o.deleted != 1 ||
			awaitFull(t, s, g).Profiles[0].ID != 9 {
			t.Fatal("partial delete readback")
		}
		if remove(check.Data.Impact).Issue.Code != "confirmation_required" || o.deleted != 1 {
			t.Fatal("confirmation replay")
		}
	}
}

func (o *operationsSession) Groups(context.Context) ([]business.Group, business.Issue) {
	return []business.Group{{ID: 0, RouteID: -1}}, business.Issue{}
}
func (o *operationsSession) Profile(_ context.Context, id int) (business.Profile, business.Issue) {
	return business.Profile{ID: id, LatencyMS: -2, LatencyState: "request_failed", UploadBitsPerSec: 18}, business.Issue{}
}
func (o *operationsSession) Jobs(context.Context) ([]business.Job, business.Issue) {
	return []business.Job{{ID: 3, State: "running"}}, business.Issue{}
}
func (o *operationsSession) Traffic(context.Context) (business.Traffic, business.Issue) {
	return business.Traffic{FromSec: 2, ToSec: 8, Items: []business.Usage{{ProfileID: -101, UpBytes: 18}}}, business.Issue{}
}
func (o *operationsSession) Disconnect(context.Context) (sidecar.Node, business.Issue) {
	return sidecar.Node{State: "idle"}, business.Issue{}
}
func (o *operationsSession) StartTest(_ context.Context, f business.Filter) (business.Job, business.Issue) {
	if !slices.Equal(f.IDs, []int{8}) {
		o.t.Error("wrong target")
	}
	return business.Job{ID: 0, State: "running", ProfileIDs: f.IDs}, business.Issue{Code: sidecar.Busy}
}
func (o *operationsSession) CancelJob(_ context.Context, id int) (business.Job, business.Issue) {
	o.cancelled++
	return business.Job{ID: id, State: "running"}, business.Issue{Code: business.Pending}
}

func TestReadBindingsAndConnectionEvidence(t *testing.T) {
	s, g, o := operations(t)
	ctx := t.Context()
	o.readJob = func(_ context.Context, id int) (business.Job, business.Issue) {
		return business.Job{ID: id, State: "done", Results: []business.Profile{{ID: 8}}}, business.Issue{}
	}
	o.live = func(context.Context) (business.LiveStats, business.Issue) {
		return business.LiveStats{Direct: business.Rates{UpBytesPerSec: 7}}, business.Issue{}
	}
	o.connections = func(context.Context) (business.Connections, business.Issue) {
		return business.Connections{UpdatedAtMS: 7001, Items: []business.Connection{{Protocol: "tls", CreatedAtMS: 6001}}}, business.Issue{}
	}
	o.connect = func(_ context.Context, id int, restart bool) (sidecar.Node, business.Issue) {
		if !restart || !o.allow() {
			t.Error("restart")
		}
		return sidecar.Node{State: "connecting", ProfileID: id, HasProfile: true}, business.Issue{Code: business.Pending}
	}
	if (*s.Groups(ctx, g, 1).Data)[0].RouteID != -1 || s.Profile(ctx, g, 2, 0).Data.LatencyMS != -2 || (*s.Jobs(ctx, g, 3).Data)[0].ID != 3 ||
		s.Job(ctx, g, 4, 3).Data.Results[0].ID != 8 || s.LiveStats(ctx, g, 5).Data.Direct.UpBytesPerSec != 7 ||
		s.Traffic(ctx, g, 6).Data.Items[0].ProfileID != -101 || s.Connections(ctx, g, 7).Data.Items[0].CreatedAtMS != 6001 {
		t.Fatal("read DTO mismatch")
	}
	r := s.Connect(ctx, g, 8, 0, true)
	if r.Issue.Code != "pending" || r.Data.Running || !r.Data.HasProfile || awaitFull(t, s, g).Node.State != "connecting" {
		t.Fatal("inferred completion")
	}
	if s.Disconnect(ctx, g, 9).Data.State != "idle" || awaitFull(t, s, g).Node.State != "idle" {
		t.Fatal("disconnect readback")
	}
	if s.Traffic(ctx, "old", 10).Issue.Code != "stale_generation" || s.ClearLogs("old", 11).Data != nil ||
		s.SetLogsVisible("old", 12, true).Data != nil || s.SetSamplingVisible("old", 13, true).Data != nil {
		t.Fatal("stale request admitted")
	}
}

func TestJobBusyLocalCancellationAndRemoteCancel(t *testing.T) {
	s, g, o := operations(t)
	started := s.StartTest(t.Context(), g, 1, Filter{IDs: []int{8}})
	if started.Issue.Code != "busy" || started.Data.ID != 0 || started.Data.State != "running" || awaitFull(t, s, g).Jobs[0].ID != 0 {
		t.Fatal("lost active task")
	}
	begin := make(chan struct{})
	o.wait = func(ctx context.Context, id int) (business.Job, business.Issue) {
		close(begin)
		return business.Job{ID: id, State: "running"}, cancelled(ctx)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ch := make(chan Result[Job], 1)
	go func() { ch <- s.WaitJob(ctx, g, 2, 0) }()
	recv(t, begin)
	cancel()
	r := recv(t, ch)
	if r.Issue.Code != "canceled" || o.cancelled != 0 || r.Data.State != "running" {
		t.Fatal("local cancel reached server")
	}
	r = s.CancelJob(t.Context(), g, 3, 0)
	if o.cancelled != 1 || r.Issue.Code != "pending" || r.Data.State != "running" {
		t.Fatal("remote cancellation counted as finished")
	}
	o.wait = func(context.Context, int) (business.Job, business.Issue) {
		return business.Job{State: "cancelled", FinishedAtSec: 10}, business.Issue{}
	}
	if s.WaitJob(t.Context(), g, 4, 0).Data.State != "cancelled" || awaitFull(t, s, g).Jobs[0].FinishedAtSec != 10 {
		t.Fatal("lost terminal job")
	}
}
