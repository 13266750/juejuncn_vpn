//go:build darwin || linux

package corestore

import (
	"errors"
	"os"
	"syscall"
)

func createStore(path string) error { return os.Mkdir(path, 0700) }

func platformCode(err error) Code {
	if errors.Is(err, syscall.EBUSY) || errors.Is(err, syscall.ETXTBSY) {
		return InUse
	}
	return StorageFailed
}
