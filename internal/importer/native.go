package importer

import (
	"github.com/13266750/juejuncn_vpn/internal/catalog"
	"slices"
	"strings"
)

// The imported controls are never reused. Even sections being replaced must
// conform to a bounded, local, file-free schema.
func (p *parser) clientSections(f fields, sing bool) {
	if f.has("inbounds") {
		for _, v := range f.list("inbounds", 8) {
			in := f.from(v, "inbounds")
			if in.need("listen") != "127.0.0.1" {
				in.fail(unsafeField("listen"))
			}
			in.str("tag", "")
			if sing {
				if !slices.Contains([]string{"mixed", "http", "socks"}, in.need("type")) {
					in.fail(unsupported("type"))
				}
				if in.num("listen_port", false) < 1 {
					in.fail(invalid("listen_port"))
				}
			} else {
				if !slices.Contains([]string{"http", "socks"}, in.need("protocol")) {
					in.fail(unsupported("protocol"))
				}
				if in.num("port", false) < 1 {
					in.fail(invalid("port"))
				}
				if in.has("settings") {
					settings := in.child("settings")
					settings.expect("auth", "noauth")
					settings.secure("udp")
					settings.finish()
				}
			}
			in.finish()
		}
		p.warn("inbounds", "原入口将由客户端的回环入口替换。")
	}
	if f.has("log") {
		log := f.child("log")
		level := "level"
		if !sing {
			level = "loglevel"
			log.expect("access", "none")
			log.expect("error", "none")
		} else {
			log.boolean("disabled", false)
			log.boolean("timestamp", false)
		}
		if !slices.Contains([]string{"", "none", "trace", "debug", "info", "warn", "warning", "error", "fatal", "panic"}, log.str(level, "")) {
			log.fail(invalid(level))
		}
		log.finish()
		p.warn("log", "原日志选项将由客户端的受限日志策略替换。")
	}
	if f.has("dns") {
		dns := f.child("dns")
		if dns.has("servers") {
			if sing {
				server := dns.one("servers")
				tag := server.str("tag", "")
				if server.has("type") {
					server.expect("type", "local")
				} else {
					if server.need("address") != "local" {
						server.fail(unsupported("address"))
					}
				}
				server.finish()
				if dns.has("final") && dns.need("final") != tag {
					dns.fail(invalid("final"))
				}
			} else {
				servers := dns.strings("servers", 1)
				if len(servers) != 1 || servers[0] != "localhost" {
					dns.fail(unsupported("servers"))
				}
			}
		}
		dns.finish()
		p.warn("dns", "仅保留系统解析策略。")
	}
	if !sing {
		if f.has("stats") {
			f.child("stats").finish()
			p.warn("stats", "原统计开关由客户端重建，默认关闭。")
		}
		if f.has("api") {
			api := f.child("api")
			api.str("tag", "")
			services := api.strings("services", 1)
			if len(services) != 1 || services[0] != "StatsService" {
				api.fail(unsupported("services"))
			}
			api.finish()
			p.warn("api", "原 API 设置不保留，观测默认关闭。")
		}
	}
}

func (p *parser) native(data []byte) *catalog.Issue {
	m, e := readJSON(data)
	if e != nil {
		return e
	}
	f := inspect(m)
	sing := p.opts.Format == catalog.SingBox
	p.clientSections(f, sing)
	out := f.list("outbounds", catalog.MaxNodes+catalog.MaxGroups+2)
	if len(out) == 0 {
		f.fail(invalid("outbounds"))
	}
	routeKey := "routing"
	if sing {
		routeKey = "route"
	}
	var routing object
	if f.has(routeKey) {
		routing = f.child(routeKey).m
	}
	if e = f.finish(); e != nil {
		return e
	}
	type selector struct {
		name     string
		members  []string
		selected string
		index    int
	}
	var groups []selector
	var first string
	tags := map[string]bool{}
	for i, v := range out {
		o := inspect(v)
		tag := o.need("tag")
		if i == 0 {
			first = tag
		}
		if !catalog.Text(tag, 128) || tags[tag] {
			o.fail(invalid("tag"))
		}
		tags[tag] = true
		key := "protocol"
		if sing {
			key = "type"
		}
		kind := o.need(key)
		switch {
		case sing && kind == "selector":
			groups = append(groups, selector{tag, o.strings("outbounds", catalog.MaxNodes), o.str("default", ""), i + 1})
			if len(groups) > catalog.MaxGroups {
				return limit("groups")
			}
		case sing && (kind == "direct" || kind == "block"), !sing && (kind == "freedom" || kind == "blackhole"):
			if !sing && o.has("settings") {
				o.child("settings").finish()
			}
			target := catalog.Direct
			if kind == "block" || kind == "blackhole" {
				target = catalog.Reject
			}
			o.fail(p.register(tag, target))
		default:
			p.entries++
			if p.entries > catalog.MaxNodes {
				return limit("nodes")
			}
			n := catalog.Node{Alias: tag}
			n.Protocol = kind
			if sing {
				singNode(o, &n)
			} else {
				rayNode(o, &n)
			}
			p.add(n, i+1, o.finish())
			continue
		}
		p.report(o.finish(), "outbound", i+1, false)
	}
	for _, g := range groups {
		p.group(g.name, g.members, g.selected, g.index, false)
	}
	if sing {
		if routing == nil {
			return invalid("final")
		}
		return p.singRoutes(inspect(routing))
	}
	p.profile.Routes.Final = p.names[first]
	if routing != nil {
		return p.rayRoutes(inspect(routing))
	}
	return nil
}

func singNode(o fields, n *catalog.Node) {
	n.Server = o.need("server")
	n.Port = o.num("server_port", false)
	switch n.Protocol {
	case "vmess", "vless":
		n.Auth = o.need("uuid")
		if n.Protocol == "vmess" {
			o.expect("security", "auto")
			if o.has("alter_id") && o.num("alter_id", false) != 0 {
				o.fail(unsupported("alter_id"))
			}
		} else {
			o.expect("flow", "")
		}
	case "shadowsocks":
		n.Method = o.need("method")
		n.Auth = o.need("password")
	case "trojan", "hysteria2":
		n.Auth = o.need("password")
		if n.Protocol == "hysteria2" {
			n.Transport = "udp"
		}
	default:
		o.fail(unsupported("type"))
	}
	if o.has("tls") {
		tls := o.child("tls")
		n.TLS = tls.boolean("enabled", false)
		tls.secure("insecure")
		n.SNI = tls.str("server_name", "")
		n.ALPN = strings.Join(tls.strings("alpn", 2), ",")
		tls.finish()
	}
	if o.has("transport") {
		t := o.child("transport")
		if t.need("type") != "ws" {
			t.fail(unsupported("transport"))
		}
		n.Transport = "ws"
		ws(t, n)
	}
}

// rayCredentials accepts either flat settings or one legacy endpoint. Finish
// each wrapper before descending so fields from both layouts cannot be mixed.
func rayCredentials(settings fields, n *catalog.Node, wrapper string) fields {
	nested := settings.has(wrapper)
	endpoint := settings
	if nested {
		endpoint = settings.one(wrapper)
		settings.finish()
	}
	n.Server = endpoint.need("address")
	n.Port = endpoint.num("port", false)
	if nested && wrapper == "vnext" {
		user := endpoint.one("users")
		endpoint.finish()
		return user
	}
	return endpoint
}

func rayNode(o fields, n *catalog.Node) {
	settings := o.child("settings")
	switch n.Protocol {
	case "vmess", "vless":
		user := rayCredentials(settings, n, "vnext")
		n.Auth = user.need("id")
		if n.Protocol == "vmess" {
			if user.has("alterId") && user.num("alterId", false) != 0 {
				user.fail(unsupported("alterId"))
			}
			user.expect("security", "auto")
		} else {
			if user.need("encryption") != "none" {
				user.fail(unsupported("encryption"))
			}
			n.Flow = user.str("flow", "")
		}
		user.finish()
	case "trojan", "shadowsocks":
		server := rayCredentials(settings, n, "servers")
		n.Auth = server.need("password")
		if n.Protocol == "shadowsocks" {
			n.Method = server.need("method")
		}
		server.finish()
	default:
		o.fail(unsupported("protocol"))
		return
	}
	if !o.has("streamSettings") {
		return
	}
	s := o.child("streamSettings")
	n.Transport = s.str("network", "tcp")
	if n.Transport == "ws" && s.has("wsSettings") {
		w := s.child("wsSettings")
		if w.has("host") {
			n.Host = w.need("host")
			if w.has("headers") {
				w.fail(unsupported("headers"))
			}
		}
		ws(w, n)
	}
	security := s.str("security", "none")
	switch security {
	case "tls":
		n.TLS = true
		if s.has("tlsSettings") {
			tls := s.child("tlsSettings")
			tls.secure("allowInsecure")
			n.SNI = tls.str("serverName", "")
			n.ALPN = strings.Join(tls.strings("alpn", 2), ",")
			tls.finish()
		}
	case "reality":
		n.TLS = true
		r := s.child("realitySettings")
		n.SNI = r.need("serverName")
		n.PublicKey = r.need("publicKey")
		n.ShortID = r.need("shortId")
		n.Fingerprint = r.need("fingerprint")
		r.finish()
	case "none":
	default:
		s.fail(unsupported("security"))
	}
	if (security == "reality") != (n.Flow != "") {
		s.fail(unsupported("flow"))
	}
	s.finish()
}

func (p *parser) singRoutes(f fields) *catalog.Issue {
	p.profile.Routes.Final = p.names[f.need("final")]
	rules := f.list("rules", catalog.MaxRules)
	if e := f.finish(); e != nil {
		return e
	}
	for i, v := range rules {
		r := inspect(v)
		var target string
		switch r.str("action", "route") {
		case "route":
			target = p.names[r.need("outbound")]
		case "reject":
			target = catalog.Reject
		default:
			r.fail(unsupported("action"))
		}
		var kind, key string
		switch {
		case r.has("domain"):
			kind = "domain"
			key = "domain"
		case r.has("domain_suffix"):
			kind = "suffix"
			key = "domain_suffix"
		case r.has("ip_cidr"):
			kind = "cidr"
			key = "ip_cidr"
		default:
			r.fail(unsupported("match"))
		}
		values := ruleValues(r, key)
		if e := r.finish(); e != nil {
			p.report(e, "rule", i+1, false)
			continue
		}
		for _, value := range values {
			p.rule(kind, value, target, i+1)
		}
	}
	return nil
}
func ruleValues(r fields, key string) []string {
	if _, ok := r.m[key].(string); ok {
		return []string{r.need(key)}
	}
	a := r.strings(key, catalog.MaxRules)
	if len(a) == 0 {
		r.fail(invalid("match"))
	}
	return a
}
func (p *parser) rayRoutes(f fields) *catalog.Issue {
	f.expect("domainStrategy", "AsIs")
	rules := f.list("rules", catalog.MaxRules)
	if e := f.finish(); e != nil {
		return e
	}
	for i, v := range rules {
		r := inspect(v)
		if r.need("type") != "field" {
			r.fail(unsupported("type"))
		}
		target := p.names[r.need("outboundTag")]
		key := "domain"
		if r.has("ip") {
			key = "ip"
		}
		values := r.strings(key, catalog.MaxRules)
		if len(values) == 0 {
			r.fail(invalid("match"))
		}
		if e := r.finish(); e != nil {
			p.report(e, "rule", i+1, false)
			continue
		}
		for _, value := range values {
			kind := "cidr"
			if key == "domain" {
				prefix, v, ok := strings.Cut(value, ":")
				if !ok || prefix != "full" && prefix != "domain" {
					p.report(unsupported("domain"), "rule", i+1, false)
					continue
				}
				kind = "domain"
				if prefix == "domain" {
					kind = "suffix"
				}
				value = v
			}
			p.rule(kind, value, target, i+1)
		}
	}
	return nil
}
