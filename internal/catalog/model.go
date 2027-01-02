// Package catalog owns the managed client graph. Snapshots are detached
// values for trusted Go callers. Only View is suitable for the UI.
package catalog

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"github.com/13266750/juejuncn_vpn/internal/engine"
	"slices"
	"time"
)

const (
	Schema      = 1
	MaxBytes    = 8 << 20
	MaxNodes    = 5000
	MaxGroups   = 256
	MaxRules    = 2000
	MaxProfiles = 128
	MaxRevision = (1 << 53) - 1

	Links   = "links"
	Clash   = "clash"
	SingBox = "sing-box"
	Xray    = "xray"
	Mihomo  = "mihomo"
	Auto    = "auto"
	Direct  = "direct"
	Reject  = "reject"
)

type Engines uint8

const (
	Sing Engines = 1 << iota
	Ray
	Meta
	All = Sing | Ray | Meta
)

func ForKind(k string) Engines {
	switch k {
	case SingBox:
		return Sing
	case Xray:
		return Ray
	case Mihomo:
		return Meta
	case Auto:
		return All
	}
	return 0
}

func NewID() string { return rand.Text() }

// Issue never contains a parser error, remote key, path or other input value.
type Issue struct {
	Code, Section, Field string
	Index                int
	Hint                 string
}

func (i Issue) Error() string {
	return fmt.Sprintf("%s (%s %d %s) %s", i.Code, i.Section, i.Index, i.Field, i.Hint)
}

type Source struct {
	ID, Alias, Kind, Mode string
	Locator               string `json:"-"`
	Parser                int
	Revision              uint64
	Updated               time.Time
	Result                string
}
type Node struct {
	ID, SourceID, Alias string
	ShareLink           string `json:"-"`
	// A portable restore preserves references, never a usable connection.
	Missing bool `json:",omitempty"`
	Connection
}

// Connection is comparable. Identity excludes display names, position and
// source metadata. Compare only within one source, never persist a fingerprint.
type Connection struct {
	Protocol, Server                              string
	Port                                          int
	Auth                                          string `json:"-"`
	Transport, Path, Host                         string
	TLS                                           bool
	SNI, ALPN                                     string
	Method, Flow, PublicKey, ShortID, Fingerprint string
	// Omit additions from old canonical records, including protected backups.
	Service   string           `json:",omitempty"`
	Mode      string           `json:",omitempty"`
	Authority string           `json:",omitempty"`
	TUIC      TUICOptions      `json:",omitzero"`
	Hysteria  HysteriaOptions  `json:",omitzero"`
	WireGuard WireGuardOptions `json:",omitzero"`
}

type TUICOptions struct {
	UUID, Congestion, Relay string
}
type HysteriaOptions struct {
	Up, Down int
}
type WireGuardOptions struct {
	IP, IPv6, PeerKey string
	MTU               int
	Reserved          [3]uint8
	PreSharedKey      string `json:"-"`
}
type Group struct {
	ID, Name string
	Members  []string
	Selected string
}
type Rule struct{ Match, Value, Target string }
type RouteSet struct {
	ID       string
	Revision uint64
	Rules    []Rule
	Final    string
}
type Profile struct {
	ID, Name, Kind              string
	SourceIDs                   []string
	Revision                    uint64
	FormatLock, Preference, DNS string
	Nodes                       []Node
	Groups                      []Group
	Routes                      RouteSet // Final is the one authoritative default target.
	LastGoodKind                string
}
type Settings struct {
	Schema                int
	Ports                 engine.Ports
	DNS, LogLevel         string
	Observe, StartOnLogin bool
}
type ActiveSelection struct {
	ProfileID        string
	LastGoodRevision uint64
}
type Snapshot struct {
	Schema   int
	Revision uint64
	Sources  []Source
	Profiles []Profile
	Settings Settings
	Active   ActiveSelection
	Pending  []uint64
}

func Empty() Snapshot {
	return Snapshot{Schema: Schema, Settings: Settings{Schema: Schema, Ports: engine.DefaultPorts(), DNS: "system", LogLevel: "error"}}
}

func (s Snapshot) Clone() Snapshot {
	s.Sources = slices.Clone(s.Sources)
	s.Pending = slices.Clone(s.Pending)
	s.Profiles = slices.Clone(s.Profiles)
	for i := range s.Profiles {
		p := &s.Profiles[i]
		p.SourceIDs = slices.Clone(p.SourceIDs)
		p.Nodes = slices.Clone(p.Nodes)
		p.Groups = slices.Clone(p.Groups)
		for j := range p.Groups {
			p.Groups[j].Members = slices.Clone(p.Groups[j].Members)
		}
		p.Routes.Rules = slices.Clone(p.Routes.Rules)
	}
	return s
}

// Index-based labels avoid echoing subscription aliases. Even a syntactically
// innocent label could be a password, a URL component or a private hostname.
type NodeView struct {
	ID, Label, Protocol string
	Engines             Engines
}
type GroupView struct {
	ID, Label, Selected string
	Members             []string
}
type ProfileView struct {
	ID, Label, FormatLock, Preference string
	Revision                          uint64
	Nodes                             []NodeView
	Groups                            []GroupView
	Rules                             int
}
type SourceView struct {
	ID, Kind string
	Updated  time.Time
}
type View struct {
	Revision uint64
	Active   ActiveSelection
	Profiles []ProfileView
	Sources  []SourceView
}

func (s Snapshot) View() View {
	if s.Validate() != nil {
		return View{}
	}
	v := View{Revision: s.Revision, Active: s.Active}
	for _, src := range s.Sources {
		v.Sources = append(v.Sources, SourceView{src.ID, src.Kind, src.Updated})
	}
	for i, p := range s.Profiles {
		pv := ProfileView{ID: p.ID, Label: fmt.Sprintf("配置 %d", i+1), FormatLock: p.FormatLock, Preference: p.Preference, Revision: p.Revision, Rules: len(p.Routes.Rules)}
		for j, n := range p.Nodes {
			pv.Nodes = append(pv.Nodes, NodeView{n.ID, fmt.Sprintf("节点 %d", j+1), n.Protocol, n.Engines() & ForKind(p.FormatLock)})
		}
		for j, g := range p.Groups {
			pv.Groups = append(pv.Groups, GroupView{g.ID, fmt.Sprintf("分组 %d", j+1), g.Selected, slices.Clone(g.Members)})
		}
		v.Profiles = append(v.Profiles, pv)
	}
	return v
}
func (s Snapshot) MarshalJSON() ([]byte, error) { return json.Marshal(s.View()) }

// Keep accidental formatting (including %#v) separate from the private wire format.
func (Snapshot) Format(f fmt.State, _ rune)   { fmt.Fprint(f, "[catalog]") }
func (Profile) Format(f fmt.State, _ rune)    { fmt.Fprint(f, "[profile]") }
func (Source) Format(f fmt.State, _ rune)     { fmt.Fprint(f, "[source]") }
func (Connection) Format(f fmt.State, _ rune) { fmt.Fprint(f, "[node]") }
