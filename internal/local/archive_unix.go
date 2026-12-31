//go:build darwin || linux

package local

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

func validArchiveName(path string) bool { return filepath.IsLocal(filepath.Base(path)) }
func openSource(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
}
func createPrivate(dir *os.File, name string) (*os.File, error) {
	fd, err := unix.Openat(int(dir.Fd()), name, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), filepath.Join(dir.Name(), name)), nil
}
func removeTemp(dir *os.File, name string) error {
	return unix.Unlinkat(int(dir.Fd()), name, 0)
}
