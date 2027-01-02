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

// NormalizeServer gives equivalent DNS names and IP literals one spelling.
func NormalizeServer(s string) string {
	if ip, err := netip.ParseAddr(s); err == nil {
		return ip.String()
	}
	return strings.ToLower(s)
}

// Normalize fills only protocol-defined defaults and canonical spellings.
func (c *Connection) Normalize() {
	c.Server = NormalizeServer(c.Server)
	if c.Protocol == "vmess" || c.Protocol == "vless" {
		c.Auth = strings.ToLower(c.Auth)
	}
	c.SNI = NormalizeServer(c.SNI)
	c.Host = strings.ToLower(c.Host)
	c.ShortID = strings.ToLower(c.ShortID)
	if c.Transport == "" {
		c.Transport = "tcp"
	}
	if c.Transport == "splithttp" {
		c.Transport = "xhttp"
	}
	if c.Protocol == "tuic" {
		c.TUIC.UUID = strings.ToLower(c.TUIC.UUID)
	}
	c.Authority = strings.ToLower(c.Authority)
	if (c.Transport == "ws" || c.Transport == "xhttp" || c.Transport == "httpupgrade") && c.Path == "" {
		c.Path = "/"
	}
}

func (c Connection) Engines() Engines {
	switch c.Protocol {
	case "wireguard":
		return Meta
	case "hysteria2", "tuic", "anytls", "hysteria":
		return Sing | Meta
	case "shadowsocks":
		if strings.HasPrefix(c.Method, "2022-") {
			return Sing | Meta
		}
	}
	if c.Flow != "" {
		return Ray | Meta
	}
	if c.PublicKey != "" || c.Transport == "xhttp" || c.Authority != "" || c.Mode == "multi" {
		return Ray
	}
	if c.Transport == "httpupgrade" {
		return Ray | Sing
	}
	return All
}

func validKey(key string, size int) bool {
	b, err := base64.StdEncoding.Strict().DecodeString(key)
	return err == nil && len(b) == size && base64.StdEncoding.EncodeToString(b) == key
}

func validLocalIP(value string, v6 bool) bool {
	ip, err := netip.ParseAddr(value)
	return err == nil && ip.Zone() == "" && !ip.Is4In6() && ip.Is6() == v6 && ip.IsGlobalUnicast()
}

func (c Connection) checkTransport() string {
	if c.Transport != "grpc" && (c.Service != "" || c.Authority != "") {
		return "serviceName"
	}
	if c.Transport != "xhttp" && c.Transport != "grpc" && c.Mode != "" {
		return "mode"
	}
	if c.Transport != "ws" && c.Transport != "xhttp" && c.Transport != "httpupgrade" && (c.Path != "" || c.Host != "") {
		return "transport"
	}
	switch c.Transport {
	case "tcp", "udp":
	case "grpc":
		if c.Service != "" && (!Text(c.Service, 1024) || strings.ContainsAny(c.Service, " \\?#") || slices.Contains(strings.Split(c.Service, "/"), "..")) {
			return "serviceName"
		}
		if c.Authority != "" && !Domain(c.Authority) {
			return "authority"
		}
		if !slices.Contains([]string{"", "gun", "multi"}, c.Mode) {
			return "mode"
		}
	case "ws", "xhttp", "httpupgrade":
		if c.Transport == "xhttp" && !slices.Contains([]string{"", "auto", "packet-up", "stream-up", "stream-one"}, c.Mode) {
			return "mode"
		}
		if !Text(c.Path, 2048) || !strings.HasPrefix(c.Path, "/") || strings.HasPrefix(c.Path, "//") || strings.ContainsAny(c.Path, "\\ #") {
			return "path"
		}
		path, _, _ := strings.Cut(c.Path, "?")
		decoded, err := url.PathUnescape(path)
		if err != nil || !Text(decoded, 2048) || strings.ContainsAny(decoded, "\\#") || strings.HasPrefix(decoded, "//") || slices.Contains(strings.Split(decoded, "/"), "..") {
			return "path"
		}
		if _, err := url.ParseRequestURI(c.Path); err != nil {
			return "path"
		}
		if c.Host != "" && !Domain(c.Host) {
			return "host"
		}
	default:
		return "transport"
	}
	return ""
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
	if field := c.checkTransport(); field != "" {
		return bad(field)
	}
	udp := slices.Contains([]string{"hysteria", "hysteria2", "tuic", "wireguard"}, c.Protocol)
	if (c.Transport == "udp") != udp {
		return bad("transport")
	}
	if c.Protocol != "tuic" && c.TUIC != (TUICOptions{}) || c.Protocol != "hysteria" && c.Hysteria != (HysteriaOptions{}) || c.Protocol != "wireguard" && c.WireGuard != (WireGuardOptions{}) {
		return bad("protocol")
	}
	if !c.TLS && (c.SNI != "" || c.ALPN != "") {
		return bad("tls")
	}
	if c.SNI != "" && !Server(c.SNI) {
		return bad("sni")
	}
	if c.ALPN != "" {
		seen := map[string]bool{}
		for _, a := range strings.Split(c.ALPN, ",") {
			if seen[a] || (a != "h2" && a != "http/1.1" && !(udp && a == "h3") && !(c.Protocol == "hysteria" && a == "hysteria")) {
				return bad("alpn")
			}
			seen[a] = true
		}
		if (c.Transport == "ws" || c.Transport == "httpupgrade") && c.ALPN != "http/1.1" || c.Transport == "grpc" && !seen["h2"] || c.Protocol == "hysteria2" && c.ALPN != "h3" {
			return bad("alpn")
		}
	}
	if c.Flow != "" && (c.Flow != "xtls-rprx-vision" || c.Transport != "tcp") {
		return bad("flow")
	}
	if c.Flow != "" || c.PublicKey != "" || c.ShortID != "" {
		if c.Protocol != "vless" || !c.TLS || c.SNI == "" || c.ALPN != "" || c.Fingerprint == "" {
			return bad("reality")
		}
		key, err := base64.RawURLEncoding.Strict().DecodeString(c.PublicKey)
		if err != nil || len(key) != 32 || bytes.Equal(key, make([]byte, 32)) || base64.RawURLEncoding.EncodeToString(key) != c.PublicKey {
			return bad("pbk")
		}
		if _, err := hex.DecodeString(c.ShortID); err != nil || len(c.ShortID) == 0 || len(c.ShortID) > 16 {
			return bad("sid")
		}
	}
	if c.Fingerprint != "" {
		if !c.TLS || !slices.Contains([]string{"vless", "vmess", "trojan"}, c.Protocol) || !slices.Contains([]string{"chrome", "firefox", "safari", "edge", "ios", "android"}, c.Fingerprint) {
			return bad("fp")
		}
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
		if c.TLS || c.Transport != "tcp" {
			return bad("transport")
		}
		switch c.Method {
		case "aes-128-gcm", "aes-256-gcm", "chacha20-ietf-poly1305":
		case "2022-blake3-aes-128-gcm", "2022-blake3-aes-256-gcm", "2022-blake3-chacha20-poly1305":
			size := 32
			if c.Method == "2022-blake3-aes-128-gcm" {
				size = 16
			}
			for _, k := range strings.Split(c.Auth, ":") {
				if !validKey(k, size) {
					return bad("password")
				}
			}
		default:
			return bad("method")
		}
	case "anytls":
		if !c.TLS || c.Transport != "tcp" {
			return bad("tls")
		}
	case "hysteria2", "hysteria", "tuic":
		if !c.TLS {
			return bad("tls")
		}
		if c.Protocol == "tuic" {
			if !uuid.MatchString(c.TUIC.UUID) || strings.Trim(c.TUIC.UUID, "0-") == "" {
				return bad("uuid")
			}
			if !slices.Contains([]string{"", "cubic", "new_reno", "bbr"}, c.TUIC.Congestion) {
				return bad("congestion-controller")
			}
			if !slices.Contains([]string{"", "native", "quic"}, c.TUIC.Relay) {
				return bad("udp-relay-mode")
			}
		}
		if c.Protocol == "hysteria" {
			if c.Hysteria.Up <= 0 || c.Hysteria.Up > 65535 {
				return bad("up")
			}
			if c.Hysteria.Down <= 0 || c.Hysteria.Down > 65535 {
				return bad("down")
			}
		}
	case "wireguard":
		w := c.WireGuard
		if c.TLS {
			return bad("tls")
		}
		if !validKey(c.Auth, 32) {
			return bad("private-key")
		}
		if !validKey(w.PeerKey, 32) {
			return bad("public-key")
		}
		if w.PreSharedKey != "" && !validKey(w.PreSharedKey, 32) {
			return bad("pre-shared-key")
		}
		if w.IP == "" && w.IPv6 == "" || w.IP != "" && !validLocalIP(w.IP, false) {
			return bad("ip")
		}
		if w.IPv6 != "" && !validLocalIP(w.IPv6, true) {
			return bad("ipv6")
		}
		if w.MTU != 0 && (w.MTU < 576 || w.MTU > 65535) {
			return bad("mtu")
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
