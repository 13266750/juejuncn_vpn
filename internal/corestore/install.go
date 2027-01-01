package corestore

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/local"
)

// Install validates an exact official tag. It never activates the new version.
// Progress runs synchronously without the snapshot lock; do not block it on
// another writer. A second writer on the same manager receives Busy.
func (m *Manager) Install(ctx context.Context, tag string, progress func(Progress)) (core InstalledCore, result Issue) {
	if !m.writer.TryLock() {
		return InstalledCore{}, issue(Busy)
	}
	defer m.writer.Unlock()
	r, i := m.lookup(ctx, tag)
	if i.Code != "" {
		return InstalledCore{}, i
	}
	report := reporter(r, progress)
	defer func() {
		if result.Code == "" && core.Version != "" {
			report(Done, r.Size)
		}
	}()
	root, i := m.open(true)
	if i.Code != "" {
		return InstalledCore{}, i
	}
	defer root.Close()
	before, i := readState(root)
	if i.Code != "" {
		return InstalledCore{}, i
	}
	if prev, ok := before.find(r.Version); ok {
		core, i = prev.inspect(root, before.Active)
		if i.Code == "" && prev.Tag == tag && prev.Size == r.Size && prev.AssetName == r.AssetName &&
			retained(root, prev) {
			return core, interrupted(ctx)
		}
		// A damaged non-active record can only be repaired once both
		// destinations have been moved aside. Never move user files for them.
		if before.Active == r.Version {
			return InstalledCore{}, issue(Conflict)
		}
	}
	if i = ensureDir(root, downloads); i.Code != "" {
		return InstalledCore{}, i
	}
	if i = targetsFree(root, r.Version); i.Code != "" {
		return InstalledCore{}, i
	}
	job, i := newStage(root)
	if i.Code != "" {
		return InstalledCore{}, i
	}
	defer job.cleanup(&result)
	dir, i := m.prepare(ctx, job, r, report)
	if i.Code != "" {
		return InstalledCore{}, i
	}
	rec := record{Version: r.Version, Tag: r.Tag, AssetName: r.AssetName, Size: r.Size,
		InstalledAt: time.Now().UTC(), ProgramDir: dir}
	next := state{Schema: schema, Active: before.Active}
	for _, prev := range before.Installed {
		if prev.Version != r.Version {
			next.Installed = append(next.Installed, prev)
		}
	}
	next.Installed = append(next.Installed, rec)
	if i = writePending(root, job.pending(), next); i.Code != "" {
		return InstalledCore{}, i
	}
	report(Installing, r.Size)
	m.snapshot.Lock()
	core, result = job.publish(ctx, before, rec)
	m.snapshot.Unlock()
	return core, result
}

func retained(root *os.Root, r record) bool {
	name := filepath.Join(downloads, r.Version, r.AssetName)
	if local.CheckPrivate(filepath.Join(root.Name(), name), false) != nil {
		return false
	}
	info, err := root.Lstat(name)
	return err == nil && info.Size() == r.Size
}

func targetsFree(root *os.Root, v string) Issue {
	if i := vacant(root, v); i.Code != "" {
		return i
	}
	return vacant(root, filepath.Join(downloads, v))
}

func (m *Manager) prepare(ctx context.Context, job stage, r Release, report notify) (string, Issue) {
	root := job.root
	if err := root.Mkdir(job.archive(), 0700); err != nil {
		return "", storage(err)
	}
	file, err := root.OpenFile(filepath.Join(job.archive(), r.AssetName), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return "", storage(err)
	}
	defer file.Close()
	if i := m.download(ctx, r, file, report); i.Code != "" {
		return "", i
	}
	if err := root.Mkdir(job.unpacked(), 0700); err != nil {
		return "", storage(err)
	}
	dest, err := root.OpenRoot(job.unpacked())
	if err != nil {
		return "", storage(err)
	}
	defer dest.Close()
	dir, i := extract(ctx, file, r.Size, dest, report)
	if i.Code != "" {
		return "", i
	}
	return dir, checkPair(dest, filepath.FromSlash(dir))
}

// The registry rename is the commit point. Both published directories
// initially have fresh names. Undo only our moves on a pre-commit failure.
func (s stage) publish(ctx context.Context, before state, r record) (core InstalledCore, result Issue) {
	root := s.root
	if ctx.Err() != nil {
		return InstalledCore{}, interrupted(ctx)
	}
	current, i := readState(root)
	if i.Code != "" {
		return InstalledCore{}, i
	}
	if current.Active != before.Active || !slices.Equal(current.Installed, before.Installed) {
		return InstalledCore{}, issue(Conflict)
	}
	if !s.owned() || local.CheckPrivate(filepath.Join(root.Name(), downloads), true) != nil {
		return InstalledCore{}, issue(UnsafePath)
	}
	if i = targetsFree(root, r.Version); i.Code != "" {
		return InstalledCore{}, i
	}
	archive := filepath.Join(downloads, r.Version)
	for _, move := range [][2]string{{s.archive(), archive}, {s.unpacked(), r.Version}} {
		src, dst := move[0], move[1]
		if err := root.Rename(src, dst); err != nil {
			return InstalledCore{}, storage(err)
		}
		defer func() {
			if result.Code != "" && root.Rename(dst, src) != nil {
				result = issue(CleanupFailed)
			}
		}()
	}
	core, i = r.inspect(root, before.Active)
	if i.Code != "" || !retained(root, r) {
		return InstalledCore{}, issue(InvalidInstall)
	}
	if ctx.Err() != nil {
		return InstalledCore{}, interrupted(ctx)
	}
	if err := root.Rename(s.pending(), stateFile); err != nil {
		return InstalledCore{}, storage(err)
	}
	return core, Issue{}
}
