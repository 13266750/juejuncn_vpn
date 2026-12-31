package business

import (
	"context"
	"slices"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/sidecar"
	throne "github.com/throneproj/Throne-api"
)

// Impact is recomputed on confirmation. A group deletion also removes its
// profiles. A dependent chain may keep running and require a restart.
type Impact struct {
	Generation      uint64 `json:"generation"`
	DeleteGroup     bool   `json:"deleteGroup"`
	GroupID         int    `json:"groupId"` // -1 for selected IDs
	ProfileIDs      []int  `json:"profileIds"`
	RouteID         int    `json:"routeId"`
	ImportRoute     bool   `json:"importRoute"`
	RunningID       int    `json:"runningId"` // -1 when idle
	StopsRunning    bool   `json:"stopsRunning"`
	MayAffectRoutes bool   `json:"mayAffectRoutes"`
}

func (a Impact) matches(b *Impact) bool {
	return b != nil && a.Generation == b.Generation && a.DeleteGroup == b.DeleteGroup &&
		a.GroupID == b.GroupID && a.RouteID == b.RouteID && a.ImportRoute == b.ImportRoute &&
		a.RunningID == b.RunningID && a.StopsRunning == b.StopsRunning && a.MayAffectRoutes == b.MayAffectRoutes &&
		slices.Equal(a.ProfileIDs, b.ProfileIDs)
}

func (s *Session) DeleteGroup(ctx context.Context, id int, confirmed *Impact) (Change, Issue) {
	return s.remove(ctx, Filter{GroupID: &id}, true, confirmed)
}
func (s *Session) DeleteProfiles(ctx context.Context, f Filter, confirmed *Impact) (Change, Issue) {
	return s.remove(ctx, f, false, confirmed)
}

func (s *Session) impact(ctx context.Context, f Filter, wholeGroup bool) (*Impact, Issue) {
	a := &Impact{Generation: s.generation, DeleteGroup: wholeGroup, GroupID: -1, RouteID: -1, RunningID: -1, MayAffectRoutes: true, ProfileIDs: []int{}}
	if f.GroupID != nil {
		g, count, p := s.group(ctx, *f.GroupID)
		if p.Code != "" {
			return nil, p
		}
		if wholeGroup && count <= 1 {
			return nil, issue(throne.CodeLastGroup)
		}
		a.GroupID, a.RouteID, a.ImportRoute = g.ID, g.RouteID, g.ImportRoute
	}
	profiles, p := s.Profiles(ctx, f)
	if p.Code != "" {
		return nil, p
	}
	for _, v := range profiles {
		a.ProfileIDs = append(a.ProfileIDs, v.ID)
	}
	slices.Sort(a.ProfileIDs)
	if f.IDs != nil {
		ids := slices.Clone(f.IDs)
		slices.Sort(ids)
		if !slices.Equal(a.ProfileIDs, slices.Compact(ids)) {
			return nil, issue(throne.CodeNotFound)
		}
	}
	if !wholeGroup && len(profiles) == 0 {
		return nil, issue(throne.CodeNoProfiles)
	}
	node, p := s.Status(ctx)
	if p.Code != "" {
		return nil, p
	}
	if transitioning(node) {
		return nil, issue(sidecar.Busy)
	}
	if node.Running {
		a.RunningID = node.ProfileID
		a.StopsRunning = wholeGroup && node.GroupID == a.GroupID || slices.Contains(a.ProfileIDs, node.ProfileID)
	}
	return a, Issue{}
}

func (s *Session) remove(ctx context.Context, f Filter, wholeGroup bool, confirmed *Impact) (Change, Issue) {
	if f.Name != "" {
		return Change{}, issue(throne.CodeBadRequest)
	}
	sel, p := f.target()
	if p.Code != "" {
		return Change{}, p
	}
	return write(s, ctx, intent{op: "delete"}, func(ctx context.Context) (Change, Issue) {
		a, p := s.impact(ctx, f, wholeGroup)
		if p.Code != "" {
			return Change{}, p
		}
		c := Change{Impact: a}
		if !a.matches(confirmed) {
			return c, issue(Confirm)
		}
		r, p := submit(s, ctx, func(ctx context.Context) (*throne.Deletion, error) {
			if wholeGroup {
				return s.api.DeleteGroup(ctx, a.GroupID)
			}
			return s.api.DeleteProfiles(ctx, sel)
		})
		if p.Code == sidecar.StaleGeneration {
			return Change{}, p
		}
		stopping := r != nil && r.State == throne.StateStopping
		if stopping || uncertain(p) {
			// An accepted delete runs only after the node has stopped.
			wait, stop := s.verification()
			_, _ = s.waitStable(wait)
			stop()
		}
		// Internal errors can mean only a subset was deleted. Always refetch both
		// lists and status, including when the write failed or its reply was lost.
		check, cancel := s.verification()
		defer cancel()
		c.Current, c.Readback = s.catalog(check)
		if c.Current.Profiles != nil {
			left := make(map[int]bool, len(c.Current.Profiles))
			for _, v := range c.Current.Profiles {
				left[v.ID] = true
			}
			for _, id := range a.ProfileIDs {
				if !left[id] {
					c.RemovedIDs = append(c.RemovedIDs, id)
				}
			}
		}
		if p.Code != "" {
			if p.Code == throne.CodeNotFound && wholeGroup && c.Current.Groups != nil {
				p = notFound(p, c.Current.hasGroup(a.GroupID), Issue{})
			}
			if len(c.RemovedIDs) > 0 && len(c.RemovedIDs) < len(a.ProfileIDs) {
				p = Issue{Code: Partial, Detail: p.Code, Status: p.Status, Hint: hints[Partial]}
			}
			return c, p
		}
		if c.Readback.Code != "" || r.State != "" && !stopping {
			return c, issue(Unconfirmed)
		}
		n := c.Current.Node
		if len(c.RemovedIDs) != len(a.ProfileIDs) || wholeGroup && c.Current.hasGroup(a.GroupID) ||
			a.StopsRunning && (transitioning(*n) || n.Running && n.ProfileID == a.RunningID) {
			if stopping {
				return c, issue(Pending)
			}
			return c, issue(Unconfirmed)
		}
		return c, Issue{}
	})
}

func transitioning(n sidecar.Node) bool {
	return n.State == throne.StateStopping || n.State == throne.StateConnecting
}

// Stop polling after a small grace period. Further progress comes from Events
// or Status, never another copy of the mutation.
func (s *Session) waitStable(ctx context.Context) (sidecar.Node, Issue) {
	for attempt := 0; ; attempt++ {
		n, p := s.Status(ctx)
		if p.Code != "" || !transitioning(n) {
			return n, p
		}
		if attempt == 3 || !s.pause(ctx, 250*time.Millisecond<<attempt) {
			return n, issue(Pending)
		}
	}
}
