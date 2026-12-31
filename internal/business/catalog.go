package business

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/13266750/juejuncn_vpn/internal/sidecar"
	throne "github.com/throneproj/Throne-api"
)

type Group struct {
	ID           int    `json:"id"`
	Name         string `json:"name"`
	Subscription bool   `json:"subscription"`
	Archived     bool   `json:"archived"`
	ProfileCount int    `json:"profileCount"`
	UpdatedAtSec int64  `json:"updatedAtSec"`
	RouteID      int    `json:"routeId"` // -1 follows the active route.
	ImportRoute  bool   `json:"importRoute"`
}

type Profile struct {
	ID                 int    `json:"id"`
	GroupID            int    `json:"groupId"`
	Name               string `json:"name"`
	Type               string `json:"type"`
	Running            bool   `json:"running"`
	LatencyMS          int    `json:"latencyMs"`
	LatencyAtSec       int64  `json:"latencyAtSec"`
	LatencyState       string `json:"latencyState"`
	DownloadBitsPerSec int64  `json:"downloadBitsPerSec"`
	UploadBitsPerSec   int64  `json:"uploadBitsPerSec"`
}

type Filter struct {
	GroupID *int   `json:"groupId,omitempty"`
	IDs     []int  `json:"ids,omitempty"`
	Name    string `json:"name,omitempty"` // PCRE, evaluated by Throne.
}

func (f Filter) selection() (throne.Selection, Issue) {
	sel := throne.Selection{Group: f.GroupID, Name: f.Name}
	if f.GroupID != nil && *f.GroupID < 0 || !utf8.ValidString(f.Name) {
		return sel, issue(throne.CodeBadRequest)
	}
	if f.IDs != nil {
		sel.IDs = make([]int, 0, len(f.IDs))
		seen := make(map[int]bool, len(f.IDs))
		for _, id := range f.IDs {
			if id < 0 {
				return sel, issue(throne.CodeBadRequest)
			}
			if !seen[id] {
				sel.IDs = append(sel.IDs, id)
				seen[id] = true
			}
		}
	}
	return sel, Issue{}
}

// Selection for a mutation must be explicit. An empty array never means all.
func (f Filter) target() (throne.Selection, Issue) {
	if f.GroupID == nil && (len(f.IDs) == 0 || f.Name != "") || f.GroupID != nil && f.IDs != nil {
		return throne.Selection{}, issue(throne.CodeBadRequest)
	}
	return f.selection()
}

var opaque = regexp.MustCompile(`(?i)[a-z0-9_-]{24,}|(?:password|passwd|token|secret|authorization|bearer|private.?key|api.?key)|[0-9]{9,}`)

// Names can themselves contain provider URLs, endpoints or pasted links.
// Allow ordinary short display labels only. Never fall back to Address.
func label(name string) string {
	const hidden = "已隐藏"
	if len(name) > 384 || !utf8.ValidString(name) || opaque.MatchString(name) {
		return hidden
	}
	for _, r := range name {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && !unicode.Is(unicode.So, r) && !strings.ContainsRune(" _-[]()（）【】|·+★", r) {
			return hidden
		}
	}
	name = strings.TrimSpace(name)
	if utf8.RuneCountInString(name) > 80 {
		return hidden
	}
	return name
}

func groupOf(g throne.Group) Group {
	return Group{ID: g.ID, Name: label(g.Name), Subscription: g.Subscription, Archived: g.Archived, ProfileCount: g.ProfileCount,
		UpdatedAtSec: g.UpdatedAt, RouteID: g.RouteID, ImportRoute: g.ImportRoute}
}

func profileOf(p throne.Profile) Profile {
	out := Profile{ID: p.ID, GroupID: p.Group, Name: label(p.Name), Running: p.Running, LatencyMS: p.LatencyMS, LatencyAtSec: p.LatencyAt, DownloadBitsPerSec: p.DownloadBPS, UploadBitsPerSec: p.UploadBPS}
	if p.Address != "" && strings.Contains(strings.ToLower(p.Name), strings.ToLower(p.Address)) {
		out.Name = "已隐藏"
	}
	switch p.Type {
	case "vless", "vmess", "shadowsocks", "shadowsocksr", "trojan", "chain", "autoselector", "http", "socks", "socks5", "wireguard", "openvpn", "hysteria", "hysteria2", "tuic", "anytls", "ssh", "naive", "mieru", "shadowtls", "custom", "direct", "tailscale", "tor":
		out.Type = p.Type
	default:
		out.Type = "unknown"
	}
	switch {
	case p.LatencyMS > 0:
		out.LatencyState = "measured"
	case p.LatencyMS == 0:
		out.LatencyState = "untested"
	case p.LatencyMS == -1:
		out.LatencyState = "failed"
	case p.LatencyMS == -2:
		out.LatencyState = "request_failed"
	default:
		out.LatencyState = "unavailable"
	}
	return out
}

func profilesOf(src []throne.Profile) []Profile {
	out := make([]Profile, len(src))
	for i, p := range src {
		out[i] = profileOf(p)
	}
	return out
}

func (s *Session) Groups(ctx context.Context) ([]Group, Issue) {
	raw, p := read(s, ctx, s.api.Groups)
	if p.Code != "" {
		return nil, p
	}
	out := make([]Group, len(raw))
	for i, g := range raw {
		out[i] = groupOf(g)
	}
	return out, p
}

func (s *Session) group(ctx context.Context, id int) (Group, int, Issue) {
	if id < 0 {
		return Group{}, 0, issue(throne.CodeBadRequest)
	}
	groups, p := s.Groups(ctx)
	if p.Code != "" {
		return Group{}, 0, p
	}
	for _, g := range groups {
		if g.ID == id {
			return g, len(groups), p
		}
	}
	return Group{}, len(groups), notFound(issue(throne.CodeNotFound), false, Issue{})
}

func (s *Session) Profiles(ctx context.Context, f Filter) ([]Profile, Issue) {
	sel, p := f.selection()
	if p.Code != "" {
		return nil, p
	}
	if sel.IDs != nil && len(sel.IDs) == 0 {
		return []Profile{}, Issue{}
	}
	raw, p := read(s, ctx, func(ctx context.Context) ([]throne.Profile, error) { return s.api.Profiles(ctx, sel) })
	if p.Code != "" {
		return nil, p
	}
	return profilesOf(raw), p
}

func (s *Session) Profile(ctx context.Context, id int) (Profile, Issue) {
	if id < 0 {
		return Profile{}, issue(throne.CodeBadRequest)
	}
	raw, p := read(s, ctx, func(ctx context.Context) (*throne.Profile, error) { return s.api.Profile(ctx, id) })
	if p.Code == throne.CodeNotFound {
		items, r := s.Profiles(ctx, Filter{IDs: []int{id}})
		return Profile{}, notFound(p, slices.ContainsFunc(items, func(v Profile) bool { return v.ID == id }), r)
	}
	if p.Code != "" {
		return Profile{}, p
	}
	if raw == nil || raw.ID != id {
		return Profile{}, issue(InvalidResponse)
	}
	return profileOf(*raw), p
}

func (s *Session) Status(ctx context.Context) (sidecar.Node, Issue) {
	raw, p := read(s, ctx, s.api.Status)
	if p.Code != "" {
		return sidecar.Node{}, p
	}
	v := s.owner.Snapshot()
	if v.Generation != s.generation {
		return sidecar.Node{}, issue(sidecar.StaleGeneration)
	}
	node, err := sidecar.ProjectNode(v, raw)
	return node, problem(err)
}

// Catalog is an authoritative readback. A nil list means its read failed,
// whereas an empty, non-nil list is confirmed empty.
type Catalog struct {
	Groups   []Group       `json:"groups"`
	Profiles []Profile     `json:"profiles"`
	Node     *sidecar.Node `json:"node,omitempty"`
}

func (s *Session) catalog(ctx context.Context) (*Catalog, Issue) {
	// One slow endpoint must not exhaust the readback budget for the others.
	// The supervisor owns an SDK Client (independent calls), never an SDK Session.
	c := &Catalog{}
	var g, p Issue
	var wg sync.WaitGroup
	wg.Go(func() { c.Groups, g = s.Groups(ctx) })
	wg.Go(func() { c.Profiles, p = s.Profiles(ctx, Filter{}) })
	node, n := s.Status(ctx)
	wg.Wait()
	if n.Code == "" {
		c.Node = &node
	}
	for _, r := range []Issue{g, p, n} {
		if r.Code != "" {
			return c, r
		}
	}
	return c, Issue{}
}

func (c *Catalog) hasGroup(id int) bool {
	return slices.ContainsFunc(c.Groups, func(g Group) bool { return g.ID == id })
}
