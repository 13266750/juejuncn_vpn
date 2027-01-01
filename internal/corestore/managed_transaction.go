package corestore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"

	"github.com/13266750/juejuncn_vpn/internal/local"
)

const journalFile = "transaction.json"

type journal struct {
	Kind    Kind   `json:"kind"`
	StageID string `json:"stageId"`
	Before  string `json:"before"`
	After   string `json:"after"`
	Added   string `json:"added"`
}

func stateID(m manifest) string {
	b, _ := json.Marshal(m)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func (s stage) journal() string { return filepath.Join(s.dir, journalFile) }

type Commit struct {
	Revision uint64
	Warning  Issue
}

func (s stage) remove() Issue {
	if !s.owned() {
		return issue(RecoveryRequired)
	}
	items, i := entries(s.root, s.dir)
	if i.Code != "" {
		return issue(CleanupFailed)
	}
	for _, item := range items {
		name := item.Name()
		dir := name == "archive" || name == "package"
		if (!dir && name != journalFile && name != stateFile) ||
			local.CheckPrivate(filepath.Join(s.root.Name(), s.dir, name), dir) != nil {
			return issue(RecoveryRequired)
		}
	}
	var problem Issue
	s.cleanup(&problem)
	return problem
}

func (s stage) cleanCommitted() Issue {
	if !s.owned() {
		return issue(CleanupFailed)
	}
	items, i := entries(s.root, s.dir)
	if i.Code != "" || len(items) != 1 || items[0].Name() != journalFile ||
		local.CheckPrivate(filepath.Join(s.root.Name(), s.journal()), false) != nil ||
		s.root.Remove(s.journal()) != nil || s.root.Remove(s.dir) != nil {
		return issue(CleanupFailed)
	}
	return Issue{}
}

var stageName = regexp.MustCompile("^[A-Z2-7]{26,64}$")

func entries(root *os.Root, name string) ([]fs.DirEntry, Issue) {
	if name != "." {
		if _, err := root.Lstat(name); errors.Is(err, os.ErrNotExist) {
			return nil, Issue{}
		}
		if local.CheckPrivate(filepath.Join(root.Name(), name), true) != nil {
			return nil, issue(UnsafePath)
		}
	}
	items, err := fs.ReadDir(root.FS(), filepath.ToSlash(name))
	return items, storage(err)
}

func layoutOK(root *os.Root, m manifest) Issue {
	for _, dir := range []string{".", downloads} {
		items, i := entries(root, dir)
		if i.Code != "" {
			return i
		}
		for _, item := range items {
			name := item.Name()
			if dir == "." && (name == lockFile || name == stateFile || name == downloads || name == staging) {
				if local.CheckPrivate(filepath.Join(root.Name(), name), name == downloads || name == staging) != nil {
					return issue(UnsafePath)
				}
				continue
			}
			if _, ok := m.find(name); !ok || !item.IsDir() {
				return issue(Conflict)
			}
		}
	}
	return Issue{}
}

// Verify exactly the staged or published objects before taking anything
// back. A different object at either name is never overwritten or removed.
func rollback(ctx context.Context, s stage, rec managedRecord) Issue {
	root := s.root
	moves := []struct{ src, dst, id string }{
		{s.unpacked(), rec.Version, rec.Files[0].ID},
		{s.archive(), filepath.Join(downloads, rec.Version), rec.DownloadID},
	}
	for n, m := range moves {
		dir := m.dst
		if vacant(root, m.dst).Code == "" {
			dir = m.src
		} else if vacant(root, m.src).Code != "" {
			return issue(RecoveryRequired)
		}
		id, i := directoryID(root, dir)
		if i.Code != "" || id != m.id {
			return issue(RecoveryRequired)
		}
		if n == 0 {
			files, i := inventory(ctx, root, dir, rec.Program, nil)
			if i.Code != "" || !reflect.DeepEqual(files, rec.Files) {
				return issue(RecoveryRequired)
			}
		} else {
			items, i := entries(root, dir)
			if i.Code != "" || len(items) != 1 || items[0].Name() != rec.AssetName {
				return issue(RecoveryRequired)
			}
			a, i := inspectFile(ctx, root, filepath.Join(dir, rec.AssetName), false, maxAssetSize, nil)
			if i.Code != "" || a.ID != rec.ArchiveID || a.Size != rec.Size || a.Digest != rec.Digest {
				return issue(RecoveryRequired)
			}
		}
	}
	for _, m := range moves {
		if vacant(root, m.dst).Code == "" {
			continue
		}
		id, i := directoryID(root, m.dst)
		if i.Code != "" || id != m.id || !s.owned() || vacant(root, m.src).Code != "" || root.Rename(m.dst, m.src) != nil {
			return issue(RecoveryRequired)
		}
	}
	return Issue{}
}

// A committed state wins even if cleanup was interrupted. An unknown stage,
// ambiguous commit or replaced directory is retained for manual recovery.
func recoverStage(ctx context.Context, root *os.Root, m manifest) Issue {
	jobs, i := entries(root, staging)
	if i.Code != "" || len(jobs) == 0 {
		return i
	}
	if len(jobs) != 1 || !jobs[0].IsDir() || !stageName.MatchString(jobs[0].Name()) {
		return issue(RecoveryRequired)
	}
	dir := filepath.Join(staging, jobs[0].Name())
	info, err := root.Lstat(dir)
	id, i := directoryID(root, dir)
	if err != nil || i.Code != "" {
		return issue(RecoveryRequired)
	}
	s := stage{root, dir, info}
	var j journal
	if readPrivate(root, s.journal(), &j).Code != "" || j.Kind != m.Kind || id != j.StageID || !s.owned() {
		return issue(RecoveryRequired)
	}
	items, i := entries(root, s.dir)
	if i.Code != "" {
		return issue(RecoveryRequired)
	}
	switch stateID(m) {
	case j.After:
		if len(items) != 1 || items[0].Name() != journalFile {
			return issue(RecoveryRequired)
		}
		if j.Added != "" {
			rec, ok := m.find(j.Added)
			if !ok || rec.verify(ctx, root, nil).Code != "" {
				return issue(RecoveryRequired)
			}
		}
		return s.cleanCommitted()
	case j.Before:
		var pending manifest
		if readPrivate(root, s.pending(), &pending).Code != "" || !pending.valid(m.Kind) || pending.Revision != m.Revision+1 ||
			stateID(pending) != j.After {
			return issue(RecoveryRequired)
		}
		for _, item := range items {
			name := item.Name()
			if name != journalFile && name != stateFile && (j.Added == "" || name != "archive" && name != "package") {
				return issue(RecoveryRequired)
			}
		}
		if j.Added != "" {
			rec, ok := pending.find(j.Added)
			_, existed := m.find(j.Added)
			if !ok || existed || rollback(ctx, s, rec).Code != "" {
				return issue(RecoveryRequired)
			}
		}
	default:
		return issue(RecoveryRequired)
	}
	return s.remove()
}

func beforeWrite(ctx context.Context, root *os.Root, k Kind) (manifest, Issue) {
	if ctx.Err() != nil {
		return manifest{}, interrupted(ctx)
	}
	m, i := loadManifest(root, k)
	if i.Code != "" {
		return manifest{}, i
	}
	if i = recoverStage(ctx, root, m); i.Code != "" {
		return manifest{}, i
	}
	return m, layoutOK(root, m)
}

// Recover is an explicit startup barrier. Only the exact recorded transaction
// may be rolled back. Legacy directories are outside both roots.
func (r *Registry) Recover(ctx context.Context) Issue {
	// A first start, including a legacy-only installation, is read-only.
	found := false
	for _, k := range []Kind{SingBox, Xray} {
		root, i := r.open(k, false)
		if i.Code != "" {
			return i
		}
		if root != nil {
			root.Close()
			found = true
		}
	}
	if !found {
		return interrupted(ctx)
	}
	return r.write(SingBox, func(_ *os.Root) Issue {
		r.manager.snapshot.Lock()
		defer r.manager.snapshot.Unlock()
		for _, k := range []Kind{SingBox, Xray} {
			root, i := r.open(k, false)
			if i.Code != "" {
				return i
			}
			if root == nil {
				return issue(RecoveryRequired)
			}
			_, i = beforeWrite(ctx, root, k)
			root.Close()
			if i.Code != "" {
				return i
			}
		}
		return Issue{}
	})
}

func stageCommit(s stage, old, next manifest, added string) Issue {
	if !next.valid(old.Kind) || !s.owned() {
		return issue(InvalidState)
	}
	id, i := directoryID(s.root, s.dir)
	if i.Code != "" {
		return i
	}
	if i = writePrivate(s.root, s.pending(), next); i.Code != "" {
		return i
	}
	j := journal{old.Kind, id, stateID(old), stateID(next), added}
	if i = writePrivate(s.root, s.journal(), j); i.Code != "" {
		return i
	}
	if err := syncDir(s.root, s.dir); err != nil {
		return storage(err)
	}
	return storage(syncDir(s.root, staging))
}

// commit owns the stage from here. No compensating write to state.json is
// permitted after the rename, including on cancellation or failed readback.
func (r *Registry) commit(ctx context.Context, s stage, old, next manifest, added string, out *Commit) (result Issue) {
	r.manager.snapshot.Lock()
	defer r.manager.snapshot.Unlock()
	root := s.root
	preserve := false
	committed := false
	defer func() {
		if preserve {
			return
		}
		if committed {
			if warning := s.cleanCommitted(); warning.Code != "" {
				out.Warning = warning
			}
		} else if i := s.remove(); i.Code != "" {
			result = i
		}
	}()
	if !s.owned() {
		return issue(RecoveryRequired)
	}
	children, i := entries(root, s.dir)
	if i.Code != "" || added != "" && len(children) != 2 || added == "" && len(children) != 0 {
		preserve = true
		return issue(RecoveryRequired)
	}
	if added != "" && (children[0].Name() != "archive" || children[1].Name() != "package") {
		preserve = true
		return issue(RecoveryRequired)
	}
	current, i := loadManifest(root, old.Kind)
	if i.Code != "" || !reflect.DeepEqual(old, current) {
		return issue(RevisionConflict)
	}
	if i = stageCommit(s, old, next, added); i.Code != "" {
		return i
	}
	if ctx.Err() != nil {
		return interrupted(ctx)
	}
	if added != "" {
		rec, _ := next.find(added)
		if i = targetsFree(root, added); i.Code != "" {
			return i
		}
		defer func() {
			if !committed && !preserve && rollback(context.Background(), s, rec).Code != "" {
				preserve = true
				result = issue(RecoveryRequired)
			}
		}()
		for _, move := range [][2]string{{s.archive(), filepath.Join(downloads, added)}, {s.unpacked(), added}} {
			if !s.owned() || local.CheckPrivate(filepath.Join(root.Name(), downloads), true) != nil {
				return issue(UnsafePath)
			}
			if err := root.Rename(move[0], move[1]); err != nil {
				return storage(err)
			}
		}
		if i = rec.verify(ctx, root, nil); i.Code != "" {
			return i
		}
		if err := syncDir(root, downloads); err != nil {
			return storage(err)
		}
		if err := syncDir(root, "."); err != nil {
			return storage(err)
		}
	}
	var pending manifest
	if !s.owned() || readPrivate(root, s.pending(), &pending).Code != "" || !reflect.DeepEqual(pending, next) {
		return issue(InvalidState)
	}
	current, i = loadManifest(root, old.Kind)
	if i.Code != "" || !reflect.DeepEqual(current, old) {
		return issue(RevisionConflict)
	}
	if ctx.Err() != nil {
		return interrupted(ctx)
	}
	moveErr := root.Rename(s.pending(), stateFile)
	current, i = loadManifest(root, old.Kind)
	if i.Code != "" || !reflect.DeepEqual(current, next) {
		if moveErr != nil && i.Code == "" && reflect.DeepEqual(current, old) {
			return storage(moveErr)
		}
		preserve = true
		return issue(RecoveryRequired)
	}
	committed = true
	out.Revision = next.Revision
	if syncDir(root, ".") != nil || moveErr != nil {
		out.Warning = issue(StorageFailed)
	}
	return Issue{}
}
