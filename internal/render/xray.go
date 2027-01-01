package render

import (
	"github.com/13266750/juejuncn_vpn/internal/catalog"
	"strconv"
)

type rayConfig struct {
	Log       rayLog        `json:"log"`
	Inbounds  []rayInbound  `json:"inbounds"`
	Outbounds []rayOutbound `json:"outbounds"`
	Routing   rayRouting    `json:"routing"`
	Stats     *struct{}     `json:"stats,omitempty"`
	Policy    *policy       `json:"policy,omitempty"`
	API       *statsAPI     `json:"api,omitempty"`
}
type rayLog struct {
	Level  string `json:"loglevel"`
	Access string `json:"access"`
}
type rayInbound struct {
	Tag      string          `json:"tag"`
	Protocol string          `json:"protocol"`
	Listen   string          `json:"listen"`
	Port     int             `json:"port"`
	Settings inboundSettings `json:"settings"`
}
type inboundSettings struct {
	Auth    string `json:"auth,omitempty"`
	Address string `json:"address,omitempty"`
	Network string `json:"network,omitempty"`
}
type rayOutbound struct {
	Tag      string      `json:"tag"`
	Protocol string      `json:"protocol"`
	Settings raySettings `json:"settings"`
	Stream   *stream     `json:"streamSettings,omitempty"`
}
type raySettings struct {
	VNext   []vnext  `json:"vnext,omitempty"`
	Servers []server `json:"servers,omitempty"`
}
type vnext struct {
	Address string `json:"address"`
	Port    int    `json:"port"`
	Users   []user `json:"users"`
}
type user struct {
	ID         string `json:"id"`
	Encryption string `json:"encryption,omitempty"`
	Security   string `json:"security,omitempty"`
	Flow       string `json:"flow,omitempty"`
}
type server struct {
	Address  string `json:"address"`
	Port     int    `json:"port"`
	Password string `json:"password"`
	Method   string `json:"method,omitempty"`
}
type stream struct {
	Network  string      `json:"network"`
	Security string      `json:"security"`
	WS       *wsSettings `json:"wsSettings,omitempty"`
	TLS      *rayTLS     `json:"tlsSettings,omitempty"`
	Reality  *reality    `json:"realitySettings,omitempty"`
}
type wsSettings struct {
	Path string `json:"path"`
	Host string `json:"host,omitempty"`
}
type rayTLS struct {
	Name string   `json:"serverName,omitempty"`
	ALPN []string `json:"alpn,omitempty"`
}
type reality struct {
	Name        string `json:"serverName"`
	Key         string `json:"publicKey"`
	Short       string `json:"shortId"`
	Fingerprint string `json:"fingerprint"`
}
type rayRouting struct {
	Strategy string    `json:"domainStrategy"`
	Rules    []rayRule `json:"rules"`
}
type rayRule struct {
	Type     string   `json:"type"`
	Inbound  []string `json:"inboundTag,omitempty"`
	Domain   []string `json:"domain,omitempty"`
	IP       []string `json:"ip,omitempty"`
	Port     string   `json:"port,omitempty"`
	Outbound string   `json:"outboundTag"`
}
type policy struct {
	System counters `json:"system"`
}
type counters struct {
	Up   bool `json:"statsOutboundUplink"`
	Down bool `json:"statsOutboundDownlink"`
}
type statsAPI struct {
	Tag      string   `json:"tag"`
	Services []string `json:"services"`
}

func rayNode(n catalog.Node) rayOutbound {
	s := &stream{Network: n.Transport, Security: "none"}
	o := rayOutbound{Protocol: n.Protocol, Tag: tag(n.ID), Stream: s}
	if n.Protocol == "vmess" || n.Protocol == "vless" {
		u := user{ID: n.Auth, Flow: n.Flow}
		if n.Protocol == "vmess" {
			u.Security = "auto"
		} else {
			u.Encryption = "none"
		}
		o.Settings.VNext = []vnext{{n.Server, n.Port, []user{u}}}
	} else {
		o.Settings.Servers = []server{{n.Server, n.Port, n.Auth, n.Method}}
	}
	if n.Transport == "ws" {
		s.WS = &wsSettings{n.Path, n.Host}
	}
	if n.Flow != "" {
		s.Security = "reality"
		s.Reality = &reality{n.SNI, n.PublicKey, n.ShortID, n.Fingerprint}
	} else if n.TLS {
		s.Security = "tls"
		s.TLS = &rayTLS{n.SNI, alpn(n)}
	}
	return o
}

func (r resolved) ray() rayConfig {
	ports := r.settings.Ports
	c := rayConfig{Log: rayLog{r.settings.LogLevel, "none"}, Routing: rayRouting{"AsIs", []rayRule{}},
		Inbounds: []rayInbound{
			{"local-http", "http", loopback, ports.HTTP, inboundSettings{}},
			{"local-socks", "socks", loopback, ports.SOCKS, inboundSettings{Auth: "noauth"}},
		}}
	if r.summary.Observe {
		c.Stats = &struct{}{}
		c.Policy = &policy{counters{true, true}}
		c.API = &statsAPI{"api", []string{"StatsService"}}
		c.Inbounds = append(c.Inbounds, rayInbound{"monitor", "dokodemo-door", loopback, ports.Stats, inboundSettings{Address: loopback, Network: "tcp"}})
		c.Routing.Rules = append(c.Routing.Rules,
			rayRule{Type: "field", Inbound: []string{"monitor"}, Outbound: "api"},
			rayRule{Type: "field", Inbound: []string{"local-http", "local-socks"}, Port: strconv.Itoa(ports.Stats), Outbound: catalog.Reject})
	}
	rejected := false
	for _, id := range r.targets {
		switch id {
		case catalog.Direct:
			c.Outbounds = append(c.Outbounds, rayOutbound{Protocol: "freedom", Tag: id})
		case catalog.Reject:
			c.Outbounds = append(c.Outbounds, rayOutbound{Protocol: "blackhole", Tag: id})
			rejected = true
		default:
			c.Outbounds = append(c.Outbounds, rayNode(r.nodes[id]))
		}
	}
	if r.summary.Observe && !rejected {
		c.Outbounds = append(c.Outbounds, rayOutbound{Protocol: "blackhole", Tag: catalog.Reject})
	}
	for _, rule := range r.rules {
		rr := rayRule{Type: "field", Outbound: tag(rule.Target)}
		switch rule.Match {
		case "domain":
			rr.Domain = []string{"full:" + rule.Value}
		case "suffix":
			rr.Domain = []string{"domain:" + rule.Value}
		case "cidr":
			rr.IP = []string{rule.Value}
		}
		c.Routing.Rules = append(c.Routing.Rules, rr)
	}
	return c
}
