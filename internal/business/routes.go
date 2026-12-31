package business

import (
	"context"
	"slices"
	"strings"

	"github.com/13266750/juejuncn_vpn/internal/sidecar"
	throne "github.com/throneproj/Throne-api"
)

// SourceGroupID identifies a subscription that rewrites the route. GroupIDs
// lists groups selecting it independently of the global choice. ID 0 is valid.
type Route struct {
	ID                  int    `json:"id"`
	Name                string `json:"name"`
	Kind                string `json:"kind"`
	Active              bool   `json:"active"`
	InUse               bool   `json:"inUse"`
	SourceGroupID       int    `json:"sourceGroupId"`
	SubscriptionManaged bool   `json:"subscriptionManaged"`
	Remote              bool   `json:"remote"`
	GroupIDs            []int  `json:"groupIds"`
}

type RouteDetail struct {
	Route                Route     `json:"route"`
	RuleCount            int       `json:"ruleCount"`
	DisabledRules        int       `json:"disabledRules"`
	CustomRules          int       `json:"customRules"`
	SimpleRules          int       `json:"simpleRules"`
	EndpointRules        int       `json:"endpointRules"`
	OtherRules           int       `json:"otherRules"`
	HasRaw               bool      `json:"hasRaw"`
	PreventModifications bool      `json:"preventModifications"`
	AutoUpdate           bool      `json:"autoUpdate"`
	RemoteUpdatedAtSec   int64     `json:"remoteUpdatedAtSec"`
	CustomDNS            bool      `json:"customDns"`
	DNS                  *RouteDNS `json:"dns,omitempty"`
}

type RouteDNS struct {
	HasRemote bool   `json:"hasRemote"`
	HasDirect bool   `json:"hasDirect"`
	Final     string `json:"final"`
	Routing   bool   `json:"routing"`
	FakeDNS   bool   `json:"fakeDns"`
}

func routeOf(v throne.Route) Route {
	r := Route{ID: v.ID, Name: label(v.Name), Active: v.Active, InUse: v.InUse,
		SourceGroupID: v.SourceGroupID, SubscriptionManaged: v.SourceGroupID >= 0,
		Remote: v.Kind == throne.RouteKindRemote, Kind: "unknown"}
	switch v.Kind {
	case throne.RouteKindRules, throne.RouteKindRaw, throne.RouteKindRemote:
		r.Kind = v.Kind
	}
	return r
}

type routeList struct {
	items       []Route
	groupRoutes map[int]int
}

func (s *Session) routeList(ctx context.Context) (routeList, Issue) {
	rev := s.revision.Load()
	raw, p := read(s, ctx, s.api.Routes)
	if p.Code != "" {
		return routeList{}, p
	}
	list := routeList{items: make([]Route, len(raw))}
	index := make(map[int]int, len(raw))
	for i, v := range raw {
		if _, duplicate := index[v.ID]; duplicate || v.ID < 0 || v.SourceGroupID < -1 {
			return routeList{}, issue(InvalidResponse)
		}
		index[v.ID] = i
		list.items[i] = routeOf(v)
	}
	groups, p := s.Groups(ctx)
	if !s.valid() {
		return routeList{}, issue(sidecar.StaleGeneration)
	}
	if rev != s.revision.Load() {
		return routeList{}, issue(throne.CodeSuperseded)
	}
	if p.Code != "" {
		return list, p
	}
	list.groupRoutes = make(map[int]int, len(groups))
	for _, g := range groups {
		if _, duplicate := list.groupRoutes[g.ID]; duplicate || g.ID < 0 || g.RouteID < -1 {
			return routeList{}, issue(InvalidResponse)
		}
		list.groupRoutes[g.ID] = g.RouteID
	}
	for i := range list.items {
		list.items[i].GroupIDs = []int{}
	}
	for _, g := range groups {
		if i, ok := index[g.RouteID]; ok {
			list.items[i].GroupIDs = append(list.items[i].GroupIDs, g.ID)
		}
	}
	return list, Issue{}
}

func (s *Session) Routes(ctx context.Context) ([]Route, Issue) {
	list, p := s.routeList(ctx)
	return list.items, p
}

func listedRoute(items []Route, id int) bool {
	return slices.ContainsFunc(items, func(r Route) bool { return r.ID == id })
}

// Detail never copies provider-controlled rule text, attributes, addresses,
// raw configuration or outbound endpoint identifiers into the returned DTO.
func (s *Session) RouteDetail(ctx context.Context, id int) (RouteDetail, Issue) {
	if id < 0 {
		return RouteDetail{}, issue(throne.CodeBadRequest)
	}
	v, p := read(s, ctx, func(ctx context.Context) (*throne.RouteDetail, error) {
		return s.api.RouteDetail(ctx, id)
	})
	if p.Code == throne.CodeNotFound {
		items, rb := s.Routes(ctx)
		return RouteDetail{}, notFound(p, listedRoute(items, id), rb)
	}
	if p.Code != "" {
		return RouteDetail{}, p
	}
	if v == nil || v.ID != id || v.SourceGroupID < -1 {
		return RouteDetail{}, issue(InvalidResponse)
	}
	r := routeOf(throne.Route{ID: v.ID, Name: v.Name, Kind: v.Kind, SourceGroupID: v.SourceGroupID, Active: v.Active, InUse: v.InUse})
	out := RouteDetail{Route: r, RuleCount: len(v.Rules), HasRaw: v.RawRoute != "", PreventModifications: v.PreventModifications,
		AutoUpdate: v.AutoUpdate, RemoteUpdatedAtSec: v.RemoteUpdatedAt, CustomDNS: v.CustomDNS}
	for _, rule := range v.Rules {
		if rule.Disabled {
			out.DisabledRules++
		}
		switch {
		case rule.Type == throne.RuleCustom:
			out.CustomRules++
		case rule.Type == throne.RuleEndpoint:
			out.EndpointRules++
		case strings.HasPrefix(rule.Type, "simple_"):
			out.SimpleRules++
		default:
			out.OtherRules++
		}
	}
	if dns := v.DNS; dns != nil {
		out.DNS = &RouteDNS{HasRemote: dns.RemoteDNS != "", HasDirect: dns.DirectDNS != "", Final: "unknown",
			Routing: dns.EnableDNSRouting, FakeDNS: dns.FakeDNS}
		switch dns.DNSFinalOut {
		case "remote", "direct":
			out.DNS.Final = dns.DNSFinalOut
		}
	}
	return out, Issue{}
}

type RouteState struct {
	Routes       []Route       `json:"routes"`
	Node         *sidecar.Node `json:"node,omitempty"`
	RouteKnown   bool          `json:"routeKnown"`
	Source       string        `json:"source"` // global, group, unknown
	GroupRouteID *int          `json:"groupRouteId,omitempty"`
}

type RouteChange struct {
	Current  *RouteState `json:"current,omitempty"`
	Readback Issue       `json:"readback"`
}

func (s *Session) routeState(ctx context.Context) (*RouteState, Issue) {
	list, st, p := withRuntime(s, ctx, s.routeList)
	out := &RouteState{Routes: list.items, Source: "unknown"}
	if st != nil {
		out.Node = &st.Node
		out.RouteKnown = st.RouteKnown
	}
	if p.Code != "" || !st.RouteKnown || transitioning(st.Node) {
		return out, p
	}
	// Status.route is the effective route. The SDK decodes a null route
	// as a zero struct, which cannot by itself confirm route ID zero.
	selected := -1
	if st.Node.Running {
		id, found := list.groupRoutes[st.Node.GroupID]
		if !found {
			return out, p
		}
		if id >= 0 {
			out.GroupRouteID = &id
			selected = id
		}
	}
	active, used := -1, -1
	for _, r := range list.items {
		if r.Active {
			if active != -1 {
				return out, issue(InvalidResponse)
			}
			active = r.ID
		}
		if r.InUse {
			if used != -1 {
				return out, issue(InvalidResponse)
			}
			used = r.ID
		}
	}
	if used != st.Node.RouteID || used < 0 || active < 0 {
		return out, p
	}
	if selected >= 0 && used == selected {
		out.Source = "group"
	} else if selected < 0 && used == active {
		out.Source = "global"
	}
	return out, p
}

func (state *RouteState) active(id int) bool {
	return slices.ContainsFunc(state.Routes, func(r Route) bool { return r.ID == id && r.Active })
}

func (s *Session) SetRoute(ctx context.Context, id int) (RouteChange, Issue) {
	if id < 0 {
		return RouteChange{}, issue(throne.CodeBadRequest)
	}
	return write(s, ctx, intent{op: "route", id: id}, func(ctx context.Context) (RouteChange, Issue) {
		before, p := s.routeState(ctx)
		c := RouteChange{Current: before}
		switch {
		case p.Code != "":
			return c, p
		case transitioning(*before.Node):
			return c, issue(sidecar.Busy)
		case !listedRoute(before.Routes, id):
			return c, notFound(issue(throne.CodeNotFound), false, Issue{})
		case before.active(id):
			if before.Source == "unknown" {
				return c, issue(Unconfirmed)
			}
			return c, Issue{}
		}
		_, p = submit(s, ctx, func(ctx context.Context) (*throne.Status, error) {
			return s.api.SetRoute(ctx, id)
		})
		if p.Code == sidecar.StaleGeneration {
			return RouteChange{}, p
		}
		check, cancel := s.verification()
		defer cancel()
		c.Current, c.Readback = s.routeState(check)
		after := c.Current
		if p.Code == throne.CodeNotFound && after.Routes != nil {
			p = notFound(p, listedRoute(after.Routes, id), Issue{})
		}
		if r := verified(p, c.Readback); r.Code != "" {
			return c, r
		}
		if transitioning(*after.Node) {
			return c, issue(Pending)
		}
		if !after.active(id) || after.Source == "unknown" || !sameProfile(*before.Node, *after.Node) ||
			before.GroupRouteID != nil && (after.GroupRouteID == nil || *after.GroupRouteID != *before.GroupRouteID) {
			return c, issue(Unconfirmed)
		}
		return c, Issue{}
	})
}
