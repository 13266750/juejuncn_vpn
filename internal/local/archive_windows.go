package local

import (
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

func validArchiveName(path string) bool {
	rest := strings.TrimPrefix(path, filepath.VolumeName(path))
	return filepath.IsLocal(filepath.Base(path)) && !strings.Contains(rest, ":") &&
		!strings.Contains(rest, ".\\") && !strings.Contains(rest, " \\") && strings.TrimRight(rest, ". ") == rest
}

func openSource(path string) (*os.File, error) {
	p, err := windows.UTF16PtrFromString(winPath(path))
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(h), path), nil
}

func createPrivate(dir *os.File, name string) (*os.File, error) {
	sa, err := privateSecurity()
	if err != nil {
		return nil, err
	}
	path := filepath.Join(dir.Name(), name)
	p, err := windows.UTF16PtrFromString(winPath(path))
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(p, windows.GENERIC_WRITE|windows.GENERIC_READ, windows.FILE_SHARE_READ, sa, windows.CREATE_NEW, windows.FILE_ATTRIBUTE_HIDDEN, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(h), path), nil
}

func publishArchive(dir *os.File, name, target string) error {
	from, err := windows.UTF16PtrFromString(winPath(filepath.Join(dir.Name(), name)))
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(winPath(filepath.Join(dir.Name(), target)))
	if err != nil {
		return err
	}
	if err = windows.SetFileAttributes(from, windows.FILE_ATTRIBUTE_NORMAL); err != nil {
		return err
	}
	// Same directory, no cross-volume copy or replacement of an existing name.
	return windows.MoveFileEx(from, to, windows.MOVEFILE_WRITE_THROUGH)
}
func removeTemp(dir *os.File, name string) error {
	return os.Remove(filepath.Join(dir.Name(), name))
}
