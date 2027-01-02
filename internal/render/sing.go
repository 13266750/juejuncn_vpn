package render

import (
	"github.com/13266750/juejuncn_vpn/internal/catalog"
	"strings"
)

type singConfig struct {
	Log          singLog        `json:"log"`
	Inbounds     []singInbound  `json:"inbounds"`
	Outbounds    []singOutbound `json:"outbounds"`
	Route        singRoute      `json:"route"`
	Experimental *experiment    `json:"experimental,omitempty"`
}
type singLog struct {
	Level string `json:"level"`
}
type singInbound struct {
	Type   string `json:"type"`
	Tag    string `json:"tag"`
	Listen string `json:"listen"`
	Port   int    `json:"listen_port"`
}
type singOutbound struct {
	Congestion string     `json:"congestion_control,omitempty"`
	Relay      string     `json:"udp_relay_mode,omitempty"`
	Up         int        `json:"up_mbps,omitempty"`
	Down       int        `json:"down_mbps,omitempty"`
	Auth       string     `json:"auth_str,omitempty"`
	Type       string     `json:"type"`
	Tag        string     `json:"tag"`
	Server     string     `json:"server,omitempty"`
	Port       int        `json:"server_port,omitempty"`
	UUID       string     `json:"uuid,omitempty"`
	Security   string     `json:"security,omitempty"`
	Password   string     `json:"password,omitempty"`
	Method     string     `json:"method,omitempty"`
	TLS        *singTLS   `json:"tls,omitempty"`
	Transport  *transport `json:"transport,omitempty"`
}
type singUTLS struct {
	Enabled     bool   `json:"enabled"`
	Fingerprint string `json:"fingerprint"`
}
type singTLS struct {
	UTLS       *singUTLS `json:"utls,omitempty"`
	Enabled    bool      `json:"enabled"`
	ServerName string    `json:"server_name,omitempty"`
	ALPN       []string  `json:"alpn,omitempty"`
}
type transport struct {
	Type    string   `json:"type"`
	Path    string   `json:"path,omitempty"`
	Host    string   `json:"host,omitempty"`
	Service string   `json:"service_name,omitempty"`
	Headers *headers `json:"headers,omitempty"`
}
type headers struct {
	Host string `json:"Host"`
}
type singRoute struct {
	AutoDetect bool       `json:"auto_detect_interface,omitempty"`
	Resolver   string     `json:"default_domain_resolver,omitempty"`
	Rules      []singRule `json:"rules,omitempty"`
	Final      string     `json:"final,omitempty"`
}
type singRule struct {
	Inbound  []string `json:"inbound,omitempty"`
	Port     []int    `json:"port,omitempty"`
	Domain   []string `json:"domain,omitempty"`
	Suffix   []string `json:"domain_suffix,omitempty"`
	CIDR     []string `json:"ip_cidr,omitempty"`
	Action   string   `json:"action"`
	Outbound string   `json:"outbound,omitempty"`
}
type experiment struct {
	Clash clashAPI `json:"clash_api"`
}
type clashAPI struct {
	Controller string `json:"external_controller"`
	Secret     string `json:"secret"`
}

func alpn(n catalog.Node) []string {
	if n.ALPN == "" {
		return nil
	}
	return strings.Split(n.ALPN, ",")
}

func (r resolved) sing(secret string) singConfig {
	level := r.settings.LogLevel
	if level == "warning" {
		level = "warn"
	}
	c := singConfig{Log: singLog{level}, Inbounds: []singInbound{{"mixed", "local", loopback, r.settings.Ports.HTTP}}, Outbounds: []singOutbound{}}
	if r.summary.Observe {
		c.Experimental = &experiment{clashAPI{r.summary.Listeners[1].Address(), secret}}
		// Match the port regardless of destination spelling, including DNS aliases.
		c.Route.Rules = append(c.Route.Rules, singRule{Inbound: []string{"local"}, Port: []int{r.settings.Ports.ClashAPI}, Action: "reject"})
	}
	for _, id := range r.targets {
		if id == catalog.Reject {
			continue
		}
		o := singOutbound{Type: "direct", Tag: tag(id)}
		if n, ok := r.nodes[id]; ok {
			o.Type = n.Protocol
			o.Server = n.Server
			o.Port = n.Port
			switch n.Protocol {
			case "tuic":
				o.UUID, o.Password = n.TUIC.UUID, n.Auth
				o.Congestion, o.Relay = n.TUIC.Congestion, n.TUIC.Relay
			case "hysteria":
				o.Auth, o.Up, o.Down = n.Auth, n.Hysteria.Up, n.Hysteria.Down
			case "vmess":
				o.UUID = n.Auth
				o.Security = "auto"
			case "vless":
				o.UUID = n.Auth
			default:
				o.Password = n.Auth
				o.Method = n.Method
			}
			if n.TLS {
				o.TLS = &singTLS{Enabled: true, ServerName: n.SNI, ALPN: alpn(n)}
				if n.Fingerprint != "" {
					o.TLS.UTLS = &singUTLS{true, n.Fingerprint}
				}
			}
			switch n.Transport {
			case "grpc":
				o.Transport = &transport{Type: "grpc", Service: n.Service}
			case "httpupgrade":
				o.Transport = &transport{Type: "httpupgrade", Host: n.Host, Path: n.Path}
			case "ws":
				o.Transport = &transport{Type: "ws", Path: n.Path}
				if n.Host != "" {
					o.Transport.Headers = &headers{n.Host}
				}
			}
		}
		c.Outbounds = append(c.Outbounds, o)
	}
	for _, rule := range r.rules {
		rr := singRule{Action: "route", Outbound: tag(rule.Target)}
		if rule.Target == catalog.Reject {
			rr.Action = "reject"
			rr.Outbound = ""
		}
		v := []string{rule.Value}
		switch rule.Match {
		case "domain":
			rr.Domain = v
		case "suffix":
			rr.Suffix = v
		case "cidr":
			rr.CIDR = v
		}
		c.Route.Rules = append(c.Route.Rules, rr)
	}
	if r.targets[0] == catalog.Reject {
		// Reject is an action. withTun extends this to both inbounds.
		c.Route.Rules = append(c.Route.Rules, singRule{Inbound: []string{"local"}, Action: "reject"})
	} else {
		c.Route.Final = tag(r.targets[0])
	}
	return c
}
