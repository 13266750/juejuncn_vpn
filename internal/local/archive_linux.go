package local

import (
	"os"

	"golang.org/x/sys/unix"
)

func publishArchive(dir *os.File, name, target string) error {
	fd := int(dir.Fd())
	return unix.Renameat2(fd, name, fd, target, unix.RENAME_NOREPLACE)
}
