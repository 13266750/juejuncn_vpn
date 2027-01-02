// Package backup owns the bounded, canonical .jvbackup wire format.
// A checksum detects damage. It does not authorize any part of the graph.
package backup

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/catalog"
	"github.com/13266750/juejuncn_vpn/internal/engine"
)

const (
	MaxBytes = 32 << 20
	Redacted = "redacted"
	Local    = "windows"
	Portable = "portable"
	format   = "jvbackup"
	schema   = 1
)

var ErrInvalid = errors.New("backup_invalid")
var ErrPassphrase = errors.New("backup_passphrase")

type Counts struct {
	Profiles       int `json:"profiles"`
	Sources        int `json:"sources"`
	Nodes          int `json:"nodes"`
	Groups         int `json:"groups"`
	Rules          int `json:"rules"`
	MissingNodes   int `json:"missingNodes"`
	MissingSources int `json:"missingSources"`
}

func Count(s catalog.Snapshot) Counts {
	c := Counts{Profiles: len(s.Profiles), Sources: len(s.Sources)}
	for _, src := range s.Sources {
		if src.Result == "missing" {
			c.MissingSources++
		}
	}
	for _, p := range s.Profiles {
		c.Nodes += len(p.Nodes)
		c.Groups += len(p.Groups)
		c.Rules += len(p.Routes.Rules)
		for _, n := range p.Nodes {
			if n.Missing {
				c.MissingNodes++
			}
		}
	}
	return c
}

type archive struct {
	Format    string     `json:"format"`
	Schema    int        `json:"schema"`
	Created   time.Time  `json:"created"`
	Mode      string     `json:"mode"`
	Counts    Counts     `json:"counts"`
	Structure *structure `json:"structure,omitempty"`
	Protected []byte     `json:"protected,omitempty"`
	Checksum  string     `json:"sha256,omitempty"`
}

// Only these fields are public in redacted exports. No free-form names, URLs,
// paths, endpoints, keys, startup registrations, runtime grants or history.
type structure struct {
	Ports                 engine.Ports
	DNS, LogLevel, Active string
	Observe               bool
	Sources               []source
	Profiles              []profile
}
type source struct {
	ID, Kind string
	Updated  time.Time
}
type node struct{ ID, SourceID, Protocol string }
type group struct {
	ID, Selected string
	Members      []string
}
type profile struct {
	ID, Kind, Preference, DNS string
	SourceIDs                 []string
	Nodes                     []node
	Groups                    []group
	RouteID, Final            string
	Rules                     []catalog.Rule
}

func redact(s catalog.Snapshot) *structure {
	v := &structure{Ports: s.Settings.Ports, DNS: s.Settings.DNS, LogLevel: s.Settings.LogLevel, Observe: s.Settings.Observe, Active: s.Active.ProfileID}
	for _, src := range s.Sources {
		v.Sources = append(v.Sources, source{src.ID, src.Kind, src.Updated.UTC()})
	}
	for _, p := range s.Profiles {
		r := profile{ID: p.ID, Kind: p.Kind, Preference: p.Preference, DNS: p.DNS, SourceIDs: p.SourceIDs,
			RouteID: p.Routes.ID, Final: p.Routes.Final, Rules: p.Routes.Rules}
		for _, n := range p.Nodes {
			r.Nodes = append(r.Nodes, node{n.ID, n.SourceID, n.Protocol})
		}
		for _, g := range p.Groups {
			r.Groups = append(r.Groups, group{g.ID, g.Selected, g.Members})
		}
		v.Profiles = append(v.Profiles, r)
	}
	return v
}

func (v *structure) snapshot() catalog.Snapshot {
	s := catalog.Empty()
	s.Revision, s.Active.ProfileID = 1, v.Active
	s.Settings.Ports, s.Settings.DNS, s.Settings.LogLevel, s.Settings.Observe = v.Ports, v.DNS, v.LogLevel, v.Observe
	for _, src := range v.Sources {
		s.Sources = append(s.Sources, catalog.Source{ID: src.ID, Kind: src.Kind, Alias: "来源", Mode: "subscription",
			Parser: 1, Revision: 1, Updated: src.Updated, Result: "missing"})
	}
	for _, r := range v.Profiles {
		p := catalog.Profile{ID: r.ID, Name: "配置", Kind: r.Kind, FormatLock: catalog.FormatLock(r.Kind),
			Preference: r.Preference, DNS: r.DNS, SourceIDs: r.SourceIDs, Revision: 1,
			Routes: catalog.RouteSet{ID: r.RouteID, Revision: 1, Rules: r.Rules, Final: r.Final}}
		for _, n := range r.Nodes {
			p.Nodes = append(p.Nodes, catalog.Node{ID: n.ID, SourceID: n.SourceID, Alias: "节点", Missing: true,
				Connection: catalog.Connection{Protocol: n.Protocol}})
		}
		for _, g := range r.Groups {
			p.Groups = append(p.Groups, catalog.Group{ID: g.ID, Name: "分组", Members: g.Members, Selected: g.Selected})
		}
		s.Profiles = append(s.Profiles, p)
	}
	return s
}

// Rebase never imports another installation's commit references.
func Rebase(s *catalog.Snapshot, revision uint64) {
	s.Revision, s.Active.LastGoodRevision, s.Pending, s.Settings.StartOnLogin = revision, 0, nil, false
	for i := range s.Sources {
		s.Sources[i].Revision = revision
	}
	for i := range s.Profiles {
		p := &s.Profiles[i]
		p.Revision, p.Routes.Revision, p.LastGoodKind = revision, revision, ""
	}
}

func (a archive) marshal() ([]byte, error) {
	a.Checksum = ""
	b, err := json.Marshal(a)
	if err != nil {
		return nil, ErrInvalid
	}
	digest := sha256.Sum256(b)
	a.Checksum = hex.EncodeToString(digest[:])
	b, err = json.Marshal(a)
	if err != nil || len(b) > MaxBytes {
		return nil, catalog.ErrLimit
	}
	return b, nil
}

func Encode(s catalog.Snapshot, mode string, now time.Time) ([]byte, error) {
	return encode(s, mode, now, "")
}

func EncodePortable(s catalog.Snapshot, now time.Time, passphrase string) ([]byte, error) {
	return encode(s, Portable, now, passphrase)
}

func (a archive) header() ([]byte, error) {
	a.Protected, a.Checksum = nil, ""
	return json.Marshal(a)
}

func encode(s catalog.Snapshot, mode string, now time.Time, passphrase string) ([]byte, error) {
	if s.Validate() != nil || now.IsZero() {
		return nil, ErrInvalid
	}
	a := archive{Format: format, Schema: schema, Created: now.UTC(), Mode: mode, Counts: Count(s)}
	switch mode {
	case Redacted:
		a.Structure = redact(s)
		a.Counts.MissingNodes, a.Counts.MissingSources = a.Counts.Nodes, a.Counts.Sources
	case Local, Portable:
		next := s.Clone()
		Rebase(&next, 1)
		var err error
		if mode == Local {
			a.Protected, err = catalog.SealBackup(next)
		} else {
			header, e := a.header()
			if e != nil {
				return nil, ErrInvalid
			}
			if !catalog.ValidPassphrase(passphrase) {
				return nil, ErrPassphrase
			}
			a.Protected, err = catalog.SealPortableBackup(next, passphrase, header)
		}
		if err != nil {
			return nil, err
		}
	default:
		return nil, ErrInvalid
	}
	return a.marshal()
}

func Decode(data []byte) (catalog.Snapshot, string, error) {
	return decode(data, "", false)
}

func DecodePortable(data []byte, passphrase string) (catalog.Snapshot, string, error) {
	return decode(data, passphrase, true)
}

func decode(data []byte, passphrase string, portable bool) (catalog.Snapshot, string, error) {
	var a archive
	// Bound allocations before decoding arrays of structs or member IDs.
	// Public strings are identifiers, enums and normalized domains/CIDRs.
	if len(data) == 0 || len(data) > MaxBytes || bytes.Count(data, []byte("{")) > 10000 ||
		bytes.Count(data, []byte(",")) > 120000 || json.Unmarshal(data, &a) != nil ||
		a.Format != format || a.Schema != schema || a.Created.IsZero() || a.Created.Location() != time.UTC {
		return catalog.Snapshot{}, "", ErrInvalid
	}
	// Compare the entire canonical representation, including the recomputed
	// digest. Unknown, duplicate, omitted or differently cased fields fail.
	canonical, err := a.marshal()
	if err != nil || !bytes.Equal(data, canonical) {
		return catalog.Snapshot{}, "", ErrInvalid
	}
	var s catalog.Snapshot
	switch {
	case a.Mode == Portable && len(a.Protected) > 0 && a.Structure == nil:
		if !portable {
			return catalog.Snapshot{}, "", ErrPassphrase
		}
		header, e := a.header()
		if e != nil {
			return catalog.Snapshot{}, "", ErrInvalid
		}
		s, err = catalog.OpenPortableBackup(a.Protected, passphrase, header)
		if errors.Is(err, catalog.ErrProtection) {
			return catalog.Snapshot{}, "", ErrPassphrase
		}
		if err != nil {
			return catalog.Snapshot{}, "", err
		}
	case portable:
		return catalog.Snapshot{}, "", ErrInvalid
	case a.Mode == Redacted && a.Structure != nil && len(a.Protected) == 0:
		s = a.Structure.snapshot()
	case a.Mode == Local && len(a.Protected) > 0 && a.Structure == nil:
		s, err = catalog.OpenBackup(a.Protected)
		if err != nil {
			return catalog.Snapshot{}, "", err
		}
	default:
		return catalog.Snapshot{}, "", ErrInvalid
	}
	if s.Validate() != nil || Count(s) != a.Counts || s.Settings.StartOnLogin || s.Active.LastGoodRevision != 0 || len(s.Pending) != 0 {
		return catalog.Snapshot{}, "", ErrInvalid
	}
	for _, p := range s.Profiles {
		if p.LastGoodKind != "" {
			return catalog.Snapshot{}, "", ErrInvalid
		}
	}
	return s, a.Mode, nil
}
