// Package render resolves a validated catalog snapshot into one immutable,
// in-memory configuration. It owns no file, process, listener or platform state.
package render

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"github.com/13266750/juejuncn_vpn/internal/catalog"
	"github.com/13266750/juejuncn_vpn/internal/corestore"
	"github.com/13266750/juejuncn_vpn/internal/engine"
	"slices"
	"strings"
)

const (
	Manual   = "manual"
	System   = "system"
	TUN      = "tun"
	loopback = "127.0.0.1"
)

// Each flag is evidence for one selected release, supplied by trusted Go
// code. There are deliberately no built-in verified releases.
type Features uint32

const (
	VMess Features = 1 << iota
	VLESS
	Trojan
	Shadowsocks
	Hysteria2
	Vision
	WebSocket
	TLS
	Routing
	Reject
	GRPC
	XHTTP
	HTTPUpgrade
	Shadowsocks2022
	TUIC
	Hysteria
	AnyTLS
	WireGuard
	TLSFingerprint
	Reality
)

type Version struct {
	Number          string
	Capabilities    engine.Capabilities
	Features        Features
	ControlIsolated bool
}
type Options struct {
	ProfileID             string
	Kind, Mode            string
	SingBox, Xray, Mihomo Version
	UDPAvailable          bool
	ConfirmObservation    bool
	// A host-generated operation ID is issued only after platform preflight.
	TunOperation string
	Occupied     []uint16
}
type Summary struct {
	Revision                       uint64
	ProfileID, Kind, Version, Mode string
	Compatible                     catalog.Engines
	Required                       Features
	Listeners                      []engine.Listener
	Observe                        bool
	Nodes, Rules                   int
}
type Plan struct {
	summary Summary
	config  []byte
	secret  string
	nodes   []string
}

func (p Plan) Summary() Summary {
	v := p.summary
	v.Listeners = slices.Clone(v.Listeners)
	return v
}
func (p Plan) MarshalJSON() ([]byte, error) { return json.Marshal(p.Summary()) }
func (p Plan) Format(f fmt.State, _ rune)   { fmt.Fprint(f, "[managed plan]") }

// Config and ClashSecret are for the trusted runtime only, never bindings.
func (p Plan) Config() []byte      { return slices.Clone(p.config) }
func (p Plan) ClashSecret() string { return p.secret }

// NodeIDs lists only resolved user outbounds in this exact plan. Group
// members not selected by any route are not potential test destinations.
func (p Plan) NodeIDs() []string { return slices.Clone(p.nodes) }

func problem(code, field, hint string) *catalog.Issue {
	return &catalog.Issue{Code: code, Section: "plan", Field: field, Hint: hint}
}

// CheckPorts uses the same socket contract as the supervisor. Occupied is
// supplied by the caller, no speculative bind or automatic port substitution.
func CheckPorts(host string, k engine.Kind, ports engine.Ports, observe bool, occupied []uint16) ([]engine.Listener, *catalog.Issue) {
	if host != loopback {
		return nil, problem("invalid_listener", "listen", "仅允许固定的 IPv4 本机回环地址。")
	}
	listeners, err := ports.Listeners(k, observe)
	if err.Code != "" {
		return nil, problem("invalid_listener", "port", "请检查端口范围和重复用途。")
	}
	for _, l := range listeners {
		if slices.Contains(occupied, l.Port) {
			return nil, problem("port_in_use", string(l.Purpose), fmt.Sprintf("端口 %d 已占用，请修改后重新预览。", l.Port))
		}
	}
	return listeners, nil
}

type resolved struct {
	summary  Summary
	settings catalog.Settings
	targets  []string // default first, others in first-use order
	nodes    map[string]catalog.Node
	rules    []catalog.Rule
}

func tag(id string) string {
	if id == catalog.Direct || id == catalog.Reject {
		return id
	}
	return "out-" + id
}
func required(n catalog.Node) Features {
	var f Features
	switch n.Protocol {
	case "vmess":
		f = VMess
	case "vless":
		f = VLESS
	case "trojan":
		f = Trojan
	case "shadowsocks":
		f = Shadowsocks
		if strings.HasPrefix(n.Method, "2022-") {
			f |= Shadowsocks2022
		}
	case "tuic":
		f = TUIC
	case "hysteria":
		f = Hysteria
	case "anytls":
		f = AnyTLS
	case "wireguard":
		f = WireGuard
	case "hysteria2":
		f = Hysteria2
	}
	if n.TLS {
		f |= TLS
	}
	if n.Flow != "" {
		f |= Vision
	}
	if n.PublicKey != "" && n.Flow == "" {
		f |= Reality
	}
	if n.PublicKey == "" && n.Fingerprint != "" {
		f |= TLSFingerprint
	}
	switch n.Transport {
	case "ws":
		f |= WebSocket
	case "grpc":
		f |= GRPC
	case "xhttp":
		f |= XHTTP
	case "httpupgrade":
		f |= HTTPUpgrade
	}
	return f
}

func resolve(s catalog.Snapshot, o Options) (resolved, *catalog.Issue) {
	var r resolved
	if e := s.Validate(); e != nil {
		return r, e
	}
	if o.ProfileID == "" {
		o.ProfileID = s.Active.ProfileID
	}
	i := slices.IndexFunc(s.Profiles, func(p catalog.Profile) bool { return p.ID == o.ProfileID })
	if i < 0 {
		return r, problem("config_invalid", "profile", "请选择有效配置。")
	}
	p := s.Profiles[i]
	for _, n := range p.Nodes {
		if n.Missing {
			return r, problem("credentials_missing", "profile", "备份未包含连接信息，请重新导入配置。")
		}
	}
	if o.Mode == "" {
		o.Mode = Manual
	}
	if o.Mode != Manual && o.Mode != System && o.Mode != TUN {
		return r, problem("config_invalid", "mode", "不支持该接入模式。")
	}
	if o.Kind == "" {
		o.Kind = catalog.Auto
	}
	r.settings = s.Settings
	r.summary = Summary{Revision: s.Revision, ProfileID: p.ID, Mode: o.Mode, Rules: len(p.Routes.Rules), Observe: s.Settings.Observe}
	allowed := catalog.ForKind(p.FormatLock) & catalog.ForKind(p.Preference) & catalog.ForKind(o.Kind)
	if o.Mode == TUN {
		allowed &= catalog.Sing
	}
	if allowed == 0 {
		return r, problem("engine_conflict", "kind", "来源格式、内核偏好或接入模式不兼容。")
	}
	groups := map[string]catalog.Group{}
	for _, g := range p.Groups {
		groups[g.ID] = g
	}
	r.nodes = map[string]catalog.Node{}
	for _, n := range p.Nodes {
		r.nodes[n.ID] = n
	}
	used := map[string]bool{}
	visit := func(id string, index int) (string, *catalog.Issue) {
		if g, ok := groups[id]; ok {
			id = g.Selected
		}
		if used[id] {
			return id, nil
		}
		used[id] = true
		r.targets = append(r.targets, id)
		if id == catalog.Reject {
			r.summary.Required |= Reject
		}
		if n, ok := r.nodes[id]; ok {
			allowed &= n.Engines()
			if allowed == 0 {
				e := problem("engine_conflict", "target", "当前出口与其他规则、所选内核或接入模式不兼容。")
				e.Section = "rule"
				e.Index = index
				if index == 0 {
					e.Section = "route"
					e.Field = "final"
				}
				return "", e
			}
			r.summary.Required |= required(n)
			r.summary.Nodes++
		}
		return id, nil
	}
	if _, e := visit(p.Routes.Final, 0); e != nil {
		return r, e
	}
	for j, rule := range p.Routes.Rules {
		id, e := visit(rule.Target, j+1)
		if e != nil {
			return r, e
		}
		rule.Target = id
		r.rules = append(r.rules, rule)
		r.summary.Required |= Routing
	}
	if s.Settings.Observe || o.Mode == TUN {
		r.summary.Required |= Routing | Reject
	}
	r.summary.Compatible = allowed
	if o.Mode == TUN && (!SupportsTun(o.SingBox) || TunName(o.TunOperation) == "") {
		return r, problem("tun_unavailable", "mode", "TUN 尚未通过平台和恢复验证，请改用手动接入。")
	}
	if r.summary.Required&(Hysteria2|TUIC|Hysteria|WireGuard) != 0 && !o.UDPAvailable {
		return r, problem("udp_unavailable", "transport", "所选节点需要可用的 UDP 网络。")
	}
	// Preserve an applicable last-good choice even if its release is missing.
	// Otherwise retain the original preference order, then consider mihomo.
	if p.LastGoodKind != "" && allowed&catalog.ForKind(p.LastGoodKind) != 0 {
		allowed = catalog.ForKind(p.LastGoodKind)
	}
	var v Version
	for _, candidate := range []struct {
		kind    string
		version Version
	}{{catalog.SingBox, o.SingBox}, {catalog.Xray, o.Xray}, {catalog.Mihomo, o.Mihomo}} {
		if allowed&catalog.ForKind(candidate.kind) == 0 {
			continue
		}
		if r.summary.Kind == "" {
			r.summary.Kind = candidate.kind
		}
		ver := candidate.version
		if corestore.ValidVersion(ver.Number) && ver.Capabilities.Verified &&
			(candidate.kind == catalog.Xray || ver.Capabilities.Mixed) && ver.Features&r.summary.Required == r.summary.Required {
			r.summary.Kind, v = candidate.kind, ver
			break
		}
	}
	k := r.summary.Kind
	if v.Number == "" {
		return r, problem("version_unverified", "version", "请安装并选择已验证所需能力的对应版本。")
	}
	r.summary.Version = v.Number
	if r.summary.Observe && (k == catalog.Mihomo || !o.ConfirmObservation || !v.ControlIsolated || k == catalog.SingBox && !v.Capabilities.ClashAPI || k == catalog.Xray && !v.Capabilities.Stats) {
		return r, problem("stats_unavailable", "observe", "未确认观测授权、隔离或版本能力，请关闭观测后重试。")
	}
	listeners, e := CheckPorts(loopback, engine.Kind(k), s.Settings.Ports, r.summary.Observe, o.Occupied)
	r.summary.Listeners = listeners
	return r, e
}

// Recommend also reports the intended kind when its selected version is absent.
func Recommend(s catalog.Snapshot, o Options) (Summary, *catalog.Issue) {
	r, e := resolve(s, o)
	return r.summary, e
}

func Build(s catalog.Snapshot, o Options) (Plan, *catalog.Issue) {
	r, e := resolve(s, o)
	if e != nil {
		return Plan{}, e
	}
	p := Plan{summary: r.summary}
	for _, id := range r.targets {
		if _, ok := r.nodes[id]; ok {
			p.nodes = append(p.nodes, id)
		}
	}
	var err error
	if p.summary.Kind == catalog.SingBox {
		if p.summary.Observe {
			p.secret = rand.Text()
		}
		c := r.sing(p.secret)
		if p.summary.Mode == TUN {
			p.config, err = json.Marshal(withTun(c, TunName(o.TunOperation)))
		} else {
			p.config, err = json.Marshal(c)
		}
	} else if p.summary.Kind == catalog.Mihomo {
		p.config, err = json.Marshal(r.mihomo())
	} else {
		p.config, err = json.Marshal(r.ray())
	}
	if err != nil || len(p.config) > catalog.MaxBytes || !json.Valid(p.config) {
		return Plan{}, problem("config_invalid", "config", "配置编码失败或大小超限。")
	}
	return p, nil
}
