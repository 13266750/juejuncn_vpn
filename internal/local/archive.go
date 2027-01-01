package local

import (
	"bytes"
	"crypto/rand"
	"io"
	"os"
	"path/filepath"
)

// SafeArchivePath rejects non-local volumes on Windows, aliases, reserved
// names and links in any existing component before inspecting a destination.
func SafeArchivePath(path string) bool {
	return validArchiveName(path) && plainPath(path)
}

// OpenArchive checks the full path and compares the opened object to the original leaf.
// The caller owns this handle for both passes. Never reopen by name.
func OpenArchive(path string) (*os.File, error) {
	if !SafeArchivePath(path) {
		return nil, ErrUnsafe
	}
	prior, err := os.Lstat(path)
	if err != nil || !prior.Mode().IsRegular() {
		return nil, ErrUnsafe
	}
	f, err := openSource(path)
	if err != nil {
		return nil, ErrUnavailable
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || !os.SameFile(info, prior) || !plainPath(path) {
		f.Close()
		return nil, ErrUnsafe
	}
	return f, nil
}

// ArchiveTemp is private from creation. Keep the directory open until
// commit or rollback. Never remove or replace an unrelated directory entry.
type ArchiveTemp struct {
	dir           *os.File
	file          *os.File
	info          os.FileInfo
	name, target  string
	sealed, saved bool
}

func archiveDir(dir *os.File) bool {
	path := dir.Name()
	if !plainPath(path) {
		return false
	}
	info, err := dir.Stat()
	if err != nil || !info.IsDir() {
		return false
	}
	now, err := os.Lstat(path)
	return err == nil && os.SameFile(info, now) && trusted(path, info, false)
}

// A non-nil temp must be discarded even on error, so that a failure to
// remove a file after the post-create checks is independently observable.
func NewArchiveTemp(path string) (*ArchiveTemp, error) {
	if !SafeArchivePath(path) {
		return nil, ErrUnsafe
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		return nil, ErrUnsafe
	}
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return nil, ErrUnavailable
	}
	if !archiveDir(dir) {
		dir.Close()
		return nil, ErrUnsafe
	}
	t := &ArchiveTemp{dir: dir, name: ".archive-" + rand.Text() + ".tmp", target: filepath.Base(path)}
	t.file, err = createPrivate(dir, t.name)
	if err != nil {
		dir.Close()
		return nil, ErrUnavailable
	}
	t.info, err = t.file.Stat()
	if err != nil || !t.valid() {
		return t, ErrUnsafe
	}
	return t, nil
}

func (t *ArchiveTemp) valid() bool {
	path := filepath.Join(t.dir.Name(), t.name)
	return archiveDir(t.dir) && CheckPrivate(path, false) == nil && t.sameFile()
}

func (t *ArchiveTemp) sameFile() bool {
	path := filepath.Join(t.dir.Name(), t.name)
	if t.info == nil || !plainPath(path) {
		return false
	}
	info, err := os.Lstat(path)
	return err == nil && os.SameFile(t.info, info)
}

func (t *ArchiveTemp) Write(b []byte) (int, error) { return t.file.Write(b) }
func (t *ArchiveTemp) Close() error                { return t.file.Close() }

// Seal closes the stream before the final generation and permission check.
func (t *ArchiveTemp) Seal(size int64) error {
	info, err := t.file.Stat()
	if err != nil || size <= 0 || info.Size() != size || t.file.Sync() != nil || t.Close() != nil || !t.valid() {
		return ErrUnavailable
	}
	t.sealed = true
	return nil
}

// Verify compares the sealed private file with the already validated bytes.
// The destination must not become visible until this succeeds.
func (t *ArchiveTemp) Verify(want []byte) error {
	if !t.sealed || t.saved || !t.valid() {
		return ErrUnsafe
	}
	f, err := OpenArchive(filepath.Join(t.dir.Name(), t.name))
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !os.SameFile(info, t.info) || info.Size() != int64(len(want)) {
		return ErrUnsafe
	}
	var buf [64 << 10]byte
	for len(want) > 0 {
		n := min(len(want), len(buf))
		if _, err = io.ReadFull(f, buf[:n]); err != nil || !bytes.Equal(buf[:n], want[:n]) {
			return ErrUnavailable
		}
		want = want[n:]
	}
	return nil
}

func (t *ArchiveTemp) Commit() error {
	if !t.sealed || t.saved || !t.valid() {
		return ErrUnsafe
	}
	if err := publishArchive(t.dir, t.name, t.target); err != nil {
		return ErrUnavailable
	}
	t.saved = true
	return nil
}

func (t *ArchiveTemp) Discard() error {
	defer t.dir.Close()
	if t.saved {
		return nil
	}
	t.file.Close()
	if !t.sameFile() || removeTemp(t.dir, t.name) != nil {
		return ErrUnavailable
	}
	return nil
}
