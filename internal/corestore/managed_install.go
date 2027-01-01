package corestore

import (
	"context"
	"os"
	"path/filepath"
	"time"
)

func (r *Registry) prepare(ctx context.Context, s stage, p Provider, o Offer, report notify) (managedRecord, Issue) {
	root := s.root
	for _, name := range []string{s.archive(), s.unpacked()} {
		if err := root.Mkdir(name, 0700); err != nil {
			return managedRecord{}, storage(err)
		}
	}
	archive := filepath.Join(s.archive(), o.AssetName)
	file, err := root.OpenFile(archive, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return managedRecord{}, storage(err)
	}
	defer file.Close()
	report(Downloading, 0)
	if !s.owned() {
		return managedRecord{}, issue(UnsafePath)
	}
	if i := r.transfer(ctx, p, o, file, report); i.Code != "" {
		return managedRecord{}, i
	}
	if !s.owned() {
		return managedRecord{}, issue(UnsafePath)
	}
	dest, err := root.OpenRoot(s.unpacked())
	if err != nil {
		return managedRecord{}, storage(err)
	}
	defer dest.Close()
	program, i := unpackManaged(ctx, file, p, o, dest, report)
	if i.Code != "" {
		return managedRecord{}, i
	}
	id, err := fileID(file)
	if err != nil {
		return managedRecord{}, storage(err)
	}
	if err = file.Close(); err != nil {
		return managedRecord{}, storage(err)
	}
	if !s.owned() {
		return managedRecord{}, issue(UnsafePath)
	}
	dirID, i := directoryID(root, s.archive())
	if i.Code != "" {
		return managedRecord{}, i
	}
	tree, i := inventory(ctx, root, s.unpacked(), program, nil)
	if i.Code != "" {
		return managedRecord{}, i
	}
	for j := len(tree) - 1; j >= 0; j-- {
		if tree[j].Digest == "" {
			if err := syncDir(dest, filepath.FromSlash(tree[j].Name)); err != nil {
				return managedRecord{}, storage(err)
			}
		}
	}
	if err := syncDir(root, s.archive()); err != nil {
		return managedRecord{}, storage(err)
	}
	return managedRecord{Version: o.Version, Tag: o.Tag, AssetID: o.id, AssetName: o.AssetName, Size: o.Size,
		Digest: o.digest, ArchiveID: id, DownloadID: dirID, Program: program, Files: tree, InstalledAt: time.Now().UTC(), Verified: true}, Issue{}
}

// Install accepts a server-held Offer, never a tag or URL from a binding.
// The host owns job IDs and cancels the matching context before commit.
func (r *Registry) Install(ctx context.Context, o Offer, progress func(Progress)) (Commit, Issue) {
	var out Commit
	if ctx.Err() != nil {
		return out, interrupted(ctx)
	}
	if _, i := r.validateOffer(o); i.Code != "" {
		return out, i
	}
	report := reporter(Release{Version: o.Version, Size: o.Size}, progress)
	result := r.write(o.Kind, func(root *os.Root) (result Issue) {
		before, i := beforeWrite(ctx, root, o.Kind)
		if i.Code != "" {
			return i
		}
		p, i := r.confirm(ctx, o)
		if i.Code != "" {
			return i
		}
		if prev, ok := before.find(o.Version); ok {
			if prev.AssetID != o.id || prev.Digest != o.digest || prev.Size != o.Size {
				return issue(Conflict)
			}
			if i = prev.verify(ctx, root, nil); i.Code != "" {
				return i
			}
			out.Revision = before.Revision
			return interrupted(ctx)
		}
		if i = ensureDir(root, downloads); i.Code != "" {
			return i
		}
		if i = targetsFree(root, o.Version); i.Code != "" {
			return i
		}
		s, i := newStage(root)
		if i.Code != "" {
			return i
		}
		rec, i := r.prepare(ctx, s, p, o, report)
		if i.Code != "" {
			if i.Code == RecoveryRequired {
				return i
			}
			if cleanup := s.remove(); cleanup.Code != "" {
				return cleanup
			}
			return i
		}
		next := before
		next.Revision++
		next.Records = append(next.Records, rec)
		report(Installing, o.Size)
		return r.commit(ctx, s, before, next, o.Version, &out)
	})
	if result.Code == "" {
		report(Done, o.Size)
	}
	return out, result
}

type SelectionGate struct {
	// Ready must include host exclusivity, both engines stopped, proxy restored,
	// TUN cleaned up and no pending write or recovery transaction.
	Ready          func() bool
	InspectVersion func(context.Context, Program) Issue
}

func (r *Registry) SetActive(ctx context.Context, k Kind, v string, expected uint64, gate SelectionGate) (Commit, Issue) {
	var out Commit
	if !ValidVersion(v) {
		return out, issue(InvalidTag)
	}
	if gate.Ready == nil || gate.InspectVersion == nil || !gate.Ready() {
		return out, issue(SelectionBlocked)
	}
	i := r.write(k, func(root *os.Root) Issue {
		before, i := beforeWrite(ctx, root, k)
		if i.Code != "" {
			return i
		}
		if before.Revision != expected {
			return issue(RevisionConflict)
		}
		rec, ok := before.find(v)
		if !ok {
			return issue(NotInstalled)
		}
		program := Program{r, k, rec, false}
		if !program.Capabilities().Verified {
			return issue(Unverified)
		}
		lease, i := program.Pin(ctx)
		if i.Code != "" {
			return i
		}
		defer lease.Close()
		if !gate.Ready() {
			return issue(SelectionBlocked)
		}
		if i = gate.InspectVersion(ctx, program); i.Code != "" {
			return issue(i.Code)
		}
		if ctx.Err() != nil {
			return interrupted(ctx)
		}
		if !lease.Recheck(ctx) {
			return issue(InvalidInstall)
		}
		if !gate.Ready() {
			return issue(SelectionBlocked)
		}
		if before.Selected == v {
			out.Revision = before.Revision
			return interrupted(ctx)
		}
		s, i := newStage(root)
		if i.Code != "" {
			return i
		}
		next := before
		next.Revision++
		next.Selected = v
		return r.commit(ctx, s, before, next, "", &out)
	})
	return out, i
}
