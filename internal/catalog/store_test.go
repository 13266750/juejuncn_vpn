package catalog

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/local"
)

const marker = "synth-CATALOG-only"

func sample() Snapshot {
	s := Empty()
	s.Revision = 1
	src := Source{ID: NewID(), Alias: marker, Kind: Links, Mode: "subscription", Locator: "https://feed.example/" + marker, Parser: 1, Revision: 1, Updated: time.Now().UTC(), Result: "ok"}
	s.Sources = []Source{src}
	n := Node{ID: NewID(), SourceID: src.ID, Alias: marker, Connection: Connection{Protocol: "trojan", Server: "relay.example", Port: 443, Transport: "tcp", TLS: true, Auth: marker}}
	g := Group{ID: NewID(), Name: marker, Members: []string{n.ID}, Selected: n.ID}
	p := Profile{ID: NewID(), Name: marker, Kind: Links, SourceIDs: []string{src.ID}, Revision: 1, FormatLock: Auto, Preference: Auto, DNS: "system", Nodes: []Node{n}, Groups: []Group{g}, Routes: RouteSet{ID: NewID(), Revision: 1, Final: g.ID, Rules: []Rule{{"suffix", "test.example", Direct}}}}
	s.Profiles = []Profile{p}
	s.Active.ProfileID = p.ID
	return s
}

func testProtection(t *testing.T) protection {
	t.Helper()
	block, err := aes.NewCipher([]byte(rand.Text()[:16]))
	if err != nil {
		t.Fatal("test cipher")
	}
	a, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		t.Fatal("test protection")
	}
	return func(data []byte, seal bool) ([]byte, error) {
		if seal {
			return a.Seal(nil, nil, data, nil), nil
		}
		return a.Open(nil, nil, data, nil)
	}
}
func directory(t *testing.T) string {
	t.Helper()
	temp, e := filepath.EvalSymlinks(t.TempDir())
	if e != nil {
		t.Fatal("physical test directory")
	}
	return filepath.Join(temp, "application")
}
func newStore(t *testing.T) *Store {
	t.Helper()
	s, e := open(directory(t), testProtection(t))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		if s.Close() != nil {
			t.Error("close")
		}
	})
	return s
}
func save(t *testing.T, s *Store, n Snapshot) {
	t.Helper()
	c, e := s.Save(n)
	if e != nil || c.Revision != n.Revision || c.CleanupWarning {
		t.Fatalf("commit %d: %v", n.Revision, e)
	}
}

func TestWireGuardProtectedRoundTrip(t *testing.T) {
	s := sample()
	raw, err := encode(backupRef, s)
	if err != nil || bytes.Contains(raw, []byte("WireGuard")) || bytes.Contains(raw, []byte("SharedKeys")) {
		t.Fatal("legacy canonical record changed")
	}
	key := func(value byte) string { return base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{value}, 32)) }
	n := &s.Profiles[0].Nodes[0]
	n.Connection = Connection{Protocol: "wireguard", Server: "peer.example", Port: 51820, Transport: "udp", Auth: key(1),
		WireGuard: WireGuardOptions{IP: "10.0.0.2", PeerKey: key(2), PreSharedKey: key(3), Reserved: [3]byte{7, 8, 9}, MTU: 1420}}
	store := newStore(t)
	save(t, store, s)
	read, e := store.Load()
	if e != nil || read.Profiles[0].Nodes[0].Connection != n.Connection {
		t.Fatal("lost WireGuard fields")
	}
	for _, v := range []any{read, read.View(), n.Connection} {
		b, e := json.Marshal(v)
		if e != nil || bytes.Contains(b, []byte(key(1))) || bytes.Contains(b, []byte(key(3))) {
			t.Fatal("secret in public data")
		}
	}
}

func TestGraphAndRedaction(t *testing.T) {
	s := sample()
	if e := s.Validate(); e != nil {
		t.Fatal(e)
	}
	v := s.View()
	b, e := json.Marshal(s)
	if e != nil || len(v.Profiles) != 1 || len(v.Sources) != 1 {
		t.Fatal("view")
	}
	for _, sensitive := range []string{marker, "feed.example", "relay.example", "test.example"} {
		if bytes.Contains(b, []byte(sensitive)) || strings.Contains(fmt.Sprintf("%#v %+v %v %v", s, s.Sources, s.Profiles, s.Profiles[0].Nodes), sensitive) {
			t.Fatal("sensitive field in presentation")
		}
	}
	v.Profiles[0].Groups[0].Members[0] = ""
	if s.Validate() != nil {
		t.Fatal("shared view")
	}
	for i, edit := range []func(*Snapshot){
		func(s *Snapshot) { s.Schema++ },
		func(s *Snapshot) { s.Active.ProfileID = NewID() },
		func(s *Snapshot) { s.Active.LastGoodRevision = 2 },
		func(s *Snapshot) { s.Profiles[0].Groups[0].Members[0] = s.Profiles[0].Groups[0].ID },
		func(s *Snapshot) { s.Profiles[0].Groups[0].Selected = NewID() },
		func(s *Snapshot) { s.Profiles[0].Routes.Final = NewID() },
		func(s *Snapshot) { s.Profiles[0].Routes.Rules[0].Target = NewID() },
		func(s *Snapshot) { s.Profiles[0].Routes.Rules[0].Match = "script" },
		func(s *Snapshot) { s.Profiles[0].Nodes[0].ID = s.Sources[0].ID },
		func(s *Snapshot) { s.Profiles[0].Nodes[0].Alias = strings.Repeat("x", 129) },
		func(s *Snapshot) { s.Profiles[0].FormatLock = SingBox },
		func(s *Snapshot) { s.Profiles[0].DNS = "remote" },
		func(s *Snapshot) { s.Profiles[0].Nodes[0].Auth = "" },
		func(s *Snapshot) { s.Profiles[0].Nodes[0].Server = "127.0.0.1" },
		func(s *Snapshot) { s.Profiles[0].Nodes[0].SourceID = NewID() },
		func(s *Snapshot) { s.Sources[0].Locator = "http://feed.example/" },
		func(s *Snapshot) { s.Settings.Ports.SOCKS = 2080 },
		func(s *Snapshot) { s.Settings.LogLevel = "debug" },
	} {
		x := s.Clone()
		edit(&x)
		if e := x.Validate(); e == nil || strings.Contains(e.Error(), marker) {
			t.Errorf("validation case %d", i)
		}
		if s.Validate() != nil {
			t.Fatal("clone mutated parent")
		}
	}
}

func TestProtectedPersistence(t *testing.T) {
	path := directory(t)
	s, e := Open(path)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	n := sample()
	n.Sources[0].Locator = "https://offline.invalid/sample"
	if runtime.GOOS != "windows" {
		if _, e = s.Save(n); !errors.Is(e, ErrProtection) {
			t.Fatal("plaintext fallback")
		}
		return
	}
	save(t, s, n)
	if s.Close() != nil {
		t.Fatal("close")
	}
	s, e = Open(path)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	x, e := s.Load()
	if e != nil || x.Profiles[0].Nodes[0].Auth != marker || x.Sources[0].Locator != n.Sources[0].Locator {
		t.Fatal("reopen")
	}
	h, e := s.head()
	if e != nil {
		t.Fatal(e)
	}
	for _, name := range []string{current, h.Keep[0].file()} {
		b, e := s.root.ReadFile(name)
		if e != nil || bytes.Contains(b, []byte(marker)) || local.CheckPrivate(filepath.Join(s.root.Name(), name), false) != nil {
			t.Fatal("unprotected data")
		}
	}
}

func TestLocalLinkStorage(t *testing.T) {
	s := newStore(t)
	n := sample()
	const address = "https://offline.invalid/sample?a=1&b=2"
	const link = "trojan://fixture@offline.invalid:443?security=tls#demo"
	n.Sources[0].Locator = address
	n.Profiles[0].Nodes[0].ShareLink = link
	n.Profiles[0].Nodes[0].Auth = "fixture"
	save(t, s, n)
	head, err := s.head()
	if err != nil {
		t.Fatal("head")
	}
	name := head.Keep[0].file()
	data, err := s.root.ReadFile(name)
	if err != nil || !bytes.Contains(data, []byte(address)) || !bytes.Contains(data, []byte(link)) ||
		bytes.Contains(data, []byte(marker)) || local.CheckPrivate(filepath.Join(s.root.Name(), name), false) != nil {
		t.Fatal("only links should be visible in local storage")
	}
	loaded, err := s.Load()
	if err != nil || loaded.Sources[0].Locator != address || loaded.Profiles[0].Nodes[0].ShareLink != link {
		t.Fatal("links did not round trip")
	}
	view, err := json.Marshal(loaded)
	if err != nil || bytes.Contains(view, []byte("offline.invalid")) {
		t.Fatal("link in public view")
	}
	data[bytes.Index(data, []byte(address))+len(address)-1] = '3'
	if s.root.WriteFile(name, data, 0600) != nil {
		t.Fatal("fixture")
	}
	if _, err = s.Load(); !errors.Is(err, ErrIntegrity) {
		t.Fatal("modified address accepted")
	}
}

func TestLegacyProtectedRevision(t *testing.T) {
	s := newStore(t)
	n := sample()
	ref := reference{n.Revision, NewID()}
	data, err := encode(ref, n)
	if err != nil {
		t.Fatal("legacy record")
	}
	if _, err := s.stage(ref.file(), data); err != nil {
		t.Fatal("legacy stage")
	}
	got, err := s.loadRef(ref)
	if err != nil || got.Sources[0].Locator != n.Sources[0].Locator || got.Profiles[0].Nodes[0].ShareLink != "" {
		t.Fatal("legacy revision unavailable")
	}
}

func TestRetainAndWriteConflict(t *testing.T) {
	path := directory(t)
	protect := testProtection(t)
	s, e := open(path, protect)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	if second, e := open(path, protect); !errors.Is(e, local.ErrLocked) {
		if second != nil {
			second.Close()
		}
		t.Fatal("writer lock")
	}
	n := sample()
	save(t, s, n)
	if _, e = s.Save(n); !errors.Is(e, ErrConflict) {
		t.Fatal("stale commit")
	}
	for i := uint64(2); i <= 6; i++ {
		n.Revision = i
		n.Pending = []uint64{1}
		n.Active.LastGoodRevision = 2
		save(t, s, n)
	}
	for _, rev := range []uint64{1, 2, 5, 6} {
		x, e := s.Revision(rev)
		if e != nil || x.Revision != rev {
			t.Fatal("missing pinned revision")
		}
	}
	n.Revision = 7
	n.Pending = []uint64{3}
	if _, e = s.Save(n); !errors.Is(e, ErrConflict) {
		t.Fatal("unknown pin")
	}
	n.Pending = nil
	n.Active.LastGoodRevision = 0
	save(t, s, n)
	for _, rev := range []uint64{1, 2, 3, 4, 5} {
		if _, e = s.Revision(rev); !errors.Is(e, ErrConflict) {
			t.Fatal("unexpected revision")
		}
	}
	entries, e := os.ReadDir(s.root.Name())
	if e != nil || len(entries) != 4 {
		t.Fatal("cleanup")
	}
}

func TestCommitFailureAndCorruption(t *testing.T) {
	s := newStore(t)
	n := sample()
	save(t, s, n)
	orig := s.protect
	n.Revision++
	s.protect = func(b []byte, seal bool) ([]byte, error) {
		if seal && bytes.Contains(b, []byte("Keep")) {
			return nil, ErrStorage
		}
		return orig(b, seal)
	}
	if _, err := s.Save(n); !errors.Is(err, ErrStorage) {
		t.Fatal("pointer failure")
	}
	x, e := s.Load()
	if e != nil || x.Revision != 1 {
		t.Fatal("old commit lost")
	}
	s.protect = orig
	save(t, s, n)
	h, e := s.head()
	if e != nil {
		t.Fatal(e)
	}
	if s.root.WriteFile(h.Keep[0].file(), []byte("broken"), 0600) != nil {
		t.Fatal("fixture")
	}
	if _, e = s.Load(); !errors.Is(e, ErrIntegrity) {
		t.Fatal("corrupt snapshot accepted")
	}
	if _, e = s.Revision(1); e != nil {
		t.Fatal("previous unavailable")
	}
	if s.root.WriteFile(current, []byte("broken"), 0600) != nil {
		t.Fatal("fixture")
	}
	if _, e = s.Load(); !errors.Is(e, ErrIntegrity) {
		t.Fatal("corrupt pointer accepted")
	}
	if s.root.Remove(current) != nil {
		t.Fatal("fixture")
	}
	if _, e = s.Load(); !errors.Is(e, ErrIntegrity) {
		t.Fatal("orphan mistaken for empty catalog")
	}
}

func TestUnconfirmedCommitFreezesWrites(t *testing.T) {
	s := newStore(t)
	n := sample()
	save(t, s, n)
	orig := s.protect
	count := 0
	s.protect = func(b []byte, seal bool) ([]byte, error) {
		x, e := orig(b, seal)
		if !seal && bytes.Contains(x, []byte("Keep")) {
			count++
			if count == 4 {
				return nil, ErrStorage
			}
		}
		return x, e
	}
	n.Revision++
	if _, e := s.Save(n); !errors.Is(e, ErrUncertain) {
		t.Fatal("unconfirmed publication")
	}
	s.protect = orig
	if x, e := s.Load(); e != nil || x.Revision != 2 {
		t.Fatal("published data rolled back")
	}
	n.Revision++
	if _, e := s.Save(n); !errors.Is(e, ErrUncertain) {
		t.Fatal("barrier")
	}
}

func TestConcurrentReaders(t *testing.T) {
	s := newStore(t)
	n := sample()
	save(t, s, n)
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			var last uint64
			for range 10 {
				x, e := s.Load()
				if e != nil || x.Revision < last || x.Validate() != nil {
					t.Error("inconsistent read")
					return
				}
				last = x.Revision
				x.Profiles[0].Nodes[0].Auth = ""
				x.Profiles[0].Groups[0].Members[0] = ""
			}
		})
	}
	for range 6 {
		n.Revision++
		save(t, s, n)
	}
	wg.Wait()
	if x, e := s.Load(); e != nil || x.Revision != 7 || x.Validate() != nil {
		t.Fatal("last revision")
	}
}

func TestUnsafePaths(t *testing.T) {
	for _, path := range []string{".", "../catalog", filepath.Join(directory(t), "throne"), directory(t) + string(os.PathSeparator) + ".."} {
		if s, e := Open(path); e == nil {
			s.Close()
			t.Fatal("unsafe path accepted")
		}
	}
	s := newStore(t)
	save(t, s, sample())
	if os.Link(filepath.Join(s.root.Name(), current), filepath.Join(s.root.Name(), "foreign")) != nil {
		t.Skip("hard links unavailable")
	}
	if _, e := s.Load(); e == nil {
		t.Fatal("linked pointer")
	}
}
