package host

import (
	"slices"

	"github.com/13266750/juejuncn_vpn/internal/business"
	"github.com/13266750/juejuncn_vpn/internal/sidecar"
)

// A missing list is unknown. Never turn a failed read into verified emptiness.
func optionalList[A, B any](in []A, project func(A) B) []B {
	if in == nil {
		return nil
	}
	return mapped(in, project)
}

func nodeCopy(in *sidecar.Node) *Node {
	if in == nil {
		return nil
	}
	n := Node(*in)
	return &n
}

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
type RouteDNS struct {
	HasRemote bool   `json:"hasRemote"`
	HasDirect bool   `json:"hasDirect"`
	Final     string `json:"final"`
	Routing   bool   `json:"routing"`
	FakeDNS   bool   `json:"fakeDns"`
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
type RouteState struct {
	Routes       []Route `json:"routes"`
	Node         *Node   `json:"node,omitempty"`
	RouteKnown   bool    `json:"routeKnown"`
	Source       string  `json:"source"`
	GroupRouteID *int    `json:"groupRouteId,omitempty"`
}
type RouteChange struct {
	Current  *RouteState `json:"current,omitempty"`
	Readback Issue       `json:"readback"`
}

func routeView(in business.Route) Route {
	r := Route(in)
	r.GroupIDs = slices.Clone(r.GroupIDs)
	return r
}
func detailView(in business.RouteDetail) RouteDetail {
	d := RouteDetail{Route: routeView(in.Route), RuleCount: in.RuleCount, DisabledRules: in.DisabledRules,
		CustomRules: in.CustomRules, SimpleRules: in.SimpleRules, EndpointRules: in.EndpointRules, OtherRules: in.OtherRules,
		HasRaw: in.HasRaw, PreventModifications: in.PreventModifications, AutoUpdate: in.AutoUpdate,
		RemoteUpdatedAtSec: in.RemoteUpdatedAtSec, CustomDNS: in.CustomDNS}
	if in.DNS != nil {
		dns := RouteDNS(*in.DNS)
		d.DNS = &dns
	}
	return d
}
func routeChangeView(in business.RouteChange) RouteChange {
	out := RouteChange{Readback: businessIssue(in.Readback)}
	if v := in.Current; v != nil {
		out.Current = &RouteState{Routes: optionalList(v.Routes, routeView), Node: nodeCopy(v.Node),
			RouteKnown: v.RouteKnown, Source: v.Source, GroupRouteID: v.GroupRouteID}
	}
	return out
}

type Setting struct {
	Key        string   `json:"key"`
	Kind       string   `json:"kind"`
	Editable   bool     `json:"editable"`
	Effect     string   `json:"effect"`
	Min        int      `json:"min"`
	Max        int      `json:"max"`
	AllowZero  bool     `json:"allowZero"`
	Options    []string `json:"options,omitempty"`
	Valid      bool     `json:"valid"`
	Number     *int     `json:"number,omitempty"`
	Bool       *bool    `json:"bool,omitempty"`
	Choice     string   `json:"choice,omitempty"`
	Configured *bool    `json:"configured,omitempty"`
}
type SettingsChange struct {
	Changed       []string  `json:"changed"`
	RestartNeeded bool      `json:"restartNeeded"`
	Current       []Setting `json:"current"`
	Node          *Node     `json:"node,omitempty"`
	Readback      Issue     `json:"readback"`
}

func settingView(in business.Setting) Setting {
	v := Setting(in)
	v.Options = slices.Clone(v.Options)
	return v
}
func settingsChangeView(in business.SettingsChange) SettingsChange {
	return SettingsChange{Changed: slices.Clone(in.Changed), RestartNeeded: in.RestartNeeded,
		Current: optionalList(in.Current, settingView), Node: nodeCopy(in.Node), Readback: businessIssue(in.Readback)}
}

type GeoAsset struct {
	Name         string `json:"name"`
	Present      bool   `json:"present"`
	SizeBytes    int64  `json:"sizeBytes"`
	UpdatedAtSec int64  `json:"updatedAtSec"`
}
type GeoFileResult struct {
	Name  string `json:"name"`
	State string `json:"state"`
	Issue Issue  `json:"issue"`
}
type GeoChange struct {
	Downloading bool            `json:"downloading"`
	Files       []GeoFileResult `json:"files"`
	Current     []GeoAsset      `json:"current"`
	Readback    Issue           `json:"readback"`
}

func geoView(in business.GeoAsset) GeoAsset {
	if in.Name != "geoip.dat" && in.Name != "geosite.dat" {
		return GeoAsset{}
	}
	return GeoAsset(in)
}
func geoChangeView(in business.GeoChange) GeoChange {
	return GeoChange{Downloading: in.Downloading, Readback: businessIssue(in.Readback), Current: optionalList(in.Current, geoView),
		Files: optionalList(in.Files, func(v business.GeoFileResult) GeoFileResult {
			if (v.Name != "geoip.dat" && v.Name != "geosite.dat") || (v.State != "failed" && v.State != "downloaded" && v.State != "skipped") {
				return GeoFileResult{Issue: businessIssue(business.Issue{Code: business.InvalidResponse})}
			}
			return GeoFileResult{Name: v.Name, State: v.State, Issue: businessIssue(v.Issue)}
		})}
}

type TunStatus struct {
	Node              Node   `json:"node"`
	Headless          bool   `json:"headless"`
	Core              bool   `json:"core"`
	Capability        string `json:"capability"`
	Conflict          bool   `json:"conflict"`
	EnableIssue       Issue  `json:"enableIssue"`
	Active            bool   `json:"active"`
	Degraded          string `json:"degraded"`
	KillSwitchCapable bool   `json:"killSwitchCapable"`
	KillSwitchError   string `json:"killSwitchError"`

	TUNPrivilegeWarning        bool `json:"tunPrivilegeWarning"`
	KillSwitchPrivilegeWarning bool `json:"killSwitchPrivilegeWarning"`
}
type TunChange struct {
	Current  *TunStatus `json:"current,omitempty"`
	Readback Issue      `json:"readback"`
}

func tunView(in business.TunStatus) TunStatus {
	v := TunStatus{Node: Node(in.Node), Headless: in.Headless, Core: in.Core, Capability: in.Capability,
		Conflict: in.Conflict, EnableIssue: businessIssue(in.EnableIssue), Active: in.Active,
		Degraded: in.Degraded, KillSwitchCapable: in.KillSwitchCapable, KillSwitchError: in.KillSwitchError,
		TUNPrivilegeWarning:        in.TUNPrivilegeWarning,
		KillSwitchPrivilegeWarning: in.KillSwitchPrivilegeWarning,
	}
	switch v.Capability {
	case "available", "unavailable":
	default:
		v.Capability = "unknown"
	}
	switch v.Degraded {
	case "", "core_gave_up", "core_unavailable", "kill_switch_failed", "api_unavailable",
		"tun_unavailable", "resume_suppressed", "vpn_auth_failed", "vpn_challenge_pending":
	default:
		v.Degraded = "unknown"
	}
	switch v.KillSwitchError {
	case "", "privilege", "unsupported", "config", "overridden", "tampered", "crash", "timeout", "internal":
	default:
		v.KillSwitchError = "unknown"
	}
	return v
}
func tunChangeView(in business.TunChange) TunChange {
	out := TunChange{Readback: businessIssue(in.Readback)}
	if in.Current != nil {
		v := tunView(*in.Current)
		out.Current = &v
	}
	return out
}
