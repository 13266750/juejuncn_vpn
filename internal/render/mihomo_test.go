package render

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/13266750/juejuncn_vpn/internal/catalog"
	"github.com/13266750/juejuncn_vpn/internal/engine"
)

func TestMihomoFieldsAndRestrictions(t *testing.T) {
	opts := syntheticOptions()
	opts.Kind = catalog.Mihomo
	opts.Mihomo = opts.SingBox
	vm := "vmess://" + base64.StdEncoding.EncodeToString([]byte(`{"add":"vm.example","port":443,"aid":0,"id":"`+uuid+`","scy":"auto","net":"ws","host":"ws.example","path":"/edge","tls":"tls","sni":"tls.example","alpn":"http/1.1"}`))
	key := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32))
	vision := "vless://" + uuid + "@vision.example:443?security=reality&flow=xtls-rprx-vision&fp=chrome&sid=0012&pbk=" + key + "&sni=site.example"
	entries := []string{
		vm, "vless://" + uuid + "@v.example:443?security=tls&encryption=none&type=ws&path=%2Fedge&sni=tls.example",
		link, "ss://aes-256-gcm:synthetic-ss@ss.example:443", vision, "hy2://synthetic-hy@hy.example:443?sni=tls.example",
	}
	s := parse(t, catalog.Links, strings.Join(entries, "\n"))
	profile := &s.Profiles[0]
	profile.Nodes[5].ALPN = "h3"
	for i, n := range profile.Nodes {
		profile.Groups[0].Selected = n.ID
		p := build(t, s, opts)
		var c mihomoConfig
		if json.Unmarshal(p.Config(), &c) != nil || len(c.Proxies) != 1 || c.AllowLAN || len(c.Listeners) != 1 ||
			c.Listeners[0] != (mixedListener{"local", "mixed", loopback, engine.MihomoPort, false}) ||
			!slices.Equal(c.Rules, []string{"MATCH," + tag(n.ID)}) || p.ClashSecret() != "" || p.Summary().Observe {
			t.Fatal("invalid listener, target or scope")
		}
		for _, field := range []string{"external-controller", "skip-cert-verify", "feed.example", "\"tun\"", "proxy-providers"} {
			if bytes.Contains(p.Config(), []byte(field)) {
				t.Fatal("unmanaged field")
			}
		}
		v := c.Proxies[0]
		if v.Server != n.Server || v.Port != n.Port || v.Name != tag(n.ID) || !slices.Equal(v.ALPN, alpn(n)) {
			t.Fatal("endpoint")
		}
		if n.Transport == "ws" && (v.Network != "ws" || v.WebSocket == nil || v.WebSocket.Path != n.Path ||
			n.Host != "" && (v.WebSocket.Headers == nil || v.WebSocket.Headers.Host != n.Host)) {
			t.Fatal("WS")
		}
		switch i {
		case 0:
			if v.Type != "vmess" || v.UUID != uuid || v.AlterID == nil || *v.AlterID != 0 || v.Cipher != "auto" || !v.TLS || v.ServerName != n.SNI {
				t.Fatal("VMess")
			}
		case 1:
			if v.Type != "vless" || v.UUID != uuid || !v.TLS || v.ServerName != n.SNI || v.Reality != nil {
				t.Fatal("VLESS")
			}
		case 2:
			if v.Type != "trojan" || v.Password != marker {
				t.Fatal("Trojan")
			}
		case 3:
			if v.Type != "ss" || v.Cipher != n.Method || v.Password != n.Auth {
				t.Fatal("Shadowsocks")
			}
		case 4:
			if v.Type != "vless" || v.UUID != uuid || !v.TLS || v.ServerName != "site.example" || v.Flow != "xtls-rprx-vision" ||
				v.ClientFingerprint != "chrome" || v.Reality == nil || *v.Reality != (realityOptions{key, "0012"}) {
				t.Fatal("REALITY Vision")
			}
		case 5:
			if v.Type != "hysteria2" || v.SNI != n.SNI || v.Password != n.Auth || v.Network != "" {
				t.Fatal("Hysteria2")
			}
		}
		limited := opts
		limited.Mihomo.Features &^= required(n)
		blocked(t, s, limited, "version_unverified")
	}
	for _, native := range []struct{ kind, data string }{{catalog.SingBox, singInput}, {catalog.Xray, rayInput}} {
		blocked(t, parse(t, native.kind, native.data), opts, "engine_conflict")
	}
	opts.UDPAvailable = false
	blocked(t, s, opts, "udp_unavailable")
	opts.UDPAvailable = true
	opts.Mode = TUN
	blocked(t, s, opts, "engine_conflict")
	opts.Mode = Manual
	opts.Occupied = []uint16{engine.MihomoPort}
	blocked(t, s, opts, "port_in_use")
	opts.Occupied = nil
	opts.ConfirmObservation = true
	s.Settings.Observe = true
	blocked(t, s, opts, "stats_unavailable")
}

func TestMihomoRulesAndAuto(t *testing.T) {
	s := parse(t, catalog.Clash, clash)
	opts := syntheticOptions()
	opts.Mihomo = opts.SingBox
	if build(t, s, opts).Summary().Kind != catalog.SingBox {
		t.Fatal("legacy tie")
	}
	s.Profiles[0].LastGoodKind = catalog.Mihomo
	p := build(t, s, opts)
	var c mihomoConfig
	if p.Summary().Kind != catalog.Mihomo || json.Unmarshal(p.Config(), &c) != nil || len(c.Proxies) != 1 ||
		!slices.Equal(c.Rules, []string{"DOMAIN,a.example,DIRECT", "DOMAIN-SUFFIX,b.example,REJECT", "IP-CIDR,10.0.0.0/8," + c.Proxies[0].Name + ",no-resolve", "MATCH," + c.Proxies[0].Name}) {
		t.Fatal("routing order or unused member")
	}
	opts.Mihomo = Version{}
	blocked(t, s, opts, "version_unverified")
}
