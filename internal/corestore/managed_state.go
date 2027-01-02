package corestore

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/local"
)

const maxManifest = 8 << 20
const maxRevision = 1<<53 - 1

type managedRecord struct {
	Version     string        `json:"version"`
	Tag         string        `json:"tag"`
	AssetID     int64         `json:"assetId"`
	AssetName   string        `json:"assetName"`
	Size        int64         `json:"size"`
	Digest      string        `json:"digest"`
	ArchiveID   string        `json:"archiveId"`
	DownloadID  string        `json:"downloadId"`
	Program     string        `json:"program"`
	Files       []fingerprint `json:"files"`
	InstalledAt time.Time     `json:"installedAt"`
	Verified    bool          `json:"verified"`
}

type manifest struct {
	Schema   int             `json:"schema"`
	Kind     Kind            `json:"kind"`
	Revision uint64          `json:"revision"`
	Selected string          `json:"selected"`
	Records  []managedRecord `json:"installed"`
}

func (m manifest) find(v string) (managedRecord, bool) {
	for _, rec := range m.Records {
		if rec.Version == v {
			return rec, true
		}
	}
	return managedRecord{}, false
}

func (m manifest) valid(k Kind) bool {
	p, ok := provider(k)
	if !ok || m.Kind != k || m.Schema != 1 || m.Revision == 0 || m.Revision > maxRevision || len(m.Records) == 0 {
		return false
	}
	seen := map[string]bool{}
	for _, rec := range m.Records {
		if !ValidVersion(rec.Version) || rec.Tag != "v"+rec.Version || seen[rec.Version] ||
			rec.AssetID <= 0 || rec.AssetName != p.asset(rec.Version) || rec.Size <= 0 || rec.Size > maxAssetSize ||
			!validDigest(rec.Digest) || rec.DownloadID == "" || rec.ArchiveID == "" || !rec.Verified ||
			!p.entry(rec.Version, rec.Program) || rec.InstalledAt.IsZero() ||
			len(rec.Files) < 2 || rec.Files[0].Name != "." || rec.Files[0].ID == "" || rec.Files[0].Digest != "" {
			return false
		}
		seen[rec.Version] = true
		programDir, _ := path.Split(rec.Program)
		found := false
		names := map[string]archiveName{}
		for _, f := range rec.Files[1:] {
			dir := f.Digest == ""
			if !safeName(f.Name) || !register(names, f.Name, dir) || f.ID == "" ||
				!dir && (!validDigest(f.Digest) || f.Size < 0 || f.Size > maxEntry) {
				return false
			}
			if !dir && f.Name == rec.Program {
				found = true
			} else if !dir && !p.allowsCompanion(programDir, f.Name) {
				return false
			}
		}
		if !found {
			return false
		}
	}
	return m.Selected == "" || seen[m.Selected]
}

func readPrivate(root *os.Root, rel string, out any) Issue {
	name := filepath.Join(root.Name(), rel)
	if err := local.CheckPrivate(name, false); err != nil {
		return storage(err)
	}
	f, err := root.Open(rel)
	if err != nil {
		return storage(err)
	}
	defer f.Close()
	if !samePath(f, name) {
		return issue(UnsafePath)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxManifest+1))
	if err != nil {
		return storage(err)
	}
	if len(data) > maxManifest || !decodeDocument(data, out, true) {
		return issue(InvalidState)
	}
	return Issue{}
}

func writePrivate(root *os.Root, rel string, value any) Issue {
	data, err := json.Marshal(value)
	if err != nil || len(data) > maxManifest {
		return issue(InvalidState)
	}
	f, err := root.OpenFile(rel, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return storage(err)
	}
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return storage(err)
	}
	if closeErr != nil {
		return storage(closeErr)
	}
	return storage(local.CheckPrivate(filepath.Join(root.Name(), rel), false))
}

func loadManifest(root *os.Root, k Kind) (manifest, Issue) {
	empty := manifest{Schema: 1, Kind: k}
	if root == nil {
		return empty, Issue{}
	}
	if _, err := root.Lstat(stateFile); errors.Is(err, os.ErrNotExist) {
		return empty, Issue{}
	}
	var m manifest
	if i := readPrivate(root, stateFile, &m); i.Code != "" {
		return manifest{}, i
	}
	if !m.valid(k) {
		return manifest{}, issue(InvalidState)
	}
	return m, Issue{}
}

// Program is an opaque reference, never an executable path supplied by a caller.
type Program struct {
	registry *Registry
	kind     Kind
	record   managedRecord
	selected bool
}

func (p Program) Kind() Kind      { return p.kind }
func (p Program) Version() string { return p.record.Version }
func (p Program) Capabilities() Capabilities {
	if p.registry == nil {
		return Capabilities{}
	}
	return p.registry.capabilities(p.kind, p.record.Version, p.record.AssetID, p.record.Size, p.record.Digest)
}

func (p Program) Pin(ctx context.Context) (*Lease, Issue) {
	if !p.Capabilities().Verified {
		return nil, issue(Unverified)
	}
	r := p.registry
	r.manager.snapshot.RLock()
	defer r.manager.snapshot.RUnlock()
	root, i := r.open(p.kind, false)
	if i.Code != "" {
		return nil, i
	}
	if root == nil {
		return nil, issue(NotInstalled)
	}
	l := &Lease{root: root, entry: p.record}
	m, i := loadManifest(root, p.kind)
	rec, exists := m.find(p.Version())
	if i.Code != "" || !exists || !reflect.DeepEqual(rec, p.record) || p.selected && m.Selected != p.Version() {
		l.Close()
		return nil, issue(InvalidActive)
	}
	if i = layoutOK(root, m); i.Code != "" {
		l.Close()
		return nil, i
	}
	if i = rec.verify(ctx, root, l); i.Code != "" {
		l.Close()
		return nil, i
	}
	return l, Issue{}
}

func (l *Lease) Path() string {
	return filepath.Join(l.root.Name(), l.entry.Version, filepath.FromSlash(l.entry.Program))
}

// Recheck path identities and the complete dependency set between commands.
// Windows read handles deny write/delete for the lifetime of the lease.
func (l *Lease) Recheck(ctx context.Context) bool {
	if l.root == nil || local.CheckPrivate(l.root.Name(), true) != nil {
		return false
	}
	tree, i := inventory(ctx, l.root, l.entry.Version, l.entry.Program, nil)
	return i.Code == "" && slices.Equal(tree, l.entry.Files)
}

type Installation struct {
	Version      string
	Tag          string
	Size         int64
	InstalledAt  time.Time
	Capabilities Capabilities
}

type Snapshot struct {
	Revision  uint64
	Selected  string
	Installed []Installation
}

func (r *Registry) Installed(ctx context.Context, k Kind) (Snapshot, Issue) {
	r.manager.snapshot.RLock()
	defer r.manager.snapshot.RUnlock()
	root, i := r.open(k, false)
	if i.Code != "" || root == nil {
		return Snapshot{}, i
	}
	defer root.Close()
	m, i := loadManifest(root, k)
	if i.Code != "" {
		return Snapshot{}, i
	}
	out := Snapshot{Revision: m.Revision}
	if i = layoutOK(root, m); i.Code != "" {
		return out, i
	}
	for _, rec := range m.Records {
		if bad := rec.verify(ctx, root, nil); bad.Code != "" {
			if ctx.Err() != nil {
				return Snapshot{}, interrupted(ctx)
			}
			if i.Code == "" {
				i = issue(InvalidInstall)
			}
			if m.Selected == rec.Version {
				i = issue(InvalidActive)
			}
			continue
		}
		caps := r.capabilities(k, rec.Version, rec.AssetID, rec.Size, rec.Digest)
		out.Installed = append(out.Installed, Installation{rec.Version, rec.Tag, rec.Size, rec.InstalledAt, caps})
		if m.Selected == rec.Version && caps.Verified {
			out.Selected = m.Selected
		}
	}
	slices.SortFunc(out.Installed, func(a, b Installation) int { return compareVersion(b.Version, a.Version) })
	return out, i
}

// Active resolves an exact plan version. Pin is required before execution.
func (r *Registry) Active(ctx context.Context, k Kind, v string) (Program, Issue) {
	r.manager.snapshot.RLock()
	defer r.manager.snapshot.RUnlock()
	root, i := r.open(k, false)
	if i.Code != "" {
		return Program{}, i
	}
	if root == nil {
		return Program{}, issue(NotInstalled)
	}
	defer root.Close()
	m, i := loadManifest(root, k)
	if i.Code != "" {
		return Program{}, i
	}
	rec, ok := m.find(v)
	if i = layoutOK(root, m); i.Code != "" {
		return Program{}, i
	}
	if !ok || v != m.Selected {
		return Program{}, issue(InvalidActive)
	}
	p := Program{r, k, rec, true}
	if !p.Capabilities().Verified {
		return Program{}, issue(Unverified)
	}
	if i = rec.verify(ctx, root, nil); i.Code != "" {
		return Program{}, i
	}
	return p, Issue{}
}
