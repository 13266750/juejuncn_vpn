package sysproxy

import (
	"slices"
	"strings"
	"testing"
)

func TestGSettingsParsing(t *testing.T) {
	if !desktopGNOME("sample:GNOME") || desktopGNOME("other") || !userProfile("# sample\nuser-db:user\n") || userProfile("user-db:user\nsystem-db:local") || userProfile("") {
		t.Fatal("desktop/profile gate")
	}
	for _, raw := range []string{"[]", "@as []", "['localhost', '::1']"} {
		if _, ok := ignoreHosts(raw); !ok {
			t.Fatal("ignore list")
		}
	}
	for _, raw := range []string{"[", "[unknown]", "['bad value']", "['@']", "''"} {
		if _, ok := ignoreHosts(raw); ok {
			t.Fatal("malformed bypass")
		}
	}
	if s, ok := variant("\"localhost\""); !ok || s != "localhost" {
		t.Fatal("variant")
	}
	for _, raw := range []string{"", "unknown", "'bad\\data'", "'trailing\"", "'a\nb'"} {
		if _, ok := variant(raw); ok {
			t.Fatal("ambiguous text")
		}
	}
	if _, ok := linuxValue(httpPort, "65536"); ok {
		t.Fatal("port bound")
	}
	if _, ok := linuxValue(mode, "'unknown'"); ok {
		t.Fatal("unknown mode")
	}
	if _, ok := linuxValue("unknown", "'x'"); ok {
		t.Fatal("unknown field")
	}
}

type gnomeSimulation struct{ gnomeAdapter }

func (gnomeSimulation) kind() string               { return gnome }
func (gnomeSimulation) services() ([]string, Code) { return nil, "" }
func TestGSettingsRoundTrip(t *testing.T) {
	defaults := map[string]string{
		mode: "'none'", httpHost: "''", httpPort: "8080", httpsHost: "''", httpsPort: "0", "ignore-hosts": "@as []",
		"use-same-proxy": "false", "http.use-authentication": "false", "autoconfig-url": "''", "socks.host": "''", "ftp.host": "''",
	}
	// Explicit values exactly equal to defaults must still be restored by set.
	user := map[string]string{httpHost: "''", httpsPort: "0"}
	var calls []string
	writable := true
	conflict := false
	run := func(path string, args ...string) (string, bool) {
		if path == dconf {
			if args[0] != "read" || len(args) != 2 || !strings.HasPrefix(args[1], "/system/proxy/") {
				t.Fatal("dconf scope")
			}
			key := strings.ReplaceAll(strings.TrimPrefix(args[1], "/system/proxy/"), "/", ".")
			if conflict && key == mode {
				return "'manual'", true
			}
			return user[key], true
		}
		if path != settings || len(args) < 3 || !strings.HasPrefix(args[1], proxySchema) {
			t.Fatal("gsettings scope")
		}
		key := strings.TrimPrefix(strings.TrimPrefix(args[1], proxySchema)+"."+args[2], ".")
		if _, ok := defaults[key]; !ok {
			t.Fatal("non-whitelisted field")
		}
		switch args[0] {
		case "writable":
			if !writable {
				return "false", true
			}
			return "true", true
		case "get":
			if v, ok := user[key]; ok {
				return v, true
			}
			return defaults[key], true
		case "set":
			if len(args) != 4 {
				t.Fatal("set field")
			}
			user[key] = args[3]
		case "reset":
			delete(user, key)
		default:
			t.Fatal("unexpected operation")
		}
		calls = append(calls, args[0]+" "+key)
		return "", true
	}
	a := gnomeSimulation{gnomeAdapter{run, unixOwner(1, "session")}}
	m := &Manager{os: a, store: &memoryLog{}}
	target := Target{Host: "::1", Port: 8181}
	take(t, m, target)
	if user[mode] != "'manual'" || user[httpHost] != "'::1'" || user[httpsPort] != "8181" {
		t.Fatal("manual target")
	}
	if _, i := m.Restore(); i.Code != "" {
		t.Fatalf("restore %s", i.Code)
	}
	if len(user) != 2 || user[httpHost] != "''" || user[httpsPort] != "0" {
		t.Fatal("explicit or inherited state lost")
	}
	want := []string{"set http.host", "set http.port", "set https.host", "set https.port", "set mode", "reset mode", "set https.port", "reset https.host", "reset http.port", "set http.host"}
	if !slices.Equal(calls, want) {
		t.Fatal("set vs reset or field order")
	}
	writable = false
	if _, i := m.Preview(target); i.Code != PolicyLocked {
		t.Fatal("writability")
	}
	writable = true
	conflict = true
	if _, i := m.Preview(target); i.Code != ExternalChange {
		t.Fatal("inconsistent dconf")
	}
	conflict = false
	for key, val := range map[string]string{mode: "'auto'", "http.use-authentication": "true", "use-same-proxy": "true", "autoconfig-url": "'configured'", "socks.host": "'other.invalid'", "ftp.host": "'other.invalid'"} {
		defaults[key], val = val, defaults[key]
		if _, i := m.Preview(target); i.Code == "" || len(calls) != len(want) {
			t.Fatal("protected state")
		}
		defaults[key] = val
	}
}
