package host

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/business"
	"github.com/13266750/juejuncn_vpn/internal/platform/sysproxy"
	"github.com/13266750/juejuncn_vpn/internal/sidecar"
)

func TestProxyEntryGates(t *testing.T) {
	cases := []struct {
		name, code string
		change     func(*m3Desktop)
	}{
		{"no-core", "stale_generation", func(x *m3Desktop) { x.f.change(func(v *sidecar.Snapshot) { v.CoreAlive = false }) }},
		{"core-down", "core_unavailable", func(x *m3Desktop) { x.b.evidenceProblem = business.Issue{Code: sidecar.CoreDown} }},
		{"idle", "invalid_target", func(x *m3Desktop) { x.b.evidence.Node.Running = false }},
		{"transition", "invalid_target", func(x *m3Desktop) { x.b.evidence.Node.State = "stopping" }},
		{"disabled", "mixed_inbound_disabled", func(x *m3Desktop) { x.b.evidence.Enabled = false }},
		{"wildcard", "invalid_target", func(x *m3Desktop) { x.b.evidence.Host = "0.0.0.0" }},
		{"wildcard-v6", "invalid_target", func(x *m3Desktop) { x.b.evidence.Host = "::" }},
		{"other", "invalid_target", func(x *m3Desktop) { x.b.evidence.Host = "discarded_input" }},
		{"zero", "invalid_target", func(x *m3Desktop) { x.b.evidence.Port = 0 }},
		{"high", "invalid_target", func(x *m3Desktop) { x.b.evidence.Port = 65536 }},
		{"management", "invalid_target", func(x *m3Desktop) { x.b.evidence.Port = sidecar.DefaultPort }},
		{"custom", "invalid_target", func(x *m3Desktop) { x.b.evidence.Port = 24567 }},
		{"restart", "restart_required", func(x *m3Desktop) { x.b.evidence.Node.RestartNeeded = true }},
		{"configured", "tun_conflict", func(x *m3Desktop) { x.b.evidence.Node.TUN = true }},
		{"conflict", "tun_conflict", func(x *m3Desktop) { x.b.evidence.Conflict = true }},
		{"expired", "stale_generation", func(x *m3Desktop) {
			x.f.change(func(v *sidecar.Snapshot) { v.UpdatedAt = time.Now().Add(-time.Minute) })
		}},
		{"future", "stale_generation", func(x *m3Desktop) {
			x.f.change(func(v *sidecar.Snapshot) { v.UpdatedAt = time.Now().Add(time.Minute) })
		}},
		{"no-listener", "invalid_target", func(x *m3Desktop) { x.platform.listening = func(context.Context, string, int) bool { return false } }},
		{"lost-during-probe", "stale_generation", func(x *m3Desktop) {
			x.platform.listening = func(context.Context, string, int) bool {
				x.f.change(func(v *sidecar.Snapshot) { v.Stale = true })
				return true
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			x := newM3(t, nil)
			ctx := t.Context()
			if p := x.ProxyPreview(ctx, x.g, 1); p.Issue.Code != "" {
				t.Fatal("initial preview")
			}
			tc.change(x)
			for _, r := range []Result[ProxyState]{x.ProxyTakeover(ctx, x.g, 2), x.ProxyPreview(ctx, x.g, 3)} {
				if r.Issue.Code != tc.code || r.Issue.Hint == "" {
					t.Errorf("wrong rejection %s", r.Issue.Code)
				}
				assertSafe(t, r)
			}
			if x.p.takes != 0 || x.p.previews != 1 || x.p.restores != 0 {
				t.Fatal("adapter reached after rejection")
			}
		})
	}
}

func TestProxyPlanIdentityAndBounds(t *testing.T) {
	for _, host := range []string{"127.0.0.1", "::1", "localhost"} {
		x := newM3(t, nil)
		ctx := t.Context()
		x.b.evidence.Host = host
		if x.GetSnapshot().Port != 24567 || x.p.recoveries != 1 || x.p.statuses+x.p.takes+x.p.previews+x.p.restores != 0 {
			t.Fatal("startup I/O")
		}
		if p := x.ProxyTakeover(ctx, x.g, 1); p.Issue.Code != "confirmation_required" {
			t.Fatal("missing preview")
		}
		var probes int
		x.platform.listening = func(_ context.Context, h string, port int) bool {
			probes++
			return h == host && port == 23456
		}
		r := x.ProxyPreview(ctx, x.g, 2)
		if r.Issue.Code != "" || r.Data.Host != host || !r.Data.Manual || !r.Data.PreserveBypass || !r.Data.HasBypass ||
			r.Data.Active || !r.Data.Reversible || x.p.takes != 0 || x.p.restores != 0 {
			t.Fatal("preview side effects")
		}
		assertSafe(t, r)
		x.b.evidence.Port++
		if x.ProxyTakeover(ctx, x.g, 3).Issue.Code != "invalid_target" || x.p.takes != 0 {
			t.Fatal("changed target accepted")
		}
		x.b.evidence.Port--
		if x.ProxyTakeover(ctx, x.g, 4).Issue.Code != "confirmation_required" {
			t.Fatal("plan reused after mismatch")
		}
		x.ProxyPreview(ctx, x.g, 5)
		x.mu.Lock()
		x.business.preview.observed = time.Now().Add(-time.Minute)
		x.mu.Unlock()
		if p := x.ProxyTakeover(ctx, x.g, 6); p.Issue.Code != "stale_generation" || x.p.takes != 0 {
			t.Fatal("expired preview")
		}
		x.take(t)
		if x.p.applied != 3 || x.p.takes != 1 || probes != 5 || x.p.previews != 3 {
			t.Fatal("wrong plan or listener checks", probes)
		}
		if x.ProxyTakeover(ctx, x.g, 7).Issue.Code != "confirmation_required" || x.p.takes != 1 {
			t.Fatal("double takeover")
		}
		active := x.ProxyStatus(x.g, 8)
		if active.Issue.Code != "" || !active.Data.Active || active.Data.Phase != "active" || active.Data.Completed != 2 ||
			x.GetSnapshot().SystemProxy || !x.GetSnapshot().Proxy.Active {
			t.Fatal("OS state confused with upstream flag")
		}
		if p := x.ProxyRestore(x.g, 9); p.Issue.Code != "" || p.Data.Active || p.Data.Pending || x.p.restores != 1 || x.GetSnapshot().Proxy != nil {
			t.Fatal("restore")
		}
	}
}

func TestProxyScopeSelectionAndPlatformFailures(t *testing.T) {
	x := newM3(t, nil)
	ctx := t.Context()
	if got := x.ProxyServices(x.g, 1); got.Issue.Code != "" || *got.Data == nil || len(*got.Data) != 0 {
		t.Fatal("unexpected selector")
	}
	x.p.names = []string{"模拟服务甲", "模拟服务乙"}
	got := x.ProxyServices(x.g, 2)
	if !slices.Equal(*got.Data, x.p.names) {
		t.Fatal("services lost")
	}
	for _, bad := range [][]string{nil, {}, {"discarded_input"}, {"模拟服务甲", "模拟服务甲"}, make([]string, 9)} {
		if r := x.ProxyPreviewServices(ctx, x.g, 3, bad); r.Issue.Code != "invalid_target" || x.p.previews != 0 {
			t.Fatal("unlisted service accepted")
		}
	}
	x.p.servicesIssue = sysproxy.Issue{Code: sysproxy.NoSession, Hint: "untrusted"}
	if r := x.ProxyServices(x.g, 4); r.Issue.Code != "no_session" || *r.Data != nil {
		t.Fatal("leaked failed enumeration")
	}
	if r := x.ProxyPreviewServices(ctx, x.g, 5, *got.Data); r.Issue.Code != "no_session" {
		t.Fatal("unchecked services")
	}
	x.p.servicesIssue = sysproxy.Issue{}
	if r := x.ProxyPreviewServices(ctx, x.g, 6, *got.Data); r.Issue.Code != "" || r.Data.ServiceCount != 2 ||
		!slices.Equal(x.p.target.Services, x.p.names) {
		t.Fatal("scope missing")
	}
	(*got.Data)[0] = "discarded_input"
	if x.p.target.Services[0] != x.p.names[0] {
		t.Fatal("mutable scope")
	}
	x.p.previewIssue = sysproxy.Issue{Code: sysproxy.PACConfigured, Hint: "untrusted", OpenSettings: true}
	p := x.ProxyPreview(ctx, x.g, 7)
	if p.Issue.Code != "pac_configured" || !p.Issue.OpenSettings || p.Data.Reversible ||
		x.ProxyTakeover(ctx, x.g, 8).Issue.Code != "confirmation_required" || x.p.takes != 0 {
		t.Fatal("old plan after denied preview")
	}
	assertSafe(t, p)
}

func TestProxyCodeProjection(t *testing.T) {
	for _, c := range []sysproxy.Code{sysproxy.PolicyLocked, sysproxy.PACConfigured, sysproxy.UnsupportedAutoAuth,
		sysproxy.Irreversible, sysproxy.NoSession, sysproxy.InvalidTarget, sysproxy.ReadFailed, sysproxy.WriteFailed,
		sysproxy.ReadbackFailed, sysproxy.RestoreFailed, sysproxy.ExternalChange, sysproxy.RecordCorrupt, sysproxy.RecordFailed,
		sysproxy.AlreadyOwned, sysproxy.RecoveryRequired, sysproxy.UnsupportedPlatform, sysproxy.Busy} {
		v := proxyIssue(sysproxy.Issue{Code: c, Cause: sysproxy.ReadbackFailed, Hint: "untrusted"}, true)
		if v.Code != string(c) || v.Hint == "" || !v.OpenSettings || !v.ConfirmExit || !v.Retry || v.Cause != "readback_failed" {
			t.Error("mapping", c)
		}
		assertSafe(t, v)
	}
	v := proxyIssue(sysproxy.Issue{Code: "untrusted", Cause: "untrusted", Hint: "untrusted"}, false)
	if v.Code != "read_failed" || v.Cause != "" || v.Hint == "" {
		t.Fatal("unknown input")
	}
	assertSafe(t, v)
	x := newM3(t, nil)
	x.p.state = sysproxy.State{Host: "untrusted", Port: 11, Scope: "untrusted", Phase: "untrusted"}
	if r := x.ProxyStatus(x.g, 10); r.Data.Host != "" || r.Data.Port != 0 || r.Data.Scope != "" || r.Data.Phase != "" {
		t.Fatal("untrusted state")
	}
	if loopbackListening(t.Context(), "discarded_input", 1) {
		t.Fatal("invalid listener")
	}
}
