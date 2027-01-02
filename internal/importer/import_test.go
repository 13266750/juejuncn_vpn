package importer

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/13266750/juejuncn_vpn/internal/catalog"
)

const (
	synthetic = "synth-IMPORT-only"
	host      = "edge.example"
	link      = "trojan://" + synthetic + "@" + host + ":443"
	uuid      = "12345678-1234-4123-8123-123456789abc"
	vless     = "vless://" + uuid + "@edge.example:443?encryption=none&security=tls"
	proxy     = "  - {name: A, type: trojan, server: edge.example, port: 443, password: " + synthetic + "}\n"
	yamlHead  = "proxies:\n" + proxy
	singOut   = `{"tag":"node","type":"trojan","server":"edge.example","server_port":443,"password":"` + synthetic + `","tls":{"enabled":true}}`
	sing      = `{"outbounds":[` + singOut + `],"route":{"final":"node"}}`
	xrayOut   = `{"tag":"node","protocol":"trojan","settings":{"servers":[{"address":"edge.example","port":443,"password":"` + synthetic + `"}]},"streamSettings":{"network":"tcp","security":"tls"}}`
	xray      = `{"outbounds":[` + xrayOut + `]}`
)

func vision() string {
	return "vless://" + uuid + "@edge.example:443?encryption=none&security=reality&flow=xtls-rprx-vision&sni=site.example&fp=chrome&pbk=" + base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{5}, 32)) + "&sid=a1b2"
}
func vm(s string) string { return "vmess://" + base64.RawURLEncoding.EncodeToString([]byte(s)) }
func require(t *testing.T, r Result) catalog.Snapshot {
	t.Helper()
	if s, ok := r.Candidate(); ok && s.Validate() == nil && len(r.Errors) == 0 {
		return s
	}
	t.Fatalf("无有效预览 %v", r.Errors)
	return catalog.Snapshot{}
}
func denied(t *testing.T, r Result) {
	t.Helper()
	if _, ok := r.Candidate(); ok || len(r.Errors) == 0 {
		t.Fatal("unexpected import")
	}
	for _, i := range r.Errors {
		if i.Code == "" || i.Hint == "" || i.Field == "" {
			t.Error("incomplete issue")
		}
	}
}
func preview(format, data string) Result {
	return Preview(catalog.Empty(), []byte(data), Options{Format: format})
}

func TestSubscriptionSafetyAndDetails(t *testing.T) {
	for _, tc := range []struct{ body, format, field string }{
		{link + "?type=grpc&serviceName=echo&insecure=1", catalog.Links, "insecure"},
		{link + "?type=httpupgrade&allowInsecure=true", catalog.Links, "allowInsecure"},
		{vm(`{"id":"` + uuid + `","net":"grpc","add":"edge.example","port":443,"allowInsecure":true}`), catalog.Links, "allowInsecure"},
		{yamlHead + "  - {name: denied, type: tuic, skip-cert-verify: true}", catalog.Clash, "skip-cert-verify"},
		{yamlHead + "  - {name: denied, type: vless, network: grpc, grpc-opts: {insecure: true}}", catalog.Clash, "insecure"},
	} {
		body := tc.body
		if tc.format == catalog.Links {
			body = link + "\n" + body
		}
		r := Preview(catalog.Empty(), []byte(body), Options{Format: tc.format, ValidOnly: true})
		denied(t, r)
		if len(r.Rejected) != 1 || r.Rejected[0].Index != 2 || r.Rejected[0].Field != tc.field || !strings.Contains(r.Rejected[0].Reason, "证书") || r.Changes.Unsupported != 1 {
			t.Fatal("unsafe option lost its diagnostic")
		}
	}
	for _, item := range []string{
		"ss://2022-blake3-aes-256-gcm:" + base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, 16)) + "@edge.example:443",
		"wireguard://synthetic@edge.example:443?address=10.0.0.2&publickey=invalid",
		"tuic://" + uuid + ":synthetic@edge.example:443?congestion_control=invalid",
		"hysteria://edge.example:443?auth=synthetic&upmbps=0&downmbps=2",
		"anytls://synthetic@edge.example:443?security=none",
		vless + "&type=grpc&serviceName=%0Aunsafe",
		link + "?type=httpupgrade&path=%2F..%2Ffile",
	} {
		denied(t, preview(catalog.Links, item))
	}
	data := strings.Join([]string{link + "?type=grpc&serviceName=One", link + "?type=grpc&serviceName=Two", link + "?type=xhttp&path=%2Fone", link + "?type=splithttp&path=%2Fone"}, "\n")
	r := preview(catalog.Links, base64.StdEncoding.EncodeToString([]byte(data)))
	require(t, r)
	if r.Changes.Added != 3 || r.Changes.Duplicates != 1 {
		t.Fatal("service or alias identity")
	}
}

func TestShareLinks(t *testing.T) {
	payload := `{"v":"2","add":"edge.example","id":"` + uuid + `","port":"443","net":"ws","aid":"0","scy":"auto","host":"ws.example","path":"/ws","tls":"tls","sni":"site.example","alpn":"http/1.1"}`
	legacy := "ss://" + base64.StdEncoding.EncodeToString([]byte("aes-128-gcm:"+synthetic+"@edge.example:443"))
	sip := "ss://" + base64.RawURLEncoding.EncodeToString([]byte("chacha20-ietf-poly1305:"+synthetic)) + "@edge.example:443/#desktop"
	data := strings.Join([]string{vm(payload), vless + "&type=ws&path=%2Fclient", vision(), link + "?type=ws&host=ws.example", legacy, sip, "hy2://" + synthetic + "@[2606:4700:4700::1111]:443?sni=tls.example"}, "\n")
	for _, text := range []string{data, base64.StdEncoding.EncodeToString([]byte(data)), base64.RawURLEncoding.EncodeToString([]byte(data))} {
		s := require(t, preview(catalog.Links, text))
		p := s.Profiles[0]
		if len(p.Nodes) != 7 || p.Nodes[2].Engines() != catalog.Ray|catalog.Meta || p.Nodes[6].Engines() != catalog.Sing|catalog.Meta || p.Nodes[1].Path != "/client" || len(p.Groups[0].Members) != 7 || len(s.Sources) > 0 {
			t.Fatal("link mapping")
		}
	}
	for i, bad := range []string{
		"tuic://synthetic", "ssr://invalid", "wireguard://invalid", "https://feed.example/unused",
		link + "?plugin=x", link + "?type=grpc&mode=invalid", link + "?type=xhttp&mode=invalid", link + "?allowInsecure=1", link + "?insecure=1", link + "?security=none",
		link + "?sni=a.example&%73ni=b.example", link + "?type=ws&path=%0d%0a", link + "?host=ws.example", link + "#%ff",
		"trojan://x@127.0.0.1:443", "trojan://x@localhost:443", "trojan://x@10.2.3.4:443", "trojan://x@0x7f.0.0.1:443",
		"trojan://x@[::ffff:127.0.0.1]:443", "trojan://x@::1:443", "trojan://x@[edge.example]:443", "trojan://x@edge.example:0",
		"trojan://x@edge.example:65536", "trojan://x@edge.example:443/path", "trojan://x@@edge.example:443",
		"hy2://x@edge.example:443,444", "hysteria2://x@edge.example:443?obfs=test", "hy2://x@edge.example:443?insecure=true",
		strings.Replace(vless, "none", "aes", 1), strings.Replace(vless, "tls", "none", 1), vless + "&flow=xtls-rprx-vision",
		strings.Replace(vision(), "a1b2", "a1b", 1), strings.Replace(vision(), "chrome", "custom", 1), vision() + "&type=ws", vision() + "&alpn=h2",
		strings.Replace(vision(), "pbk=", "pbk=@", 1), strings.Replace(vision(), "sni=", "unknown=", 1),
		sip[:strings.Index(sip, "#")] + "?plugin=x", "ss://rc4:x@edge.example:443", "ss://2022-blake3-aes-128-gcm:x@edge.example:443",
		vm(strings.Replace(payload, `"0"`, `"1"`, 1)), vm(strings.Replace(payload, "auto", "none", 1)), vm(strings.Replace(payload, `"ws"`, `"grpc"`, 1)),
		base64.StdEncoding.EncodeToString([]byte(base64.StdEncoding.EncodeToString([]byte(link)))),
	} {
		t.Run(fmt.Sprintf("bad-%02d", i), func(t *testing.T) { denied(t, preview(catalog.Links, bad)) })
	}
}

func TestPreviewAndUpdate(t *testing.T) {
	opts := Options{Format: catalog.Links, Subscription: "https://feed.example/update?source=" + synthetic, Name: synthetic}
	other := strings.Replace(link, "edge.", "other.", 1)
	r := Preview(catalog.Empty(), []byte(link+"#"+synthetic+"\n"+link+"#rename\n"+other+"#"+synthetic), opts)
	s := require(t, r)
	p := s.Profiles[0]
	if r.Changes.Added != 2 || r.Changes.Duplicates != 1 || len(s.Sources) != 1 {
		t.Fatal("dedup")
	}
	s.Profiles[0].Groups[0].Selected = p.Nodes[1].ID
	opts.UpdateProfile = p.ID
	opts.Subscription = ""
	r = Preview(s, []byte(other+"#name\n"+link+"#new"), opts)
	n := require(t, r)
	if r.Changes.Kept != 2 || n.Profiles[0].Nodes[1].ID != p.Nodes[0].ID || n.Profiles[0].Groups[0].Selected != p.Nodes[1].ID || n.Sources[0].ID != s.Sources[0].ID {
		t.Fatal("selection or identity changed")
	}
	n.Profiles[0].Nodes[0].Auth = ""
	if require(t, r).Profiles[0].Nodes[0].Auth == "" {
		t.Fatal("candidate shared")
	}
	rr := Preview(s, []byte(link), opts)
	denied(t, rr)
	if rr.Changes.InvalidReferences == 0 {
		t.Fatal("missing invalid reference count")
	}
	denied(t, Preview(s, []byte(strings.Replace(other, synthetic, "new-synthetic", 1)), opts))
	opts.Subscription = "https://different.example/"
	denied(t, Preview(s, []byte(other), opts))
	opts.UpdateProfile = ""
	n = require(t, Preview(s, []byte(link), opts))
	if n.Profiles[1].Nodes[0].ID == p.Nodes[0].ID {
		t.Fatal("cross-source dedup")
	}
	for _, bad := range []string{"http://feed.example/", "file:///ignored", "https://127.0.0.1/", "https://u@feed.example/"} {
		opts.Subscription = bad
		denied(t, Preview(catalog.Empty(), []byte(link), opts))
	}
}

func TestPartialAndSafeDiagnostics(t *testing.T) {
	raw := []byte(link + "#" + synthetic + "\nunknown://" + synthetic)
	opts := Options{Format: catalog.Links}
	r := Preview(catalog.Empty(), raw, opts)
	denied(t, r)
	if r.Errors[0].Index != 2 || r.Errors[0].Field != "protocol" {
		t.Fatal("location")
	}
	opts.ValidOnly = true
	ok := Preview(catalog.Empty(), raw, opts)
	s := require(t, ok)
	if ok.Changes.Unsupported != 1 || len(ok.Warnings) < 2 {
		t.Fatal("silent drop")
	}
	for _, v := range []any{r, ok, ok.View, s, s.View(), r.Errors, preview(catalog.SingBox, `{"`+synthetic+`":true}`)} {
		b, e := json.Marshal(v)
		if e != nil {
			t.Fatal("safe marshal")
		}
		for _, word := range []string{host, synthetic, uuid, "trojan://"} {
			if bytes.Contains(b, []byte(word)) || strings.Contains(fmt.Sprintf("%#v", v), word) {
				t.Fatal("diagnostics contain private input")
			}
		}
	}
}

func TestClashGroupsAndRules(t *testing.T) {
	data := yamlHead + `  - {name: B, type: vless, uuid: ` + uuid + `, tls: true, server: b.example, port: 443, network: ws, ws-opts: {path: /ws, headers: {Host: h.example}}}
proxy-groups:
  - name: choose
    type: select
    proxies: [B, A]
rules:
  - DOMAIN,A.Example,DIRECT
  - DOMAIN-SUFFIX,b.example,choose
  - IP-CIDR,10.1.1.1/8,REJECT
  - IP-CIDR6,::1/128,A
  - MATCH,choose`
	p := require(t, preview(catalog.Clash, data)).Profiles[0]
	if len(p.Groups) != 1 || len(p.Routes.Rules) != 4 || p.Routes.Final != p.Groups[0].ID || p.Groups[0].Selected != p.Nodes[1].ID || p.Routes.Rules[2].Value != "10.0.0.0/8" || p.Nodes[1].Host != "h.example" {
		t.Fatal("clash graph")
	}
	for i, bad := range []string{
		yamlHead + proxy, strings.Replace(data, "type: select", "type: url-test", 1), strings.Replace(data, "B, A", "choose, A", 1),
		strings.Replace(data, "MATCH", "UNKNOWN", 1), strings.Replace(data, "choose\n  - IP", "missing\n  - IP", 1),
		strings.Replace(data, "Host:", "Cookie:", 1), strings.Replace(data, "type: trojan", "type: trojan, skip-cert-verify: true", 1),
		yamlHead + "proxy-providers: {}", yamlHead + "script: run", yamlHead + "rules: [\"RULE-SET,file,A\"]", yamlHead + "rules: [\"DOMAIN,test.example,A\"]",
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) { denied(t, preview(catalog.Clash, bad)) })
	}
	opts := Options{Format: catalog.Clash, NodesOnly: true}
	rr := Preview(catalog.Empty(), []byte(strings.Replace(data, "type: select", "type: fallback", 1)), opts)
	if len(require(t, rr).Profiles[0].Routes.Rules) != 0 || len(rr.Warnings) < 2 {
		t.Fatal("nodes only")
	}
	denied(t, Preview(catalog.Empty(), []byte(yamlHead+"script: run"), opts))
}

func TestNativeSubset(t *testing.T) {
	a := `{"log":{"level":"warn"},"dns":{"servers":[{"type":"local","tag":"sys"}],"final":"sys"},"inbounds":[{"type":"mixed","listen":"127.0.0.1","listen_port":9999}],"outbounds":[{"type":"selector","tag":"g","outbounds":["node"]},` + singOut + `,{"type":"direct","tag":"d"}],"route":{"final":"g","rules":[{"domain_suffix":["example.org","test.example"],"outbound":"d"},{"ip_cidr":"10.0.0.0/8","action":"reject"}]}}`
	b := `{"dns":{"servers":["localhost"]},"stats":{},"api":{"tag":"old","services":["StatsService"]},"outbounds":[` + xrayOut + `,{"protocol":"blackhole","tag":"b","settings":{}}],"routing":{"domainStrategy":"AsIs","rules":[{"type":"field","domain":["domain:example.org","full:test.example"],"outboundTag":"b"},{"type":"field","ip":["10.0.0.0/8"],"outboundTag":"node"}]}}`
	for kind, data := range map[string]string{catalog.SingBox: a, catalog.Xray: b} {
		r := preview(kind, data)
		s := require(t, r)
		if len(r.Warnings) < 3 || len(s.Profiles[0].Routes.Rules) != 3 || s.Profiles[0].FormatLock != kind || s.Settings.Observe || s.Settings.Ports.HTTP != 2080 {
			t.Fatal("native projection")
		}
		denied(t, preview("", data))
	}
	for i, bad := range []string{
		strings.Replace(a, "127.0.0.1", "0.0.0.0", 1), strings.Replace(a, "127.0.0.1", "::1", 1), strings.Replace(a, "local", "https", 1),
		strings.Replace(a, `"enabled":true`, `"enabled":true,"insecure":true`, 1), strings.Replace(a, `"level":"warn"`, `"output":"../out"`, 1),
		strings.Replace(a, `"domain_suffix"`, `"rule_set"`, 1), strings.Replace(a, `"final":"g"`, `"final":"absent"`, 1),
		strings.Replace(a, `"tag":"d"`, `"tag":"node"`, 1), strings.Replace(a, `"tag":"d"`, `"detour":"node"`, 1),
		`{"outbounds":[` + singOut + `]}`, `{"experimental":{},"outbounds":[]}`, xray,
	} {
		t.Run(fmt.Sprintf("sing-%d", i), func(t *testing.T) { denied(t, preview(catalog.SingBox, bad)) })
	}
	for i, bad := range []string{
		strings.Replace(b, "AsIs", "IPIfNonMatch", 1), strings.Replace(b, "domain:", "geosite:", 1), strings.Replace(b, "StatsService", "HandlerService", 1),
		strings.Replace(b, `"security":"tls"`, `"security":"tls","tlsSettings":{"allowInsecure":true}`, 1),
		strings.Replace(b, `"servers":[{"address"`, `"servers":[{},{"address"`, 1),
		strings.Replace(b, `"settings":{}`, `"settings":{"response":{"type":"http"}}`, 1),
		strings.Replace(b, "localhost", "resolver.example", 1), sing,
	} {
		t.Run(fmt.Sprintf("ray-%d", i), func(t *testing.T) { denied(t, preview(catalog.Xray, bad)) })
	}
}

func TestXraySettingsLayouts(t *testing.T) {
	const endpoint = `"address":"edge.example","port":443`
	const account = `"id":"` + uuid + `","encryption":"none"`
	const flat = endpoint + "," + account
	const legacy = `"vnext":[{` + endpoint + `,"users":[{` + account + `}]}]`
	const password = `"password":"` + synthetic + `"`
	const servers = `"servers":[{` + endpoint + "," + password + `}]`
	read := func(protocol, settings string) Result {
		return preview(catalog.Xray, `{"outbounds":[{"tag":"node","protocol":"`+protocol+`","settings":{`+settings+`},"streamSettings":{"security":"tls"}}]}`)
	}
	for _, tc := range []struct{ protocol, flat, wrapped string }{
		{"vless", flat, legacy},
		{"trojan", endpoint + "," + password, servers},
	} {
		a := require(t, read(tc.protocol, tc.flat))
		b := require(t, read(tc.protocol, tc.wrapped))
		if a.Profiles[0].Nodes[0].Connection != b.Profiles[0].Nodes[0].Connection {
			t.Fatal("legacy endpoint changed")
		}
		denied(t, read(tc.protocol, tc.flat+","+tc.wrapped))
		denied(t, read(tc.protocol, tc.flat+`,"proxySettings":{}`))
		denied(t, read(tc.protocol, tc.flat+`,"unknown":true`))
	}
	for _, bad := range []string{
		flat + "," + password, flat + `,"users":[]`, flat + `,"servers":[]`,
		endpoint + `,"users":[{` + account + `}]`, account,
		`"vnext":[{` + flat + `,"users":[{` + account + `}]}]`,
	} {
		denied(t, read("vless", bad))
	}
	denied(t, read("trojan", endpoint+","+password+`,"method":"aes-256-gcm"`))
}

func TestDocumentLimits(t *testing.T) {
	for i, input := range []string{
		"proxies: &items []\nother: *items", "proxies: !!seq []", "proxies: [{<<: {name: foo}}]",
		yamlHead + "---\n" + yamlHead, yamlHead + yamlHead, "1: a\n" + yamlHead, strings.Repeat("[", 34) + strings.Repeat("]", 34),
		"proxies: [!unsafe {}]", strings.Replace(yamlHead, "name: A", "name: A, name: B", 1),
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) { denied(t, preview(catalog.Clash, input)) })
	}
	for _, input := range []string{sing + sing, strings.Replace(sing, "443", "\"443\"", 1), strings.Replace(sing, `"server":`, `"server":"a.example","ser\u0076er":`, 1), strings.Repeat("[", 34) + strings.Repeat("]", 34), "{", string([]byte{0xff})} {
		denied(t, preview(catalog.SingBox, input))
	}
	for _, input := range []string{strings.Repeat("x", catalog.MaxBytes+1), link + "#" + strings.Repeat("x", maxLine), strings.Repeat(link+"\n", catalog.MaxNodes+1)} {
		denied(t, preview(catalog.Links, input))
	}
}

func FuzzPreview(f *testing.F) {
	for _, s := range []string{sing, xray, link, yamlHead, "[{}", vision()} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, data string) {
		if len(data) > 65536 {
			t.Skip()
		}
		for _, kind := range []string{catalog.Links, catalog.Clash, catalog.SingBox, catalog.Xray} {
			r := preview(kind, data)
			if x, ok := r.Candidate(); ok {
				if x.Validate() != nil || len(r.Errors) > 0 {
					t.Fatal("invalid candidate")
				}
			} else if len(r.Errors) == 0 {
				t.Fatal("missing error")
			}
		}
	})
}
