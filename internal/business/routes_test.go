package business

import (
	"context"
	"slices"
	"testing"

	"github.com/13266750/juejuncn_vpn/internal/sidecar"
	throne "github.com/throneproj/Throne-api"
)

func routeFixture(t *testing.T) (*Session, *fake) {
	t.Helper()
	s, f := setup(t)
	f.routes = []throne.Route{
		{ID: 7, Name: "全局", Kind: throne.RouteKindRules, Active: true, InUse: true, SourceGroupID: -1},
		{ID: 0, Name: "其他", Kind: throne.RouteKindRemote, SourceGroupID: 0},
	}
	f.status = running(5, 0)
	f.status.Route = f.routes[0]
	return s, f
}

func chooseRoute(f *fake) {
	f.routes[0].Active = false
	f.routes[1].Active = true
	if f.status.Profile == nil || f.groups[0].RouteID == -1 || f.groups[0].RouteID == f.routes[1].ID {
		f.routes[0].InUse = false
		f.routes[1].InUse = true
		f.status.Route = f.routes[1]
	} else {
		f.status.Route = f.routes[0]
	}
}

func TestRouteSummariesKeepSourceSeparateFromOverrides(t *testing.T) {
	s, f := routeFixture(t)
	m := marker()
	f.routes[1].Name = sourceURL(m)
	f.routes = append(f.routes, throne.Route{ID: 3, Name: "普通", Kind: m, SourceGroupID: -1})
	f.groups = append(f.groups, throne.Group{ID: 2, RouteID: 0}, throne.Group{ID: 3, RouteID: 0})
	rows, p := s.Routes(t.Context())
	check(t, p, "")
	if len(rows) != 3 || rows[0].ID != 7 || rows[0].SubscriptionManaged || !rows[0].Active || !rows[0].InUse ||
		rows[0].GroupIDs == nil || rows[1].SourceGroupID != 0 || !rows[1].SubscriptionManaged || !rows[1].Remote ||
		!slices.Equal(rows[1].GroupIDs, []int{2, 3}) || rows[2].Kind != "unknown" {
		t.Fatal("source group, order or independent selections lost")
	}
	f.detail = func(id int) (*throne.RouteDetail, error) {
		return &throne.RouteDetail{ID: id, Name: sourceURL(m), Kind: throne.RouteKindRemote, SourceGroupID: 0, RemoteURL: m,
			RemoteUpdatedAt: 123, AutoUpdate: true, RawRoute: m, PreventModifications: true,
			Rules: []throne.RouteRule{{Type: throne.RuleCustom, Name: m, Attributes: map[string]any{m: m}},
				{Type: "simple_address_proxy", Disabled: true}, {Type: throne.RuleEndpoint}, {Type: m}},
			CustomDNS: true, DNS: &throne.RouteDNS{RemoteDNS: m, DirectDNS: m, DNSFinalOut: m, EnableDNSRouting: true, FakeDNS: true}}, nil
	}
	d, p := s.RouteDetail(t.Context(), 0)
	check(t, p, "")
	if !d.Route.Remote || !d.Route.SubscriptionManaged || !d.AutoUpdate || d.RemoteUpdatedAtSec != 123 || !d.HasRaw || !d.PreventModifications ||
		d.RuleCount != 4 || d.CustomRules != 1 || d.DisabledRules != 1 || d.SimpleRules != 1 || d.OtherRules != 1 || d.EndpointRules != 1 ||
		!d.CustomDNS || !d.DNS.HasRemote || !d.DNS.HasDirect || !d.DNS.Routing || d.DNS.Final != "unknown" || !d.DNS.FakeDNS {
		t.Fatal("incomplete restricted detail")
	}
	f.detail = func(id int) (*throne.RouteDetail, error) {
		return &throne.RouteDetail{ID: id, Kind: throne.RouteKindRaw, SourceGroupID: -1, RawRoute: m, DNS: &throne.RouteDNS{DNSFinalOut: "direct"}}, nil
	}
	raw, p := s.RouteDetail(t.Context(), 3)
	check(t, p, "")
	if raw.DNS.Final != "direct" || !raw.HasRaw || raw.Route.Remote || raw.Route.Kind != "raw" {
		t.Fatal("raw summary")
	}
	private(t, m, rows, d, raw)
}

func TestRouteSelectionAndReadback(t *testing.T) {
	for _, mode := range []string{"global", "override", "same-id-override", "idle"} {
		t.Run(mode, func(t *testing.T) {
			s, f := routeFixture(t)
			expected := 0
			source := "global"
			switch mode {
			case "override":
				f.groups[0].RouteID = 7
				expected, source = 7, "group"
			case "same-id-override":
				f.groups[0].RouteID = 0
				f.routes[0].InUse, f.routes[1].InUse = false, true
				f.status.Route = f.routes[1]
				source = "group"
			case "idle":
				f.status = idle()
				f.status.Route = f.routes[0]
			}
			initial := f.groups[0]
			f.setRoute = func(id int) (*throne.Status, error) {
				if id != 0 {
					t.Fatal("wrong global ID")
				}
				chooseRoute(f)
				// The SDK reply is an intermediate status, not the final evidence.
				accepted := idle()
				accepted.State = throne.StateConnecting
				return accepted, nil
			}
			c, p := s.SetRoute(t.Context(), 0)
			check(t, p, "")
			if c.Readback.Code != "" || !c.Current.Routes[1].Active || c.Current.Routes[1].InUse != (expected == 0) ||
				c.Current.Source != source || c.Current.Node.RouteID != expected || f.groups[0] != initial ||
				f.routeReads != 2 || f.groupReads != 2 || f.statusReads != 2 || f.routeWrites != 1 {
				t.Fatal("global choice, group selection or independent readback")
			}
			if source == "group" && (c.Current.GroupRouteID == nil || *c.Current.GroupRouteID != expected) {
				t.Fatal("override not attributed")
			}
			_, p = s.SetRoute(t.Context(), 0)
			check(t, p, "")
			if f.routeWrites != 1 {
				t.Fatal("repeated active route")
			}
		})
	}
}

func TestSetRoutePendingFailureAndInconsistentReadbacks(t *testing.T) {
	for mode, want := range map[string]sidecar.Code{
		"switching": Pending, "busy": sidecar.Busy, "timeout": sidecar.TimedOut, "invalid": throne.CodeInvalidRoute,
		"unchanged": Unconfirmed, "wrongUse": Unconfirmed, "wrongStatus": Unconfirmed, "lostProfile": Unconfirmed,
		"missingGroup": Unconfirmed, "missingRoute": Unconfirmed, "null": InvalidResponse, "lostList": Unconfirmed,
		"lostStatus": Unconfirmed, "notFound": throne.CodeNotFound, "duplicate": Unconfirmed, "overrideChanged": Unconfirmed,
	} {
		t.Run(mode, func(t *testing.T) {
			s, f := routeFixture(t)
			if mode == "overrideChanged" {
				f.groups[0].RouteID = 7
			}
			f.setRoute = func(int) (*throne.Status, error) {
				switch mode {
				case "busy":
					return nil, reject(throne.CodeBusy, 409)
				case "invalid":
					return nil, reject(throne.CodeInvalidRoute, 422)
				case "notFound":
					return nil, reject(throne.CodeNotFound, 404)
				case "unchanged":
					return idle(), nil
				case "null":
					return nil, nil
				case "overrideChanged":
					f.groups[0].RouteID = -1
				}
				chooseRoute(f)
				switch mode {
				case "timeout":
					return nil, context.DeadlineExceeded
				case "switching":
					f.status.State = throne.StateConnecting
				case "wrongUse":
					f.routes[1].InUse = false
				case "wrongStatus":
					f.status.Route = f.routes[0]
				case "missingRoute":
					f.status.Route = throne.Route{}
				case "lostProfile":
					f.status = idle()
					f.status.Route = f.routes[1]
				case "missingGroup":
					f.groups = nil
				case "duplicate":
					f.routes[0].Active = true
				case "lostList":
					f.routesFn = func(context.Context) ([]throne.Route, error) { return nil, reject(throne.CodeForbidden, 403) }
				case "lostStatus":
					f.statusFn = func(context.Context) (*throne.Status, error) { return nil, context.DeadlineExceeded }
				}
				return f.status, nil
			}
			c, p := s.SetRoute(t.Context(), 0)
			check(t, p, want)
			if p.Retryable || f.routeWrites != 1 || f.routeReads != 2 || f.statusReads != 2 || c.Current == nil {
				t.Fatal("mutation replay or lost verification")
			}
			switch mode {
			case "timeout":
				if !c.Current.Routes[1].Active {
					t.Fatal("lost evidence on timeout")
				}
			case "lostList":
				if c.Current.Routes != nil || c.Current.Node == nil || c.Readback.Code != sidecar.Forbidden {
					t.Fatal("lost independent node")
				}
			case "lostStatus":
				if c.Current.Routes == nil || c.Current.Node != nil || c.Readback.Code != sidecar.TimedOut {
					t.Fatal("lost independent list")
				}
			case "notFound":
				if p.Detail != "endpoint_unavailable" {
					t.Fatal("lost route list evidence")
				}
			}
		})
	}
}

func TestRouteGuardsAndMalformedObjects(t *testing.T) {
	s, f := routeFixture(t)
	_, p := s.SetRoute(t.Context(), -1)
	check(t, p, throne.CodeBadRequest)
	_, p = s.RouteDetail(t.Context(), -1)
	check(t, p, throne.CodeBadRequest)
	_, p = s.SetRoute(t.Context(), 42)
	check(t, p, throne.CodeNotFound)
	f.detail = func(int) (*throne.RouteDetail, error) { return nil, reject(throne.CodeNotFound, 404) }
	_, p = s.RouteDetail(t.Context(), 42)
	if p.Detail != "object_missing" {
		t.Fatal("missing route")
	}
	f.detail = func(int) (*throne.RouteDetail, error) { return &throne.RouteDetail{ID: 1}, nil }
	_, p = s.RouteDetail(t.Context(), 0)
	check(t, p, InvalidResponse)
	f.detail = func(int) (*throne.RouteDetail, error) { return nil, throne.ErrRejected }
	_, p = s.RouteDetail(t.Context(), 0)
	check(t, p, sidecar.Refused)
	f.status.State = throne.StateStopping
	_, p = s.SetRoute(t.Context(), 0)
	check(t, p, sidecar.Busy)
	f.groupsFn = func() ([]throne.Group, error) { return nil, reject(throne.CodeForbidden, 403) }
	rows, p := s.Routes(t.Context())
	check(t, p, sidecar.Forbidden)
	if len(rows) != 2 || rows[0].GroupIDs != nil {
		t.Fatal("group data invented")
	}
	f.groupsFn = func() ([]throne.Group, error) { s.revision.Add(1); return f.groups, nil }
	rows, p = s.Routes(t.Context())
	check(t, p, throne.CodeSuperseded)
	if rows != nil {
		t.Fatal("mixed revisions")
	}
	f.groupsFn = nil
	f.groups = append(f.groups, f.groups[0])
	_, p = s.Routes(t.Context())
	check(t, p, InvalidResponse)
	f.routes = append(f.routes, f.routes[0])
	_, p = s.Routes(t.Context())
	check(t, p, InvalidResponse)
}

func TestRouteUnknownEffectiveStatusAndLateGroupRead(t *testing.T) {
	s, f := routeFixture(t)
	f.routes[1].InUse = true
	_, p := s.SetRoute(t.Context(), 0)
	check(t, p, InvalidResponse)
	f.routes[1].InUse = false
	f.status.Route = throne.Route{}
	c, p := s.SetRoute(t.Context(), 7)
	check(t, p, Unconfirmed)
	if c.Current.Source != "unknown" || c.Current.RouteKnown || f.routeWrites != 0 {
		t.Fatal("null route mistaken for ID zero")
	}
	f.groupsFn = func() ([]throne.Group, error) {
		f.view.Generation++
		return f.groups, nil
	}
	list, p := s.Routes(t.Context())
	check(t, p, sidecar.StaleGeneration)
	if list != nil {
		t.Fatal("group read crossed lease boundary")
	}
}
