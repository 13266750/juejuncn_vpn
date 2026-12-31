package business

import (
	"context"
	"slices"
	"testing"
	"testing/synctest"

	"github.com/13266750/juejuncn_vpn/internal/sidecar"
	throne "github.com/throneproj/Throne-api"
)

func TestStopTimeoutStillReconcilesProfiles(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, f := setup(t)
		f.profiles = []throne.Profile{{ID: 4}}
		f.status = running(4, 0)
		target := Filter{IDs: []int{4}}
		c, p := s.DeleteProfiles(t.Context(), target, nil)
		check(t, p, Confirm)
		f.delProfiles = func(throne.Selection) (*throne.Deletion, error) {
			f.profiles = nil
			f.statusFn = func(ctx context.Context) (*throne.Status, error) {
				<-ctx.Done()
				return nil, ctx.Err()
			}
			return &throne.Deletion{Deleted: 1, State: throne.StateStopping}, nil
		}
		c, p = s.DeleteProfiles(t.Context(), target, c.Impact)
		check(t, p, Unconfirmed)
		if c.Readback.Code != sidecar.TimedOut || c.Current.Node != nil || !slices.Equal(c.RemovedIDs, []int{4}) ||
			c.Current.Groups == nil || c.Current.Profiles == nil {
			t.Fatal("slow status suppressed the list reads")
		}
	})
}

func TestDeleteGroupChecksImpactAndWaitsForStop(t *testing.T) {
	s, f := setup(t)
	_, p := s.DeleteGroup(t.Context(), 0, nil)
	check(t, p, throne.CodeLastGroup)
	f.groups = append(f.groups, throne.Group{ID: 2, ProfileCount: 1, RouteID: 5, ImportRoute: true})
	f.profiles = []throne.Profile{{ID: 4, Group: 2}}
	c, p := s.DeleteGroup(t.Context(), 2, nil)
	check(t, p, Confirm)
	if c.Impact.RouteID != 5 || !c.Impact.ImportRoute || !c.Impact.MayAffectRoutes || c.Impact.StopsRunning || !slices.Equal(c.Impact.ProfileIDs, []int{4}) {
		t.Fatal("missing delete impact")
	}
	f.status = running(4, 2)
	c, p = s.DeleteGroup(t.Context(), 2, c.Impact)
	check(t, p, Confirm)
	if !c.Impact.StopsRunning || c.Impact.RunningID != 4 {
		t.Fatal("danger increased without new confirmation")
	}
	reads := 0
	f.delGroup = func(id int) (*throne.Deletion, error) {
		if id != 2 {
			t.Fatal("wrong group")
		}
		f.statusFn = func(context.Context) (*throne.Status, error) {
			reads++
			if reads == 1 {
				st := idle()
				st.State = throne.StateStopping
				return st, nil
			}
			if reads == 2 {
				f.groups = f.groups[:1]
				f.profiles = nil
			}
			return idle(), nil
		}
		return &throne.Deletion{Deleted: 2, State: throne.StateStopping}, nil
	}
	c, p = s.DeleteGroup(t.Context(), 2, c.Impact)
	check(t, p, "")
	if reads < 3 || len(c.Current.Groups) != 1 || c.Current.Node.Running || len(c.Current.Profiles) > 0 || !slices.Equal(c.RemovedIDs, []int{4}) {
		t.Fatal("finished before stop and readback")
	}
}

func TestDeletePartialFailureUsesActualRemainingIDs(t *testing.T) {
	s, f := setup(t)
	f.profiles = []throne.Profile{{ID: 5}, {ID: 7}, {ID: 3}}
	ids := Filter{IDs: []int{5, 3, 5}}
	c, p := s.DeleteProfiles(t.Context(), ids, nil)
	check(t, p, Confirm)
	calls := 0
	f.delProfiles = func(sel throne.Selection) (*throne.Deletion, error) {
		calls++
		if !slices.Equal(sel.IDs, []int{5, 3}) || sel.Group != nil {
			t.Fatal("wrong delete selection")
		}
		f.profiles = f.profiles[1:]
		return nil, reject(throne.CodeInternal, 500)
	}
	c, p = s.DeleteProfiles(t.Context(), ids, c.Impact)
	check(t, p, Partial)
	if p.Status != 500 || p.Detail != throne.CodeInternal || p.Retryable || calls != 1 || len(c.Current.Profiles) != 2 || !slices.Equal(c.RemovedIDs, []int{5}) || f.groupReads != 1 || f.profileReads != 3 {
		t.Fatal("failed batch not reconciled")
	}
	_, p = s.DeleteProfiles(t.Context(), ids, c.Impact)
	check(t, p, throne.CodeNotFound)
	if calls != 1 {
		t.Fatal("replayed failed batch")
	}
}

func TestDeleteProfilesByGroupStillStopping(t *testing.T) {
	s, f := setup(t)
	f.profiles = []throne.Profile{{ID: 5, Group: 0}}
	f.status = running(5, 0)
	g := 0
	sel := Filter{GroupID: &g}
	c, p := s.DeleteProfiles(t.Context(), sel, nil)
	check(t, p, Confirm)
	f.delProfiles = func(q throne.Selection) (*throne.Deletion, error) {
		if q.Group == nil || *q.Group != 0 || q.IDs != nil {
			t.Fatal("wrong group")
		}
		f.status.State = throne.StateStopping
		return &throne.Deletion{State: throne.StateStopping, Deleted: 1}, nil
	}
	c, p = s.DeleteProfiles(t.Context(), sel, c.Impact)
	check(t, p, Pending)
	if len(c.RemovedIDs) != 0 || len(c.Current.Profiles) != 1 {
		t.Fatal("premature delete")
	}
	for _, bad := range []Filter{{}, {IDs: []int{}}, {IDs: []int{-1}}, {GroupID: &g, IDs: []int{1}}, {GroupID: &g, Name: "x"}} {
		_, p = s.DeleteProfiles(t.Context(), bad, nil)
		check(t, p, throne.CodeBadRequest)
	}
}

func TestDeleteErrorRefreshesEvenWithoutDiff(t *testing.T) {
	s, f := setup(t)
	f.groups = append(f.groups, throne.Group{ID: 9})
	c, p := s.DeleteGroup(t.Context(), 9, nil)
	check(t, p, Confirm)
	f.delGroup = func(int) (*throne.Deletion, error) { return nil, reject(throne.CodeBusy, 409) }
	c, p = s.DeleteGroup(t.Context(), 9, c.Impact)
	check(t, p, sidecar.Busy)
	if !c.Current.hasGroup(9) || c.Current.Node == nil || c.Current.Profiles == nil {
		t.Fatal("did not read after failed delete")
	}
}
