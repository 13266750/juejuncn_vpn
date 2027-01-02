package importer

import (
	"strings"
	"testing"

	"github.com/13266750/juejuncn_vpn/internal/catalog"
)

func TestLinkSNIAliases(t *testing.T) {
	const tcp = vless + "&type=tcp&"
	for _, tc := range []struct{ query, want string }{
		{"sni=site.example&servername=site.example", "site.example"},
		{"sni=site.example", "site.example"},
		{"servername=site.example", "site.example"},
		{"servername=SITE.example&peer=site.example&sni=Site.example", "site.example"},
		{"sni=1.1.1.1&servername=1.1.1.1", "1.1.1.1"},
		{"sni=2606:4700:4700:0:0:0:0:1111&servername=2606:4700:4700::1111", "2606:4700:4700::1111"},
	} {
		t.Run(tc.query, func(t *testing.T) {
			r := preview(catalog.Links, tcp+tc.query)
			n := require(t, r).Profiles[0].Nodes[0]
			if r.Changes.Added != 1 || r.Changes.Unsupported != 0 || n.SNI != tc.want || !n.TLS || n.Transport != "tcp" {
				t.Fatal("unexpected TLS preview")
			}
		})
	}
	for _, bad := range []string{"single", "localhost", "host.localhost", "host.local", "a_b.example", "127.0.0.1", "10.0.0.1", "::1", "ff02::1", "fe80::1", "0.0.0.0"} {
		r := preview(catalog.Links, tcp+"sni="+bad+"&servername="+bad)
		denied(t, r)
		if len(r.Rejected) != 1 || r.Rejected[0].Field != "sni" {
			t.Errorf("%s: expected an invalid SNI", bad)
		}
	}
}

func TestLinkTransportAliases(t *testing.T) {
	const grpc = vless + "&type=grpc&"
	for _, query := range []string{
		"host=RPC.example&authority=rpc.example&path=%2FOne&serviceName=One&fp=Chrome&client-fingerprint=chrome",
		"host=rpc.example&path=%2FOne&fp=chrome",
		"authority=rpc.example&serviceName=One&client-fingerprint=chrome",
	} {
		r := preview(catalog.Links, grpc+query)
		n := require(t, r).Profiles[0].Nodes[0]
		if n.Service != "One" || n.Authority != "rpc.example" || n.Path != "" || n.Host != "" || n.Fingerprint != "chrome" {
			t.Fatal("unexpected gRPC settings")
		}
	}
}

func TestLinkAliasConflicts(t *testing.T) {
	for _, tc := range []struct{ query, field, other string }{
		{"type=tcp&sni=site.example&servername=other.example", "servername", "sni"},
		{"type=tcp&sni=&servername=site.example", "servername", "sni"},
		{"type=grpc&host=site.example&authority=other.example", "authority", "host"},
		{"type=grpc&path=%2FOne&serviceName=one", "serviceName", "path"},
		{"type=tcp&fp=chrome&client-fingerprint=edge", "client-fingerprint", "fp"},
	} {
		t.Run(tc.field, func(t *testing.T) {
			r := preview(catalog.Links, vless+"&"+tc.query)
			denied(t, r)
			if r.Changes.Unsupported != 1 || r.Changes.Added != 0 || len(r.Rejected) != 1 {
				t.Fatal("missing rejection")
			}
			rej := r.Rejected[0]
			if rej.Field != tc.field || !strings.Contains(rej.Reason, tc.other) || !strings.Contains(rej.Reason, "冲突") || strings.Contains(rej.Reason, ".example") {
				t.Errorf("unexpected conflict: %s / %s", rej.Field, rej.Reason)
			}
		})
	}
}

func TestLinkAliasSafety(t *testing.T) {
	const same = vless + "&type=tcp&sni=site.example&servername=site.example"
	r := Preview(catalog.Empty(), []byte(link+"\n"+same+"&insecure=1"), Options{Format: catalog.Links, ValidOnly: true})
	denied(t, r)
	if len(r.Rejected) != 1 || r.Rejected[0].Field != "insecure" || !strings.Contains(r.Rejected[0].Reason, "证书") {
		t.Fatal("certificate rejection lost")
	}
	denied(t, preview(catalog.Links, same+"&sni=site.example"))
	denied(t, preview(catalog.Links, same+"&host=site.example&authority=site.example"))
	const hy = "hysteria://edge.example:443?up=10&down=20&auth=Case&auth_str="
	require(t, preview(catalog.Links, hy+"Case"))
	denied(t, preview(catalog.Links, hy+"case"))
}

func TestStructuredAliases(t *testing.T) {
	const clash = "proxies:\n  - {name: test, type: trojan, server: edge.example, port: 443, password: " + synthetic + ", sni: site.example, servername: SITE.example, fp: chrome, client-fingerprint: chrome}"
	require(t, preview(catalog.Clash, clash))
	denied(t, preview(catalog.Clash, strings.Replace(clash, "SITE.example", "false", 1)))
	payload := `{"v":"2","add":"edge.example","id":"` + uuid + `","port":"443","tls":"tls","sni":"site.example","servername":"site.example","fp":"chrome","client-fingerprint":"chrome"}`
	require(t, preview(catalog.Links, vm(payload)))
	denied(t, preview(catalog.Links, vm(strings.Replace(payload, "chrome", "edge", 1))))
}
