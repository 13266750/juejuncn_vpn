package host

import (
	"slices"

	"github.com/13266750/juejuncn_vpn/internal/business"
	"github.com/13266750/juejuncn_vpn/internal/sidecar"
)

// A nil Data means that the call produced no publishable evidence. In
// particular, an Issue does not imply that a mutation had no effect.
type Result[T any] struct {
	Generation string `json:"generation"`
	RequestID  uint64 `json:"requestId"`
	Data       *T     `json:"data"`
	Issue      Issue  `json:"issue"`
}

var preparing = Issue{Code: "preparing", Hint: "正在等待业务快照，请稍候。"}
var superseded = Issue{Code: "superseded", Hint: "已有更新的请求，请以最新结果为准。"}

func knownCode(c sidecar.Code) bool {
	switch c {
	case "", business.Pending, business.Partial, business.Confirm, business.InvalidResponse,
		business.FirstUpdateFailed, business.UpdateFailed, business.Unconfirmed,
		business.BackupFailed, business.BackupWriteFailed, business.BackupCleanupUnconfirmed,
		business.ArchiveTooLarge, business.ArchiveInvalid, business.UploadFailed, business.BadOffset,
		business.InspectFailed, business.ApplyFailed, business.RestoreNotReady, business.RestoreAlreadyApplied,
		business.PartUnavailable,
		sidecar.StaleGeneration, sidecar.Busy, sidecar.Canceled, sidecar.TimedOut, sidecar.Unreachable,
		sidecar.Refused, sidecar.Forbidden, sidecar.Conflict, sidecar.APIProblem, sidecar.APIStarting,
		sidecar.NeedsPrivileges, sidecar.Exiting, sidecar.Restarting, sidecar.Unsupported, sidecar.NotHeadless,
		sidecar.CoreDown, sidecar.InvalidStatus, sidecar.DegradedState, sidecar.Unhealthy,
		"bad_request", "not_found", "no_profiles", "group_archived", "subscription_group", "not_subscription",
		"last_group", "nothing_imported", "fetch_failed", "stats_disabled", "superseded", "editing",
		"geo_assets_missing", "kill_switch_inactive", "kill_switch_blocked", "tun_conflict", "tun_failed",
		business.TunUnknown, business.TunUnavailable, business.KillSwitchFailed, "strict_route_unavailable",
		"invalid_route", "system_proxy_unsupported", "mixed_inbound_disabled",
		"build_failed", "start_failed", "internal", "object_missing", "endpoint_unavailable":
		return true
	}
	return knownCoreCode(string(c))
}

func businessIssue(p business.Issue) Issue {
	if p.Code == "" {
		return Issue{}
	}
	if !knownCode(p.Code) {
		return issue(sidecar.Problem{Code: sidecar.APIProblem})
	}
	if !knownCode(p.Detail) {
		p.Detail = ""
	}
	if p.Status < 400 || p.Status > 599 {
		p.Status = 0
	}
	out := issue(sidecar.Problem{Code: p.Code, Detail: p.Detail, Status: p.Status, Retryable: p.Retryable})
	out.Hint = p.LocalHint()
	// Two short M2 host messages are intentionally more specific than
	// their general business codes. No pattern match on free-form text.
	if p.Code == "not_found" && p.Detail == "object_missing" && p.Hint == "最新列表已没有此项。" ||
		p.Code == "bad_request" && p.Hint == "请选择普通组，并仅填写一种导入来源。" {
		out.Hint = p.Hint
	}
	return out
}

// Explicit host projections. Structural conversions below fail to compile
// if a business type grows a new (possibly private) field.
type Node struct {
	State         string `json:"state"`
	Running       bool   `json:"running"`
	HasProfile    bool   `json:"hasProfile"`
	ProfileID     int    `json:"profileId"`
	GroupID       int    `json:"groupId"`
	LastProfileID int    `json:"lastProfileId"`
	RouteID       int    `json:"routeId"`
	TUN           bool   `json:"tun"`
	SystemProxy   bool   `json:"systemProxy"`
	KillSwitch    string `json:"killSwitch"`
	RestartNeeded bool   `json:"restartNeeded"`
}

type Group struct {
	ID           int    `json:"id"`
	Name         string `json:"name"`
	Subscription bool   `json:"subscription"`
	Archived     bool   `json:"archived"`
	ProfileCount int    `json:"profileCount"`
	UpdatedAtSec int64  `json:"updatedAtSec"`
	RouteID      int    `json:"routeId"`
	ImportRoute  bool   `json:"importRoute"`
}

type Profile struct {
	ID                 int    `json:"id"`
	GroupID            int    `json:"groupId"`
	Name               string `json:"name"`
	Type               string `json:"type"`
	Running            bool   `json:"running"`
	LatencyMS          int    `json:"latencyMs"`
	LatencyAtSec       int64  `json:"latencyAtSec"`
	LatencyState       string `json:"latencyState"`
	DownloadBitsPerSec int64  `json:"downloadBitsPerSec"`
	UploadBitsPerSec   int64  `json:"uploadBitsPerSec"`
}

type Filter struct {
	GroupID *int   `json:"groupId,omitempty"`
	IDs     []int  `json:"ids,omitempty"`
	Name    string `json:"name,omitempty"`
}

type Job struct {
	ID            int       `json:"id"`
	Kind          string    `json:"kind"`
	State         string    `json:"state"`
	ProfileIDs    []int     `json:"profileIds"`
	StartedAtSec  int64     `json:"startedAtSec"`
	FinishedAtSec int64     `json:"finishedAtSec"`
	Results       []Profile `json:"results,omitempty"`
}

type Rates struct {
	UpBytesPerSec   int64 `json:"upBytesPerSec"`
	DownBytesPerSec int64 `json:"downBytesPerSec"`
}
type LiveStats struct {
	Proxy        Rates `json:"proxy"`
	Direct       Rates `json:"direct"`
	SampledAtSec int64 `json:"sampledAtSec"`
}
type Usage struct {
	ProfileID int   `json:"profileId"`
	UpBytes   int64 `json:"upBytes"`
	DownBytes int64 `json:"downBytes"`
}
type Traffic struct {
	FromSec int64   `json:"fromSec"`
	ToSec   int64   `json:"toSec"`
	Items   []Usage `json:"items"`
}
type Connections struct {
	Running     bool         `json:"running"`
	UpdatedAtMS int64        `json:"updatedAtMs"`
	MayBeStale  bool         `json:"mayBeStale"`
	AtLimit     bool         `json:"atLimit"`
	Items       []Connection `json:"items"`
}
type Connection struct {
	ID          string `json:"id"`
	CreatedAtMS int64  `json:"createdAtMs"`
	ClosedAtMS  int64  `json:"closedAtMs"`
	Network     string `json:"network"`
	Protocol    string `json:"protocol"`
	UpBytes     int64  `json:"upBytes"`
	DownBytes   int64  `json:"downBytes"`
	Rates       Rates  `json:"rates"`
}

type Impact struct {
	Generation      string `json:"generation"`
	DeleteGroup     bool   `json:"deleteGroup"`
	GroupID         int    `json:"groupId"`
	ProfileIDs      []int  `json:"profileIds"`
	RouteID         int    `json:"routeId"`
	ImportRoute     bool   `json:"importRoute"`
	RunningID       int    `json:"runningId"`
	StopsRunning    bool   `json:"stopsRunning"`
	MayAffectRoutes bool   `json:"mayAffectRoutes"`
}
type Update struct {
	GroupID int    `json:"groupId"`
	State   string `json:"state"`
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

// Null means read failed. [] means that emptiness was verified.
type Catalog struct {
	Groups   []Group   `json:"groups"`
	Profiles []Profile `json:"profiles"`
	Node     *Node     `json:"node"`
}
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

func mapped[A, B any](src []A, project func(A) B) []B {
	dst := make([]B, len(src))
	for i, v := range src {
		dst[i] = project(v)
	}
	return dst
}
func groups(src []business.Group) []Group {
	return mapped(src, func(g business.Group) Group { return Group(g) })
}
func profiles(src []business.Profile) []Profile {
	return mapped(src, func(p business.Profile) Profile { return Profile(p) })
}

func jobView(j business.Job) Job {
	return Job{
		ID: j.ID, Kind: j.Kind, State: j.State, ProfileIDs: append([]int{}, j.ProfileIDs...),
		StartedAtSec: j.StartedAtSec, FinishedAtSec: j.FinishedAtSec, Results: profiles(j.Results),
	}
}
func liveView(l business.LiveStats) LiveStats {
	return LiveStats{Proxy: Rates(l.Proxy), Direct: Rates(l.Direct), SampledAtSec: l.SampledAtSec}
}
func connectionsView(c business.Connections) Connections {
	return Connections{Running: c.Running, UpdatedAtMS: c.UpdatedAtMS, MayBeStale: c.MayBeStale, AtLimit: c.AtLimit,
		Items: mapped(c.Items, func(v business.Connection) Connection {
			return Connection{
				ID: v.ID, CreatedAtMS: v.CreatedAtMS, ClosedAtMS: v.ClosedAtMS,
				Network: v.Network, Protocol: v.Protocol, UpBytes: v.UpBytes,
				DownBytes: v.DownBytes, Rates: Rates(v.Rates),
			}
		})}
}

func changeView(g string, c business.Change) Change {
	out := Change{Created: c.Created, RemovedIDs: slices.Clone(c.RemovedIDs), Readback: businessIssue(c.Readback)}
	if c.Group != nil {
		v := Group(*c.Group)
		out.Group = &v
	}
	if c.Import != nil {
		v := ImportReport(*c.Import)
		out.Import = &v
	}
	out.Updates = mapped(c.Updates, func(u business.Update) Update {
		return Update{GroupID: u.GroupID, State: u.State, Added: u.Added, Updated: u.Updated, Removed: u.Removed, Kept: u.Kept, Issue: businessIssue(u.Issue)}
	})
	if a := c.Impact; a != nil {
		out.Impact = &Impact{
			Generation: g, DeleteGroup: a.DeleteGroup, GroupID: a.GroupID,
			ProfileIDs: append([]int{}, a.ProfileIDs...), RouteID: a.RouteID, ImportRoute: a.ImportRoute,
			RunningID: a.RunningID, StopsRunning: a.StopsRunning, MayAffectRoutes: a.MayAffectRoutes,
		}
	}
	if r := c.Current; r != nil {
		out.Current = &Catalog{}
		if r.Groups != nil {
			out.Current.Groups = groups(r.Groups)
		}
		if r.Profiles != nil {
			out.Current.Profiles = profiles(r.Profiles)
		}
		if r.Node != nil {
			v := Node(*r.Node)
			out.Current.Node = &v
		}
	}
	return out
}
