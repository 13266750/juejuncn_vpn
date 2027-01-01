package render

import (
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"maps"
	"testing"

	"github.com/13266750/juejuncn_vpn/internal/catalog"
)

type m2Scenario struct {
	name, format, input string
	nodes, rules        int
}

func m2Scenarios(t *testing.T, kind string) []m2Scenario {
	t.Helper()
	vmess := `{"v":"2","add":"vm.example","port":"443","aid":"0","id":"` + uuid + `","net":"ws","path":"/test","host":"ws.example","tls":"tls","sni":"vm.example","scy":"auto"}`
	const mixed = `proxies:
  - {name: A, type: trojan, server: a.example, port: 443, password: synthetic-a}
  - {name: B, type: ss, server: b.example, port: 8443, cipher: aes-256-gcm, password: synthetic-b}
proxy-groups:
  - {name: choice, type: select, proxies: [A, B]}
rules:
  - DOMAIN,second.example,B
  - DOMAIN-SUFFIX,direct.example,DIRECT
  - IP-CIDR,10.0.0.0/8,REJECT
  - MATCH,choice`
	cases := []m2Scenario{
		{"vmess-ws-tls", catalog.Links, "vmess://" + base64.StdEncoding.EncodeToString([]byte(vmess)), 1, 0},
		{"vless-tcp-tls", catalog.Links, "vless://" + uuid + "@vl.example:443?encryption=none&type=tcp&security=tls&sni=vl.example", 1, 0},
		{"trojan-tcp-tls", catalog.Links, "trojan://synthetic-trojan@tr.example:443?type=tcp&security=tls&sni=tr.example", 1, 0},
		{"shadowsocks-aes-256-gcm", catalog.Links, "ss://" + base64.RawURLEncoding.EncodeToString([]byte("aes-256-gcm:synthetic-ss")) + "@ss.example:8443", 1, 0},
		{"mixed-routing", catalog.Clash, mixed, 2, 3},
	}
	if kind == catalog.SingBox {
		return append(cases, m2Scenario{"hysteria2", catalog.Links, "hy2://synthetic-hy@hy.example:443?sni=hy.example", 1, 0})
	}
	// Only a fresh public value goes into the synthetic share link.
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal("stage=synthetic_public_key")
	}
	public := base64.RawURLEncoding.EncodeToString(key.PublicKey().Bytes())
	return append(cases, m2Scenario{"vless-reality-vision", catalog.Links, "vless://" + uuid + "@reality.example:443?encryption=none&type=tcp&security=reality&flow=xtls-rprx-vision&sni=site.example&fp=chrome&sid=1234abcd&pbk=" + public, 1, 0})
}

// Exercise the exact VM inputs in ordinary tests without starting either core.
// Check the wire shape independently of both our encoder and native importer.
func TestM2ScenarioConfigs(t *testing.T) {
	for _, kind := range []string{catalog.SingBox, catalog.Xray} {
		cases := m2Scenarios(t, kind)
		if len(cases) != 6 {
			t.Fatal("incomplete preflight matrix")
		}
		for _, tc := range cases {
			t.Run(kind+"/"+tc.name, func(t *testing.T) {
				s := parse(t, tc.format, tc.input)
				o := syntheticOptions()
				o.Kind = kind
				p := build(t, s, o)
				if p.Summary().Nodes != tc.nodes || p.Summary().Rules != tc.rules {
					t.Fatal("scenario coverage")
				}
				if kind == catalog.Xray {
					checkXrayOutbounds(t, p.Config(), s.Profiles[0].Nodes)
				}
				again := parse(t, kind, string(p.Config())).Profiles[0]
				if again.FormatLock != kind || len(again.Nodes) != tc.nodes || len(again.Routes.Rules) != tc.rules {
					t.Fatal("native round trip")
				}
				for i, node := range again.Nodes {
					if node.Connection != s.Profiles[0].Nodes[i].Connection {
						t.Fatal("connection changed on round trip")
					}
				}
			})
		}
	}
}

func checkXrayOutbounds(t *testing.T, data []byte, nodes []catalog.Node) {
	t.Helper()
	var c struct {
		Outbounds []struct {
			Protocol string
			Settings map[string]any
		}
	}
	if json.Unmarshal(data, &c) != nil || len(c.Outbounds) < len(nodes) {
		t.Fatal("missing outbounds")
	}
	for i, out := range c.Outbounds {
		if i >= len(nodes) {
			if (out.Protocol != "freedom" && out.Protocol != "blackhole") || out.Settings == nil || len(out.Settings) != 0 {
				t.Fatal("unexpected direct or reject settings")
			}
			continue
		}
		n := nodes[i]
		want := map[string]any{"address": n.Server, "port": float64(n.Port)}
		switch n.Protocol {
		case "vmess":
			want["id"], want["security"] = n.Auth, "auto"
		case "vless":
			want["id"], want["encryption"] = n.Auth, "none"
			if n.Flow != "" {
				want["flow"] = n.Flow
			}
		case "trojan":
			want["password"] = n.Auth
		case "shadowsocks":
			want["password"], want["method"] = n.Auth, n.Method
		default:
			t.Fatal("unexpected protocol")
		}
		if out.Protocol != n.Protocol || !maps.Equal(out.Settings, want) {
			t.Fatalf("outbound %d requires flat protocol-specific settings", i)
		}
	}
}
