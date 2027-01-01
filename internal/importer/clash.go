package importer

import (
	"github.com/13266750/juejuncn_vpn/internal/catalog"
	"strings"
)

func ws(f fields, n *catalog.Node) {
	n.Path = f.str("path", "/")
	if f.has("headers") {
		h := f.child("headers")
		n.Host = h.need("Host")
		h.finish()
	}
	f.finish()
}

func clashNode(v any) (catalog.Node, *catalog.Issue) {
	f := inspect(v)
	var n catalog.Node
	n.Alias = f.need("name")
	n.Protocol = f.need("type")
	n.Server = f.need("server")
	n.Port = f.num("port", false)
	switch n.Protocol {
	case "vmess", "vless":
		n.Auth = f.need("uuid")
		if n.Protocol == "vmess" {
			f.expect("cipher", "auto")
			if f.has("alterId") && f.num("alterId", false) != 0 {
				f.fail(unsupported("alterId"))
			}
		} else {
			f.expect("encryption", "none")
			if f.has("reality-opts") {
				n.Flow = f.need("flow")
				n.Fingerprint = f.need("client-fingerprint")
				r := f.child("reality-opts")
				n.PublicKey = r.need("public-key")
				n.ShortID = r.need("short-id")
				r.finish()
			}
		}
	case "trojan", "hysteria2":
		n.Auth = f.need("password")
	case "ss":
		n.Protocol = "shadowsocks"
		n.Auth = f.need("password")
		n.Method = f.need("cipher")
	default:
		f.fail(unsupported("type"))
	}
	if n.Protocol == "hysteria2" {
		n.Transport = "udp"
	} else {
		n.Transport = f.str("network", "tcp")
		if f.has("ws-opts") {
			if n.Transport != "ws" {
				f.fail(unsupported("ws-opts"))
			}
			ws(f.child("ws-opts"), &n)
		}
	}
	if n.Protocol != "shadowsocks" {
		n.TLS = f.boolean("tls", n.Protocol == "trojan" || n.Protocol == "hysteria2")
		f.secure("skip-cert-verify")
		if f.has("servername") {
			n.SNI = f.need("servername")
		} else {
			n.SNI = f.str("sni", "")
		}
		n.ALPN = strings.Join(f.strings("alpn", 2), ",")
	}
	return n, f.finish()
}

func (p *parser) clash(data []byte) *catalog.Issue {
	m, e := readYAML(data)
	if e != nil {
		return e
	}
	f := inspect(m)
	p.names["DIRECT"] = catalog.Direct
	p.names["REJECT"] = catalog.Reject
	nodes := f.list("proxies", catalog.MaxNodes)
	groups := f.list("proxy-groups", catalog.MaxGroups)
	rules := f.strings("rules", catalog.MaxRules)
	if e = f.finish(); e != nil {
		return e
	}
	labels := map[string]bool{}
	for i, v := range nodes {
		if field := dangerousOption(v); field != "" {
			p.report(unsafeField(field), "node", i+1, false)
			continue
		}
		if m, ok := v.(object); ok {
			if name, ok := m["name"].(string); ok {
				if labels[name] || name == "DIRECT" || name == "REJECT" {
					return invalid("duplicate_tag")
				}
				labels[name] = true
			}
		}
		n, err := clashNode(v)
		p.add(n, i+1, err)
	}
	for i, v := range groups {
		g := inspect(v)
		name, kind := g.need("name"), g.need("type")
		members := g.strings("proxies", catalog.MaxNodes)
		if e := g.finish(); e != nil {
			p.report(e, "group", i+1, false)
			continue
		}
		if p.opts.NodesOnly {
			continue
		}
		if kind != "select" {
			p.report(unsupported("type"), "group", i+1, false)
			continue
		}
		if labels[name] {
			p.report(invalid("duplicate_tag"), "group", i+1, false)
			continue
		}
		p.group(name, members, "", i+1, false)
	}
	if (len(groups) == 0 || p.opts.NodesOnly) && len(p.profile.Nodes) > 0 {
		p.defaultGroup()
	}
	if p.opts.NodesOnly {
		p.warn("nodes_only", "已明确选择只导入节点，原分组和规则均不保留。")
	}
	if (len(rules) == 0 || p.opts.NodesOnly) && len(p.profile.Groups) > 0 {
		p.profile.Routes.Final = p.profile.Groups[0].ID
		p.warn("final", "没有导入默认规则，使用首个静态选择组。")
	}
	for i, line := range rules {
		parts := strings.Split(line, ",")
		for j := range parts {
			parts[j] = strings.TrimSpace(parts[j])
		}
		switch parts[0] {
		case "RULE-SET", "SCRIPT", "PROVIDER", "SUB-RULE":
			return unsafeField("rule")
		}
		if p.opts.NodesOnly {
			if strings.ContainsAny(line, "\\/") && parts[0] != "IP-CIDR" && parts[0] != "IP-CIDR6" || strings.Contains(line, "://") {
				return unsafeField("rule")
			}
			continue
		}
		if parts[0] == "MATCH" {
			if len(parts) != 2 || i+1 != len(rules) {
				p.report(invalid("match"), "rule", i+1, false)
				continue
			}
			p.profile.Routes.Final = p.names[parts[1]]
			if p.profile.Routes.Final == "" {
				p.missing("rule", "target", i+1)
			}
			continue
		}
		if len(parts) != 3 {
			p.report(unsupported("rule"), "rule", i+1, false)
			continue
		}
		var match string
		switch parts[0] {
		case "DOMAIN":
			match = "domain"
		case "DOMAIN-SUFFIX":
			match = "suffix"
		case "IP-CIDR", "IP-CIDR6":
			if strings.Contains(parts[1], ":") != (parts[0] == "IP-CIDR6") {
				p.report(invalid("cidr"), "rule", i+1, false)
				continue
			}
			match = "cidr"
		default:
			p.report(unsupported("match"), "rule", i+1, false)
			continue
		}
		p.rule(match, parts[1], p.names[parts[2]], i+1)
	}
	return nil
}

// Even explicit partial import cannot hide a dangerous option behind an
// earlier unsupported protocol or a nested extension.
func dangerousOption(v any) string {
	switch x := v.(type) {
	case object:
		for k, item := range x {
			field := strings.ToLower(k)
			switch field {
			case "script", "exec", "command", "proxy-providers", "rule-providers", "plugin", "certificate", "certificate_path", "file", "url", "external-ui":
				return field
			case "skip-cert-verify", "allowinsecure", "insecure":
				if item != false {
					return field
				}
			}
			if found := dangerousOption(item); found != "" {
				return found
			}
		}
	case []any:
		for _, item := range x {
			if found := dangerousOption(item); found != "" {
				return found
			}
		}
	}
	return ""
}
