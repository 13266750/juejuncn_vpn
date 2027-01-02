package host

import (
	"bytes"
	"encoding/base64"
	"testing"

	"github.com/13266750/juejuncn_vpn/internal/catalog"
	"github.com/13266750/juejuncn_vpn/internal/engine"
	"github.com/13266750/juejuncn_vpn/internal/importer"
	"github.com/13266750/juejuncn_vpn/internal/render"
)

// The same synthetic profile is used for offline checks and VM acceptance.
// Every outbound is reachable from the rules. No upstream traffic is needed.
func mihomoSample() ManagedInput {
	const uuid = "12345678-1234-4123-8123-123456789abc"
	key := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{5}, 32))
	data := `proxies:
  - {name: trojan-out, type: trojan, server: t.example, port: 443, password: synthetic-trojan, sni: t.example}
  - {name: vm, type: vmess, uuid: ` + uuid + `, cipher: auto, alterId: 0, server: vm.example, port: 443, tls: true, servername: vm.example, network: ws, ws-opts: {path: /edge, headers: {Host: ws.example}}}
  - {name: ss, type: ss, password: synthetic-ss, cipher: aes-256-gcm, server: ss.example, port: 8080}
  - {name: hy, type: hysteria2, password: synthetic-hy, server: hy.example, port: 443, sni: hy.example, alpn: [h3]}
  - {name: vision, type: vless, uuid: ` + uuid + `, server: v.example, port: 443, tls: true, servername: site.example, client-fingerprint: chrome, flow: xtls-rprx-vision, reality-opts: {public-key: ` + key + `, short-id: "abcd"}}
rules:
  - DOMAIN,one.example,vm
  - DOMAIN-SUFFIX,two.example,ss
  - IP-CIDR,10.0.0.0/8,hy
  - DOMAIN,three.example,vision
  - DOMAIN,four.example,REJECT
  - DOMAIN,five.example,DIRECT
  - MATCH,trojan-out`
	return ManagedInput{Options: importer.Options{Format: catalog.Clash}, Data: []byte(data)}
}

func TestMihomoProfile(t *testing.T) {
	for _, version := range []string{"1.19.36", "1.19.35"} {
		t.Run(version, func(t *testing.T) { testMihomoProfile(t, version) })
	}
}

func testMihomoProfile(t *testing.T, version string) {
	h, proxy := managedDesktop(t)
	h.opts.Features = nil
	h.reg[engine.Mihomo] = version
	h.save(mihomoSample())
	plan := h.preview(catalog.Mihomo)
	if plan.Summary.Nodes != 5 || plan.Summary.Compatible != catalog.Meta || plan.Summary.Observe {
		t.Fatal("incomplete mihomo plan")
	}
	assertManaged(t, h.Start(t.Context(), h.current(), plan.ID), "")
	v := h.Snapshot()
	if v.HTTP != engine.MihomoPort || v.SOCKS != v.HTTP || !v.Capabilities.Mixed {
		t.Fatal("wrong mihomo ports")
	}
	_, p := h.PreviewTun(t.Context(), h.current(), true)
	assertManaged(t, p, "tun_unavailable")
	takeManagedProxy(t, h)
	if proxy.target.Host != managedLoopback || proxy.target.Port != engine.MihomoPort {
		t.Fatal("proxy target mismatch")
	}
	assertManaged(t, h.Stop(t.Context(), h.current().Generation), "")
}

func TestProductionManualPlan(t *testing.T) {
	for _, tc := range []struct {
		kind                engine.Kind
		version, other, tun string
	}{
		{engine.SingBox, "1.14.13", "26.12.31", "tun_unverified"},
		{engine.SingBox, "1.14.12", "26.12.22", "tun_unverified"},
		{engine.Xray, "26.12.31", "1.14.13", "tun_unavailable"},
		{engine.Xray, "26.12.22", "1.14.12", "tun_unavailable"},
		{engine.Mihomo, "1.19.36", "1.14.13", "tun_unavailable"},
		{engine.Mihomo, "1.19.35", "1.14.12", "tun_unavailable"},
	} {
		t.Run(string(tc.kind)+"/"+tc.version, func(t *testing.T) {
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
			features := render.Trojan | render.TLS | render.Routing | render.Reject
			if tc.kind == engine.Mihomo {
				features |= render.VMess | render.VLESS | render.Vision | render.WebSocket | render.Shadowsocks | render.Hysteria2
			}
			switch tc.version {
			case "1.14.13":
				features |= render.VMess | render.VLESS | render.WebSocket | render.Shadowsocks | render.Shadowsocks2022 | render.GRPC | render.HTTPUpgrade | render.TLSFingerprint | render.TUIC | render.Hysteria | render.Hysteria2 | render.AnyTLS
			case "26.12.31":
				features |= render.VMess | render.VLESS | render.WebSocket | render.Shadowsocks | render.Vision | render.GRPC | render.XHTTP | render.HTTPUpgrade | render.TLSFingerprint | render.Reality
			case "1.19.36":
				features |= render.GRPC | render.Shadowsocks2022 | render.TLSFingerprint | render.TUIC | render.Hysteria | render.AnyTLS | render.WireGuard
			}
			if v.Features != features || v.Capabilities.TUN || v.Capabilities.ClashAPI {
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
