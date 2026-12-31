package sysproxy

import (
	"strings"
)

const (
	proxySchema = "org.gnome.system.proxy"
	settings    = "/usr/bin/gsettings"
	dconf       = "/usr/bin/dconf"
	gdbus       = "/usr/bin/gdbus"
)

// GVariant strings are quoted. Only accept the plain subset that can be
// represented losslessly as a host name, mode, or bypass entry.
func variant(s string) (string, bool) {
	if len(s) < 2 || s[0] != s[len(s)-1] || s[0] != '\'' && s[0] != '"' {
		return "", false
	}
	text := s[1 : len(s)-1]
	return text, safeText(text) && !strings.ContainsAny(text, "\"'\\")
}
func ignoreHosts(s string) (string, bool) {
	s = strings.TrimPrefix(s, "@as ")
	if len(s) < 2 || s[0] != '[' || s[len(s)-1] != ']' {
		return "", false
	}
	if s == "[]" {
		return "", true
	}
	for _, part := range strings.Split(s[1:len(s)-1], ",") {
		v, ok := variant(strings.TrimSpace(part))
		if !ok || v == "" || strings.ContainsAny(v, "@?# ") || strings.Contains(v, "://") {
			return "", false
		}
	}
	return s, true
}

func linuxKey(field string) (schema, key, path string) {
	schema = proxySchema
	key = field
	path = "/system/proxy/"
	if sub, k, ok := strings.Cut(field, "."); ok {
		schema += "." + sub
		key = k
		path += sub + "/"
	}
	return schema, key, path + key
}
func linuxValue(field, s string) (string, bool) {
	switch field {
	case httpPort, httpsPort:
		return s, validPort(s, true)
	case "ignore-hosts":
		return ignoreHosts(s)
	case httpHost, httpsHost, mode:
		v, ok := variant(s)
		if field == mode {
			return v, ok && (v == "manual" || v == "none" || v == "auto")
		}
		return v, ok && (v == "" || validHost(v))
	}
	return "", false
}

type gnomeAdapter struct {
	run   runCommand
	owner [16]byte
}

func (a gnomeAdapter) readField(field string) (value, Code) {
	schema, key, path := linuxKey(field)
	if field != "ignore-hosts" {
		can, ok := a.run(settings, "writable", schema, key)
		if !ok {
			return value{}, ReadFailed
		}
		if can != "true" {
			return value{}, PolicyLocked
		}
	}
	raw, ok := a.run(settings, "get", schema, key)
	if !ok {
		return value{}, ReadFailed
	}
	text, ok := linuxValue(field, raw)
	if !ok {
		return value{}, Irreversible
	}
	// This adapter only runs under the single user-db profile. A nonempty
	// dconf read then proves an explicit value, even if equal to the default.
	user, ok := a.run(dconf, "read", path)
	if !ok {
		return value{}, Irreversible
	}
	if user != "" {
		actual, ok := linuxValue(field, user)
		if !ok || actual != text {
			return value{}, ExternalChange
		}
	}
	return value{text, user != ""}, ""
}

func (a gnomeAdapter) read(_ []string) (snapshot, Code) {
	s := snapshot{Platform: gnome, Owner: a.owner}
	for _, k := range []string{"http.use-authentication", "use-same-proxy", "autoconfig-url", "socks.host", "ftp.host"} {
		schema, key, _ := linuxKey(k)
		raw, ok := a.run(settings, "get", schema, key)
		if !ok {
			return s, ReadFailed
		}
		switch k {
		case "http.use-authentication":
			if raw != "false" {
				return s, UnsupportedAutoAuth
			}
		case "use-same-proxy":
			if raw != "false" {
				return s, Irreversible
			}
		default:
			v, ok := variant(raw)
			if !ok || v != "" {
				if k == "autoconfig-url" {
					return s, PACConfigured
				}
				return s, Irreversible
			}
		}
	}
	e := entry{}
	var c Code
	for _, f := range []string{mode, httpHost, httpPort, httpsHost, httpsPort} {
		if *linuxField(&e, f), c = a.readField(f); c != "" {
			return s, c
		}
		if e.Mode.Text == "auto" {
			return s, PACConfigured
		}
	}
	if e.Bypass, c = a.readField("ignore-hosts"); c != "" {
		return s, c
	}
	s.Items = []entry{e}
	return s, ""
}
func (a gnomeAdapter) write(ch change) Code {
	v := linuxField(&ch.to, ch.field)
	if v == nil {
		return WriteFailed
	}
	schema, key, _ := linuxKey(ch.field)
	args := []string{"reset", schema, key}
	if v.Set {
		raw := v.Text
		if ch.field != httpPort && ch.field != httpsPort {
			raw = "'" + raw + "'"
		}
		if _, ok := linuxValue(ch.field, raw); !ok || ch.field == mode && v.Text == "auto" {
			return WriteFailed
		}
		args = []string{"set", schema, key, raw}
	}
	if _, ok := a.run(settings, args...); !ok {
		return WriteFailed
	}
	return ""
}

func desktopGNOME(desktop string) bool {
	for _, part := range strings.Split(desktop, ":") {
		if strings.EqualFold(part, "GNOME") {
			return true
		}
	}
	return false
}
func userProfile(text string) bool {
	seen := false
	for _, line := range strings.Split(text, "\n") {
		v := strings.TrimSpace(line)
		if v == "" || strings.HasPrefix(v, "#") {
			continue
		}
		if seen || v != "user-db:user" {
			return false
		}
		seen = true
	}
	return seen
}
