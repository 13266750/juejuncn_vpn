package render

import (
	"strings"

	"github.com/13266750/juejuncn_vpn/internal/catalog"
)

// The release accepts JSON through its YAML reader. Emit only managed fields,
// never the original Clash document, aliases, providers or script options.
type mihomoConfig struct {
	Mode      string          `json:"mode"`
	LogLevel  string          `json:"log-level"`
	AllowLAN  bool            `json:"allow-lan"`
	Listeners []mixedListener `json:"listeners"`
	Profile   struct {
		StoreSelected bool `json:"store-selected"`
		StoreFakeIP   bool `json:"store-fake-ip"`
	} `json:"profile"`
	Proxies []mihomoProxy `json:"proxies"`
	Rules   []string      `json:"rules"`
}

type mixedListener struct {
	Name   string `json:"name"`
	Type   string `json:"type"`
	Listen string `json:"listen"`
	Port   uint16 `json:"port"`
	UDP    bool   `json:"udp"`
}

type grpcOptions struct {
	Service string `json:"grpc-service-name"`
}
type mihomoProxy struct {
	GRPC              *grpcOptions    `json:"grpc-opts,omitempty"`
	Up                int             `json:"up,omitempty"`
	Down              int             `json:"down,omitempty"`
	Auth              string          `json:"auth-str,omitempty"`
	Congestion        string          `json:"congestion-controller,omitempty"`
	Relay             string          `json:"udp-relay-mode,omitempty"`
	IP                string          `json:"ip,omitempty"`
	IPv6              string          `json:"ipv6,omitempty"`
	PrivateKey        string          `json:"private-key,omitempty"`
	PublicKey         string          `json:"public-key,omitempty"`
	SharedKey         string          `json:"pre-shared-key,omitempty"`
	Reserved          [3]uint8        `json:"reserved,omitzero"`
	MTU               int             `json:"mtu,omitempty"`
	Name              string          `json:"name"`
	Type              string          `json:"type"`
	Server            string          `json:"server"`
	Port              int             `json:"port"`
	UUID              string          `json:"uuid,omitempty"`
	AlterID           *int            `json:"alterId,omitempty"`
	Password          string          `json:"password,omitempty"`
	Cipher            string          `json:"cipher,omitempty"`
	TLS               bool            `json:"tls,omitempty"`
	ServerName        string          `json:"servername,omitempty"`
	SNI               string          `json:"sni,omitempty"`
	ALPN              []string        `json:"alpn,omitempty"`
	Network           string          `json:"network,omitempty"`
	WebSocket         *wsOptions      `json:"ws-opts,omitempty"`
	Flow              string          `json:"flow,omitempty"`
	ClientFingerprint string          `json:"client-fingerprint,omitempty"`
	Reality           *realityOptions `json:"reality-opts,omitempty"`
}

type wsOptions struct {
	Path    string   `json:"path"`
	Headers *headers `json:"headers,omitempty"`
}

type realityOptions struct {
	PublicKey string `json:"public-key"`
	ShortID   string `json:"short-id"`
}

func mihomoTarget(id string) string {
	if id == catalog.Direct || id == catalog.Reject {
		return strings.ToUpper(id)
	}
	return tag(id)
}

func (r resolved) mihomo() mihomoConfig {
	c := mihomoConfig{
		Mode: "rule", LogLevel: r.settings.LogLevel,
		Listeners: []mixedListener{{Name: "local", Type: "mixed", Listen: loopback, Port: r.summary.Listeners[0].Port}},
		Proxies:   []mihomoProxy{},
	}
	for _, id := range r.targets {
		n, ok := r.nodes[id]
		if !ok {
			continue
		}
		p := mihomoProxy{Name: tag(id), Type: n.Protocol, Server: n.Server, Port: n.Port, ALPN: alpn(n), ClientFingerprint: n.Fingerprint}
		switch n.Protocol {
		case "vmess", "vless":
			p.UUID, p.TLS, p.ServerName, p.Network = n.Auth, n.TLS, n.SNI, n.Transport
			if n.Protocol == "vmess" {
				p.AlterID, p.Cipher = new(int), "auto"
			} else if n.Flow != "" {
				p.Flow, p.ClientFingerprint = n.Flow, n.Fingerprint
				p.Reality = &realityOptions{n.PublicKey, n.ShortID}
			}
		case "wireguard":
			w := n.WireGuard
			p.IP, p.IPv6, p.MTU, p.Reserved = w.IP, w.IPv6, w.MTU, w.Reserved
			p.PrivateKey, p.PublicKey, p.SharedKey = n.Auth, w.PeerKey, w.PreSharedKey
		case "hysteria":
			p.Auth, p.SNI, p.Up, p.Down = n.Auth, n.SNI, n.Hysteria.Up, n.Hysteria.Down
		case "tuic":
			p.UUID, p.Password, p.SNI = n.TUIC.UUID, n.Auth, n.SNI
			p.Congestion, p.Relay = n.TUIC.Congestion, n.TUIC.Relay
		case "trojan", "hysteria2", "anytls":
			// These protocols require TLS intrinsically.
			p.Password, p.SNI = n.Auth, n.SNI
			if n.Protocol == "trojan" {
				p.Network = n.Transport
			}
		case "shadowsocks":
			p.Type, p.Cipher, p.Password = "ss", n.Method, n.Auth
		}
		if n.Transport == "grpc" {
			p.GRPC = &grpcOptions{n.Service}
		}
		if n.Transport == "ws" {
			p.WebSocket = &wsOptions{Path: n.Path}
			if n.Host != "" {
				p.WebSocket.Headers = &headers{n.Host}
			}
		}
		c.Proxies = append(c.Proxies, p)
	}
	for _, rule := range r.rules {
		match := "DOMAIN"
		switch rule.Match {
		case "suffix":
			match = "DOMAIN-SUFFIX"
		case "cidr":
			match = "IP-CIDR"
		}
		line := match + "," + rule.Value + "," + mihomoTarget(rule.Target)
		if rule.Match == "cidr" {
			line += ",no-resolve"
		}
		c.Rules = append(c.Rules, line)
	}
	c.Rules = append(c.Rules, "MATCH,"+mihomoTarget(r.targets[0]))
	return c
}
