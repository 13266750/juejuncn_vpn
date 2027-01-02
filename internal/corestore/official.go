package corestore

import (
	"context"
	"encoding/hex"
	"net/http"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

type Kind string

const (
	SingBox Kind = "sing-box"
	Xray    Kind = "xray"
	Mihomo  Kind = "mihomo"
)

func managedKinds() [3]Kind { return [3]Kind{SingBox, Xray, Mihomo} }

// Provider is closed over the allowed repositories. No caller supplies a URL.
type Provider struct {
	kind Kind
	repo string
	exe  string
}

func provider(k Kind) (Provider, bool) {
	switch k {
	case SingBox:
		return Provider{k, "SagerNet/sing-box", "sing-box.exe"}, true
	case Mihomo:
		return Provider{k, "MetaCubeX/mihomo", "mihomo-windows-amd64.exe"}, true
	case Xray:
		return Provider{k, "XTLS/Xray-core", "xray.exe"}, true
	}
	return Provider{}, false
}

func (p Provider) api() string { return "https://api.github.com/repos/" + p.repo + "/releases" }
func (p Provider) asset(v string) string {
	if p.kind == SingBox {
		return "sing-box-" + v + "-windows-amd64.zip"
	}
	if p.kind == Mihomo {
		return "mihomo-windows-amd64-v" + v + ".zip"
	}
	return "Xray-windows-64.zip"
}
func (p Provider) download(v string) string {
	return "https://github.com/" + p.repo + "/releases/download/v" + v + "/" + p.asset(v)
}

func (p Provider) entry(v, name string) bool {
	return name == p.exe || p.kind == SingBox && name == strings.TrimSuffix(p.asset(v), ".zip")+"/"+p.exe
}

var officialVersion = regexp.MustCompile("^(0|[1-9][0-9]*)\\.(0|[1-9][0-9]*)\\.(0|[1-9][0-9]*)$")

func ValidVersion(v string) bool { return len(v) <= 63 && officialVersion.MatchString(v) }

func validDigest(d string) bool {
	if len(d) != len("sha256:")+64 || !strings.HasPrefix(d, "sha256:") {
		return false
	}
	_, err := hex.DecodeString(d[len("sha256:"):])
	return err == nil
}

// Approval is bound to one specific Windows amd64 release asset.
type approval struct {
	kind        Kind
	version     string
	id          int64
	size        int64
	digest      string
	observation bool
	tun         bool
}

// Manual-mode releases from docs/71, docs/72 and docs/81. Only the exact sing-box
// asset can attempt the additional protected Windows TUN gates (docs/76).
// A republished asset needs its own acceptance, even at the same tag.
func approvedVersions() []approval {
	if runtime.GOOS != "windows" || runtime.GOARCH != "amd64" {
		return nil
	}
	return []approval{
		{kind: Mihomo, version: "1.19.36", id: 934760264, size: 24829029,
			digest: "sha256:be7d4d65be38412824e1e2b0a416ca05ddacaaf74153756b4f0b7285c678cde7"},
		{kind: Mihomo, version: "1.19.35", id: 869492338, size: 22403183,
			digest: "sha256:802bfedf75c9ae55dbf8140941467dffb38750e802a2332dc3f6ad66fc436a18"},
		{kind: SingBox, version: "1.14.13", id: 977324468, size: 31412280, tun: true,
			digest: "sha256:1f26cda2c91e9b295ca9d19d593bfa31cc42265638c36df7c0d24400d22eab11"},
		{kind: SingBox, version: "1.14.12", id: 959052444, size: 31405525,
			digest: "sha256:9ac21f14aa2b5e7c9f93109959403fcdbce16932af774e134c34f0ee0da89a47"},
		{kind: Xray, version: "26.12.31", id: 976034009, size: 17187063,
			digest: "sha256:541f954e95784443e84a0fe5fd09d636d139e155273b095cd810adc008bcd4b3"},
		{kind: Xray, version: "26.12.22", id: 922437879, size: 17059899,
			digest: "sha256:911102b2e68f91e38c44a54081657c25c586a1f4119a809b68e24c2e382a369d"},
	}
}

type Capabilities struct {
	Verified    bool
	Observation bool
	TUN         bool
}

// Managed reuses the host writer and snapshot locks but never reads legacy state.
func (m *Manager) Managed() *Registry {
	return &Registry{manager: m, api: officialClient(true), assets: officialClient(false), approvals: approvedVersions(), idle: 30 * time.Second}
}

type Registry struct {
	manager     *Manager
	api, assets *http.Client
	approvals   []approval
	idle        time.Duration
}

func (r *Registry) capabilities(k Kind, v string, id, size int64, digest string) Capabilities {
	for _, a := range r.approvals {
		if a.kind == k && a.version == v && a.id == id && a.size == size && a.digest == digest && validDigest(digest) {
			return Capabilities{Verified: true, Observation: a.observation, TUN: k == SingBox && a.tun}
		}
	}
	return Capabilities{}
}

type Offer struct {
	Kind                    Kind
	Tag, Version, AssetName string
	Size                    int64
	PublishedAt             time.Time
	Capabilities            Capabilities
	Blocked                 Issue
	id                      int64
	digest                  string
}

type Releases struct {
	Items     []Offer
	Truncated bool
}

type remoteRelease struct {
	Tag         string        `json:"tag_name"`
	Draft       *bool         `json:"draft"`
	Prerelease  *bool         `json:"prerelease"`
	PublishedAt time.Time     `json:"published_at"`
	Assets      []remoteAsset `json:"assets"`
}
type remoteAsset struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	Digest string `json:"digest"`
	URL    string `json:"browser_download_url"`
}

func (g remoteRelease) stable() bool {
	return g.Draft != nil && !*g.Draft && g.Prerelease != nil && !*g.Prerelease &&
		strings.HasPrefix(g.Tag, "v") && ValidVersion(g.Tag[1:])
}

func (r *Registry) offer(p Provider, g remoteRelease) (Offer, Issue) {
	if !g.stable() {
		return Offer{}, issue(InvalidTag)
	}
	v := g.Tag[1:]
	var a remoteAsset
	for _, candidate := range g.Assets {
		if !strings.EqualFold(candidate.Name, p.asset(v)) {
			continue
		}
		if a.Name != "" || candidate.Name != p.asset(v) {
			return Offer{}, issue(InvalidRelease)
		}
		a = candidate
	}
	switch {
	case a.Name == "":
		return Offer{}, issue(NoAsset)
	case a.ID <= 0 || a.Size <= 0:
		return Offer{}, issue(InvalidRelease)
	case a.Size > maxAssetSize:
		return Offer{}, issue(TooLarge)
	case a.URL != p.download(v):
		return Offer{}, issue(UnsafeRedirect)
	case a.Digest != "" && !validDigest(a.Digest):
		return Offer{}, issue(InvalidDigest)
	}
	for _, other := range g.Assets {
		if other.ID == a.ID && other.Name != a.Name {
			return Offer{}, issue(InvalidRelease)
		}
	}
	o := Offer{Kind: p.kind, Tag: g.Tag, Version: v, AssetName: a.Name, Size: a.Size, PublishedAt: g.PublishedAt, id: a.ID, digest: strings.ToLower(a.Digest)}
	o.Capabilities = r.capabilities(o.Kind, v, o.id, o.Size, o.digest)
	switch {
	case a.Digest == "":
		// No alternate checksum format has been approved. Never guess.
		o.Blocked = issue(NoDigest)
	case !o.Capabilities.Verified:
		o.Blocked = issue(Unverified)
	}
	return o, Issue{}
}

// Asset-rich pages can span several MiB each and share a one-minute deadline.
const (
	officialPageSize = 20
	officialMaxPages = 2
)

func (r *Registry) Available(ctx context.Context, k Kind) (Releases, Issue) {
	p, ok := provider(k)
	if !ok {
		return Releases{}, issue(InvalidRelease)
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	seen := map[string]bool{}
	out := Releases{Items: []Offer{}}
	for page := 1; page <= officialMaxPages; page++ {
		addr := p.api() + "?per_page=" + strconv.Itoa(officialPageSize)
		if page > 1 {
			addr += "&page=" + strconv.Itoa(page)
		}
		var batch []remoteRelease
		next, i := r.metadata(ctx, addr, &batch)
		if i.Code != "" {
			return Releases{}, i
		}
		if batch == nil || len(batch) > officialPageSize {
			return Releases{}, issue(InvalidRelease)
		}
		for _, g := range batch {
			if !g.stable() {
				continue
			}
			if seen[g.Tag] {
				return Releases{}, issue(InvalidRelease)
			}
			seen[g.Tag] = true
			o, i := r.offer(p, g)
			if i.Code == NoAsset {
				continue
			}
			if i.Code != "" {
				return Releases{}, i
			}
			out.Items = append(out.Items, o)
		}
		if !next {
			break
		}
		out.Truncated = page == officialMaxPages
	}
	slices.SortFunc(out.Items, func(a, b Offer) int { return compareVersion(b.Version, a.Version) })
	return out, interrupted(ctx)
}

func (r *Registry) validateOffer(o Offer) (Provider, Issue) {
	p, ok := provider(o.Kind)
	if !ok || !ValidVersion(o.Version) || o.Tag != "v"+o.Version {
		return Provider{}, issue(InvalidTag)
	}
	if o.digest == "" {
		return p, issue(NoDigest)
	}
	if !r.capabilities(o.Kind, o.Version, o.id, o.Size, o.digest).Verified {
		return p, issue(Unverified)
	}
	if o.AssetName != p.asset(o.Version) || o.Size <= 0 || o.Size > maxAssetSize {
		return p, issue(InvalidRelease)
	}
	return p, Issue{}
}

// Re-read the tag, never trusting a URL, digest or capability from a UI.
func (r *Registry) confirm(ctx context.Context, o Offer) (Provider, Issue) {
	p, i := r.validateOffer(o)
	if i.Code != "" {
		return p, i
	}
	var g remoteRelease
	_, i = r.metadata(ctx, p.api()+"/tags/"+o.Tag, &g)
	if i.Code != "" {
		return p, i
	}
	fresh, i := r.offer(p, g)
	if i.Code != "" {
		return p, i
	}
	if fresh.Tag != o.Tag || fresh.id != o.id || fresh.AssetName != o.AssetName ||
		fresh.Size != o.Size || fresh.digest != o.digest {
		return p, issue(Conflict)
	}
	return p, fresh.Blocked
}
