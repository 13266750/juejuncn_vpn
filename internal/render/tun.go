package render

import "regexp"

// Only this dialect was reviewed. An exact asset approval and a trusted
// platform preflight are independent requirements.
func SupportsTun(v Version) bool {
	c := v.Capabilities
	return v.Number == "1.14.13" && c.Verified && c.Mixed && c.TUN
}

var tunID = regexp.MustCompile(`^[A-Z2-7]{26}$`)

// TunName is a lookup key, never proof of interface ownership.
func TunName(operation string) string {
	if !tunID.MatchString(operation) {
		return ""
	}
	return "JV-" + operation[:12]
}

type singTun struct {
	Type        string   `json:"type"`
	Tag         string   `json:"tag"`
	Name        string   `json:"interface_name"`
	Address     []string `json:"address"`
	Stack       string   `json:"stack"`
	AutoRoute   bool     `json:"auto_route"`
	StrictRoute bool     `json:"strict_route"`
	Exclude     []string `json:"route_exclude_address"`
	DNSMode     string   `json:"dns_mode"`
}

type singDNS struct {
	Servers        []dnsServer `json:"servers"`
	Final          string      `json:"final"`
	ReverseMapping bool        `json:"reverse_mapping"`
}

type dnsServer struct {
	Type     string `json:"type"`
	Tag      string `json:"tag"`
	PreferGo bool   `json:"prefer_go"`
}

type tunConfig struct {
	singConfig
	Inbounds [2]any  `json:"inbounds"`
	DNS      singDNS `json:"dns"`
}

func withTun(c singConfig, name string) tunConfig {
	in := singTun{Type: "tun", Tag: "tunnel", Name: name, Stack: "gvisor",
		Address:   []string{"172.19.0.1/30", "fdfe:dcba:9876::1/126"},
		AutoRoute: true, StrictRoute: true, DNSMode: "hijack",
		Exclude: []string{"127.0.0.0/8", "::1/128"}}
	// Bind upstream dials to the physical interface. Use the local resolver
	// explicitly, without importing a server or endpoint from the profile.
	c.Route.AutoDetect, c.Route.Resolver = true, "uplink"
	dns := singDNS{Servers: []dnsServer{{Type: "local", Tag: "uplink", PreferGo: true}},
		Final: "uplink", ReverseMapping: true}
	// Extend the controller guard and terminal reject to both entry points.
	for i, r := range c.Route.Rules {
		if len(r.Inbound) == 1 && r.Inbound[0] == "local" {
			c.Route.Rules[i].Inbound = []string{"local", in.Tag}
		}
	}
	c.Route.Rules = append([]singRule{
		{Inbound: []string{in.Tag}, CIDR: in.Exclude, Action: "reject"},
		{Inbound: []string{in.Tag}, Port: []int{53}, Action: "hijack-dns"},
	}, c.Route.Rules...)
	return tunConfig{singConfig: c, Inbounds: [2]any{c.Inbounds[0], in}, DNS: dns}
}
