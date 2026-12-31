//go:build darwin || linux

package local

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"syscall"

	"golang.org/x/sys/unix"
)

func defaults() (Dirs, error) {
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return Dirs{}, ErrUnavailable
	}
	if runtime.GOOS == "darwin" {
		return layout(filepath.Join(home, "Library", "Application Support")), nil
	}
	return xdgDirs(home, os.Getenv), nil
}

func localVolume(string) bool { return true }

func lockName() (string, error) {
	// A terminal's process group is not a desktop session. Use a numeric
	// logind session when available, otherwise scope to the user's state.
	if runtime.GOOS == "linux" {
		if n, err := strconv.ParseUint(os.Getenv("XDG_SESSION_ID"), 10, 32); err == nil {
			return "ui-" + strconv.FormatUint(n, 10) + ".lock", nil
		}
	}
	return "ui.lock", nil
}

func mkdir(path string) error  { return os.Mkdir(path, 0700) }
func reparse(os.FileInfo) bool { return false }

func trusted(path string, info os.FileInfo, private bool) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return false
	}
	own := st.Uid == uint32(os.Geteuid())
	if private {
		return own && info.Mode().Perm()&0077 == 0 && (info.IsDir() || st.Nlink == 1)
	}
	return (own || st.Uid == 0) && info.Mode().Perm()&0022 == 0 && unix.Access(path, unix.X_OK) == nil
}

func tryLock(file *os.File) error {
	err := unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	if errors.Is(err, unix.EWOULDBLOCK) {
		return ErrLocked
	}
	if err != nil {
		return ErrUnavailable
	}
	return nil
}
