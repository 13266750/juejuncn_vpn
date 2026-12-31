package sysproxy

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
)

const (
	networksetup = "/usr/sbin/networksetup"
	plutil       = "/usr/bin/plutil"
	preferences  = "/Library/Preferences/SystemConfiguration/preferences.plist"
)

type macAdapter struct {
	run   runCommand
	owner [16]byte
}

func parseServices(raw string) ([]string, bool) {
	lines := strings.Split(raw, "\n")
	if len(lines) < 2 || lines[0] != "An asterisk (*) denotes that a network service is disabled." {
		return nil, false
	}
	var names []string
	for _, n := range lines[1:] {
		if strings.HasPrefix(n, "*") {
			continue
		}
		if !validName(n) || slices.Contains(names, n) {
			return nil, false
		}
		names = append(names, n)
	}
	return names, len(names) > 0
}
func (a macAdapter) services() ([]string, Code) {
	raw, ok := a.run(networksetup, "-listallnetworkservices")
	names, parsed := parseServices(raw)
	if !ok || !parsed {
		return nil, ReadFailed
	}
	return names, ""
}

func attributes(raw string, keys ...string) (map[string]string, bool) {
	lines := strings.Split(raw, "\n")
	if len(lines) != len(keys) {
		return nil, false
	}
	out := map[string]string{}
	for _, line := range lines {
		name, v, ok := strings.Cut(line, ":")
		if !ok || !slices.Contains(keys, name) || !safeText(v) {
			return nil, false
		}
		if _, dup := out[name]; dup {
			return nil, false
		}
		out[name] = strings.TrimSpace(v)
	}
	return out, true
}
func parseWeb(raw string) (endpoint, Code) {
	f, ok := attributes(raw, "Enabled", "Server", "Port", "Authenticated Proxy Enabled")
	if !ok || f["Enabled"] != "Yes" && f["Enabled"] != "No" {
		return endpoint{}, Irreversible
	}
	if f["Authenticated Proxy Enabled"] != "0" {
		return endpoint{}, UnsupportedAutoAuth
	}
	host, port := f["Server"], f["Port"]
	if host != "" && !validHost(host) || !validPort(port, true) {
		return endpoint{}, Irreversible
	}
	return endpoint{explicit(host), explicit(port), f["Enabled"] == "Yes"}, ""
}
func parseAuto(pac, detect string) Code {
	f, ok := attributes(pac, "URL", "Enabled")
	if !ok {
		return Irreversible
	}
	if f["Enabled"] != "No" || f["URL"] != "" && f["URL"] != "(null)" {
		return PACConfigured
	}
	if detect != "Auto Proxy Discovery: Off" {
		return UnsupportedAutoAuth
	}
	return ""
}
func parseBypass(raw, name string) (value, bool) {
	if raw == "There aren't any bypass domains set on "+name+"." {
		return value{}, true
	}
	for _, v := range strings.Split(raw, "\n") {
		if v == "" || !safeText(v) || strings.ContainsAny(v, " \t;@?#") || strings.Contains(v, "://") {
			return value{}, false
		}
	}
	return explicit(strings.ReplaceAll(raw, "\n", ";")), true
}

func uuid(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, c := range s {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if c != '-' {
				return false
			}
		} else if !strings.ContainsRune("0123456789ABCDEFabcdef", c) {
			return false
		}
	}
	return true
}

// Extract just the active set, its service links and individual display names.
// Never load a full preferences file. Names alone can be reused after removal.
func (a macAdapter) ids(names []string) (map[string][16]byte, Code) {
	extract := func(key, kind string) (string, bool) {
		return a.run(plutil, "-extract", key, kind, "-o", "-", preferences)
	}
	loc, ok := a.run(networksetup, "-getcurrentlocation")
	if !ok || !validName(loc) {
		return nil, ReadFailed
	}
	path, ok := extract("CurrentSet", "raw")
	set, prefix := strings.CutPrefix(path, "/Sets/")
	if !ok || !prefix || !uuid(set) {
		return nil, Irreversible
	}
	raw, ok := extract("Sets."+set+".Network.Service", "json")
	var links map[string]struct {
		Link string `json:"__LINK__"`
	}
	if !ok || json.Unmarshal([]byte(raw), &links) != nil || len(links) > 64 {
		return nil, Irreversible
	}
	ids := map[string][16]byte{}
	for id, link := range links {
		if !uuid(id) || link.Link != "/NetworkServices/"+id {
			return nil, Irreversible
		}
		name, ok := extract("NetworkServices."+id+".UserDefinedName", "raw")
		if !ok {
			return nil, ReadFailed
		}
		if !slices.Contains(names, name) {
			continue
		}
		if _, dup := ids[name]; dup {
			return nil, Irreversible
		}
		ids[name] = identity(loc, set, id, name)
	}
	if len(ids) != len(names) {
		return nil, ExternalChange
	}
	return ids, ""
}

func (a macAdapter) read(names []string) (snapshot, Code) {
	s := snapshot{Platform: mac, Owner: a.owner}
	available, c := a.services()
	if c != "" {
		return s, c
	}
	for _, n := range names {
		if !slices.Contains(available, n) {
			return s, ExternalChange
		}
	}
	ids, c := a.ids(names)
	if c != "" {
		return s, c
	}
	for _, name := range names {
		e := entry{Name: name, ID: ids[name]}
		values := map[string]string{}
		for _, field := range []string{"webproxy", "securewebproxy", "socksfirewallproxy", "autoproxyurl", "proxyautodiscovery", "proxybypassdomains"} {
			raw, ok := a.run(networksetup, "-get"+field, name)
			if !ok {
				return s, ReadFailed
			}
			values[field] = raw
		}
		if c = parseAuto(values["autoproxyurl"], values["proxyautodiscovery"]); c != "" {
			return s, c
		}
		socks, c := parseWeb(values["socksfirewallproxy"])
		if c != "" {
			return s, c
		}
		if socks.On || socks.Host.Text != "" {
			return s, Irreversible
		}
		if e.HTTP, c = parseWeb(values["webproxy"]); c != "" {
			return s, c
		}
		if e.HTTPS, c = parseWeb(values["securewebproxy"]); c != "" {
			return s, c
		}
		var ok bool
		if e.Bypass, ok = parseBypass(values["proxybypassdomains"], name); !ok {
			return s, Irreversible
		}
		s.Items = append(s.Items, e)
	}
	return s, ""
}

func (a macAdapter) write(ch change) Code {
	name := ch.to.Name
	if !validName(name) {
		return WriteFailed
	}
	id, c := a.ids([]string{name})
	if c != "" || id[name] != ch.to.ID {
		return ExternalChange
	}
	field, ep := "webproxy", ch.to.HTTP
	if ch.field == secureWeb || ch.field == secureState {
		field, ep = "securewebproxy", ch.to.HTTPS
	}
	var args []string
	switch ch.field {
	case web, secureWeb:
		if !validHost(ep.Host.Text) || !validPort(ep.Port.Text, false) {
			return WriteFailed
		}
		args = []string{"-set" + field, name, ep.Host.Text, ep.Port.Text, "off"}
	case webState, secureState:
		state := "off"
		if ep.On {
			state = "on"
		}
		args = []string{"-set" + field + "state", name, state}
	default:
		return WriteFailed
	}
	if out, ok := a.run(networksetup, args...); !ok || strings.Contains(out, "** Error:") {
		return WriteFailed
	}
	return ""
}

func unixOwner(uid int, scope string) [16]byte { return identity(strconv.Itoa(uid), scope) }
