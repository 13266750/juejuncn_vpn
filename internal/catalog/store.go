package catalog

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/13266750/juejuncn_vpn/internal/local"
)

var (
	ErrProtection = errors.New("secure_storage_unavailable")
	ErrStorage    = errors.New("storage_unavailable")
	ErrIntegrity  = errors.New("integrity_failed")
	ErrConflict   = errors.New("revision_conflict")
	ErrUncertain  = errors.New("commit_unconfirmed")
	ErrLimit      = errors.New("catalog_limit")
	ErrReverted   = errors.New("restore_reverted")
)

const (
	maxPlain  = 23 << 20 // leaves space for encryption and Base64 in a 32 MiB backup
	maxSealed = 24 << 20
	current   = "current"
	lockName  = "writer.lock"
)

// A commit names exactly the retained files. Never infer ownership by
// globbing the directory or let an untrusted string become a pathname.
type reference struct {
	Revision uint64
	ID       string
}

func (r reference) file() string { return "rev-" + r.ID }

type pointer struct {
	Schema int
	Keep   []reference // current, previous, then explicitly referenced history
}
type graph Snapshot // exclude the public JSON marshaler
type record struct {
	ID         string
	Data       graph
	Secrets    map[string]string
	ShareLinks map[string]string `json:",omitempty"`
	SharedKeys map[string]string `json:",omitempty"`
}

func encode(r reference, s Snapshot) ([]byte, error) {
	return encodeRecord(r, s, nil)
}

// Full backups and old revisions use the self-contained record. New local
// revisions keep only the display links outside the protected graph.
func encodeRecord(r reference, s Snapshot, links map[string]string) ([]byte, error) {
	rec := record{ID: r.ID, Data: graph(s), Secrets: map[string]string{}, ShareLinks: map[string]string{}}
	for _, src := range s.Sources {
		if links != nil {
			links[src.ID] = src.Locator
		} else {
			rec.Secrets[src.ID] = src.Locator
		}
	}
	for _, p := range s.Profiles {
		for _, n := range p.Nodes {
			rec.Secrets[n.ID] = n.Auth
			if n.WireGuard.PreSharedKey != "" {
				if rec.SharedKeys == nil {
					rec.SharedKeys = make(map[string]string)
				}
				rec.SharedKeys[n.ID] = n.WireGuard.PreSharedKey
			}
			if n.ShareLink != "" {
				if links != nil {
					links[n.ID] = n.ShareLink
				} else {
					rec.ShareLinks[n.ID] = n.ShareLink
				}
			}
		}
	}
	b, err := json.Marshal(rec)
	if err != nil || len(b) > maxPlain {
		return nil, ErrLimit
	}
	return b, nil
}

func decode(r reference, b []byte) (Snapshot, error) {
	return decodeRecord(r, b, nil)
}

func decodeRecord(r reference, b []byte, links map[string]string) (Snapshot, error) {
	var rec record
	if json.Unmarshal(b, &rec) != nil || rec.ID != r.ID || rec.Data.Revision != r.Revision {
		return Snapshot{}, ErrIntegrity
	}
	s := Snapshot(rec.Data)
	for i := range s.Sources {
		src := &s.Sources[i]
		src.Locator = rec.Secrets[src.ID]
		if links != nil {
			src.Locator = links[src.ID]
		}
	}
	for _, p := range s.Profiles {
		for i := range p.Nodes {
			n := &p.Nodes[i]
			n.Auth = rec.Secrets[n.ID]
			n.WireGuard.PreSharedKey = rec.SharedKeys[n.ID]
			n.ShareLink = rec.ShareLinks[n.ID]
			if links != nil {
				n.ShareLink = links[n.ID]
			}
		}
	}
	if s.Validate() != nil {
		return Snapshot{}, ErrIntegrity
	}
	var check map[string]string
	if links != nil {
		check = make(map[string]string)
	}
	canonical, err := encodeRecord(r, s, check)
	if err != nil || !bytes.Equal(canonical, b) || !maps.Equal(links, check) {
		return Snapshot{}, ErrIntegrity
	}
	return s, nil
}

type protection func([]byte, bool) ([]byte, error)
type Store struct {
	mu      sync.RWMutex
	root    *os.Root
	lock    *os.File
	protect protection
	blocked bool
}

// Open takes the application data parent of managed/v1, never the legacy
// data directory. One handle owns the kernel writer lock for its lifetime.
func Open(app string) (*Store, error) { return open(app, userProtect) }
func open(app string, protect protection) (*Store, error) {
	if !filepath.IsAbs(app) || filepath.Clean(app) != app || filepath.Dir(app) == app {
		return nil, local.ErrUnsafe
	}
	for p := app; filepath.Dir(p) != p; p = filepath.Dir(p) {
		part := filepath.Base(p)
		if !filepath.IsLocal(part) || strings.EqualFold(strings.TrimRight(part, ". "), "throne") {
			return nil, local.ErrUnsafe
		}
	}
	if !local.SafeArchivePath(app) {
		return nil, local.ErrUnsafe
	}
	dir := app
	for _, part := range []string{"", "managed", "v1", "catalog"} {
		dir = filepath.Join(dir, part)
		if err := local.EnsurePrivateDir(dir); err != nil {
			return nil, err
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, ErrStorage
	}
	s := &Store{root: root, protect: protect}
	f, err := s.openFile(lockName, os.O_CREATE|os.O_RDWR)
	if err != nil {
		root.Close()
		return nil, err
	}
	s.lock = f
	if err = local.LockExclusive(f); err != nil {
		s.Close()
		return nil, err
	}
	if _, err = s.Load(); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.root == nil {
		return nil
	}
	a, b := s.lock.Close(), s.root.Close()
	s.root = nil
	if a != nil || b != nil {
		return ErrStorage
	}
	return nil
}

func (s *Store) openFile(name string, flags int) (*os.File, error) {
	path := filepath.Join(s.root.Name(), name)
	if err := local.CheckPrivate(path, false); err != nil && !(flags&os.O_CREATE != 0 && errors.Is(err, os.ErrNotExist)) {
		return nil, err
	}
	f, err := s.root.OpenFile(name, flags, 0600)
	if err != nil {
		return nil, ErrStorage
	}
	fi, e := f.Stat()
	now, e2 := os.Lstat(path)
	if e != nil || e2 != nil || !os.SameFile(fi, now) || local.CheckPrivate(path, false) != nil {
		f.Close()
		return nil, local.ErrUnsafe
	}
	return f, nil
}

func (s *Store) readFile(name string, limit int) ([]byte, error) {
	f, err := s.openFile(name, os.O_RDONLY)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil || len(b) == 0 || len(b) > limit {
		return nil, ErrIntegrity
	}
	return b, nil
}

func (s *Store) read(name string, limit int) ([]byte, error) {
	b, err := s.readFile(name, limit)
	if err != nil {
		return nil, err
	}
	plain, err := s.protect(b, false)
	if err != nil || len(plain) > maxPlain {
		return nil, ErrIntegrity
	}
	return plain, nil
}

func (s *Store) head() (pointer, error) {
	if s.root == nil {
		return pointer{}, ErrStorage
	}
	b, err := s.read(current, 64<<10)
	if errors.Is(err, os.ErrNotExist) {
		// A missing pointer with other files is not an empty catalog.
		f, e := s.root.Open(".")
		if e != nil {
			return pointer{}, ErrStorage
		}
		defer f.Close()
		names, e := f.Readdirnames(2)
		if e != nil || len(names) != 1 || names[0] != lockName {
			return pointer{}, ErrIntegrity
		}
		return pointer{Schema: Schema}, nil
	}
	if err != nil {
		return pointer{}, err
	}
	var h pointer
	if json.Unmarshal(b, &h) != nil || h.Schema != Schema || len(h.Keep) < 1 || len(h.Keep) > 19 {
		return pointer{}, ErrIntegrity
	}
	canonical, _ := json.Marshal(h)
	if !bytes.Equal(canonical, b) {
		return pointer{}, ErrIntegrity
	}
	last := uint64(MaxRevision + 1)
	for i, r := range h.Keep {
		if !idPattern.MatchString(r.ID) || r.Revision == 0 || r.Revision >= last || i == 1 && r.Revision+1 != last {
			return pointer{}, ErrIntegrity
		}
		last = r.Revision
	}
	if h.Keep[0].Revision > 1 && len(h.Keep) < 2 {
		return pointer{}, ErrIntegrity
	}
	return h, nil
}

const linkHeader = "JV-LINKS-1\n"

// One atomic revision file. Bind the visible JSON line to the protected
// graph so editing or swapping links cannot redirect a later update.
func (s *Store) sealRevision(r reference, next Snapshot) ([]byte, error) {
	links := make(map[string]string)
	data, err := encodeRecord(r, next, links)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	buf.WriteString(linkHeader)
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if enc.Encode(links) != nil || buf.Len()+len(data) > maxPlain {
		return nil, ErrLimit
	}
	sum := sha256.Sum256(buf.Bytes())
	sealed, err := s.protect(append(sum[:], data...), true)
	if err != nil {
		return nil, err
	}
	return append(buf.Bytes(), sealed...), nil
}

func (s *Store) loadRef(r reference) (Snapshot, error) {
	b, err := s.readFile(r.file(), maxSealed)
	if err != nil {
		return Snapshot{}, ErrIntegrity
	}
	if !bytes.HasPrefix(b, []byte(linkHeader)) {
		plain, err := s.protect(b, false)
		if err != nil || len(plain) > maxPlain {
			return Snapshot{}, ErrIntegrity
		}
		return decode(r, plain)
	}
	line, sealed, ok := bytes.Cut(b[len(linkHeader):], []byte{'\n'})
	if !ok || len(sealed) == 0 {
		return Snapshot{}, ErrIntegrity
	}
	plain, err := s.protect(sealed, false)
	sum := sha256.Sum256(b[:len(b)-len(sealed)])
	var links map[string]string
	if err != nil || len(plain)+len(line) > maxSealed || !bytes.HasPrefix(plain, sum[:]) ||
		json.Unmarshal(line, &links) != nil || links == nil {
		return Snapshot{}, ErrIntegrity
	}
	return decodeRecord(r, plain[len(sum):], links)
}

// Load rereads the commit point and returns a freshly decoded, detached graph.
func (s *Store) Load() (Snapshot, error) { return s.Revision(0) }
func (s *Store) Revision(rev uint64) (Snapshot, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	h, err := s.head()
	if err != nil {
		return Snapshot{}, err
	}
	if len(h.Keep) == 0 && rev == 0 {
		return Empty(), nil
	}
	for _, r := range h.Keep {
		if rev == 0 || rev == r.Revision {
			return s.loadRef(r)
		}
	}
	return Snapshot{}, ErrConflict
}

func (s *Store) stage(name string, plain []byte) (os.FileInfo, error) {
	sealed, err := s.protect(plain, true)
	if err != nil {
		return nil, err
	}
	info, err := s.stageFile(name, sealed)
	if err != nil {
		return info, err
	}
	b, err := s.read(name, maxSealed)
	if err != nil || !bytes.Equal(b, plain) {
		return info, ErrIntegrity
	}
	return info, nil
}

func (s *Store) stageFile(name string, sealed []byte) (os.FileInfo, error) {
	if len(sealed) == 0 || len(sealed) > maxSealed {
		return nil, ErrLimit
	}
	f, err := s.openFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if err != nil {
		return nil, err
	}
	info, statErr := f.Stat()
	_, writeErr := f.Write(sealed)
	syncErr, closeErr := f.Sync(), f.Close()
	if statErr != nil || writeErr != nil || syncErr != nil || closeErr != nil {
		return info, ErrStorage
	}
	return info, nil
}

func (s *Store) removeOwned(name string, owned os.FileInfo) bool {
	info, err := s.root.Lstat(name)
	return owned != nil && err == nil && os.SameFile(owned, info) && local.CheckPrivate(filepath.Join(s.root.Name(), name), false) == nil && s.root.Remove(name) == nil
}

type Commit struct {
	Revision       uint64
	CleanupWarning bool
}

// Save compares the candidate revision with the persisted one. A successful
// pointer replacement is never rolled back on cleanup or readback failure.
func (s *Store) Save(next Snapshot) (Commit, error) {
	return s.save(next, nil)
}

// Restore keeps the old revision files under the writer lock through
// readback. The host grants a final, non-cancelable commit at the rename.
func (s *Store) Restore(next Snapshot, beforeCommit func() error) (Commit, error) {
	if beforeCommit == nil {
		return Commit{}, ErrConflict
	}
	return s.save(next, beforeCommit)
}

func (s *Store) save(next Snapshot, beforeCommit func() error) (Commit, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.blocked {
		return Commit{}, ErrUncertain
	}
	if issue := next.Validate(); issue != nil {
		return Commit{}, issue
	}
	old, err := s.head()
	if err != nil {
		return Commit{}, err
	}
	var base uint64
	if len(old.Keep) > 0 {
		base = old.Keep[0].Revision
	}
	if next.Revision != base+1 {
		return Commit{}, ErrConflict
	}
	r := reference{next.Revision, NewID()}
	h := pointer{Schema: Schema, Keep: []reference{r}}
	pins := slices.Clone(next.Pending)
	pins = append(pins, next.Active.LastGoodRevision)
	var drop []reference
	for i, prev := range old.Keep {
		if i == 0 || slices.Contains(pins, prev.Revision) {
			if _, err = s.loadRef(prev); err != nil {
				return Commit{}, err
			}
			h.Keep = append(h.Keep, prev)
		} else {
			drop = append(drop, prev)
		}
	}
	for _, rev := range pins {
		if rev != 0 && !slices.ContainsFunc(h.Keep, func(x reference) bool { return x.Revision == rev }) {
			return Commit{}, ErrConflict
		}
	}
	data, err := s.sealRevision(r, next)
	if err != nil {
		return Commit{}, err
	}
	info, err := s.stageFile(r.file(), data)
	committed := false
	defer func() {
		if !committed {
			s.removeOwned(r.file(), info)
		}
	}()
	if err != nil {
		return Commit{}, err
	}
	if _, err = s.loadRef(r); err != nil {
		return Commit{}, err
	}
	tmp := "pending-" + NewID()
	b, _ := json.Marshal(h)
	pending, err := s.stage(tmp, b)
	defer func() {
		if !committed {
			s.removeOwned(tmp, pending)
		}
	}()
	if err != nil {
		return Commit{}, err
	}
	if err = syncDirectory(s); err != nil {
		return Commit{}, err
	}
	before, err := s.headBeforeRename(old)
	if err != nil || !slices.Equal(before.Keep, old.Keep) {
		return Commit{}, ErrConflict
	}
	if beforeCommit != nil {
		if err = beforeCommit(); err != nil {
			return Commit{}, err
		}
	}
	if err = s.root.Rename(tmp, current); err != nil {
		return Commit{}, ErrStorage
	}
	committed = true
	after, e := s.head()
	ok := e == nil && slices.Equal(after.Keep, h.Keep) && syncDirectory(s) == nil
	if ok {
		_, e = s.loadRef(r)
		ok = e == nil
	}
	if !ok {
		if beforeCommit != nil && s.revertRestore(old, pending) && s.removeOwned(r.file(), info) && syncDirectory(s) == nil {
			return Commit{}, ErrReverted
		}
		s.blocked = true
		return Commit{}, ErrUncertain
	}
	result := Commit{Revision: r.Revision}
	for _, prev := range drop {
		fi, e := s.root.Lstat(prev.file())
		if _, verify := s.loadRef(prev); e != nil || verify != nil || !s.removeOwned(prev.file(), fi) {
			result.CleanupWarning = true
		}
	}
	return result, nil
}

// Only undo our own pointer replacement. Never overwrite an unknown head,
// even if its contents happen to decode as the same revision.
func (s *Store) revertRestore(old pointer, published os.FileInfo) bool {
	ours := func() bool {
		info, err := s.root.Lstat(current)
		return err == nil && os.SameFile(info, published) && local.CheckPrivate(filepath.Join(s.root.Name(), current), false) == nil
	}
	if len(old.Keep) == 0 {
		return s.removeOwned(current, published)
	}
	if _, err := s.loadRef(old.Keep[0]); err != nil {
		return false
	}
	b, _ := json.Marshal(old)
	tmp := "revert-" + NewID()
	info, err := s.stage(tmp, b)
	if err != nil || !ours() || s.root.Rename(tmp, current) != nil {
		s.removeOwned(tmp, info)
		return false
	}
	h, err := s.head()
	return err == nil && slices.Equal(h.Keep, old.Keep) && syncDirectory(s) == nil
}

func (s *Store) headBeforeRename(old pointer) (pointer, error) {
	if len(old.Keep) > 0 {
		return s.head()
	}
	if _, err := s.root.Lstat(current); !errors.Is(err, os.ErrNotExist) {
		return pointer{}, ErrConflict
	}
	return old, nil
}
