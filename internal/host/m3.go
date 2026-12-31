package host

import (
	"context"
	"slices"

	"github.com/13266750/juejuncn_vpn/internal/business"
	"github.com/13266750/juejuncn_vpn/internal/sidecar"
)

func (s *Service) Routes(ctx context.Context, generation string, requestID uint64) Result[[]Route] {
	return invoke(s, ctx, generation, requestID, readRoutes, func(ctx context.Context, b *businessRun) ([]Route, business.Issue) {
		v, p := b.api.Routes(ctx)
		return optionalList(v, routeView), p
	})
}

func (s *Service) RouteDetail(ctx context.Context, generation string, requestID uint64, id int) Result[RouteDetail] {
	return invoke(s, ctx, generation, requestID, readRouteDetail, func(ctx context.Context, b *businessRun) (RouteDetail, business.Issue) {
		v, p := b.api.RouteDetail(ctx, id)
		return detailView(v), p
	})
}

func (s *Service) SetRoute(ctx context.Context, generation string, requestID uint64, id int) Result[RouteChange] {
	return invokeHost(s, ctx, generation, requestID, setRoute, func(ctx context.Context, b *businessRun) (RouteChange, Issue) {
		// A real switch can restart the profile. Do not dismantle the
		// working entry for an invalid selection or a no-op.
		if id >= 0 && s.ownsEntry() {
			routes, p := b.api.Routes(ctx)
			if p.Code != "" {
				return RouteChange{}, businessIssue(p)
			}
			i := slices.IndexFunc(routes, func(r business.Route) bool { return r.ID == id })
			if i < 0 {
				return RouteChange{}, businessIssue(business.Issue{Code: "not_found", Detail: "object_missing"})
			}
			if !routes[i].Active {
				if problem := s.releaseEntry(ctx, b); problem.Code != "" {
					return RouteChange{}, problem
				}
			}
		}
		v, p := b.api.SetRoute(ctx, id)
		return routeChangeView(v), businessIssue(p)
	})
}

func (s *Service) Settings(ctx context.Context, generation string, requestID uint64) Result[[]Setting] {
	return invoke(s, ctx, generation, requestID, readSettings, func(ctx context.Context, b *businessRun) ([]Setting, business.Issue) {
		v, p := b.api.Settings(ctx)
		return optionalList(v, settingView), p
	})
}

// Pass the complete JSON object to the business validator. Unknown keys and
// values of the wrong type must invalidate the entire batch.
func (s *Service) SetSettings(ctx context.Context, generation string, requestID uint64, changes map[string]any) Result[SettingsChange] {
	return invoke(s, ctx, generation, requestID, setSettings, func(ctx context.Context, b *businessRun) (SettingsChange, business.Issue) {
		v, p := b.api.SetSettings(ctx, changes)
		return settingsChangeView(v), p
	})
}

func (s *Service) GeoAssets(ctx context.Context, generation string, requestID uint64) Result[[]GeoAsset] {
	return invoke(s, ctx, generation, requestID, readGeo, func(ctx context.Context, b *businessRun) ([]GeoAsset, business.Issue) {
		v, p := b.api.GeoAssets(ctx)
		return optionalList(v, geoView), p
	})
}

func (s *Service) UpdateGeoAssets(ctx context.Context, generation string, requestID uint64, onlyMissing bool) Result[GeoChange] {
	return invoke(s, ctx, generation, requestID, updateGeo, func(ctx context.Context, b *businessRun) (GeoChange, business.Issue) {
		v, p := b.api.UpdateGeoAssets(ctx, onlyMissing)
		return geoChangeView(v), p
	})
}

func (s *Service) TunStatus(ctx context.Context, generation string, requestID uint64) Result[TunStatus] {
	return invoke(s, ctx, generation, requestID, readTun, func(ctx context.Context, b *businessRun) (TunStatus, business.Issue) {
		v, p := b.api.TunStatus(ctx)
		return tunView(v), p
	})
}

func enableProblem(v TunStatus) Issue {
	if v.EnableIssue.Code != "" {
		return v.EnableIssue
	}
	var code sidecar.Code
	switch {
	case !v.Headless:
		code = sidecar.NotHeadless
	case !v.Core:
		code = sidecar.CoreDown
	case v.Conflict:
		code = "tun_conflict"
	case v.Capability == "unknown":
		code = business.TunUnknown
	case v.Capability != "available":
		code = sidecar.NeedsPrivileges
	case v.Node.State != "running" && v.Node.State != "idle":
		code = sidecar.Busy
	case v.Degraded != "" || v.Node.KillSwitch == "failed":
		code = sidecar.DegradedState
	}
	return businessIssue(business.Issue{Code: code})
}

func (s *Service) SetTun(ctx context.Context, generation string, requestID uint64, enabled bool) Result[TunChange] {
	op := disableTun
	if enabled {
		op = enableTun
	}
	return invokeHost(s, ctx, generation, requestID, op, func(ctx context.Context, b *businessRun) (TunChange, Issue) {
		if enabled {
			raw, p := b.api.TunStatus(ctx)
			current := tunView(raw)
			var before TunChange
			if current.Node.State != "" {
				before.Current = &current
			}
			if p.Code != "" {
				return before, businessIssue(p)
			}
			if problem := enableProblem(current); problem.Code != "" {
				return before, problem
			}
			if problem := s.releaseEntry(ctx, b); problem.Code != "" {
				return before, problem
			}
		}
		v, p := b.api.SetTun(ctx, enabled)
		return tunChangeView(v), businessIssue(p)
	})
}
