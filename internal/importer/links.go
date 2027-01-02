package importer

import (
	"bytes"
	"encoding/base64"
	"github.com/13266750/juejuncn_vpn/internal/catalog"
	"net"
	"net/netip"
	"net/url"
	"strings"
)

func unbase(s string) ([]byte, *catalog.Issue) {
	if s == "" || strings.ContainsAny(s, "\r\n\t ") {
		return nil, invalid("base64")
	}
	enc := base64.StdEncoding
	if strings.ContainsAny(s, "-_") {
		enc = base64.URLEncoding
	}
	if !strings.Contains(s, "=") {
		enc = enc.WithPadding(base64.NoPadding)
	}
	b, err := enc.Strict().DecodeString(s)
	if err != nil {
		return nil, invalid("base64")
	}
	if e := input(b); e != nil {
		return nil, e
	}
	return b, nil
}

func (p *parser) links(data []byte) *catalog.Issue {
	if !bytes.Contains(data, []byte("://")) {
		decoded, e := unbase(string(data))
		if e != nil {
			return e
		}
		data = bytes.TrimSpace(decoded)
		if !bytes.Contains(data, []byte("://")) {
			return invalid("links")
		}
	}
	for len(data) > 0 {
		raw, rest, _ := bytes.Cut(data, []byte{'\n'})
		data = rest
		if len(raw) > maxLine {
			return limit("line")
		}
		line := strings.TrimSpace(string(raw))
		if line == "" {
			continue
		}
		p.entries++
		if p.entries > catalog.MaxNodes {
			return limit("nodes")
		}
		n, e := parseLink(line)
		n.ShareLink = line
		p.add(n, p.entries, e)
	}
	if len(p.profile.Nodes) > 0 {
		p.defaultGroup()
		if len(p.profile.Groups) == 1 {
			p.profile.Routes.Final = p.profile.Groups[0].ID
		}
	}
	return nil
}

func vmess(s string) (catalog.Node, *catalog.Issue) {
	var n catalog.Node
	n.Protocol = "vmess"
	b, e := unbase(s)
	if e != nil {
		return n, e
	}
	m, e := readJSON(b)
	if e != nil {
		return n, e
	}
	f := inspect(m)
	f.certificates()
	if f.has("v") && f.num("v", true) != 2 {
		f.fail(unsupported("v"))
	}
	n.Alias = f.str("ps", "")
	n.Server = f.need("add")
	n.Port = f.num("port", true)
	n.Auth = f.need("id")
	if f.has("aid") && f.num("aid", true) != 0 {
		f.fail(unsupported("aid"))
	}
	f.expect("scy", "auto")
	n.Transport = f.str("net", "tcp")
	linkTransport(f, &n)
	if t := f.str("type", ""); t != "" && t != "none" {
		if n.Transport == "grpc" && n.Mode == "" {
			n.Mode = t
		} else {
			f.fail(unsupported("type"))
		}
	}
	n.Fingerprint = f.str("fp", "")
	switch f.str("tls", "") {
	case "", "none":
	case "tls":
		n.TLS = true
	default:
		f.fail(unsupported("tls"))
	}
	n.SNI = f.str("sni", "")
	n.ALPN = f.str("alpn", "")
	return n, f.finish()
}

func parseLink(line string) (catalog.Node, *catalog.Issue) {
	var n catalog.Node
	raw, frag, _ := strings.Cut(line, "#")
	scheme, body, ok := strings.Cut(raw, "://")
	if !ok {
		return n, invalid("scheme")
	}
	scheme = strings.ToLower(scheme)
	n.Protocol = scheme
	if !catalog.Text(line, maxLine) || strings.ContainsAny(raw, " \\") {
		return n, invalid("link")
	}
	alias, err := url.PathUnescape(frag)
	if err != nil || strings.Contains(frag, "#") {
		return n, invalid("fragment")
	}
	n.Alias = alias
	switch scheme {
	case "vmess":
		v, e := vmess(body)
		if alias != "" {
			v.Alias = alias
		}
		return v, e
	case "hy2", "hysteria2":
		n.Protocol = "hysteria2"
	case "hysteria", "hysteria1", "hy":
		n.Protocol = "hysteria"
	case "wireguard", "wg":
		n.Protocol = "wireguard"
	case "ss", "shadowsocks":
		scheme = "ss"
		n.Protocol = "shadowsocks"
	}
	main, query, _ := strings.Cut(body, "?")
	params, err := url.ParseQuery(query)
	if err != nil {
		return n, invalid("query")
	}
	m := object{}
	for k, v := range params {
		if len(v) != 1 || !catalog.Text(k, 64) || v[0] != "" && !catalog.Text(v[0], 2048) {
			if certField(k) != "" {
				return n, unsafeField(certField(k))
			}
			return n, invalid("query")
		}
		m[k] = v[0]
	}
	f := inspect(m)
	f.certificates()
	if t, ok := m["type"].(string); ok {
		n.Transport = t
	}
	switch n.Protocol {
	case "tuic", "hysteria", "hysteria2", "wireguard":
		n.Transport = "udp"
	case "shadowsocks", "vless", "trojan", "anytls":
	default:
		f.fail(unsupported("protocol"))
		return n, f.finish()
	}
	// Do not downgrade a certificate rejection to a skippable parse error.
	if f.err != nil && n.Protocol != "shadowsocks" {
		return n, f.err
	}
	main = strings.TrimSuffix(main, "/")
	legacy := scheme == "ss" && !strings.Contains(main, "@")
	if legacy {
		b, e := unbase(main)
		if e != nil {
			return n, e
		}
		main = string(b)
	}
	rawUser, endpoint, ok := strings.Cut(main, "@")
	if legacy {
		pos := strings.LastIndexByte(main, '@')
		if pos > 0 {
			rawUser = main[:pos]
			endpoint = main[pos+1:]
		}
	}
	if !ok && n.Protocol == "hysteria" {
		rawUser, endpoint, ok = "", main, true
	}
	if !ok || strings.ContainsAny(endpoint, "/@%") || scheme != "ss" && n.Protocol != "wireguard" && strings.Contains(rawUser, "/") {
		return n, invalid("authority")
	}
	host, port, err := net.SplitHostPort(endpoint)
	if err != nil {
		return n, invalid("port")
	}
	if strings.HasPrefix(endpoint, "[") {
		ip, e := netip.ParseAddr(host)
		if e != nil || !ip.Is6() {
			return n, invalid("server")
		}
	}
	n.Server = host
	n.Port = number(port)
	if !legacy {
		rawUser, err = url.PathUnescape(rawUser)
		if err != nil {
			return n, invalid("auth")
		}
	}
	if scheme == "ss" {
		if !strings.Contains(rawUser, ":") {
			b, e := unbase(rawUser)
			if e != nil {
				return n, e
			}
			rawUser = string(b)
		}
		n.Method, n.Auth, ok = strings.Cut(rawUser, ":")
		if !ok {
			return n, invalid("auth")
		}
		return n, f.finish()
	}
	if scheme == "vless" && strings.Contains(rawUser, ":") {
		return n, invalid("userinfo")
	}
	n.Auth = rawUser
	if n.Protocol == "wireguard" {
		wireGuardOptions(f, &n)
		return n, f.finish()
	}
	n.SNI = f.option("sni", "peer", "servername")
	n.ALPN = f.str("alpn", "")
	n.TLS = true
	switch n.Protocol {
	case "hysteria2":
		return n, f.finish()
	case "hysteria":
		if n.Auth == "" {
			n.Auth = f.option("auth", "auth_str", "auth-str")
		}
		hysteriaOptions(f, &n)
		return n, f.finish()
	case "tuic":
		n.TUIC.UUID, n.Auth, ok = strings.Cut(rawUser, ":")
		if !ok {
			f.fail(invalid("userinfo"))
		}
		tuicOptions(f, &n)
		return n, f.finish()
	case "anytls":
		f.expect("security", "tls")
		f.expect("type", "tcp")
		return n, f.finish()
	}
	n.Transport = f.str("type", "tcp")
	linkTransport(f, &n)
	if n.Transport == "tcp" {
		f.expect("headerType", "none")
	}
	n.Fingerprint = f.str("fp", "")
	if scheme == "vless" {
		f.expect("encryption", "none")
		security := f.need("security")
		switch security {
		case "tls":
			f.expect("flow", "")
		case "reality":
			n.Flow = f.str("flow", "")
			n.PublicKey = f.need("pbk")
			n.ShortID = f.need("sid")
		default:
			f.fail(unsupported("security"))
		}
	} else {
		f.expect("security", "tls")
	}
	return n, f.finish()
}
