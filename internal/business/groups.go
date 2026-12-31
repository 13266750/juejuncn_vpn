package business

import (
	"context"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/13266750/juejuncn_vpn/internal/sidecar"
	throne "github.com/throneproj/Throne-api"
)

// Input only. Never persist, log or echo these values. A nil option preserves
// the SDK default (immediate and automatic updates for subscriptions).
type NewGroup struct {
	Name        string `json:"-"`
	URL         string `json:"-"`
	AutoUpdate  *bool  `json:"-"`
	Update      *bool  `json:"-"`
	RouteID     *int   `json:"-"`
	ImportRoute bool   `json:"-"`
}

type ImportSource struct {
	GroupID int    `json:"-"`
	Text    string `json:"-"`
	URL     string `json:"-"`
}

type Update struct {
	GroupID int    `json:"groupId"`
	State   string `json:"state"` // queued, updated, unchanged or failed
	Added   int    `json:"added"`
	Updated int    `json:"updated"`
	Removed int    `json:"removed"`
	Kept    int    `json:"kept"`
	Issue   Issue  `json:"issue"`
}

type ImportReport struct {
	GroupID  int  `json:"groupId"`
	Queued   bool `json:"queued"`
	Imported int  `json:"imported"`
	Failed   int  `json:"failed"`
	Warned   int  `json:"warned"`
}

// Change preserves evidence even on errors. Readback describes the independent
// refresh, not whether the server accepted a mutation.
type Change struct {
	Created    bool          `json:"created"`
	Group      *Group        `json:"group,omitempty"`
	Updates    []Update      `json:"updates,omitempty"`
	Import     *ImportReport `json:"import,omitempty"`
	Impact     *Impact       `json:"impact,omitempty"`
	RemovedIDs []int         `json:"removedIds,omitempty"`
	Current    *Catalog      `json:"current,omitempty"`
	Readback   Issue         `json:"readback"`
}

func validURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" && !strings.ContainsAny(raw, " \t\r\n")
}

func (s *Session) refreshChange(c Change, p Issue) (Change, Issue) {
	if p.Code == sidecar.StaleGeneration {
		return Change{}, p
	}
	ctx, cancel := s.verification()
	defer cancel()
	c.Current, c.Readback = s.catalog(ctx)
	if p.Code == throne.CodeNotFound && c.Group != nil && c.Current.Groups != nil {
		p = notFound(p, c.Current.hasGroup(c.Group.ID), Issue{})
	}
	if p.Code == "" {
		if c.Readback.Code != "" {
			p = issue(Unconfirmed)
			p.Detail = c.Readback.Code
		} else if c.Group != nil && !c.Current.hasGroup(c.Group.ID) {
			p = issue(Unconfirmed)
		}
	}
	return c, p
}

func updateOf(id int, u *throne.UpdateResult) Update {
	out := Update{GroupID: id}
	switch {
	case u == nil:
		out.State = "queued"
		out.Issue = issue(Pending)
	case !u.OK:
		out.State = "failed"
		out.Issue = issue(UpdateFailed)
	default:
		out.Added, out.Updated, out.Removed, out.Kept = u.Added, u.Updated, u.Removed, u.Kept
		out.State = "updated"
		if u.Added == 0 && u.Updated == 0 && u.Removed == 0 {
			out.State = "unchanged"
		}
	}
	return out
}

func (s *Session) AddGroup(ctx context.Context, in NewGroup) (Change, Issue) {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || !utf8.ValidString(in.Name) || in.URL != "" && !validURL(in.URL) || in.ImportRoute && in.URL == "" || in.RouteID != nil && *in.RouteID < -1 {
		return Change{}, issue(throne.CodeBadRequest)
	}
	req := throne.NewGroup{Name: in.Name, URL: in.URL, RouteID: in.RouteID, ImportRoute: in.ImportRoute,
		SkipAutoUpdate: in.AutoUpdate != nil && !*in.AutoUpdate, SkipUpdate: in.Update != nil && !*in.Update}
	return write(s, ctx, intent{op: "add"}, func(ctx context.Context) (Change, Issue) {
		r, p := submit(s, ctx, func(ctx context.Context) (*throne.GroupResult, error) { return s.api.AddGroup(ctx, req) })
		c := Change{}
		if p.Code == "" {
			g := groupOf(r.Group)
			c.Created, c.Group = true, &g
			if r.Update != nil || req.URL != "" && !req.SkipUpdate {
				u := updateOf(g.ID, r.Update)
				c.Updates = []Update{u}
				p = u.Issue
				if p.Code == UpdateFailed {
					p = issue(FirstUpdateFailed)
				}
			}
		}
		return s.refreshChange(c, p)
	})
}

func (s *Session) UpdateGroup(ctx context.Context, id int) (Change, Issue) {
	return write(s, ctx, intent{op: "update", id: id}, func(ctx context.Context) (Change, Issue) {
		g, _, p := s.group(ctx, id)
		if p.Code != "" {
			return Change{}, p
		}
		c := Change{Group: &g}
		if g.Archived {
			return c, issue(throne.CodeGroupArchived)
		}
		if !g.Subscription {
			return c, issue(throne.CodeNotSubscription)
		}
		r, p := submit(s, ctx, func(ctx context.Context) (*throne.GroupResult, error) { return s.api.UpdateGroup(ctx, id) })
		if p.Code == "" {
			if r.Group.ID != id {
				p = issue(InvalidResponse)
			} else {
				g = groupOf(r.Group)
				u := updateOf(id, r.Update)
				c.Updates = []Update{u}
				p = u.Issue
			}
		} else if p.Code == throne.CodeFetchFailed || p.Code == throne.CodeNothingImported {
			c.Updates = []Update{{GroupID: id, State: "failed", Issue: p}}
		}
		return s.refreshChange(c, p)
	})
}

func (s *Session) UpdateGroups(ctx context.Context) (Change, Issue) {
	return write(s, ctx, intent{op: "updateAll"}, func(ctx context.Context) (Change, Issue) {
		r, p := submit(s, ctx, func(ctx context.Context) (*throne.UpdateGroupsResult, error) { return s.api.UpdateGroups(ctx) })
		c := Change{}
		if p.Code == "" {
			for _, v := range r.Results {
				u := updateOf(v.ID, &v.UpdateResult)
				c.Updates = append(c.Updates, u)
				if u.State == "failed" {
					p = issue(Partial)
				}
			}
			for _, id := range r.Queued {
				c.Updates = append(c.Updates, updateOf(id, nil))
				if p.Code == "" {
					p = issue(Pending)
				}
			}
			if r.Results == nil && r.Queued == nil {
				p = issue(InvalidResponse)
			}
		}
		return s.refreshChange(c, p)
	})
}

func (s *Session) Import(ctx context.Context, in ImportSource) (Change, Issue) {
	if (in.Text == "") == (in.URL == "") || in.URL != "" && !validURL(in.URL) || in.Text != "" && (strings.TrimSpace(in.Text) == "" || !utf8.ValidString(in.Text)) {
		return Change{}, issue(throne.CodeBadRequest)
	}
	return write(s, ctx, intent{op: "import", id: in.GroupID}, func(ctx context.Context) (Change, Issue) {
		g, _, p := s.group(ctx, in.GroupID)
		if p.Code != "" {
			return Change{}, p
		}
		if g.Archived {
			return Change{}, issue(throne.CodeGroupArchived)
		}
		if g.Subscription {
			return Change{}, issue(throne.CodeSubscriptionGroup)
		}
		src := throne.ImportSource{Text: in.Text, URL: in.URL, Group: &in.GroupID}
		r, p := submit(s, ctx, func(ctx context.Context) (*throne.ImportResult, error) { return s.api.Import(ctx, src) })
		c := Change{}
		if p.Code == "" {
			switch {
			case r.Group != in.GroupID || r.State != "" && r.State != throne.StateQueued:
				p = issue(InvalidResponse)
			case r.State == throne.StateQueued:
				c.Import = &ImportReport{GroupID: r.Group, Queued: true}
				p = issue(Pending)
			default:
				c.Import = &ImportReport{GroupID: r.Group, Imported: r.Imported, Failed: r.Failed, Warned: r.Warned}
				if r.Imported == 0 {
					p = issue(throne.CodeNothingImported)
				} else if r.Failed > 0 || len(r.Errors) > 0 {
					p = issue(Partial)
				}
			}
		}
		return s.refreshChange(c, p)
	})
}

// A mutation that may have reached the server must not advertise automatic retry.
func uncertain(p Issue) bool {
	return p.Code == sidecar.Unreachable || p.Code == sidecar.TimedOut || p.Code == sidecar.Canceled
}
