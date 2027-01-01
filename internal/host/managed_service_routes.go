package host

import (
	"context"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/catalog"
	"github.com/13266750/juejuncn_vpn/internal/engine"
	"github.com/13266750/juejuncn_vpn/internal/render"
)

// A positive index reuses a predicate from this profile at expectedRevision.
// The bound view never exposes the old domain or network.
type RuleInput struct {
	Index  int    `json:"index"`
	Match  string `json:"match"`
	Value  string `json:"value"`
	Target string `json:"target"`
}
type RuleView struct {
	Index  int    `json:"index"`
	Match  string `json:"match"`
	Target string `json:"target"`
}
type RouteView struct {
	ProfileID  string       `json:"profileId"`
	Revision   uint64       `json:"revision"`
	Rules      []RuleView   `json:"rules"`
	Final      string       `json:"final"`
	Compatible uint8        `json:"compatible"`
	Warning    ManagedIssue `json:"warning"`
}
type RoutePreview struct {
	ID            string    `json:"id"`
	ExpiresAt     time.Time `json:"expiresAt"`
	PreviousCount int       `json:"previousCount"`
	Routes        RouteView `json:"routes"`
}

func managedRouteView(a catalog.Snapshot, i int) RouteView {
	p := a.Profiles[i]
	out := RouteView{ProfileID: p.ID, Revision: p.Routes.Revision, Final: p.Routes.Final}
	for n, rule := range p.Routes.Rules {
		out.Rules = append(out.Rules, RuleView{n + 1, rule.Match, rule.Target})
	}
	// Compute the intersection only. Release and network readiness are verified
	// separately by PreviewApply, never inferred from the format mask.
	summary, e := render.Recommend(a, render.Options{ProfileID: p.ID, UDPAvailable: true})
	out.Compatible = uint8(summary.Compatible)
	if e != nil && e.Code != "version_unverified" {
		out.Warning = publicIssue(managedIssue(e.Code))
	}
	return out
}
func (s *ManagedService) Routes(r ManagedRequest, profileID string) ManagedResult[RouteView] {
	return readManaged(s, r, func(a catalog.Snapshot) (RouteView, Issue) {
		i := profileIndex(a, profileID)
		if i < 0 {
			return RouteView{}, managedIssue("invalid_reference")
		}
		return managedRouteView(a, i), Issue{}
	})
}
func (s *ManagedService) PreviewRoutes(ctx context.Context, r ManagedRequest, profileID string, rules []RuleInput, final string) ManagedResult[RoutePreview] {
	return managedCall(s, r, func(m *ManagedCoordinator) (out RoutePreview, issue Issue) {
		j, p := m.begin(ctx, r.cursor(), "preview_routes")
		if p.Code != "" {
			return out, p
		}
		defer m.finish(j, &issue)
		a, p := m.loadManaged(j)
		if p.Code != "" {
			return out, p
		}
		i := profileIndex(a, profileID)
		if i < 0 {
			return out, managedIssue("invalid_reference")
		}
		if len(rules) > catalog.MaxRules {
			return out, managedIssue("input_limit")
		}
		profile := &a.Profiles[i]
		old := profile.Routes.Rules
		next := make([]catalog.Rule, len(rules))
		for n, v := range rules {
			if v.Index != 0 {
				if v.Index < 1 || v.Index > len(old) || v.Value != "" {
					return out, managedIssue("invalid_reference")
				}
				original := old[v.Index-1]
				if v.Match != "" && v.Match != original.Match {
					return out, managedIssue("invalid_reference")
				}
				next[n] = catalog.Rule{Match: original.Match, Value: original.Value, Target: v.Target}
			} else {
				value, ok := catalog.NormalizeRule(v.Match, v.Value)
				if !ok {
					return out, managedIssue("unsupported_field")
				}
				next[n] = catalog.Rule{Match: v.Match, Value: value, Target: v.Target}
			}
		}
		a.Revision++
		profile.Revision, profile.Routes.Revision = a.Revision, a.Revision
		profile.Routes.Rules, profile.Routes.Final = next, final
		if e := a.Validate(); e != nil {
			return out, managedIssue(e.Code)
		}
		out = RoutePreview{ID: j.id, ExpiresAt: m.opts.Now().Add(time.Minute), PreviousCount: len(old), Routes: managedRouteView(a, i)}
		if out.Routes.Warning.Code != "" {
			return RoutePreview{}, managedIssue(out.Routes.Warning.Code)
		}
		return out, m.publish(j, &managedPreview{action: "routes", expires: out.ExpiresAt, candidate: &a})
	})
}
func (s *ManagedService) SaveRoutes(ctx context.Context, r ManagedRequest, previewID string) ManagedResult[bool] {
	return managedChange(s, r, func(m *ManagedCoordinator) Issue { return m.commitCandidate(ctx, r.cursor(), previewID, "routes") })
}

type ManagedSettings struct {
	HTTP     int    `json:"http"`
	SOCKS    int    `json:"socks"`
	ClashAPI int    `json:"clashApi"`
	Stats    int    `json:"stats"`
	DNS      string `json:"dns"`
	LogLevel string `json:"logLevel"`
	Observe  bool   `json:"observe"`
}

func (s *ManagedService) Settings(r ManagedRequest) ManagedResult[ManagedSettings] {
	return readManaged(s, r, func(a catalog.Snapshot) (ManagedSettings, Issue) {
		v := a.Settings
		return ManagedSettings{v.Ports.HTTP, v.Ports.SOCKS, v.Ports.ClashAPI, v.Ports.Stats, v.DNS, v.LogLevel, v.Observe}, Issue{}
	})
}
func (s *ManagedService) SaveSettings(ctx context.Context, r ManagedRequest, input ManagedSettings) ManagedResult[bool] {
	return editManaged(ctx, s, r, func(a *catalog.Snapshot) Issue {
		a.Settings.Ports = engine.Ports{HTTP: input.HTTP, SOCKS: input.SOCKS, ClashAPI: input.ClashAPI, Stats: input.Stats}
		a.Settings.DNS, a.Settings.LogLevel, a.Settings.Observe = input.DNS, input.LogLevel, input.Observe
		return Issue{}
	})
}
