package render

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/13266750/juejuncn_vpn/internal/catalog"
	"github.com/13266750/juejuncn_vpn/internal/engine"
	"github.com/13266750/juejuncn_vpn/internal/importer"
)

const (
	marker = "synth-RENDER-only"
	uuid   = "12345678-1234-4123-8123-123456789abc"
	link   = "trojan://" + marker + "@node.example:443?type=ws&path=%2Fws&host=ws.example#" + marker
	clash  = `proxies:
  - {name: first, type: trojan, server: node.example, port: 443, password: ` + marker + `}
  - {name: second, type: hysteria2, server: hy.example, port: 8443, password: synthetic-hy}
proxy-groups:
  - {name: local, type: select, proxies: [first, second]}
rules:
  - DOMAIN,a.example,DIRECT
  - DOMAIN-SUFFIX,b.example,REJECT
  - IP-CIDR,10.0.0.0/8,local
  - MATCH,local`
	singInput = `{"outbounds":[{"type":"trojan","tag":"first","server":"node.example","server_port":443,"password":"` + marker + `","tls":{"enabled":true}}],"route":{"final":"first"}}`
	rayInput  = `{"outbounds":[{"protocol":"trojan","tag":"first","settings":{"servers":[{"address":"node.example","port":443,"password":"` + marker + `"}]},"streamSettings":{"security":"tls"}}]}`
)

func syntheticOptions() Options {
	features := VMess | VLESS | Trojan | Shadowsocks | Hysteria2 | Vision | WebSocket | TLS | Routing | Reject
	return Options{UDPAvailable: true,
		SingBox: Version{"1.0.0", engine.Capabilities{Verified: true, Mixed: true, ClashAPI: true}, features, true},
		Xray:    Version{"2.0.0", engine.Capabilities{Verified: true, Stats: true}, features, true}}
}
func parse(t *testing.T, format, data string) catalog.Snapshot {
	t.Helper()
	r := importer.Preview(catalog.Empty(), []byte(data), importer.Options{Format: format, Subscription: "https://feed.example/synthetic"})
	s, ok := r.Candidate()
	if !ok {
		t.Fatalf("preview: %v", r.Errors)
	}
	return s
}
func build(t *testing.T, s catalog.Snapshot, o Options) Plan {
	t.Helper()
	p, e := Build(s, o)
	if e != nil {
		t.Fatal(e)
	}
	if p.Summary().Revision != s.Revision || !json.Valid(p.Config()) {
		t.Fatal("plan identity")
	}
	return p
}
func blocked(t *testing.T, s catalog.Snapshot, o Options, code string) {
	t.Helper()
	p, e := Build(s, o)
	if e == nil || e.Code != code || len(p.Config()) > 0 || strings.Contains(e.Error(), marker) {
		t.Fatalf("expected %s, got %v", code, e)
	}
}

func TestPreviewSaveReadGenerate(t *testing.T) {
	for kind, data := range map[string]string{catalog.Links: link, catalog.Clash: clash, catalog.SingBox: singInput, catalog.Xray: rayInput} {
		t.Run(kind, func(t *testing.T) {
			s := parse(t, kind, data)
			if runtime.GOOS == "windows" {
				root := filepath.Join(t.TempDir(), "managed-test")
				store, e := catalog.Open(root)
				if e != nil {
					t.Fatal(e)
				}
				if _, e = store.Save(s); e != nil {
					t.Fatal(e)
				}
				if store.Close() != nil {
					t.Fatal("close")
				}
				store, e = catalog.Open(root)
				if e != nil {
					t.Fatal(e)
				}
				defer store.Close()
				s, e = store.Load()
				if e != nil {
					t.Fatal(e)
				}
			}
			for _, k := range []string{catalog.SingBox, catalog.Xray} {
				opts := syntheticOptions()
				opts.Kind = k
				if kind == catalog.SingBox && k != kind || kind == catalog.Xray && k != kind {
					blocked(t, s, opts, "engine_conflict")
					continue
				}
				p := build(t, s, opts)
				b := p.Config()
				summary := p.Summary()
				if summary.Kind != k || summary.Nodes != 1 || !bytes.Equal(b, build(t, s, opts).Config()) || !bytes.Contains(b, []byte(marker)) {
					t.Fatal("non-deterministic plan or credentials lost")
				}
				for _, value := range []string{"feed.example", "hy.example", "synthetic-hy", "insecure", "allowInsecure", "external_controller", "StatsService", "experimental", "\"tun\""} {
					if bytes.Contains(b, []byte(value)) {
						t.Fatal("unexpected config field")
					}
				}
				if k == catalog.SingBox {
					var c singConfig
					if json.Unmarshal(b, &c) != nil || len(c.Inbounds) != 1 || c.Inbounds[0] != (singInbound{"mixed", "local", loopback, 2080}) || c.Route.Final != c.Outbounds[0].Tag || c.Outbounds[0].TLS == nil || c.Outbounds[0].Tag == "first" {
						t.Fatal("sing config")
					}
					if kind == catalog.Clash && (len(c.Route.Rules) != 3 || c.Route.Rules[1].Action != "reject" || c.Route.Rules[2].Outbound != c.Route.Final) {
						t.Fatal("sing routes")
					}
				} else {
					var c rayConfig
					if json.Unmarshal(b, &c) != nil || len(c.Inbounds) != 2 || c.Inbounds[0].Listen != loopback || c.Inbounds[0].Port != 2080 || c.Inbounds[1].Port != 2081 || c.Inbounds[1].Listen != loopback || c.Outbounds[0].Stream.Security != "tls" || c.Log.Access != "none" || c.Routing.Strategy != "AsIs" {
						t.Fatal("xray config")
					}
					if kind == catalog.Clash && (len(c.Routing.Rules) != 3 || c.Routing.Rules[0].Domain[0] != "full:a.example" || c.Routing.Rules[1].Domain[0] != "domain:b.example" || c.Routing.Rules[2].Outbound != c.Outbounds[0].Tag) {
						t.Fatal("xray routes")
					}
				}
				safe, _ := json.Marshal(p)
				if bytes.Contains(safe, []byte(marker)) || bytes.Contains(safe, []byte("node.example")) || strings.Contains(fmt.Sprintf("%#v", p), marker) {
					t.Fatal("plan leak")
				}
				b[0] = 0
				summary.Listeners[0].Port = 1
				s.Profiles[0].Nodes[0].Auth = "modified"
				if p.Config()[0] != '{' || p.Summary().Listeners[0].Port != 2080 || !bytes.Contains(p.Config(), []byte(marker)) {
					t.Fatal("mutable plan")
				}
				s.Profiles[0].Nodes[0].Auth = marker
			}
		})
	}
}

func TestCommonAndExclusiveProtocols(t *testing.T) {
	vmess := "vmess://" + base64.StdEncoding.EncodeToString([]byte(`{"add":"vm.example","port":443,"aid":0,"id":"`+uuid+`","scy":"auto","net":"tcp"}`))
	vless := "vless://" + uuid + "@v.example:443?security=tls&encryption=none&type=ws&path=%2Fedge"
	reality := "vless://" + uuid + "@vision.example:443?security=reality&flow=xtls-rprx-vision&fp=chrome&sid=abcd&pbk=" + base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32)) + "&sni=site.example"
	hy := "hy2://synthetic-hy@hy.example:443"
	for i, line := range []string{vmess, vless, link, "ss://aes-256-gcm:synthetic-ss@ss.example:443", reality, hy} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			s := parse(t, catalog.Links, line)
			for _, kind := range []string{catalog.SingBox, catalog.Xray} {
				o := syntheticOptions()
				o.Kind = kind
				if i == 4 && kind == catalog.SingBox || i == 5 && kind == catalog.Xray {
					blocked(t, s, o, "engine_conflict")
					continue
				}
				p := build(t, s, o)
				if i == 4 && (!bytes.Contains(p.Config(), []byte("realitySettings")) || !bytes.Contains(p.Config(), []byte("xtls-rprx-vision"))) {
					t.Fatal("reality lost")
				}
				if i == 5 && !bytes.Contains(p.Config(), []byte("hysteria2")) {
					t.Fatal("hy2 lost")
				}
				// The typed result must also satisfy the strict native input subset.
				re := parse(t, kind, string(p.Config()))
				if re.Profiles[0].Nodes[0].Connection != s.Profiles[0].Nodes[0].Connection {
					t.Fatal("lossy protocol mapping")
				}
			}
		})
	}
	s := parse(t, catalog.Links, strings.Join([]string{vmess, reality, hy}, "\n"))
	o := syntheticOptions()
	p := &s.Profiles[0]
	if build(t, s, o).Summary().Nodes != 1 {
		t.Fatal("unused nodes")
	}
	p.Groups[0].Selected = p.Nodes[1].ID
	if build(t, s, o).Summary().Kind != catalog.Xray {
		t.Fatal("vision choice")
	}
	p.Routes.Rules = []catalog.Rule{{Match: "domain", Value: "test.example", Target: p.Nodes[2].ID}}
	if summary, e := Recommend(s, o); e == nil || e.Code != "version_unverified" || summary.Kind != catalog.Mihomo || summary.Compatible != catalog.Meta {
		t.Fatal("expected a verified mihomo release for both protocols")
	}
	o.Kind = catalog.Xray
	if _, e := Build(s, o); e == nil || e.Code != "engine_conflict" || e.Index != 1 || e.Section != "rule" {
		t.Fatal("intersection")
	}
	o.Kind = catalog.Auto
	p.Routes.Rules = nil
	p.Groups[0].Selected = p.Nodes[2].ID
	if build(t, s, o).Summary().Kind != catalog.SingBox {
		t.Fatal("hy choice")
	}
	o.UDPAvailable = false
	blocked(t, s, o, "udp_unavailable")
}

func TestPreferenceCapabilitiesAndPorts(t *testing.T) {
	s := parse(t, catalog.Links, link)
	o := syntheticOptions()
	p := &s.Profiles[0]
	if build(t, s, o).Summary().Kind != catalog.SingBox {
		t.Fatal("tie")
	}
	o.SingBox = Version{}
	if build(t, s, o).Summary().Kind != catalog.Xray {
		t.Fatal("available")
	}
	p.LastGoodKind = catalog.SingBox
	if v, e := Recommend(s, o); e == nil || e.Code != "version_unverified" || v.Kind != catalog.SingBox {
		t.Fatal("last-good silently changed")
	}
	o = syntheticOptions()
	p.LastGoodKind = catalog.Xray
	if build(t, s, o).Summary().Kind != catalog.Xray {
		t.Fatal("last good")
	}
	p.Preference = catalog.SingBox
	o.Kind = catalog.Xray
	blocked(t, s, o, "engine_conflict")
	o.Kind = catalog.Auto
	o.SingBox.Features &^= WebSocket
	blocked(t, s, o, "version_unverified")
	o = syntheticOptions()
	o.Mode = TUN
	blocked(t, s, o, "tun_unavailable")
	p.Preference = catalog.Xray
	blocked(t, s, o, "engine_conflict")
	o.Mode = System
	s.Settings.Ports.HTTP = 65535
	s.Settings.Ports.SOCKS = 1024
	if build(t, s, o).Summary().Listeners[0].Port != 65535 {
		t.Fatal("custom ports")
	}
	o.Occupied = []uint16{1024}
	blocked(t, s, o, "port_in_use")
	for i, test := range []struct {
		host string
		port int
	}{{"localhost", 2080}, {"0.0.0.0", 2080}, {"::1", 2080}, {loopback, 1023}, {loopback, 65536}, {loopback, 2081}, {loopback, 2091}} {
		ports := engine.DefaultPorts()
		ports.HTTP = test.port
		if _, e := CheckPorts(test.host, engine.Xray, ports, true, nil); e == nil {
			t.Errorf("port validation %d", i)
		}
	}
	p.Nodes[0].Transport = "grpc"
	blocked(t, s, o, "unsupported_field")
}

func TestControlIsolation(t *testing.T) {
	s := parse(t, catalog.Clash, clash)
	s.Settings.Observe = true
	for _, kind := range []string{catalog.SingBox, catalog.Xray} {
		o := syntheticOptions()
		o.Kind = kind
		blocked(t, s, o, "stats_unavailable")
		o.ConfirmObservation = true
		denied := o
		denied.Xray.ControlIsolated = false
		denied.SingBox.ControlIsolated = false
		blocked(t, s, denied, "stats_unavailable")
		p := build(t, s, o)
		if kind == catalog.SingBox {
			var c singConfig
			if json.Unmarshal(p.Config(), &c) != nil || c.Experimental.Clash.Controller != "127.0.0.1:2090" || c.Experimental.Clash.Secret != p.ClashSecret() || c.Route.Rules[0].Port[0] != 2090 || c.Route.Rules[0].Action != "reject" {
				t.Fatal("clash api")
			}
			b, _ := json.Marshal(p)
			if p.ClashSecret() == "" || p.ClashSecret() == build(t, s, o).ClashSecret() || bytes.Contains(b, []byte(p.ClashSecret())) || strings.Contains(fmt.Sprintf("%+v", p), p.ClashSecret()) {
				t.Fatal("secret handling")
			}
		} else {
			var c rayConfig
			if json.Unmarshal(p.Config(), &c) != nil || !slices.Equal(c.API.Services, []string{"StatsService"}) || c.Inbounds[2].Listen != loopback || c.Inbounds[2].Port != 2091 || c.Routing.Rules[0].Outbound != "api" || c.Routing.Rules[1].Port != "2091" || c.Routing.Rules[1].Outbound != "reject" || !c.Policy.System.Up || !c.Policy.System.Down {
				t.Fatal("stats guard")
			}
		}
	}
}
