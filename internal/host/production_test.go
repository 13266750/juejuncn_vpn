package host

import (
	"testing"

	"github.com/13266750/juejuncn_vpn/internal/engine"
	"github.com/13266750/juejuncn_vpn/internal/render"
)

func TestProductionManualPlan(t *testing.T) {
	for _, tc := range []struct {
		kind                engine.Kind
		version, other, tun string
	}{
		{engine.SingBox, "1.14.13", "26.12.31", "tun_unverified"},
		{engine.Xray, "26.12.31", "1.14.13", "tun_unavailable"},
	} {
		t.Run(string(tc.kind), func(t *testing.T) {
			h := newManagedHarness(t)
			h.opts.Features = nil
			h.opts.UDPAvailable = false
			h.save()
			ctx := t.Context()
			for _, bad := range []string{"99.99.99", tc.other, "v" + tc.version, "0" + tc.version} {
				h.reg[tc.kind] = bad
				preview, p := h.PreviewApply(ctx, h.current(), string(tc.kind))
				assertManaged(t, p, "version_unverified")
				if preview.ID != "" || len(h.core.starts) != 0 {
					t.Fatal("unexpected runnable plan")
				}
			}
			h.reg[tc.kind] = tc.version
			v, p := h.selected(ctx, tc.kind)
			assertManaged(t, p, "")
			if v.Features != render.Trojan|render.TLS|render.Routing|render.Reject || v.Capabilities.TUN || v.Capabilities.ClashAPI {
				t.Fatal("unexpected feature set")
			}
			plan := h.preview(string(tc.kind))
			if plan.Summary.Version != tc.version || plan.Summary.Mode != render.Manual || plan.Summary.Kind != string(tc.kind) {
				t.Fatal("wrong release or mode")
			}
			assertManaged(t, h.Start(ctx, h.current(), plan.ID), "")
			tun, p := h.PreviewTun(ctx, h.current(), true)
			assertManaged(t, p, tc.tun)
			if tun.ID != "" || h.Snapshot().Mode != render.Manual || len(h.core.starts) != 1 || h.core.starts[0].TUN {
				t.Fatal("TUN escaped approval boundary")
			}
			assertManaged(t, h.Stop(ctx, h.current().Generation), "")
			if !h.core.Idle() {
				t.Fatal("stop failed")
			}
		})
	}
	if productionFeatures("unknown", "1.14.13") != 0 {
		t.Fatal("unknown core")
	}
}
