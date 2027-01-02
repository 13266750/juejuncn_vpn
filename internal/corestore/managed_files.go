package corestore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/13266750/juejuncn_vpn/internal/local"
)

const lockFile = ".install.lock"

func (r *Registry) open(k Kind, create bool) (*os.Root, Issue) {
	if _, ok := provider(k); !ok {
		return nil, issue(InvalidRelease)
	}
	base, i := r.manager.open(create)
	if i.Code != "" || base == nil {
		return nil, i
	}
	defer base.Close()
	if create {
		if i = ensureDir(base, string(k)); i.Code != "" {
			return nil, i
		}
	}
	if err := local.CheckPrivate(filepath.Join(base.Name(), string(k)), true); err != nil {
		if !create && errors.Is(err, os.ErrNotExist) {
			return nil, Issue{}
		}
		return nil, storage(err)
	}
	root, err := base.OpenRoot(string(k))
	return root, storage(err)
}

// Take both locks in fixed order, even for a single-kind write. Unlike
// a session-scoped UI lock this also serializes different Windows sessions.
func (r *Registry) write(k Kind, work func(*os.Root) Issue) Issue {
	if _, ok := provider(k); !ok {
		return issue(InvalidRelease)
	}
	if !r.manager.writer.TryLock() {
		return issue(Busy)
	}
	defer r.manager.writer.Unlock()
	var target *os.Root
	for _, kind := range []Kind{SingBox, Xray} {
		root, i := r.open(kind, true)
		if i.Code != "" {
			return i
		}
		defer root.Close()
		name := filepath.Join(root.Name(), lockFile)
		if err := local.CheckPrivate(name, false); err != nil && !errors.Is(err, os.ErrNotExist) {
			return storage(err)
		}
		f, err := root.OpenFile(lockFile, os.O_RDWR|os.O_CREATE, 0600)
		if err != nil {
			return storage(err)
		}
		defer f.Close()
		if local.CheckPrivate(name, false) != nil || !samePath(f, name) {
			return issue(UnsafePath)
		}
		if i = lockStore(f); i.Code != "" {
			return i
		}
		if kind == k {
			target = root
		}
	}
	return work(target)
}

func samePath(f *os.File, name string) bool {
	info, err := f.Stat()
	if err != nil {
		return false
	}
	current, err := os.Lstat(name)
	return err == nil && os.SameFile(info, current)
}

func directoryID(root *os.Root, rel string) (string, Issue) {
	name := filepath.Join(root.Name(), rel)
	if local.CheckPrivate(name, true) != nil {
		return "", issue(UnsafePath)
	}
	f, err := root.Open(rel)
	if err != nil {
		return "", storage(err)
	}
	defer f.Close()
	if !samePath(f, name) {
		return "", issue(UnsafePath)
	}
	id, err := fileID(f)
	return id, storage(err)
}

type fingerprint struct {
	Name   string `json:"name"`
	ID     string `json:"id"`
	Size   int64  `json:"size"`
	Digest string `json:"digest"` // empty for a directory
}

// Lease pins all installed files against replacement on Windows. Keep it
// open across inspection, preflight and foreground execution.
type Lease struct {
	files []*os.File
	root  *os.Root
	entry managedRecord
}

// CheckFiles lets the host check additional platform protections on every
// pinned file, including dependencies, while the verified lease is held.
func (l *Lease) CheckFiles(check func(string) bool) bool {
	if l.root == nil || len(l.files) == 0 {
		return false
	}
	for _, f := range l.files {
		if !check(f.Name()) {
			return false
		}
	}
	return true
}

func (l *Lease) Close() {
	for _, f := range l.files {
		f.Close()
	}
	l.files = nil
	if l.root != nil {
		l.root.Close()
		l.root = nil
	}
}

func checksum(ctx context.Context, f *os.File, size int64) (string, Issue) {
	h := sha256.New()
	buf := make([]byte, min(size, 128<<10))
	var n int64
	for n < size {
		if ctx.Err() != nil {
			return "", interrupted(ctx)
		}
		count, err := f.ReadAt(buf[:min(int64(len(buf)), size-n)], n)
		if err != nil || count == 0 {
			return "", issue(InvalidInstall)
		}
		h.Write(buf[:count])
		n += int64(count)
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil)), interrupted(ctx)
}

func inspectFile(ctx context.Context, root *os.Root, rel string, program bool, limit int64, l *Lease) (fingerprint, Issue) {
	name := filepath.Join(root.Name(), rel)
	if local.CheckPrivate(name, false) != nil {
		return fingerprint{}, issue(UnsafePath)
	}
	f, err := local.OpenArchive(name)
	if err != nil {
		return fingerprint{}, storage(err)
	}
	keep := false
	defer func() {
		if !keep {
			f.Close()
		}
	}()
	info, err := f.Stat()
	if err != nil || info.Size() > limit {
		return fingerprint{}, issue(InvalidInstall)
	}
	if program && (local.CheckProgram(name) != nil || !executable(f, info.Size())) {
		return fingerprint{}, issue(WrongBinary)
	}
	id, err := fileID(f)
	if err != nil {
		return fingerprint{}, storage(err)
	}
	sum, i := checksum(ctx, f, info.Size())
	if i.Code != "" {
		return fingerprint{}, i
	}
	if l != nil {
		l.files = append(l.files, f)
		keep = true
	}
	return fingerprint{filepath.ToSlash(rel), id, info.Size(), sum}, Issue{}
}

func inventory(ctx context.Context, root *os.Root, dir, program string, l *Lease) ([]fingerprint, Issue) {
	if _, i := directoryID(root, dir); i.Code != "" {
		return nil, i
	}
	sub, err := root.OpenRoot(dir)
	if err != nil {
		return nil, storage(err)
	}
	defer sub.Close()
	var entries []fingerprint
	var problem Issue
	var total int64
	err = fs.WalkDir(sub.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if len(entries) > maxEntries*32 || name != "." && !safeName(name) {
			return local.ErrUnsafe
		}
		var item fingerprint
		if d.IsDir() {
			item.Name = name
			item.ID, problem = directoryID(sub, filepath.FromSlash(name))
		} else {
			item, problem = inspectFile(ctx, sub, filepath.FromSlash(name), name == program, maxEntry, l)
			total += item.Size
			if total > maxExpanded {
				return local.ErrUnsafe
			}
		}
		if problem.Code != "" {
			return fs.SkipAll
		}
		entries = append(entries, item)
		return nil
	})
	if ctx.Err() != nil {
		return nil, interrupted(ctx)
	}
	if err != nil {
		return nil, storage(err)
	}
	return entries, problem
}

func (rec managedRecord) verify(ctx context.Context, root *os.Root, l *Lease) Issue {
	dir := filepath.Join(downloads, rec.Version)
	id, i := directoryID(root, dir)
	if i.Code != "" || id != rec.DownloadID || local.CheckPrivate(filepath.Join(root.Name(), downloads), true) != nil {
		return issue(InvalidInstall)
	}
	items, err := fs.ReadDir(root.FS(), filepath.ToSlash(dir))
	if err != nil || len(items) != 1 || items[0].Name() != rec.AssetName {
		return issue(InvalidInstall)
	}
	var archive Lease
	defer archive.Close()
	zip, i := inspectFile(ctx, root, filepath.Join(dir, rec.AssetName), false, maxAssetSize, &archive)
	if i.Code != "" {
		return i
	}
	if zip.ID != rec.ArchiveID || zip.Size != rec.Size || zip.Digest != rec.Digest {
		return issue(InvalidInstall)
	}
	tree, i := inventory(ctx, root, rec.Version, rec.Program, l)
	if i.Code != "" {
		return i
	}
	if !slices.Equal(tree, rec.Files) {
		return issue(InvalidInstall)
	}
	return rec.matchesArchive(ctx, archive.files[0])
}
