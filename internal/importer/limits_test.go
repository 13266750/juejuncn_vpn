package importer

import (
	"bytes"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/13266750/juejuncn_vpn/internal/catalog"
)

func TestClashProtocolMatrix(t *testing.T) {
	key := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{5}, 32))
	data := yamlHead + `  - {name: vm, type: vmess, uuid: ` + uuid + `, cipher: auto, alterId: 0, server: vm.example, port: 443}
  - {name: ss, type: ss, password: synthetic-ss, cipher: aes-256-gcm, server: ss.example, port: 8080}
  - {name: hy, type: hysteria2, password: synthetic-hy, server: hy.example, port: 443, alpn: [h3]}
  - {name: reality, type: vless, uuid: ` + uuid + `, server: r.example, port: 443, tls: true, servername: site.example, client-fingerprint: chrome, flow: xtls-rprx-vision, reality-opts: {public-key: ` + key + `, short-id: "abcd"}}`
	s := require(t, preview(catalog.Clash, data))
	if len(s.Profiles[0].Nodes) != 5 || s.Profiles[0].Nodes[4].Engines() != catalog.Ray|catalog.Meta {
		t.Fatal("protocol intersection")
	}
	for i, bad := range []string{
		strings.Replace(data, "alterId: 0", "alterId: 1", 1),
		strings.Replace(data, "cipher: auto", "cipher: rc4", 1),
		strings.Replace(data, "aes-256-gcm", "aes-256-cfb", 1),
		strings.Replace(data, `"abcd"`, `"xx"`, 1),
		strings.Replace(data, "tls: true", "tls: false", 1),
		strings.Replace(data, "alpn: [h3]", "obfs: custom", 1),
	} {
		if _, ok := preview(catalog.Clash, bad).Candidate(); ok {
			t.Errorf("clash variant %d", i)
		}
	}
}

func TestPartialCannotBypassSecurity(t *testing.T) {
	multi := `{"outbounds":[{"tag":"proxy","protocol":"vless","settings":{"vnext":[{"address":"server.example","port":443,"users":[{"id":"` + uuid + `","encryption":"none"},{"id":"` + uuid + `","encryption":"none"}]}]},"streamSettings":{"security":"tls"}}]}`
	denied(t, preview(catalog.Xray, multi))
	denied(t, preview(catalog.Xray, strings.Replace(xray, `"protocol":"trojan"`, `"protocol":"trojan","proxySettings":{"tag":"other"}`, 1)))
	denied(t, preview(catalog.SingBox, strings.Replace(sing, `"type":"trojan"`, `"type":"trojan","detour":"other"`, 1)))
	opts := Options{Format: catalog.Clash, ValidOnly: true}
	for _, entry := range []string{
		"{type: invalid, script: synthetic}",
		"{name: B, type: unsupported, skip-cert-verify: true}",
		"{name: B, type: invalid, extra: {command: synthetic}}",
		"{name: B, type: invalid, plugin: x}",
	} {
		denied(t, Preview(catalog.Empty(), []byte(yamlHead+"  - "+entry), opts))
	}
	denied(t, Preview(catalog.Empty(), []byte(yamlHead+"  - {name: B, type: tuic}\nproxy-groups:\n  - {name: bad, type: select, proxies: [A, B]}"), opts))
	denied(t, preview(catalog.Links, link+"?type=ws&path=%2F..%2Ffile"))
	denied(t, preview(catalog.SingBox, strings.Replace(sing, "\"enabled\":true", "\"enabled\":true,\"certificate_path\":\"../ignored\"", 1)))
	denied(t, preview(catalog.Xray, strings.Replace(xray, `"security":"tls"`, `"security":"tls","tlsSettings":{"certificate":"ignored"}`, 1)))
}

func TestSizeDepthAndCounts(t *testing.T) {
	cases := []struct{ kind, text string }{
		{catalog.Clash, yamlHead + "proxy-groups:\n" + strings.Repeat("  - {name: group, type: select, proxies: [A]}\n", catalog.MaxGroups+1)},
		{catalog.Clash, yamlHead + "rules:\n" + strings.Repeat("  - DOMAIN,s.example,DIRECT\n", catalog.MaxRules+1)},
		{catalog.Clash, "proxies:\n" + strings.Repeat(proxy, catalog.MaxNodes+1)},
		{catalog.Clash, strings.Repeat("- ", maxDepth+1) + "{}"},
		{catalog.Clash, "proxies: [" + strings.Repeat("a,", maxEvents+1) + "]"},
		{catalog.SingBox, `{"entries":[` + strings.Repeat("1,", maxEvents) + `2]}`},
		{catalog.Links, link + "#" + strings.Repeat("x", 129)},
	}
	for i, c := range cases {
		r := preview(c.kind, c.text)
		if _, ok := r.Candidate(); ok || len(r.Errors) == 0 {
			t.Errorf("limit %d", i)
		}
	}
}
