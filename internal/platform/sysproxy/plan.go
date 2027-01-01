package sysproxy

import (
	"crypto/sha256"
	"encoding/json"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	win   = "wininet_default"
	mac   = "network_service"
	gnome = "gnome_session"
)

// Set differentiates an absent option (or inherited GSettings value) from an
// explicitly supplied empty value. Text always contains the effective value.
type value struct {
	Text string
	Set  bool
}

func explicit(s string) value { return value{s, true} }

type endpoint struct {
	Host, Port value
	On         bool
}
type entry struct {
	Name                 string
	ID                   [16]byte
	Mode, Server, Bypass value
	HTTP, HTTPS          endpoint
}
type snapshot struct {
	Platform string
	Owner    [16]byte
	Items    []entry
}

func identity(parts ...string) [16]byte {
	b, _ := json.Marshal(parts)
	h := sha256.Sum256(b)
	return [16]byte(h[:16])
}
func (s snapshot) same(other snapshot) bool {
	return s.Platform == other.Platform && s.Owner == other.Owner && slices.Equal(s.Items, other.Items)
}
func (s snapshot) with(step change) snapshot {
	s.Items = slices.Clone(s.Items)
	s.Items[step.index] = step.to
	return s
}

func safeText(text string) bool {
	return len(text) <= 32768 && utf8.ValidString(text) && !strings.ContainsRune(text, utf8.RuneError) && strings.IndexFunc(text, unicode.IsControl) < 0
}

func validTarget(platform string, t Target) bool {
	if (t.Host != "127.0.0.1" && t.Host != "::1" && t.Host != "localhost") || t.Port < 1 || t.Port > 65535 || t.Port == 9095 {
		return false
	}
	return validServices(platform, t.Services)
}

func validServices(platform string, services []string) bool {
	if platform != mac {
		return len(services) == 0
	}
	if len(services) < 1 || len(services) > 8 {
		return false
	}
	for i, n := range services {
		if !validName(n) || slices.Contains(services[:i], n) {
			return false
		}
	}
	return true
}

func validName(n string) bool {
	return n != "" && len(n) <= 255 && safeText(n) && n == strings.TrimSpace(n) && !strings.HasPrefix(n, "-") && !strings.HasPrefix(n, "*")
}

// Accept only unambiguous host names and numeric IP literals. In particular
// user info, schemes, paths, options and escaped delimiters are never persisted.
func validHost(h string) bool {
	if h == "" || len(h) > 253 {
		return false
	}
	if addr, err := netip.ParseAddr(h); err == nil {
		return addr.Zone() == ""
	}
	for _, part := range strings.Split(strings.TrimSuffix(h, "."), ".") {
		if len(part) == 0 || len(part) > 63 || part[0] == '-' || part[len(part)-1] == '-' {
			return false
		}
		for _, c := range part {
			if !(c == '-' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z') {
				return false
			}
		}
	}
	return true
}
func validPort(s string, allowZero bool) bool {
	n, err := strconv.ParseUint(s, 10, 16)
	return err == nil && (allowZero || n > 0) && strconv.FormatUint(n, 10) == s
}

// A bare WinINet server applies to other protocols too. Never replace it.
func winServer(s string) Code {
	if strings.ContainsAny(s, "@/\\%?#") {
		return UnsupportedAutoAuth
	}
	if s == "" {
		return ""
	}
	seen := map[string]bool{}
	for _, p := range strings.Split(strings.TrimSuffix(s, ";"), ";") {
		scheme, addr, ok := strings.Cut(p, "=")
		scheme = strings.ToLower(scheme)
		if !ok || scheme != "http" && scheme != "https" || seen[scheme] {
			return Irreversible
		}
		seen[scheme] = true
		h, port, err := net.SplitHostPort(addr)
		if err != nil || !validHost(h) || !validPort(port, false) {
			return Irreversible
		}
	}
	return ""
}

func build(s snapshot, t Target) (snapshot, Code) {
	if !validTarget(s.Platform, t) || len(s.Items) != max(1, len(t.Services)) || s.Owner == [16]byte{} {
		return snapshot{}, Irreversible
	}
	out := s
	out.Items = slices.Clone(s.Items)
	port := strconv.Itoa(t.Port)
	for i, e := range s.Items {
		if !safeText(e.Bypass.Text) || strings.ContainsAny(e.Bypass.Text, "@?#") || strings.Contains(e.Bypass.Text, "://") || !e.Bypass.Set && e.Bypass.Text != "" && s.Platform != gnome {
			return snapshot{}, Irreversible
		}
		if s.Platform != mac && (e.Name != "" || e.ID != [16]byte{}) {
			return snapshot{}, Irreversible
		}
		switch s.Platform {
		case win:
			if !e.Mode.Set || e.Mode.Text != "1" && e.Mode.Text != "2" && e.Mode.Text != "3" || !e.Server.Set && e.Server.Text != "" || e.Mode.Text != "1" && e.Server.Text == "" || e.HTTP != (endpoint{}) || e.HTTPS != (endpoint{}) {
				return snapshot{}, Irreversible
			}
			if c := winServer(e.Server.Text); c != "" {
				return snapshot{}, c
			}
			addr := net.JoinHostPort(t.Host, port)
			e.Server = explicit("http=" + addr + ";https=" + addr)
			if e.Mode.Text == "1" {
				e.Mode = explicit("3")
			}
		case mac, gnome:
			if e.Server != (value{}) {
				return snapshot{}, Irreversible
			}
			if s.Platform == mac {
				if e.Name != t.Services[i] || e.ID == [16]byte{} || e.Mode != (value{}) {
					return snapshot{}, Irreversible
				}
			} else {
				if e.Mode.Text != "none" && e.Mode.Text != "manual" {
					return snapshot{}, Irreversible
				}
				if e.Mode.Text != "manual" {
					e.Mode = explicit("manual")
				}
			}
			for _, ep := range []*endpoint{&e.HTTP, &e.HTTPS} {
				if s.Platform == mac && (!ep.Host.Set || !ep.Port.Set || ep.Host.Text == "") || s.Platform == gnome && ep.On {
					return snapshot{}, Irreversible
				}
				if ep.Host.Text != "" && !validHost(ep.Host.Text) || !validPort(ep.Port.Text, s.Platform == gnome && ep.Host.Text == "") {
					return snapshot{}, Irreversible
				}
				// Do not turn matching inherited defaults into user overrides.
				if ep.Host.Text != t.Host {
					ep.Host = explicit(t.Host)
				}
				if ep.Port.Text != port {
					ep.Port = explicit(port)
				}
				ep.On = s.Platform == mac
			}
		default:
			return snapshot{}, UnsupportedPlatform
		}
		out.Items[i] = e
	}
	return out, ""
}

const (
	connection  = "connection"
	web         = "web"
	secureWeb   = "secureweb"
	webState    = "webstate"
	secureState = "securewebstate"
	httpHost    = "http.host"
	httpPort    = "http.port"
	httpsHost   = "https.host"
	httpsPort   = "https.port"
	mode        = "mode"
)

type change struct {
	index int
	field string
	to    entry
}

// Generate both directions from actual snapshots. On macOS setting a server
// implicitly enables it. Restoring that protocol may take a second state call.
func steps(from, to snapshot, undo bool) []change {
	var list []change
	for i := range from.Items {
		if undo {
			i = len(from.Items) - 1 - i
		}
		a, b := from.Items[i], to.Items[i]
		add := func(field string, next entry) {
			if next != a {
				list = append(list, change{i, field, next})
				a = next
			}
		}
		switch from.Platform {
		case win:
			add(connection, b)
		case mac:
			fields := []string{web, secureWeb}
			if undo {
				slices.Reverse(fields)
			}
			for _, f := range fields {
				n := a
				dst, src, state := &n.HTTP, b.HTTP, webState
				if f == secureWeb {
					dst, src, state = &n.HTTPS, b.HTTPS, secureState
				}
				if dst.Host != src.Host || dst.Port != src.Port {
					*dst = src
					dst.On = true
					add(f, n)
				}
				dst.On = src.On
				add(state, n)
			}
		case gnome:
			fields := []string{httpHost, httpPort, httpsHost, httpsPort, mode}
			if undo {
				slices.Reverse(fields)
			}
			for _, f := range fields {
				n := a
				*linuxField(&n, f) = *linuxField(&b, f)
				add(f, n)
			}
		}
	}
	return list
}

func linuxField(e *entry, f string) *value {
	switch f {
	case httpHost:
		return &e.HTTP.Host
	case httpPort:
		return &e.HTTP.Port
	case httpsHost:
		return &e.HTTPS.Host
	case httpsPort:
		return &e.HTTPS.Port
	case mode:
		return &e.Mode
	}
	return nil
}
