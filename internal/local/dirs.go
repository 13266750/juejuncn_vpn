// Package local manages the current user's private desktop state and kernel-held
// instance lock. Paths are for Go callers only, never for diagnostics or the UI.
package local

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
)

const appDir = "juejuncn_vpn"

var (
	ErrUnsafe      = errors.New("unsafe_path")
	ErrUnavailable = errors.New("storage_unavailable")
	ErrLocked      = errors.New("instance_locked")
)

type Dirs struct {
	UI    string `json:"-"`
	State string `json:"-"`
	Data  string `json:"-"`
}

func layout(root string) Dirs {
	root = filepath.Join(root, appDir)
	return Dirs{filepath.Join(root, "ui"), filepath.Join(root, "state"), filepath.Join(root, "throne")}
}

// DefaultDirs resolves the OS user directories without creating any files.
func DefaultDirs() (Dirs, error) {
	d, err := defaults()
	if err != nil || !d.valid() {
		return Dirs{}, ErrUnavailable
	}
	return d, nil
}

func (d Dirs) valid() bool {
	for _, path := range []string{d.UI, d.State, d.Data} {
		if !filepath.IsAbs(path) || filepath.Clean(path) != path || filepath.Dir(path) == path {
			return false
		}
	}
	return d.UI != d.State && d.UI != d.Data && d.State != d.Data
}

// Ensure creates only application directories. Throne owns everything below Data.
func (d Dirs) Ensure() error {
	if !d.valid() {
		return ErrUnsafe
	}
	for _, path := range []string{d.UI, d.State, d.Data} {
		parent := filepath.Dir(path)
		if filepath.Base(parent) == appDir {
			if err := ensurePrivate(parent); err != nil {
				return err
			}
		}
		if err := ensurePrivate(path); err != nil {
			return err
		}
	}
	return nil
}

// Reject symbolic links and Windows junctions, including those in ancestors.
// The base may not exist yet on first use of XDG directories.
func plainPath(path string) bool {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || !localVolume(path) {
		return false
	}
	// Walk from the volume root so Lstat on a leaf never traverses a
	// junction or symbolic link that was already present in a parent.
	var parts []string
	for p := path; ; p = filepath.Dir(p) {
		parts = append(parts, p)
		if filepath.Dir(p) == p {
			break
		}
	}
	for i := len(parts) - 1; i >= 0; i-- {
		info, err := os.Lstat(parts[i])
		if os.IsNotExist(err) {
			return true
		}
		if err != nil || info.Mode()&os.ModeSymlink != 0 || reparse(info) {
			return false
		}
	}
	return true
}

func ensurePrivate(path string) error {
	if !plainPath(path) {
		return ErrUnsafe
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return ErrUnavailable
	}
	if err := mkdir(path); err != nil && !os.IsExist(err) {
		return ErrUnavailable
	}
	return CheckPrivate(path, true)
}

// CheckPrivate rejects shared access, wrong ownership and unexpected file types.
// It does not rewrite permissions on existing data.
func CheckPrivate(path string, directory bool) error {
	return check(path, directory, true)
}

// CheckProgram verifies both the installation directory and its executable.
func CheckProgram(path string) error {
	if err := check(filepath.Dir(path), true, false); err != nil {
		return err
	}
	return check(path, false, false)
}

func check(path string, dir, private bool) error {
	if !plainPath(path) {
		return ErrUnsafe
	}
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return os.ErrNotExist
	}
	if err != nil {
		return ErrUnavailable
	}
	if info.IsDir() != dir || (!dir && !info.Mode().IsRegular()) || !trusted(path, info, private) {
		return ErrUnsafe
	}
	return nil
}

// Lock is scoped to a private user state directory. The file stays in place so
// that waiters can never end up locking different files after a close.
type Lock struct {
	file *os.File
	once sync.Once
	err  error
}

func Acquire(state string) (*Lock, error) {
	if err := CheckPrivate(state, true); err != nil {
		return nil, err
	}
	base, err := lockName()
	if err != nil {
		return nil, ErrUnavailable
	}
	name := filepath.Join(state, base)
	if err := CheckPrivate(name, false); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	file, err := os.OpenFile(name, os.O_RDWR|os.O_CREATE, 0600)
	if err != nil {
		return nil, ErrUnavailable
	}
	if err = CheckPrivate(name, false); err == nil {
		err = tryLock(file)
	}
	if err != nil {
		file.Close()
		return nil, err
	}
	return &Lock{file: file}, nil
}

// Close releases the lock. Process termination also releases the kernel lock.
func (l *Lock) Close() error {
	l.once.Do(func() {
		if l.file.Close() != nil {
			l.err = ErrUnavailable
		}
	})
	return l.err
}
