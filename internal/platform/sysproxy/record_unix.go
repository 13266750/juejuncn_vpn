//go:build linux || darwin

package sysproxy

import (
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

func lockFile(f *os.File) Code {
	err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	if errors.Is(err, unix.EWOULDBLOCK) {
		return Busy
	}
	if err != nil {
		return RecordFailed
	}
	return ""
}

func replace(from, to string, initial bool) error {
	if initial {
		if _, err := os.Lstat(to); !os.IsNotExist(err) {
			return os.ErrExist
		}
	}
	if err := os.Rename(from, to); err != nil {
		return err
	}
	return syncDir(filepath.Dir(to))
}
func syncDir(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}
