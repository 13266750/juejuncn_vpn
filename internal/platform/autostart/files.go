package autostart

import (
	"io"
	"os"
	"path/filepath"
)

type fileEntry struct{ path string }

func (e fileEntry) checkParents() error {
	if !filepath.IsAbs(e.path) || filepath.Clean(e.path) != e.path {
		return os.ErrInvalid
	}
	for p := filepath.Dir(e.path); filepath.Dir(p) != p; p = filepath.Dir(p) {
		st, err := os.Lstat(p)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
			return os.ErrPermission
		}
	}
	return nil
}

func (e fileEntry) read() (string, bool, error) {
	if err := e.checkParents(); err != nil {
		return "", false, err
	}
	info, err := os.Lstat(e.path)
	if os.IsNotExist(err) {
		return "", false, nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > 65536 {
		return "", false, os.ErrPermission
	}
	f, err := os.Open(e.path)
	if err != nil {
		return "", false, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return "", false, os.ErrPermission
	}
	data, err := io.ReadAll(io.LimitReader(f, 65537))
	return string(data), true, err
}
func (e fileEntry) install(content string) error {
	if err := e.checkParents(); err != nil {
		return err
	}
	dir := filepath.Dir(e.path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".login-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.WriteString(content); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	// Link only if the final name is still vacant. Never replace a foreign item.
	return os.Link(f.Name(), e.path)
}
func (e fileEntry) remove(expected string) error {
	actual, found, err := e.read()
	if err != nil || !found || actual != expected {
		return os.ErrPermission
	}
	return os.Remove(e.path)
}
