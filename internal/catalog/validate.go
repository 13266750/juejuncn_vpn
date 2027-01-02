package catalog

import (
	"github.com/13266750/juejuncn_vpn/internal/engine"
	"regexp"
	"slices"
	"strings"
)

var idPattern = regexp.MustCompile(`^[A-Z2-7]{26}$`)

func FormatLock(kind string) string {
	switch kind {
	case Links, Clash:
		return Auto
	case SingBox, Xray:
		return kind
	}
	return ""
}

func invalid(section string, index int, field string) *Issue {
	return &Issue{"config_invalid", section, field, index, "数据、引用或数量不符合要求，请检查后重新预览。"}
}

func (s Snapshot) Validate() *Issue {
	if s.Schema != Schema || s.Settings.Schema != Schema || s.Revision > MaxRevision || len(s.Sources) > MaxProfiles || len(s.Profiles) > MaxProfiles || len(s.Pending) > 16 ||
		s.Active.LastGoodRevision > s.Revision || s.Revision == 0 && (len(s.Profiles)+len(s.Sources) > 0) {
		return invalid("catalog", 0, "schema")
	}
	for _, rev := range s.Pending {
		if rev == 0 || rev > s.Revision {
			return invalid("catalog", 0, "pending")
		}
	}
	cfg := s.Settings
	if cfg.DNS != "system" || !slices.Contains([]string{"error", "warning"}, cfg.LogLevel) || cfg.Ports == (engine.Ports{}) {
		return invalid("settings", 0, "policy")
	}
	for _, k := range []engine.Kind{engine.SingBox, engine.Xray} {
		if _, err := cfg.Ports.Listeners(k, true); err.Code != "" {
			return invalid("settings", 0, "ports")
		}
	}
	ids := map[string]bool{}
	claim := func(id string) bool {
		if !idPattern.MatchString(id) || ids[id] {
			return false
		}
		ids[id] = true
		return true
	}
	validRev := func(r uint64) bool { return r > 0 && r <= s.Revision }
	sources := map[string]string{}
	missing := map[string]bool{}
	for i, src := range s.Sources {
		missing[src.ID] = src.Result == "missing" && src.Locator == ""
		if !claim(src.ID) || !Text(src.Alias, 128) || FormatLock(src.Kind) == "" || src.Mode != "subscription" || src.Parser != 1 ||
			!validRev(src.Revision) || src.Updated.IsZero() || !missing[src.ID] && (src.Result != "ok" || !Locator(src.Locator)) {
			return invalid("source", i+1, "source")
		}
		sources[src.ID] = src.Kind
	}
	active := s.Active.ProfileID == ""
	nodes, groups, rules, members := 0, 0, 0, 0
	for i, p := range s.Profiles {
		if !claim(p.ID) || !claim(p.Routes.ID) || !validRev(p.Revision) || !validRev(p.Routes.Revision) || p.Routes.Revision > p.Revision || !Text(p.Name, 128) ||
			p.FormatLock == "" || p.FormatLock != FormatLock(p.Kind) || ForKind(p.Preference) == 0 || p.DNS != "system" ||
			!slices.Contains([]string{"", SingBox, Xray, Mihomo}, p.LastGoodKind) || len(p.SourceIDs) > MaxProfiles || p.FormatLock != Auto && len(p.SourceIDs) > 1 {
			return invalid("profile", i+1, "profile")
		}
		if p.ID == s.Active.ProfileID {
			active = true
		}
		allowed := map[string]bool{}
		for _, id := range p.SourceIDs {
			if sources[id] == "" || allowed[id] || FormatLock(sources[id]) != p.FormatLock {
				return invalid("profile", i+1, "source")
			}
			allowed[id] = true
		}
		nodes += len(p.Nodes)
		groups += len(p.Groups)
		rules += len(p.Routes.Rules)
		if len(p.Nodes) == 0 || nodes > MaxNodes || groups > MaxGroups || rules > MaxRules {
			return invalid("profile", i+1, "count")
		}
		targets := map[string]bool{Direct: true, Reject: true}
		type identity struct {
			source string
			c      Connection
		}
		unique := map[identity]bool{}
		for j, n := range p.Nodes {
			key := identity{n.SourceID, n.Connection}
			if !claim(n.ID) || !Text(n.Alias, 128) || unique[key] || n.SourceID != "" && !allowed[n.SourceID] || n.SourceID == "" && len(allowed) > 0 ||
				n.Engines()&ForKind(p.FormatLock) == 0 {
				return invalid("node", j+1, "identity")
			}
			if n.SourceID != "" && missing[n.SourceID] != n.Missing {
				return invalid("node", j+1, "source")
			}
			if n.ShareLink != "" && (n.Missing || !Text(n.ShareLink, 16<<10) || !strings.Contains(n.ShareLink, "://")) {
				return invalid("node", j+1, "link")
			}
			if n.Missing {
				if n.Connection != (Connection{Protocol: n.Protocol}) || !slices.Contains([]string{"vmess", "vless", "trojan", "shadowsocks", "hysteria2", "hysteria", "tuic", "anytls", "wireguard"}, n.Protocol) {
					return invalid("node", j+1, "missing")
				}
				targets[n.ID] = true
				continue
			}
			if err := n.Check(); err != nil {
				err.Index = j + 1
				return err
			}
			c := n.Connection
			c.Normalize()
			if c != n.Connection {
				return invalid("node", j+1, "canonical")
			}
			unique[key] = true
			targets[n.ID] = true
		}
		for j, g := range p.Groups {
			members += len(g.Members)
			if !claim(g.ID) || !Text(g.Name, 128) || members > 50000 || len(g.Members) == 0 || !slices.Contains(g.Members, g.Selected) {
				return invalid("group", j+1, "selected")
			}
			seen := map[string]bool{}
			for _, id := range g.Members {
				if id == Direct || id == Reject || !targets[id] || seen[id] {
					return invalid("group", j+1, "members")
				}
				seen[id] = true
			}
		}
		for _, g := range p.Groups {
			targets[g.ID] = true
		}
		if !targets[p.Routes.Final] {
			return invalid("route", 0, "final")
		}
		for j, r := range p.Routes.Rules {
			v, ok := NormalizeRule(r.Match, r.Value)
			if !ok || v != r.Value || !targets[r.Target] {
				return invalid("rule", j+1, "target")
			}
		}
	}
	if !active {
		return invalid("catalog", 0, "active")
	}
	return nil
}
