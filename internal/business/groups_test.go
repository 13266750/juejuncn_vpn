package business

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/13266750/juejuncn_vpn/internal/sidecar"
	throne "github.com/throneproj/Throne-api"
)

func TestSubscriptionFailureRetainsGroupThenUpdatesOnce(t *testing.T) {
	s, f := setup(t)
	marker := marker()
	raw := sourceURL(marker)
	count := 0
	f.add = func(req throne.NewGroup) (*throne.GroupResult, error) {
		count++
		if req.URL != raw || !req.SkipAutoUpdate || req.SkipUpdate || req.RouteID == nil || *req.RouteID != 0 || req.ImportRoute {
			t.Fatal("wrong subscription options")
		}
		g := throne.Group{ID: 3, Subscription: true, Name: req.URL}
		f.groups = append(f.groups, g)
		return &throne.GroupResult{Group: g, Update: &throne.UpdateResult{OK: false, Error: raw}}, nil
	}
	auto := false
	route := 0
	input := NewGroup{Name: "持续", URL: raw, AutoUpdate: &auto, RouteID: &route}
	c, p := s.AddGroup(t.Context(), input)
	check(t, p, FirstUpdateFailed)
	if !c.Created || c.Group.ID != 3 || !c.Current.hasGroup(3) || len(c.Updates) != 1 || c.Updates[0].State != "failed" {
		t.Fatal("lost failed first update")
	}
	private(t, marker, input, c, p)
	f.update = func(id int) (*throne.GroupResult, error) {
		if id != 3 {
			t.Fatal("updated a different group")
		}
		f.groups[1].ProfileCount = 2
		f.groups[1].UpdatedAt = 123
		return &throne.GroupResult{Group: f.groups[1], Update: &throne.UpdateResult{OK: true, Added: 1, Updated: 2, Removed: 3, Kept: 4}}, nil
	}
	c, p = s.UpdateGroup(t.Context(), c.Group.ID)
	check(t, p, "")
	u := c.Updates[0]
	if count != 1 || c.Created || c.Group.UpdatedAtSec != 123 || c.Current.Groups[1].ProfileCount != 2 || u.Added != 1 || u.Updated != 2 || u.Removed != 3 || u.Kept != 4 {
		t.Fatal("did not retry original group update")
	}
	private(t, marker, c)
}

func TestPlainDelayedAndQueuedGroups(t *testing.T) {
	for _, mode := range []string{"plain", "skip", "queued"} {
		t.Run(mode, func(t *testing.T) {
			s, f := setup(t)
			input := NewGroup{Name: mode}
			if mode != "plain" {
				input.URL = sourceURL(marker())
				input.ImportRoute = true
			}
			if mode == "skip" {
				skip := false
				input.Update = &skip
			}
			f.add = func(v throne.NewGroup) (*throne.GroupResult, error) {
				if v.SkipUpdate != (mode == "skip") || v.SkipAutoUpdate || v.ImportRoute != (mode != "plain") || v.RouteID != nil {
					t.Fatal("wrong create flags")
				}
				group := throne.Group{ID: 1, Name: v.Name, Subscription: v.URL != "", ImportRoute: v.ImportRoute}
				f.groups = append(f.groups, group)
				return &throne.GroupResult{Group: group}, nil
			}
			c, p := s.AddGroup(t.Context(), input)
			if mode == "queued" {
				check(t, p, Pending)
				if c.Updates[0].State != "queued" {
					t.Fatal("first update reported complete")
				}
			} else {
				check(t, p, "")
				if len(c.Updates) != 0 {
					t.Fatal("non-requested update")
				}
			}
			if !c.Created || c.Group.ID != 1 || c.Group.Subscription != (mode != "plain") {
				t.Fatal("wrong group kind")
			}
		})
	}
}

func TestOneShotImportAndWarnings(t *testing.T) {
	s, f := setup(t)
	m := marker()
	f.groups = append(f.groups, throne.Group{ID: 1, Subscription: true}, throne.Group{ID: 2, Archived: true})
	for _, in := range []ImportSource{{GroupID: 0, Text: m}, {GroupID: 0, URL: sourceURL(m)}} {
		f.importFn = func(v throne.ImportSource) (*throne.ImportResult, error) {
			if v.Group == nil || *v.Group != 0 || v.Text != in.Text || v.URL != in.URL {
				t.Fatal("wrong import destination or source")
			}
			return &throne.ImportResult{Group: 0, Imported: 3, Failed: 1, Warned: 2, Issues: []throne.ImportIssue{{Examples: []string{m}, Message: m, Field: m}}}, nil
		}
		c, p := s.Import(t.Context(), in)
		check(t, p, Partial)
		if c.Import.Imported != 3 || c.Import.Failed != 1 || c.Import.Warned != 2 || c.Created || c.Current.Groups[0].Subscription {
			t.Fatal("bad one-shot result")
		}
		private(t, m, p, c, in)
	}
	f.importFn = nil
	for _, tc := range []struct {
		in   ImportSource
		code sidecar.Code
	}{
		{ImportSource{GroupID: 1, Text: m}, throne.CodeSubscriptionGroup},
		{ImportSource{GroupID: 2, Text: m}, throne.CodeGroupArchived},
		{ImportSource{GroupID: 8, Text: m}, throne.CodeNotFound},
		{ImportSource{GroupID: 0, Text: m, URL: sourceURL(m)}, throne.CodeBadRequest},
		{ImportSource{GroupID: 0, URL: m}, throne.CodeBadRequest},
		{ImportSource{}, throne.CodeBadRequest},
	} {
		_, p := s.Import(t.Context(), tc.in)
		check(t, p, tc.code)
	}
	f.importFn = func(throne.ImportSource) (*throne.ImportResult, error) {
		return &throne.ImportResult{State: throne.StateQueued}, nil
	}
	c, p := s.Import(t.Context(), ImportSource{Text: m})
	check(t, p, Pending)
	if !c.Import.Queued || c.Current == nil {
		t.Fatal("queued import lost")
	}
	_, p = s.UpdateGroup(t.Context(), 0)
	check(t, p, throne.CodeNotSubscription)
}

func TestUpdateStatesAndBatch(t *testing.T) {
	s, f := setup(t)
	g := throne.Group{ID: 2, Subscription: true, ProfileCount: 4}
	f.groups = append(f.groups, g, throne.Group{ID: 3, Subscription: true, Archived: true})
	_, p := s.UpdateGroup(t.Context(), 3)
	check(t, p, throne.CodeGroupArchived)
	for _, code := range []string{throne.CodeNothingImported, throne.CodeFetchFailed} {
		f.update = func(int) (*throne.GroupResult, error) { return nil, reject(code, 422) }
		c, p := s.UpdateGroup(t.Context(), 2)
		check(t, p, sidecar.Code(code))
		if c.Group.ID != 2 || c.Updates[0].State != "failed" || c.Current == nil {
			t.Fatal("missing failed group readback")
		}
	}
	f.update = func(int) (*throne.GroupResult, error) { return &throne.GroupResult{Group: g}, nil }
	c, p := s.UpdateGroup(t.Context(), 2)
	check(t, p, Pending)
	if c.Group.ProfileCount != 4 || c.Updates[0].State != "queued" || c.Current == nil {
		t.Fatal("queued update lost")
	}
	f.update = func(int) (*throne.GroupResult, error) {
		return &throne.GroupResult{Group: g, Update: &throne.UpdateResult{OK: true}}, nil
	}
	c, p = s.UpdateGroup(t.Context(), 2)
	check(t, p, "")
	if c.Updates[0].State != "unchanged" {
		t.Fatal("empty diff")
	}
	m := marker()
	response := &throne.UpdateGroupsResult{Results: []throne.GroupUpdate{
		{ID: 2, UpdateResult: throne.UpdateResult{OK: true, Added: 5}},
		{ID: 7, UpdateResult: throne.UpdateResult{Error: m}},
	}}
	f.updateAll = func() (*throne.UpdateGroupsResult, error) { return response, nil }
	c, p = s.UpdateGroups(t.Context())
	check(t, p, Partial)
	if len(c.Updates) != 2 || c.Updates[0].Added != 5 || c.Updates[1].GroupID != 7 || c.Updates[1].State != "failed" {
		t.Fatal("partial batch")
	}
	private(t, m, c, p)
	response = &throne.UpdateGroupsResult{Queued: []int{2, 7}}
	c, p = s.UpdateGroups(t.Context())
	check(t, p, Pending)
	if len(c.Updates) != 2 || c.Updates[1].State != "queued" {
		t.Fatal("queued batch")
	}
	response = &throne.UpdateGroupsResult{Results: []throne.GroupUpdate{}}
	c, p = s.UpdateGroups(t.Context())
	check(t, p, "")
	if len(c.Updates) != 0 || c.Current == nil {
		t.Fatal("no eligible updates")
	}
}

func TestCatalogFiltersProjectionAndReadRetry(t *testing.T) {
	s, f := setup(t)
	m := marker()
	raw := sourceURL(m)
	f.groupsFn = func() ([]throne.Group, error) {
		if f.groupReads == 1 {
			return nil, errors.New(m)
		}
		return []throne.Group{{ID: 7, Name: raw, Subscription: true, UpdatedAt: 1234}}, nil
	}
	groups, p := s.Groups(t.Context())
	check(t, p, "")
	if len(groups) != 1 || f.groupReads != 2 || groups[0].UpdatedAtSec != 1234 {
		t.Fatal("bounded retry")
	}
	f.profiles = []throne.Profile{{ID: 0, Group: 7, Name: "线路 01", Type: "vless", Address: m, IPOut: m, LatencyMS: 15, LatencyAt: 5678, DownloadBPS: 110, UploadBPS: 120},
		{ID: 1, Group: 7, Name: m, Address: m, Type: raw}, {ID: 2, Group: 9, Name: raw}}
	g := 7
	items, p := s.Profiles(t.Context(), Filter{GroupID: &g, Name: "线路|备用", IDs: []int{0, 1, 1, 2}})
	check(t, p, "")
	if !slices.Equal(f.selection.IDs, []int{0, 1, 2}) || f.selection.Name != "线路|备用" || len(items) != 2 ||
		items[0].Name != "线路 01" || items[0].LatencyAtSec != 5678 || items[0].DownloadBitsPerSec != 110 || items[0].UploadBitsPerSec != 120 {
		t.Fatal("summary conversion")
	}
	f.profileFn = func(int) (*throne.Profile, error) { return &f.profiles[2], nil }
	item, p := s.Profile(t.Context(), 2)
	check(t, p, "")
	f.status.Profile = &f.profiles[1]
	f.status.Route.Name = m
	f.status.Inbound.Address = m
	n, p := s.Status(t.Context())
	check(t, p, "")
	private(t, m, groups, items, item, n, normalize(errors.New(m)), normalize(&throne.APIError{Message: m, Code: m, Status: 500}))
	for ms, state := range map[int]string{12: "measured", 0: "untested", -1: "failed", -2: "request_failed", -3: "unavailable"} {
		if profileOf(throne.Profile{LatencyMS: ms}).LatencyState != state {
			t.Fatal("incorrect latency classification")
		}
	}
	empty, p := s.Profiles(t.Context(), Filter{IDs: []int{}})
	check(t, p, "")
	if len(empty) != 0 || f.profileReads != 1 {
		t.Fatal("empty ids became all")
	}
	f.groupsFn = func() ([]throne.Group, error) { return nil, throne.ErrRejected }
	_, p = s.Groups(t.Context())
	check(t, p, sidecar.Refused)
	if f.groupReads != 3 {
		t.Fatal("rejection was retried")
	}
}

func TestLostAddReplyAndFailedReadback(t *testing.T) {
	s, f := setup(t)
	adds := 0
	f.add = func(throne.NewGroup) (*throne.GroupResult, error) {
		adds++
		f.groups = append(f.groups, throne.Group{ID: 5})
		return nil, context.DeadlineExceeded
	}
	c, p := s.AddGroup(t.Context(), NewGroup{Name: "组"})
	check(t, p, sidecar.TimedOut)
	if p.Retryable || c.Created || !c.Current.hasGroup(5) || adds != 1 {
		t.Fatal("lost response was treated as safe to repeat")
	}
	f.groupsFn = func() ([]throne.Group, error) { return nil, reject(throne.CodeForbidden, 403) }
	f.add = func(throne.NewGroup) (*throne.GroupResult, error) {
		return &throne.GroupResult{Group: f.groups[1]}, nil
	}
	c, p = s.AddGroup(t.Context(), NewGroup{Name: "组"})
	check(t, p, Unconfirmed)
	if !c.Created || c.Current.Groups != nil || c.Current.Profiles == nil || c.Readback.Code != sidecar.Forbidden {
		t.Fatal("failed readback lost evidence")
	}
}
