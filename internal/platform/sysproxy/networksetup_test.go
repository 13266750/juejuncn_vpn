package sysproxy

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

const (
	header            = "An asterisk (*) denotes that a network service is disabled."
	setID             = "00000000-0000-0000-0000-000000000001"
	serviceID         = "00000000-0000-0000-0000-000000000002"
	sampleName        = "Sample A"
	disabledPAC       = "URL: (null)\nEnabled: No"
	disabledDiscovery = "Auto Proxy Discovery: Off"
)

func webText(e endpoint) string {
	enabled := "No"
	if e.On {
		enabled = "Yes"
	}
	return fmt.Sprintf("Enabled: %s\nServer: %s\nPort: %s\nAuthenticated Proxy Enabled: 0", enabled, e.Host.Text, e.Port.Text)
}
func TestNetworksetupParsing(t *testing.T) {
	available, ok := parseServices(header + "\nSample A\n*Sample B\nSample C")
	if !ok || !slices.Equal(available, []string{"Sample A", "Sample C"}) {
		t.Fatal("enumeration")
	}
	for _, bad := range []string{"unknown", header + "\n*Disabled", header + "\nA\nA", header + "\n-flag", header + "\nA\tB"} {
		if _, ok := parseServices(bad); ok {
			t.Fatal("unconfirmed service")
		}
	}
	e := endpoint{explicit("old.invalid"), explicit("8111"), true}
	raw := webText(e)
	if got, c := parseWeb(raw); c != "" || got != e {
		t.Fatal("web read")
	}
	if _, c := parseWeb(strings.TrimSuffix(raw, "0") + "1"); c != UnsupportedAutoAuth {
		t.Fatal("auth")
	}
	for _, bad := range []string{raw + "\nunknown", strings.Replace(raw, "Yes", "On", 1), strings.Replace(raw, "Server", "Port", 1), strings.Replace(raw, "8111", "65536", 1), "unknown"} {
		if _, c := parseWeb(bad); c == "" {
			t.Fatal("accepted malformed output")
		}
	}
	if parseAuto(disabledPAC, disabledDiscovery) != "" || parseAuto("URL: configured\nEnabled: No", disabledDiscovery) != PACConfigured || parseAuto(disabledPAC, "Auto Proxy Discovery: On") != UnsupportedAutoAuth || parseAuto("unknown", disabledDiscovery) != Irreversible {
		t.Fatal("auto guards")
	}
	if v, ok := parseBypass("There aren't any bypass domains set on Sample A.", sampleName); !ok || v.Set {
		t.Fatal("empty bypass")
	}
	if v, ok := parseBypass("*.invalid\nlocalhost", sampleName); !ok || !v.Set {
		t.Fatal("bypass")
	}
	if _, ok := parseBypass("unknown output", sampleName); ok {
		t.Fatal("unknown bypass")
	}
	for _, v := range []string{"bad", strings.Replace(setID, "-", "z", 1), "x" + setID[1:]} {
		if uuid(v) {
			t.Fatal("service identity")
		}
	}
}

type macSimulation struct{ macAdapter }

func (macSimulation) kind() string { return mac }
func TestNetworksetupRoundTrip(t *testing.T) {
	original := entry{HTTP: endpoint{explicit("old.invalid"), explicit("8001"), false}, HTTPS: endpoint{explicit("secure.invalid"), explicit("8002"), false}}
	cur := original
	var commands []string
	location := "Sample"
	override := map[string]string{}
	run := func(path string, args ...string) (string, bool) {
		if path == plutil {
			if len(args) != 6 || args[0] != "-extract" || args[5] != preferences {
				t.Fatal("plist command")
			}
			switch args[1] {
			case "CurrentSet":
				return "/Sets/" + setID, true
			case "Sets." + setID + ".Network.Service":
				return `{"` + serviceID + `":{"__LINK__":"/NetworkServices/` + serviceID + `"}}`, true
			case "NetworkServices." + serviceID + ".UserDefinedName":
				return sampleName, true
			}
			t.Fatal("unexpected plist scope")
		}
		if path != networksetup {
			t.Fatal("unexpected executable")
		}
		cmd := args[0]
		if x, ok := override[cmd]; ok {
			return x, true
		}
		switch cmd {
		case "-listallnetworkservices":
			return header + "\n" + sampleName + "\n*Other", true
		case "-getcurrentlocation":
			return location, true
		}
		if len(args) < 2 || args[1] != sampleName {
			t.Fatal("uncertain scope")
		}
		switch cmd {
		case "-getwebproxy":
			return webText(cur.HTTP), true
		case "-getsecurewebproxy":
			return webText(cur.HTTPS), true
		case "-getautoproxyurl":
			return disabledPAC, true
		case "-getproxyautodiscovery":
			return disabledDiscovery, true
		case "-getsocksfirewallproxy":
			return webText(endpoint{Port: explicit("0")}), true
		case "-getproxybypassdomains":
			return "localhost", true
		}
		ep := &cur.HTTP
		if strings.HasPrefix(cmd, "-setsecure") {
			ep = &cur.HTTPS
		}
		commands = append(commands, cmd)
		switch cmd {
		case "-setwebproxy", "-setsecurewebproxy":
			if len(args) != 5 || args[4] != "off" {
				t.Fatal("unexpected server parameters")
			}
			*ep = endpoint{explicit(args[2]), explicit(args[3]), true}
		case "-setwebproxystate", "-setsecurewebproxystate":
			if len(args) != 3 || args[2] != "off" {
				t.Fatal("original enable state")
			}
			ep.On = false
		default:
			t.Fatal("non-whitelisted write")
		}
		return "", true
	}
	a := macSimulation{macAdapter{run, unixOwner(1, "sample")}}
	m := &Manager{os: a, store: &memoryLog{}}
	names, i := m.Services()
	if i.Code != "" || !slices.Equal(names, []string{sampleName}) {
		t.Fatal("services")
	}
	target := Target{"localhost", 8118, names}
	take(t, m, target)
	location = "Other"
	if _, i = m.Restore(); i.Code != ExternalChange || len(commands) != 2 {
		t.Fatal("location changed")
	}
	location = "Sample"
	if _, i = m.Restore(); i.Code != "" || cur != original {
		t.Fatalf("restore: %s", i.Code)
	}
	if !slices.Equal(commands, []string{"-setwebproxy", "-setsecurewebproxy", "-setsecurewebproxy", "-setsecurewebproxystate", "-setwebproxy", "-setwebproxystate"}) {
		t.Fatal("must restore endpoint before enable state")
	}
	override["-getwebproxy"] = webText(endpoint{Port: explicit("0")})
	if _, i = m.Preview(target); i.Code != Irreversible {
		t.Fatal("unrecoverable empty server")
	}
	delete(override, "-getwebproxy")
	override["-getsocksfirewallproxy"] = webText(original.HTTP)
	if _, i = m.Preview(target); i.Code != Irreversible {
		t.Fatal("SOCKS")
	}
	delete(override, "-getsocksfirewallproxy")
	for _, services := range [][]string{nil, {"-option"}, {sampleName, sampleName}, {"Other"}} {
		target.Services = services
		if _, i = m.Preview(target); i.Code == "" || len(commands) != 6 {
			t.Fatal("unconfirmed selection")
		}
	}
}
