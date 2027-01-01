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
	Type      string     `json:"type"`
	Tag       string     `json:"tag"`
	Server    string     `json:"server,omitempty"`
	Port      int        `json:"server_port,omitempty"`
	UUID      string     `json:"uuid,omitempty"`
	Security  string     `json:"security,omitempty"`
	Password  string     `json:"password,omitempty"`
	Method    string     `json:"method,omitempty"`
	TLS       *singTLS   `json:"tls,omitempty"`
	Transport *transport `json:"transport,omitempty"`
}
type singTLS struct {
	Enabled    bool     `json:"enabled"`
	ServerName string   `json:"server_name,omitempty"`
	ALPN       []string `json:"alpn,omitempty"`
}
type transport struct {
	Type    string   `json:"type"`
	Path    string   `json:"path"`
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
				o.TLS = &singTLS{true, n.SNI, alpn(n)}
			}
			if n.Transport == "ws" {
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
