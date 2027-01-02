package importer

import (
	"encoding/json"
	"net/netip"
	"strings"

	"github.com/13266750/juejuncn_vpn/internal/catalog"
)

func (f fields) option(keys ...string) string {
	return f.normalizedOption(nil, keys...)
}

// Consume every spelling, even when it repeats the first value. Credentials
// and other case-sensitive options use the exact decoded string.
func (f fields) normalizedOption(normalize func(string) string, keys ...string) string {
	var first, value string
	for _, k := range keys {
		if !f.has(k) {
			continue
		}
		v := f.str(k, "")
		if normalize != nil {
			v = normalize(v)
		}
		if first == "" {
			first, value = k, v
		} else if v != value {
			f.fail(conflict(k, first))
		}
	}
	return value
}

func conflict(field, other string) *catalog.Issue {
	return issue("invalid_input", field, "与 "+other+" 字段的值冲突。")
}

func (f fields) sni() string {
	return f.normalizedOption(catalog.NormalizeServer, "sni", "peer", "servername")
}

func (f fields) fingerprint() string {
	return f.normalizedOption(strings.ToLower, "fp", "client-fingerprint")
}

func (f fields) certificates() {
	for k, v := range f.m {
		if certField(k) != "" {
			delete(f.m, k)
			switch v {
			case false, "0", "false", json.Number("0"):
			default:
				f.err = unsafeField(certField(k))
			}
		}
	}
}

func certField(key string) string {
	switch strings.ToLower(key) {
	case "insecure":
		return "insecure"
	case "allowinsecure", "allow_insecure":
		return "allowInsecure"
	case "skip-cert-verify", "skip_cert_verify", "skipcertverify":
		return "skip-cert-verify"
	}
	return ""
}

func (f fields) speed(keys ...string) int {
	for _, k := range keys {
		if !f.has(k) {
			continue
		}
		if s, ok := f.m[k].(string); ok {
			f.pop(k)
			return number(strings.TrimSpace(strings.TrimSuffix(s, "Mbps")))
		}
		return f.num(k, false)
	}
	return 0
}

func hysteriaOptions(f fields, n *catalog.Node) {
	f.expect("protocol", "udp")
	n.Hysteria.Up = f.speed("up", "upmbps", "up_mbps")
	n.Hysteria.Down = f.speed("down", "downmbps", "down_mbps")
}

func tuicOptions(f fields, n *catalog.Node) {
	n.TUIC.Congestion = f.option("congestion_control", "congestion-controller", "congestion-control")
	n.TUIC.Relay = f.option("udp_relay_mode", "udp-relay-mode")
	for _, k := range []string{"disable-sni", "disable_sni", "reduce-rtt", "zero_rtt_handshake"} {
		if f.has(k) {
			switch f.pop(k) {
			case false, "0", "false":
			default:
				f.fail(unsupported(k))
			}
		}
	}
}

func wireGuardOptions(f fields, n *catalog.Node) {
	w := &n.WireGuard
	w.PeerKey = f.option("publickey", "public-key", "publicKey", "public_key", "peer_public_key")
	w.PreSharedKey = f.option("presharedkey", "pre-shared-key", "preshared-key", "preSharedKey", "pre_shared_key")
	if f.has("mtu") {
		w.MTU = f.num("mtu", true)
	}
	for _, k := range []string{"address", "ip", "ipv6"} {
		if !f.has(k) {
			continue
		}
		for _, s := range strings.Split(f.need(k), ",") {
			s = strings.TrimSpace(s)
			ip, err := netip.ParseAddr(s)
			if err != nil {
				p, err := netip.ParsePrefix(s)
				if err != nil {
					f.fail(invalid(k))
					continue
				}
				ip = p.Addr()
			}
			if ip.Is4() && w.IP == "" && k != "ipv6" {
				w.IP = ip.String()
			} else if ip.Is6() && w.IPv6 == "" && k != "ip" {
				w.IPv6 = ip.String()
			} else {
				f.fail(invalid(k))
			}
		}
	}
	if f.has("reserved") {
		var values []string
		if _, ok := f.m["reserved"].([]any); ok {
			for _, item := range f.list("reserved", 3) {
				v, ok := item.(json.Number)
				if !ok {
					f.fail(invalid("reserved"))
				}
				values = append(values, string(v))
			}
		} else {
			values = strings.Split(f.need("reserved"), ",")
		}
		if len(values) != 3 {
			f.fail(invalid("reserved"))
			return
		}
		for i, v := range values {
			b := number(v)
			if b < 0 || b > 255 {
				f.fail(invalid("reserved"))
				return
			}
			w.Reserved[i] = byte(b)
		}
	}
}

// Some exporters attach mode to every link. Only gRPC and XHTTP (including
// its SplitHTTP spelling) have a mode to preserve and validate.
func linkMode(f fields, n *catalog.Node) {
	mode := f.str("mode", "")
	switch n.Transport {
	case "grpc", "xhttp", "splithttp":
		n.Mode = mode
	}
}

func linkTransport(f fields, n *catalog.Node) {
	if n.Transport == "grpc" {
		n.Authority = f.normalizedOption(strings.ToLower, "host", "authority")
		hasService := f.has("serviceName") || f.has("service_name") || f.has("grpc-service-name")
		n.Service = f.option("serviceName", "service_name", "grpc-service-name")
		if f.has("path") {
			path := f.str("path", "")
			service := strings.TrimPrefix(path, "/")
			if !hasService {
				n.Service = service
			} else if n.Service != path && n.Service != service {
				f.fail(conflict("serviceName", "path"))
			}
		}
	} else {
		n.Path = f.str("path", "")
		n.Host = f.str("host", "")
	}
}

func clashTransport(f fields, n *catalog.Node) {
	n.Transport = f.str("network", "tcp")
	for _, k := range []string{"ws-opts", "grpc-opts", "xhttp-opts", "splithttp-opts", "httpupgrade-opts"} {
		if !f.has(k) {
			continue
		}
		if k != n.Transport+"-opts" && !(n.Transport == "splithttp" && k == "xhttp-opts" || n.Transport == "xhttp" && k == "splithttp-opts") {
			f.fail(unsupported(k))
			continue
		}
		o := f.child(k)
		switch n.Transport {
		case "ws":
			if o.boolean("v2ray-http-upgrade", false) {
				n.Transport = "httpupgrade"
			}
			ws(o, n)
		case "grpc":
			n.Service = o.option("grpc-service-name", "service-name", "serviceName")
			n.Mode = o.str("mode", "")
			n.Authority = o.str("authority", "")
		default:
			n.Host = o.str("host", "")
			n.Path = o.str("path", "/")
			n.Mode = o.str("mode", "")
			if o.has("headers") && n.Host == "" {
				h := o.child("headers")
				n.Host = h.need("Host")
				h.finish()
			}
		}
		o.finish()
	}
}
