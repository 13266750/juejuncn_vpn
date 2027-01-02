package host

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"testing"

	"github.com/13266750/juejuncn_vpn/internal/catalog"
	"github.com/13266750/juejuncn_vpn/internal/engine"
	"github.com/13266750/juejuncn_vpn/internal/importer"
	"github.com/13266750/juejuncn_vpn/internal/render"
)

func subscriptionVersion(kind engine.Kind, version string) render.Version {
	return render.Version{Number: version, Features: productionFeatures(kind, version),
		Capabilities: engine.Capabilities{Verified: true, Mixed: kind != engine.Xray}}
}

// A share and a Clash proxy describing the same node must produce the same
// identity. Exercise the real feature gate rather than the fake core's mask.
func TestSubscriptionMatrix(t *testing.T) {
	const id = "12345678-1234-4123-8123-123456789abc"
	const endpoint = "@edge.example:443"
	const fake = "synthetic"
	key := func(count int, b byte) string {
		return base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{b}, count))
	}
	type sample struct {
		name, link, proxy string
		engines           catalog.Engines
		value             string
	}
	var samples []sample
	for _, p := range []string{"vless", "vmess", "trojan"} {
		for _, tr := range []struct {
			network, query, vmess, clash, value string
			mask                                catalog.Engines
		}{
			{"grpc", "serviceName=Echo", `"path":"Echo"`, "grpc-opts: {grpc-service-name: Echo}", "Echo", catalog.All},
			{"splithttp", "path=%2Fsplit&mode=stream-up", `"path":"/split","mode":"stream-up"`, "xhttp-opts: {path: /split, mode: stream-up}", "stream-up", catalog.Ray},
			{"httpupgrade", "path=%2Fupgrade&host=front.example", `"path":"/upgrade","host":"front.example"`, "httpupgrade-opts: {path: /upgrade, host: front.example}", "front.example", catalog.Sing | catalog.Ray},
		} {
			auth := "uuid: " + id
			link := p + "://" + id + endpoint + "?security=tls&type=" + tr.network + "&" + tr.query
			switch p {
			case "vmess":
				raw := fmt.Sprintf(`{"v":"2","id":"%s","net":"%s","add":"edge.example","port":443,"tls":"tls",%s}`, id, tr.network, tr.vmess)
				link = "vmess://" + base64.RawURLEncoding.EncodeToString([]byte(raw))
			case "trojan":
				auth = "password: " + fake
				link = strings.Replace(link, id, fake, 1)
			}
			samples = append(samples, sample{p + "-" + tr.network, link, "type: " + p + ", " + auth + ", tls: true, network: " + tr.network + ", " + tr.clash, tr.mask, tr.value})
		}
	}
	for _, method := range []string{"2022-blake3-aes-128-gcm", "2022-blake3-aes-256-gcm", "2022-blake3-chacha20-poly1305"} {
		size := 32
		if strings.Contains(method, "128") {
			size = 16
		}
		auth := key(size, 7)
		link := "ss://" + base64.RawURLEncoding.EncodeToString([]byte(method+":"+auth)) + endpoint
		samples = append(samples, sample{method, link, "type: ss, cipher: " + method + ", password: " + auth, catalog.Sing | catalog.Meta, method})
	}
	const dual = catalog.Sing | catalog.Meta
	private, public, shared := key(32, 1), key(32, 2), key(32, 3)
	samples = append(samples,
		sample{"tuic", "tuic://" + id + ":" + fake + endpoint + "?congestion_control=bbr&udp_relay_mode=native&alpn=h3", "type: tuic, uuid: " + id + ", password: synthetic, congestion-controller: bbr, udp-relay-mode: native, alpn: [h3], udp: true", dual, "bbr"},
		sample{"anytls", "anytls://" + fake + endpoint + "?sni=tls.example&insecure=0", "type: anytls, password: synthetic, sni: tls.example, skip-cert-verify: false", dual, "tls.example"},
		sample{"hysteria", "hysteria://edge.example:443?auth=synthetic&upmbps=12&downmbps=40&protocol=udp", "type: hysteria, auth-str: synthetic, up: 12 Mbps, down: 40", dual, fake},
		sample{"hysteria2", "hy2://" + fake + endpoint, "type: hysteria2, password: synthetic", dual, fake},
		sample{"wireguard", "wg://" + url.PathEscape(private) + endpoint + "?publickey=" + url.QueryEscape(public) + "&presharedkey=" + url.QueryEscape(shared) + "&address=10.7.0.2%2F32&reserved=1,2,3&mtu=1420", "type: wireguard, ip: 10.7.0.2, private-key: " + private + ", public-key: " + public + ", pre-shared-key: " + shared + ", reserved: [1,2,3], mtu: 1420", catalog.Meta, shared},
	)
	for _, tc := range samples {
		t.Run(tc.name, func(t *testing.T) {
			read := func(format, body string) catalog.Snapshot {
				t.Helper()
				result := importer.Preview(catalog.Empty(), []byte(body), importer.Options{Format: format})
				s, ok := result.Candidate()
				if !ok || result.Changes.Added != 1 || len(result.Rejected) > 0 {
					t.Fatalf("rejected %s: %v", format, result.Errors)
				}
				return s
			}
			s := read(catalog.Links, tc.link)
			y := read(catalog.Clash, "proxies:\n  - {name: test, server: edge.example, port: 443, "+tc.proxy+"}")
			n := s.Profiles[0].Nodes[0]
			if n.ShareLink != tc.link || n.Connection != y.Profiles[0].Nodes[0].Connection || n.Engines() != tc.engines {
				t.Fatal("link / Clash mismatch")
			}
			o := render.Options{UDPAvailable: true, SingBox: subscriptionVersion(engine.SingBox, "1.14.13"), Xray: subscriptionVersion(engine.Xray, "26.12.31"), Mihomo: subscriptionVersion(engine.Mihomo, "1.19.36")}
			for _, kind := range []string{catalog.SingBox, catalog.Xray, catalog.Mihomo} {
				o.Kind = kind
				plan, e := render.Build(s, o)
				if tc.engines&catalog.ForKind(kind) == 0 {
					if e == nil || e.Code != "engine_conflict" {
						t.Fatalf("incompatible %s", kind)
					}
					continue
				}
				cfg := plan.Config()
				if e != nil || !json.Valid(cfg) || !bytes.Contains(cfg, []byte(tc.value)) || bytes.Contains(cfg, []byte("insecure")) || bytes.Contains(cfg, []byte("skip-cert-verify")) {
					t.Fatalf("incomplete %s plan: %v", kind, e)
				}
				if n.Transport == "udp" {
					offline := o
					offline.UDPAvailable = false
					if _, e := render.Build(s, offline); e == nil || e.Code != "udp_unavailable" {
						t.Fatal("missing UDP check")
					}
				}
				tun := o
				tun.Mode = render.TUN
				if _, e := render.Build(s, tun); e == nil {
					t.Fatal("TUN unexpectedly enabled")
				}
			}
		})
	}
}

func TestImportRejectionsReachBinding(t *testing.T) {
	h := newManagedHarness(t)
	s := boundService(h.ManagedCoordinator)
	r := requestFor(s)
	good := "anytls://" + syntheticMarker + "@edge.example:443"
	in := ImportInput{Format: catalog.Links, ValidOnly: true, Text: good + "\nssr://" + syntheticMarker + "\ntrojan://" + syntheticMarker + "@edge.example:443?type=grpc&insecure=1\nss://2022-blake3-aes-128-gcm:bad@edge.example:443"}
	got := s.PreviewImport(t.Context(), r, []ImportInput{in})
	bindingError(t, got, "unsafe_input")
	if got.Data == nil || got.Data.ID != "" || len(got.Data.Changes) != 1 {
		t.Fatal("failed preview became executable or lost detail")
	}
	d := got.Data.Changes[0]
	if d.Added != 1 || d.Unsupported != 3 || len(d.Rejected) != 3 {
		t.Fatal("incorrect preview counts")
	}
	for i, want := range []struct{ protocol, transport, field string }{{"ssr", "tcp", "protocol"}, {"trojan", "grpc", "insecure"}, {"shadowsocks-2022", "tcp", "password"}} {
		row := d.Rejected[i]
		if row.Index != i+2 || row.Protocol != want.protocol || row.Transport != want.transport || row.Field != want.field || row.Reason == "" {
			t.Fatalf("missing row %d", i)
		}
	}
	in.Text = good + "\nssr://" + syntheticMarker
	partial := bindingData(t, s.PreviewImport(t.Context(), r, []ImportInput{in}))
	if partial.ID == "" || len(partial.Changes[0].Rejected) != 1 || len(partial.Nodes) != 1 {
		t.Fatal("partial preview lost warning")
	}
	links := s.CatalogLinks(r, partial.Profile.ID, partial.ID)
	if links.Data == nil || (*links.Data)[partial.Nodes[0].ID] != good {
		t.Fatal("accepted link was truncated")
	}
}
