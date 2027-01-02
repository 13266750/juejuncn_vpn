package catalog

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

var uuid = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
var numericLabel = regexp.MustCompile(`^(0x[0-9a-f]+|[0-9]+)$`)
var label = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

func Text(s string, max int) bool {
	return len(s) > 0 && len(s) <= max && utf8.ValidString(s) && !strings.Contains(s, "\x24{") &&
		!strings.Contains(s, "$(") && !strings.ContainsRune(s, '\uFFFD') &&
		!strings.ContainsFunc(s, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) })
}
func Domain(s string) bool {
	if len(s) > 253 || !strings.Contains(s, ".") {
		return false
	}
	parts := strings.Split(s, ".")
	for _, p := range parts {
		if !label.MatchString(p) {
			return false
		}
	}
	return !numericLabel.MatchString(parts[len(parts)-1])
}

var reserved = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"), netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"), netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("3fff::/20"),
}

func Server(s string) bool {
	a, err := netip.ParseAddr(s)
	if err != nil {
		if !Domain(s) {
			return false
		}
		for _, suffix := range []string{".localhost", ".local", ".internal", ".home.arpa", ".localdomain"} {
			if strings.HasSuffix(s, suffix) {
				return false
			}
		}
		return true
	}
	if a.Zone() != "" || a.Is4In6() || !a.IsGlobalUnicast() || a.IsPrivate() || (a.Is6() && a.As16()[0]&0xe0 != 0x20) {
		return false
	}
	for _, prefix := range reserved {
		if prefix.Contains(a) {
			return false
		}
	}
	return true
}

func Locator(s string) bool {
	if !Text(s, 4096) || strings.ContainsAny(s, "\\ #") {
		return false
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" || u.User != nil || !Server(strings.ToLower(u.Hostname())) || strings.HasSuffix(u.Host, ":") {
		return false
	}
	_, err = url.ParseQuery(u.RawQuery)
	if err != nil {
		return false
	}
	if u.Port() == "" {
		return true
	}
	port, e := strconv.ParseUint(u.Port(), 10, 16)
	return e == nil && port != 0
}

// Normalize fills only protocol-defined defaults and canonical spellings.
func (c *Connection) Normalize() {
	c.Server = strings.ToLower(c.Server)
	if ip, e := netip.ParseAddr(c.Server); e == nil {
		c.Server = ip.String()
	}
	if c.Protocol == "vmess" || c.Protocol == "vless" {
		c.Auth = strings.ToLower(c.Auth)
	}
	c.SNI = strings.ToLower(c.SNI)
	c.Host = strings.ToLower(c.Host)
	c.ShortID = strings.ToLower(c.ShortID)
	if c.Transport == "" {
		c.Transport = "tcp"
	}
	if c.Transport == "ws" && c.Path == "" {
		c.Path = "/"
	}
}

func (c Connection) Engines() Engines {
	if c.Protocol == "hysteria2" {
		return Sing | Meta
	}
	if c.Flow != "" {
		return Ray | Meta
	}
	return All
}

func (c Connection) Check() *Issue {
	bad := func(field string) *Issue {
		return &Issue{"unsupported_field", "node", field, 0, "字段无效或当前协议不支持该组合。"}
	}
	if !Server(c.Server) {
		return bad("server")
	}
	if c.Port < 1 || c.Port > 65535 {
		return bad("port")
	}
	if !Text(c.Auth, 1024) {
		return bad("auth")
	}
	if c.Protocol == "vmess" || c.Protocol == "vless" {
		if !uuid.MatchString(c.Auth) || strings.Trim(c.Auth, "0-") == "" {
			return bad("uuid")
		}
	}
	if c.Transport == "ws" {
		if !Text(c.Path, 2048) || !strings.HasPrefix(c.Path, "/") || strings.HasPrefix(c.Path, "//") || strings.ContainsAny(c.Path, "\\ #") {
			return bad("path")
		}
		path, _, _ := strings.Cut(c.Path, "?")
		decoded, err := url.PathUnescape(path)
		if err != nil || !Text(decoded, 2048) || strings.ContainsAny(decoded, "\\#") || strings.HasPrefix(decoded, "//") || slices.Contains(strings.Split(decoded, "/"), "..") {
			return bad("path")
		}
		if _, err := url.ParseRequestURI(c.Path); err != nil {
			return bad("path")
		}
		if c.Host != "" && !Domain(c.Host) {
			return bad("host")
		}
	} else if c.Transport != "tcp" && !(c.Transport == "udp" && c.Protocol == "hysteria2") || c.Path != "" || c.Host != "" {
		return bad("transport")
	}
	if !c.TLS && (c.SNI != "" || c.ALPN != "") {
		return bad("tls")
	}
	if c.SNI != "" && !Domain(c.SNI) {
		return bad("sni")
	}
	if c.ALPN != "" {
		seen := map[string]bool{}
		for _, a := range strings.Split(c.ALPN, ",") {
			if seen[a] || (a != "h2" && a != "http/1.1" && !(c.Protocol == "hysteria2" && a == "h3")) {
				return bad("alpn")
			}
			seen[a] = true
		}
		if c.Transport == "ws" && c.ALPN != "http/1.1" || c.Protocol == "hysteria2" && c.ALPN != "h3" {
			return bad("alpn")
		}
	}
	if c.Flow != "" {
		if c.Protocol != "vless" || c.Flow != "xtls-rprx-vision" || !c.TLS || c.Transport != "tcp" || c.SNI == "" || c.ALPN != "" {
			return bad("flow")
		}
		key, err := base64.RawURLEncoding.Strict().DecodeString(c.PublicKey)
		if err != nil || len(key) != 32 || bytes.Equal(key, make([]byte, 32)) || base64.RawURLEncoding.EncodeToString(key) != c.PublicKey {
			return bad("pbk")
		}
		if _, err := hex.DecodeString(c.ShortID); err != nil || len(c.ShortID) == 0 || len(c.ShortID) > 16 {
			return bad("sid")
		}
		if !slices.Contains([]string{"chrome", "firefox", "safari", "edge", "ios", "android"}, c.Fingerprint) {
			return bad("fp")
		}
	} else if c.PublicKey != "" || c.ShortID != "" || c.Fingerprint != "" {
		return bad("reality")
	}
	if c.Protocol != "shadowsocks" && c.Method != "" {
		return bad("method")
	}
	switch c.Protocol {
	case "vmess":
	case "vless", "trojan":
		if !c.TLS {
			return bad("tls")
		}
	case "shadowsocks":
		if c.TLS || c.Transport != "tcp" || !slices.Contains([]string{"aes-128-gcm", "aes-256-gcm", "chacha20-ietf-poly1305"}, c.Method) {
			return bad("method")
		}
	case "hysteria2":
		if !c.TLS || c.Transport != "udp" {
			return bad("transport")
		}
	default:
		return bad("protocol")
	}
	return nil
}

func NormalizeRule(kind, value string) (string, bool) {
	switch kind {
	case "domain", "suffix":
		value = strings.ToLower(value)
		return value, Domain(value)
	case "cidr":
		p, err := netip.ParsePrefix(value)
		if err != nil || p.Addr().Is4In6() {
			return "", false
		}
		return p.Masked().String(), true
	}
	return "", false
}
