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
	b, e := unbase(s)
	if e != nil {
		return n, e
	}
	m, e := readJSON(b)
	if e != nil {
		return n, e
	}
	f := inspect(m)
	if f.has("v") && f.num("v", true) != 2 {
		f.fail(unsupported("v"))
	}
	n.Protocol = "vmess"
	n.Alias = f.str("ps", "")
	n.Server = f.need("add")
	n.Port = f.num("port", true)
	n.Auth = f.need("id")
	if f.has("aid") && f.num("aid", true) != 0 {
		f.fail(unsupported("aid"))
	}
	f.expect("scy", "auto")
	if t := f.str("type", ""); t != "" && t != "none" {
		f.fail(unsupported("type"))
	}
	n.Transport = f.str("net", "tcp")
	n.Path = f.str("path", "")
	n.Host = f.str("host", "")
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
	if !catalog.Text(line, maxLine) || strings.ContainsAny(line, " \\") {
		return n, invalid("link")
	}
	raw, frag, _ := strings.Cut(line, "#")
	alias, err := url.PathUnescape(frag)
	if err != nil || strings.Contains(frag, "#") {
		return n, invalid("fragment")
	}
	n.Alias = alias
	scheme, body, ok := strings.Cut(raw, "://")
	if !ok {
		return n, invalid("scheme")
	}
	switch scheme {
	case "vmess":
		v, e := vmess(body)
		if alias != "" {
			v.Alias = alias
		}
		return v, e
	case "hy2", "hysteria2":
		n.Protocol = "hysteria2"
	case "vless", "trojan":
		n.Protocol = scheme
	case "ss":
		n.Protocol = "shadowsocks"
	default:
		return n, unsupported("protocol")
	}
	main, query, _ := strings.Cut(body, "?")
	params, err := url.ParseQuery(query)
	if err != nil {
		return n, invalid("query")
	}
	m := object{}
	for k, v := range params {
		if len(v) != 1 || !catalog.Text(k, 64) || !catalog.Text(v[0], 2048) {
			return n, invalid("query")
		}
		m[k] = v[0]
	}
	f := inspect(m)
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
	if !ok || strings.ContainsAny(endpoint, "/@%") || scheme != "ss" && strings.Contains(rawUser, "/") {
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
	n.SNI = f.str("sni", "")
	n.TLS = true
	if scheme == "hy2" || scheme == "hysteria2" {
		n.Transport = "udp"
		if v := f.str("insecure", "0"); v != "0" && v != "false" {
			f.fail(unsafeField("insecure"))
		}
		return n, f.finish()
	}
	n.Transport = f.str("type", "tcp")
	n.Host = f.str("host", "")
	n.Path = f.str("path", "")
	n.ALPN = f.str("alpn", "")
	if scheme == "vless" {
		f.expect("encryption", "none")
		security := f.need("security")
		switch security {
		case "tls":
		case "reality":
			n.Flow = f.need("flow")
			n.Fingerprint = f.need("fp")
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
