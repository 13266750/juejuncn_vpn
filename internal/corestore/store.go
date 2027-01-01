package corestore

import (
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"

	"github.com/13266750/juejuncn_vpn/internal/local"
)

const (
	stateFile = "state.json"
	staging   = ".staging"
	downloads = "downloads"
)

// All writes below the private store use relative paths through os.Root.
// Recheck the path on every open; the host can live much longer than a job.
func (m *Manager) open(create bool) (*os.Root, Issue) {
	if !local.SafeArchivePath(m.dir) {
		return nil, issue(UnsafePath)
	}
	if create {
		if err := createStore(m.dir); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, storage(err)
		}
	}
	if err := local.CheckPrivate(m.dir, true); err != nil {
		if !create && errors.Is(err, os.ErrNotExist) {
			return nil, Issue{}
		}
		return nil, storage(err)
	}
	root, err := os.OpenRoot(m.dir)
	if err != nil {
		return nil, storage(err)
	}
	return root, Issue{}
}

func ensureDir(root *os.Root, dir string) Issue {
	if err := root.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return storage(err)
	}
	return storage(local.CheckPrivate(filepath.Join(root.Name(), dir), true))
}

type stage struct {
	root *os.Root
	dir  string
	info os.FileInfo
}

func newStage(root *os.Root) (stage, Issue) {
	if i := ensureDir(root, staging); i.Code != "" {
		return stage{}, i
	}
	dir := filepath.Join(staging, rand.Text())
	if err := root.Mkdir(dir, 0700); err != nil {
		return stage{}, storage(err)
	}
	// Stat the opened directory so Windows captures the file ID before
	// any callback can replace its name.
	d, err := root.Open(dir)
	if err != nil {
		return stage{}, storage(err)
	}
	info, err := d.Stat()
	d.Close()
	if err != nil || local.CheckPrivate(filepath.Join(root.Name(), dir), true) != nil {
		if root.Remove(dir) != nil {
			return stage{}, issue(CleanupFailed)
		}
		return stage{}, issue(UnsafePath)
	}
	return stage{root, dir, info}, Issue{}
}

func (s stage) pending() string  { return filepath.Join(s.dir, stateFile) }
func (s stage) archive() string  { return filepath.Join(s.dir, "archive") }
func (s stage) unpacked() string { return filepath.Join(s.dir, "package") }

func (s stage) owned() bool {
	info, err := s.root.Lstat(s.dir)
	return err == nil && os.SameFile(s.info, info) &&
		local.CheckPrivate(filepath.Join(s.root.Name(), s.dir), true) == nil
}

func (s stage) cleanup(result *Issue) {
	if !s.owned() || s.root.RemoveAll(s.dir) != nil {
		*result = issue(CleanupFailed)
	}
}

func targetsFree(root *os.Root, v string) Issue {
	if i := vacant(root, v); i.Code != "" {
		return i
	}
	return vacant(root, filepath.Join(downloads, v))
}

func vacant(root *os.Root, path string) Issue {
	_, err := root.Lstat(path)
	if err == nil {
		return issue(Conflict)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return storage(err)
	}
	return Issue{}
}
