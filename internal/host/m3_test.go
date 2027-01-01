package host

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/13266750/juejuncn_vpn/internal/business"
	"github.com/13266750/juejuncn_vpn/internal/sidecar"
)

func TestM3BindingProjectionsAndPartialEvidence(t *testing.T) {
	x := newM3(t, nil)
	ctx, g := t.Context(), x.g
	r := x.Routes(ctx, g, 10)
	if r.Generation != g || r.RequestID != 10 || r.Issue.Code != "" || len(*r.Data) != 2 ||
		(*r.Data)[0].GroupIDs[0] != 1 || !(*r.Data)[1].SubscriptionManaged {
		t.Fatal("routes")
	}
	(*r.Data)[0].GroupIDs[0] = 9
	if x.b.routes[0].GroupIDs[0] != 1 {
		t.Fatal("shared relation")
	}
	x.b.routeProblem = business.Issue{Code: sidecar.TimedOut}
	x.b.routes[0].GroupIDs = nil
	partial := x.Routes(ctx, g, 11)
	if partial.Data == nil || (*partial.Data)[0].GroupIDs != nil || partial.Issue.Code != "timeout" {
		t.Fatal("missing partial route list")
	}
	x.b.routeProblem = business.Issue{}
	d := x.RouteDetail(ctx, g, 12, 0).Data
	if d.Route.ID != 0 || d.RuleCount != 4 || d.DNS.Final != "direct" || !d.DNS.Routing || !d.HasRaw || d.RemoteUpdatedAtSec != 25 {
		t.Fatal("route detail")
	}
	initial := awaitFull(t, x.Service, g)
	change := x.SetRoute(ctx, g, 13, 0)
	if change.Issue.Code != "unconfirmed" || change.Issue.Detail != "invalid_route" || change.Issue.Retryable ||
		change.Data.Readback.Code != "invalid_route" || change.Data.Current.Source != "group" || !change.Data.Current.RouteKnown ||
		*change.Data.Current.GroupRouteID != 0 || change.Data.Current.Node.RouteID != 0 {
		t.Fatal("lost route evidence")
	}
	assertSafe(t, change)
	if got := awaitFull(t, x.Service, g); got.Changed.Routes <= initial.Changed.Routes || got.Changed.Status <= initial.Changed.Status ||
		got.Changed.RouteDetail <= initial.Changed.RouteDetail {
		t.Fatal("route changes not published")
	}

	settings := x.Settings(ctx, g, 14)
	if len(*settings.Data) != 2 || *(*settings.Data)[0].Number != 0 || *(*settings.Data)[1].Bool {
		t.Fatal("valid zero settings")
	}
	for _, raw := range []string{
		`{"test_timeout_ms":0,"discarded_input":false}`,
		`{"test_timeout_ms":0.5}`, `{"test_timeout_ms":"0"}`, `{"test_timeout_ms":null}`,
		`{"test_timeout_ms":0,"discarded_input":{"nested":[1,null]}}`,
	} {
		var in, want map[string]any
		if json.Unmarshal([]byte(raw), &in) != nil || json.Unmarshal([]byte(raw), &want) != nil {
			t.Fatal("input")
		}
		result := x.SetSettings(ctx, g, 15, in)
		if result.Issue.Code != "bad_request" || !reflect.DeepEqual(x.b.submitted, want) || result.Data.Changed != nil ||
			result.Data.Current != nil {
			t.Fatal("silently filtered or coerced input")
		}
		assertSafe(t, result)
	}
	changed := x.SetSettings(ctx, g, 16, map[string]any{business.SettingTestTimeoutMS: float64(0)})
	if changed.Issue.Code != "timeout" || changed.Issue.Retryable || changed.Data.Readback.Code != "api_unreachable" ||
		len(changed.Data.Current) != 2 || len(changed.Data.Changed) != 1 || !changed.Data.RestartNeeded || !changed.Data.Node.RestartNeeded {
		t.Fatal("settings evidence")
	}
	assertSafe(t, changed)
	if got := awaitFull(t, x.Service, g); !got.Node.RestartNeeded || got.Changed.Settings <= initial.Changed.Settings {
		t.Fatal("settings state lost")
	}

	assets := x.GeoAssets(ctx, g, 17)
	if len(x.b.geoFlags) != 0 || len(*assets.Data) != 2 || (*assets.Data)[0].SizeBytes != 17 || (*assets.Data)[1].Present {
		t.Fatal("geo inventory")
	}
	geo := x.UpdateGeoAssets(ctx, g, 18, true)
	if geo.Issue.Code != "partial" || geo.Issue.Retryable || geo.Data.Files[1].Issue.Code != "fetch_failed" ||
		geo.Data.Readback.Code != "api_error" || !geo.Data.Current[0].Present {
		t.Fatal("geo report")
	}
	assertSafe(t, geo)
	all := x.UpdateGeoAssets(ctx, g, 19, false)
	if all.Issue.Code != "pending" || !all.Data.Downloading || all.Data.Files != nil || all.Data.Current == nil ||
		!slices.Equal(x.b.geoFlags, []bool{true, false}) {
		t.Fatal("geo update replay or scope")
	}
	if geoView(business.GeoAsset{Name: "untrusted"}).Name != "" {
		t.Fatal("invalid file name")
	}
	assertSafe(t, geoChangeView(business.GeoChange{Files: []business.GeoFileResult{{Name: "untrusted", State: "untrusted"}}}))
}

func TestM3PrivilegeWarningsAreIndependentAndGenerationScoped(t *testing.T) {
	x := newM3(t, nil)
	x.f.change(func(v *sidecar.Snapshot) {
		v.Preflight.KillSwitchPrivilegeWarning = true
		v.Capabilities.KillSwitch = true
	})
	x.b.tun.KillSwitchPrivilegeWarning = true
	x.b.tun.KillSwitchCapable = true
	snap := x.GetSnapshot()
	st := x.TunStatus(t.Context(), x.g, 1)
	if !snap.ProtectionCapable || !snap.KillSwitchPrivilegeWarning || snap.TUNPrivilegeWarning ||
		st.Issue.Code != "" || st.Data.TUNPrivilegeWarning || !st.Data.KillSwitchPrivilegeWarning ||
		!st.Data.KillSwitchCapable || st.Data.Active || enableProblem(*st.Data).Code != "" {
		t.Fatal("protection warning changed TUN eligibility or capability")
	}
	x.f.change(func(v *sidecar.Snapshot) {
		v.Generation++
		v.Preflight = sidecar.Check{TUNPrivilegeWarning: true}
	})
	next := x.GetSnapshot()
	if next.Generation == snap.Generation || !next.TUNPrivilegeWarning || next.KillSwitchPrivilegeWarning {
		t.Fatal("warning carried into a different generation")
	}
}

func TestM3TunReadAndFailedReadback(t *testing.T) {
	x := newM3(t, nil)
	x.b.tunProblem = business.Issue{Code: business.KillSwitchFailed, Detail: "untrusted", Hint: "untrusted"}
	x.b.tun.EnableIssue = business.Issue{Code: sidecar.NeedsPrivileges, Status: 412, Detail: business.TunUnknown, Hint: "untrusted"}
	x.b.tun.Degraded = "untrusted"
	x.b.tun.KillSwitchError = "untrusted"
	x.b.tun.TUNPrivilegeWarning = true
	x.b.tun.Node.TUN = true
	status := x.TunStatus(t.Context(), x.g, 1)
	if status.Issue.Code != "kill_switch_failed" || status.Data.EnableIssue.Detail != "tun_capability_unknown" ||
		status.Data.EnableIssue.Status != 412 || status.Data.KillSwitchError != "unknown" || status.Data.Degraded != "unknown" {
		t.Fatal("diagnostics")
	}
	assertSafe(t, status)
	x.b.onCall = func(op string) {
		if op == "tunStatus" {
			t.Error("disable gated by enable check")
		}
	}
	off := x.SetTun(t.Context(), x.g, 2, false)
	if off.Issue.Code != "kill_switch_failed" || off.Data.Readback.Code != "kill_switch_failed" || !off.Data.Current.Node.TUN ||
		!off.Data.Current.TUNPrivilegeWarning || off.Data.Current.KillSwitchPrivilegeWarning ||
		!awaitFull(t, x.Service, x.g).Node.TUN || !slices.Equal(x.b.tunChanges, []bool{false}) {
		t.Fatal("disabled without confirmation")
	}
	assertSafe(t, off)
}

func TestM3BusinessCodes(t *testing.T) {
	if p := businessIssue(business.Issue{Code: "invalid_route", Hint: "未核对的任意正文。"}); p.Hint == "未核对的任意正文。" {
		t.Fatal("free-form message")
	}
	for c, word := range map[sidecar.Code]string{business.TunUnknown: "自检", business.TunUnavailable: "恢复", business.KillSwitchFailed: "阻断",
		"strict_route_unavailable": "严格路由", "invalid_route": "路由", "system_proxy_unsupported": "系统代理",
		"mixed_inbound_disabled": "混合入口", sidecar.NeedsPrivileges: "授权", "tun_conflict": "占用", "tun_failed": "隧道",
		"geo_assets_missing": "地理", "fetch_failed": "下载", "kill_switch_inactive": "保护", "kill_switch_blocked": "保护"} {
		v := businessIssue(business.Issue{Code: c, Detail: c, Hint: "untrusted", Status: 999})
		if v.Code != string(c) || v.Detail != v.Code || v.Status != 0 || !strings.Contains(v.Hint, word) {
			t.Errorf("mapping %s", c)
		}
		assertSafe(t, v)
	}
}

func TestM3SupersededReadsAndRetirement(t *testing.T) {
	for _, name := range []string{"routes", "settings", "detail", "geo", "tunStatus", "generation"} {
		t.Run(name, func(t *testing.T) {
			x := newM3(t, nil)
			ctx, g := t.Context(), x.g
			entered, release := make(chan struct{}), make(chan struct{})
			var seen atomic.Bool
			x.b.onCall = func(op string) {
				if (op == name || name == "generation" && op == "routes") && !seen.Swap(true) {
					close(entered)
					<-release
				}
			}
			got := make(chan Issue, 1)
			go func() {
				switch name {
				case "detail":
					got <- discarded(t, x.RouteDetail(ctx, g, 1, 0))
				case "settings":
					got <- discarded(t, x.Settings(ctx, g, 1))
				case "geo":
					got <- discarded(t, x.GeoAssets(ctx, g, 1))
				case "tunStatus":
					got <- discarded(t, x.TunStatus(ctx, g, 1))
				default:
					got <- discarded(t, x.Routes(ctx, g, 1))
				}
			}()
			recv(t, entered)
			want := "superseded"
			switch name {
			case "detail":
				x.emit(business.Event{Generation: 1, Refresh: business.Refresh{RouteDetail: true}})
			case "settings":
				x.emit(business.Event{Generation: 1, Refresh: business.Refresh{Settings: true}})
			case "routes":
				x.SetRoute(ctx, g, 2, 1)
			case "geo":
				x.UpdateGeoAssets(ctx, g, 2, true)
			case "tunStatus":
				x.TunStatus(ctx, g, 2)
			case "generation":
				want = "stale_generation"
				x.f.change(func(v *sidecar.Snapshot) { v.Generation++ })
				x.GetSnapshot()
			}
			close(release)
			if p := recv(t, got); p.Code != want {
				t.Fatal("stale response", p.Code)
			}
		})
	}
}
func discarded[T any](t *testing.T, r Result[T]) Issue {
	t.Helper()
	if r.Data != nil || r.RequestID != 1 {
		t.Error("late response published")
	}
	return r.Issue
}
