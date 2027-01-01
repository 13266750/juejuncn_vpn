package backup

import (
	"bytes"
	"encoding/json"
	"errors"
	"runtime"
	"testing"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/catalog"
)

const marker = "synthetic-archive-marker"

func fixture() catalog.Snapshot {
	s := catalog.Empty()
	s.Revision = 7
	s.Settings.LogLevel, s.Settings.Observe, s.Settings.StartOnLogin = "warning", true, true
	s.Pending = []uint64{3}
	src := catalog.Source{ID: catalog.NewID(), Alias: marker, Kind: catalog.Links, Mode: "subscription",
		Locator: "https://feed.example/" + marker, Revision: 2, Parser: 1, Updated: time.Unix(1, 0).UTC(), Result: "ok"}
	n := catalog.Node{ID: catalog.NewID(), Alias: marker, SourceID: src.ID, Connection: catalog.Connection{
		Protocol: "trojan", Transport: "ws", TLS: true, Auth: marker, Server: "host.example", Port: 443, Path: "/" + marker}}
	other := n
	other.ID, other.Auth = catalog.NewID(), marker+"-other"
	g := catalog.Group{ID: catalog.NewID(), Name: marker, Members: []string{other.ID, n.ID}, Selected: n.ID}
	p := catalog.Profile{ID: catalog.NewID(), Name: marker, SourceIDs: []string{src.ID}, Revision: 4,
		Kind: catalog.Links, FormatLock: catalog.Auto, Preference: catalog.SingBox, DNS: "system", LastGoodKind: catalog.Xray,
		Nodes: []catalog.Node{n, other}, Groups: []catalog.Group{g}, Routes: catalog.RouteSet{ID: catalog.NewID(), Revision: 4,
			Rules: []catalog.Rule{{Match: "domain", Value: "rule.example", Target: other.ID}}, Final: g.ID}}
	s.Profiles, s.Sources = []catalog.Profile{p}, []catalog.Source{src}
	s.Active = catalog.ActiveSelection{ProfileID: p.ID, LastGoodRevision: 3}
	return s
}

func TestRoundTrip(t *testing.T) {
	for _, mode := range []string{Redacted, Local} {
		t.Run(mode, func(t *testing.T) {
			s := fixture()
			data, err := Encode(s, mode, time.Now())
			if mode == Local && runtime.GOOS != "windows" {
				if !errors.Is(err, catalog.ErrProtection) || len(data) != 0 {
					t.Fatal("plaintext fallback")
				}
				return
			}
			if err != nil {
				t.Fatal("encode")
			}
			for _, secret := range []string{marker, "host.example", "feed.example", "https://", `"StartOnLogin"`, `"LastGoodKind"`, `"Auth"`, `"Locator"`} {
				if bytes.Contains(data, []byte(secret)) {
					t.Fatal("private field in archive")
				}
			}
			restored, got, err := Decode(data)
			if err != nil || got != mode || restored.Validate() != nil || restored.Active.ProfileID != s.Active.ProfileID ||
				restored.Settings.LogLevel != "warning" || !restored.Settings.Observe || restored.Settings.StartOnLogin ||
				restored.Revision != 1 || restored.Active.LastGoodRevision != 0 || len(restored.Pending) != 0 {
				t.Fatal("round trip")
			}
			p, orig := restored.Profiles[0], s.Profiles[0]
			if !restored.Sources[0].Updated.Equal(s.Sources[0].Updated) {
				t.Fatal("source update time was replaced")
			}
			if p.Groups[0].Selected != orig.Groups[0].Selected || p.Routes.Final != orig.Routes.Final ||
				p.Routes.Rules[0] != orig.Routes.Rules[0] || p.LastGoodKind != "" || p.Preference != orig.Preference {
				t.Fatal("graph")
			}
			if mode == Redacted {
				if Count(restored).MissingNodes != 2 || restored.Sources[0].Locator != "" || p.Nodes[0].Auth != "" || p.Nodes[1].Server != "" {
					t.Fatal("missing markers")
				}
				p.Nodes[1].Auth = marker
				if restored.Validate() == nil {
					t.Fatal("mixed placeholder")
				}
			} else if p.Nodes[1].Connection != orig.Nodes[1].Connection || restored.Sources[0].Locator != s.Sources[0].Locator {
				t.Fatal("protected fields")
			}
			if s.Revision != 7 || !s.Settings.StartOnLogin || s.Sources[0].Revision != 2 {
				t.Fatal("source mutated")
			}
		})
	}
}

func TestRejectMalformedArchive(t *testing.T) {
	data, err := Encode(fixture(), Redacted, time.Now())
	if err != nil {
		t.Fatal("encode")
	}
	reject := func(b []byte) {
		t.Helper()
		if _, _, err := Decode(b); err == nil {
			t.Fatal("invalid archive accepted")
		}
	}
	reject(nil)
	reject(data[:len(data)-1])
	reject(append(bytes.Clone(data), data...))
	reject(bytes.Replace(data, []byte("warning"), []byte("error"), 1))
	reject(bytes.Replace(data, []byte(`"schema":`), []byte(`"schema":1,"schema":`), 1))
	reject(bytes.Replace(data, []byte(`"schema":`), []byte(`"command":"synthetic","schema":`), 1))
	reject(make([]byte, MaxBytes+1))
	for _, edit := range []func(*archive){
		func(a *archive) { a.Schema++ }, func(a *archive) { a.Mode = "other" }, func(a *archive) { a.Counts.Nodes++ },
		func(a *archive) { a.Structure.Profiles[0].Nodes[1].ID = a.Structure.Profiles[0].Nodes[0].ID },
		func(a *archive) { a.Structure.Profiles[0].Groups[0].Selected = catalog.NewID() },
		func(a *archive) { a.Structure.Profiles[0].Rules[0].Value = "../file" },
		func(a *archive) { a.Structure.Profiles[0].Nodes[0].Protocol = "unknown" },
		func(a *archive) { a.Structure.Sources[0].ID = catalog.NewID() },
		func(a *archive) { a.Structure.Ports.HTTP = 0 }, func(a *archive) { a.Protected = []byte{1} },
	} {
		var a archive
		if json.Unmarshal(data, &a) != nil {
			t.Fatal("fixture")
		}
		edit(&a)
		b, err := a.marshal()
		if err != nil {
			t.Fatal("recompute")
		}
		reject(b)
	}
}
