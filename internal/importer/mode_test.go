package importer

import (
	"strings"
	"testing"

	"github.com/13266750/juejuncn_vpn/internal/catalog"
)

const modeLink = "vless://" + uuid + "@example.test:443?security=tls"

func TestUnusedLinkMode(t *testing.T) {
	for _, tc := range []struct{ name, raw string }{
		{"tcp", modeLink + "&type=tcp"},
		{"default", modeLink},
		{"ws", modeLink + "&type=ws&path=%2Fweb"},
		{"httpupgrade", modeLink + "&type=httpupgrade&path=%2Fweb"},
		{"udp", "hy2://" + synthetic + "@example.test:443?sni=example.test"},
		{"anytls", "anytls://" + synthetic + "@example.test:443?type=tcp"},
		{"trojan", "trojan://" + synthetic + "@example.test:443?type=tcp"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plain := require(t, preview(catalog.Links, tc.raw)).Profiles[0].Nodes[0]
			r := preview(catalog.Links, tc.raw+"&mode=unused")
			n := require(t, r).Profiles[0].Nodes[0]
			if n.Mode != "" || n.Connection != plain.Connection || r.Changes.Added != 1 {
				t.Fatal("unused mode changed connection")
			}
		})
	}
	denied(t, preview(catalog.Links, modeLink+"&type=ws&path=bad&mode=unused"))
	denied(t, preview(catalog.Links, modeLink+"&type=tcp&mode=unused&mode=unused"))
	payload := `{"v":"2","add":"example.test","id":"` + uuid + `","port":"443","net":"tcp","tls":"tls","mode":"unused"}`
	require(t, preview(catalog.Links, vm(payload)))
	denied(t, preview(catalog.Links, vm(strings.Replace(payload, `"unused"`, "true", 1))))
}

func TestTransportLinkMode(t *testing.T) {
	for _, transport := range []string{"grpc", "xhttp", "splithttp"} {
		t.Run(transport, func(t *testing.T) {
			values := []string{"", "auto", "packet-up", "stream-up", "stream-one"}
			invalid := "multi"
			if transport == "grpc" {
				values = []string{"", "gun", "multi"}
				invalid = "auto"
			}
			base := modeLink + "&type=" + transport + "&mode="
			for _, mode := range values {
				n := require(t, preview(catalog.Links, base+mode)).Profiles[0].Nodes[0]
				if n.Mode != mode {
					t.Fatal("transport mode lost")
				}
			}
			r := preview(catalog.Links, base+invalid)
			denied(t, r)
			if len(r.Rejected) != 1 || r.Rejected[0].Field != "mode" || !strings.Contains(r.Rejected[0].Reason, "模式") {
				t.Fatal("missing mode rejection")
			}
		})
	}
}

func TestUnusedModePreservesCertificateRejections(t *testing.T) {
	for _, field := range []string{"insecure", "allowInsecure", "skip-cert-verify"} {
		bad := "anytls://" + synthetic + "@example.test:443?type=tcp&mode=unused&" + field + "=1"
		r := Preview(catalog.Empty(), []byte(modeLink+"\n"+bad), Options{Format: catalog.Links, ValidOnly: true})
		denied(t, r)
		if len(r.Rejected) != 1 || r.Rejected[0].Field != field || !strings.Contains(r.Rejected[0].Reason, "证书") {
			t.Fatal("certificate rejection lost")
		}
	}
}
