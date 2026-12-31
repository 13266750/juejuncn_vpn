package business

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/13266750/juejuncn_vpn/internal/sidecar"
	throne "github.com/throneproj/Throne-api"
)

func TestBadInputsNeverReachMutations(t *testing.T) {
	s, _ := setup(t)
	ctx := t.Context()
	bad := -2
	for _, input := range []NewGroup{{Name: " "}, {Name: "组", RouteID: &bad}, {Name: "组", URL: marker()}, {Name: "组", ImportRoute: true}} {
		_, p := s.AddGroup(ctx, input)
		check(t, p, throne.CodeBadRequest)
	}
	_, p := s.Profiles(ctx, Filter{GroupID: &bad})
	check(t, p, throne.CodeBadRequest)
	_, p = s.Profile(ctx, bad)
	check(t, p, throne.CodeBadRequest)
	_, p = s.UpdateGroup(ctx, bad)
	check(t, p, throne.CodeBadRequest)
	_, p = s.Connect(ctx, bad, false)
	check(t, p, throne.CodeBadRequest)
	_, p = s.StartTest(ctx, Filter{})
	check(t, p, throne.CodeBadRequest)
	_, p = s.Job(ctx, bad)
	check(t, p, throne.CodeBadRequest)
	_, p = s.CancelJob(ctx, bad)
	check(t, p, throne.CodeBadRequest)
	check(t, s.Logs(ctx, nil), throne.CodeBadRequest)
	check(t, s.Events(ctx, nil), throne.CodeBadRequest)
	_, p = Open(nil, 1, nil)
	check(t, p, throne.CodeBadRequest)
	_, p = Open(sidecar.New(sidecar.Config{}), 0, func() bool { return true })
	check(t, p, sidecar.StaleGeneration)
}

func TestNotFoundDistinguishesObjectAndEndpoint(t *testing.T) {
	s, f := setup(t)
	f.profileFn = func(int) (*throne.Profile, error) { return nil, reject(throne.CodeNotFound, 404) }
	f.job = func(int) (*throne.Job, error) { return nil, reject(throne.CodeNotFound, 404) }
	f.update = func(int) (*throne.GroupResult, error) { return nil, reject(throne.CodeNotFound, 404) }
	f.profiles = []throne.Profile{{ID: 3}}
	f.jobs = []throne.Job{{ID: 3, State: throne.JobDone}}
	f.groups[0].Subscription = true
	_, group := s.UpdateGroup(t.Context(), 0)
	if group.Detail != "endpoint_unavailable" {
		t.Fatal("group still listed")
	}
	for id, want := range map[int]sidecar.Code{3: "endpoint_unavailable", 9: "object_missing"} {
		_, profile := s.Profile(t.Context(), id)
		_, job := s.Job(t.Context(), id)
		for _, p := range []Issue{profile, job} {
			check(t, p, throne.CodeNotFound)
			if p.Status != 404 || p.Detail != want {
				t.Fatal("not_found misclassified")
			}
		}
	}
}

func TestUnexpectedSDKResponsesAreNotSuccess(t *testing.T) {
	s, f := setup(t)
	ctx := t.Context()
	f.profileFn = func(id int) (*throne.Profile, error) { return &throne.Profile{ID: id + 1}, nil }
	_, p := s.Profile(ctx, 3)
	check(t, p, InvalidResponse)
	f.profileFn = func(int) (*throne.Profile, error) { return nil, reject(throne.CodeNotFound, 404) }
	_, p = s.Profile(ctx, 3)
	check(t, p, throne.CodeNotFound)
	f.job = func(int) (*throne.Job, error) { return nil, nil }
	_, p = s.Job(ctx, 3)
	check(t, p, InvalidResponse)
	f.jobs = []throne.Job{{State: marker()}}
	_, p = s.Jobs(ctx)
	check(t, p, InvalidResponse)
	f.live = func() (*throne.LiveStats, error) { return nil, nil }
	_, p = s.LiveStats(ctx)
	check(t, p, InvalidResponse)
	f.traffic = func(throne.TrafficQuery) (*throne.TrafficStats, error) {
		return &throne.TrafficStats{By: throne.TrafficByProfile, Items: []throne.TrafficItem{{Name: marker()}}}, nil
	}
	_, p = s.Traffic(ctx)
	check(t, p, InvalidResponse)
	f.connections = func() (*throne.Connections, error) { return nil, nil }
	_, p = s.Connections(ctx)
	check(t, p, InvalidResponse)
	f.add = func(throne.NewGroup) (*throne.GroupResult, error) { return nil, nil }
	_, p = s.AddGroup(ctx, NewGroup{Name: "组"})
	check(t, p, InvalidResponse)
	f.importFn = func(throne.ImportSource) (*throne.ImportResult, error) { return &throne.ImportResult{Group: 1}, nil }
	_, p = s.Import(ctx, ImportSource{Text: marker()})
	check(t, p, InvalidResponse)
	f.importFn = func(throne.ImportSource) (*throne.ImportResult, error) { return &throne.ImportResult{Group: 0}, nil }
	_, p = s.Import(ctx, ImportSource{Text: marker()})
	check(t, p, throne.CodeNothingImported)
	f.updateAll = func() (*throne.UpdateGroupsResult, error) { return &throne.UpdateGroupsResult{}, nil }
	_, p = s.UpdateGroups(ctx)
	check(t, p, InvalidResponse)
	f.events = func(context.Context, throne.EventsQuery) (*throne.Events, error) { return nil, nil }
	check(t, s.Events(ctx, func(Event) {}), InvalidResponse)
}

func TestFailureProjectionAndSafeLabels(t *testing.T) {
	m := marker()
	for _, raw := range []string{sourceURL(m), m + "@" + m, strings.Repeat("长", 81), strings.Repeat("a", 512), m + "\n", m + ".invalid"} {
		if label(raw) != "已隐藏" {
			t.Fatal("sensitive label")
		}
	}
	for _, sample := range []string{"WARN timeout", "debug core", "import", "connection", "dns", "route", "trace", "unknown"} {
		line := summarize(throne.LogLine{Text: sample + " " + m})
		private(t, m, line)
		if line.Text == "" || line.Level == "" || len(line.Text) > 64 {
			t.Fatal("unsafe line")
		}
	}
	for _, input := range []error{&throne.APIError{Status: 409, Code: m, Message: m}, &throne.APIError{Status: 999, Code: m, Message: m}, errors.New(m), throne.ErrRejected, context.Canceled, context.DeadlineExceeded} {
		p := normalize(input)
		private(t, m, p)
		if p.Hint == "" || p.Code == "" || p.Status > 599 {
			t.Fatal("unclassified error")
		}
	}
}

func TestUnexpectedStatusAndFailedVerification(t *testing.T) {
	s, f := setup(t)
	f.status.Core = false
	_, p := s.Connect(t.Context(), 1, false)
	check(t, p, sidecar.CoreDown)
	f.status = idle()
	writes := 0
	f.connect = func(context.Context, int, ...throne.Option) (*throne.Status, error) {
		writes++
		f.statusFn = func(context.Context) (*throne.Status, error) { return nil, errors.New(marker()) }
		return running(1, 0), nil
	}
	n, p := s.Connect(t.Context(), 1, false)
	check(t, p, sidecar.Unreachable)
	if n.Running || p.Retryable || writes != 1 || f.statusReads != 4 {
		t.Fatal("failed verification invited replay")
	}
}

func TestExpiredCursorsAndInvalidLogPages(t *testing.T) {
	s, f := setup(t)
	f.events = func(_ context.Context, q throne.EventsQuery) (*throne.Events, error) {
		c := int64(2)
		if q.Instance != "" {
			c = 1
		}
		return &throne.Events{Instance: instance(1), Cursor: c}, nil
	}
	check(t, s.Events(t.Context(), func(Event) { t.Fatal("cursor moved backwards") }), InvalidResponse)
	for _, page := range []*throne.Logs{
		{Cursor: 5, Lines: []throne.LogLine{{Seq: 4}}},
		{Cursor: 3, Lines: []throne.LogLine{{Seq: 3}, {Seq: 2}}},
		{Cursor: 1, Dropped: -1},
	} {
		page.Instance = instance(1)
		f.logs = func(context.Context, throne.LogQuery) (*throne.Logs, error) { return page, nil }
		check(t, s.Logs(t.Context(), func(LogBuffer) { t.Fatal("malformed log page published") }), InvalidResponse)
	}
}
