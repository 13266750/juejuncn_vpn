package autostart

import (
	"encoding/binary"
	"errors"
	"os"
	"unicode/utf16"

	"golang.org/x/sys/windows/registry"
)

const runKey = `Software\Microsoft\Windows\CurrentVersion\Run`

type runAccess interface {
	GetValue(string, []byte) (int, uint32, error)
	SetStringValue(string, string) error
	DeleteValue(string) error
	Close() error
}

type runValue struct {
	open func(write, create bool) (runAccess, error)
}

func openRun(write, create bool) (runAccess, error) {
	access := uint32(registry.QUERY_VALUE)
	if write {
		access |= registry.SET_VALUE
	}
	if create {
		key, _, err := registry.CreateKey(registry.CURRENT_USER, runKey, access)
		return key, err
	}
	return registry.OpenKey(registry.CURRENT_USER, runKey, access)
}

func system(exe string) *Manager {
	return &Manager{entry: runValue{openRun}, expected: windowsCommand(exe)}
}

func (v runValue) read() (string, bool, error) {
	key, err := v.open(false, false)
	if errors.Is(err, registry.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	defer key.Close()
	return readRun(key)
}

func readRun(key runAccess) (string, bool, error) {
	var data [524]byte
	n, typ, err := key.GetValue(name, data[:])
	if errors.Is(err, registry.ErrNotExist) {
		return "", false, nil
	}
	if errors.Is(err, registry.ErrShortBuffer) || err == nil && (typ != registry.SZ || n < 2 || n%2 != 0) {
		return "", true, nil
	}
	if err != nil {
		return "", false, err
	}
	chars := make([]uint16, n/2)
	for i := range chars {
		chars[i] = binary.LittleEndian.Uint16(data[i*2:])
	}
	if chars[len(chars)-1] != 0 {
		return "", true, nil
	}
	return string(utf16.Decode(chars[:len(chars)-1])), true, nil
}
func (v runValue) install(content string) error {
	key, err := v.open(true, true)
	if err != nil {
		return err
	}
	defer key.Close()
	if _, exists, err := readRun(key); err != nil || exists {
		return os.ErrExist
	}
	return key.SetStringValue(name, content)
}
func (v runValue) remove(expected string) error {
	key, err := v.open(true, false)
	if err != nil {
		return err
	}
	defer key.Close()
	current, found, err := readRun(key)
	if err != nil || !found || current != expected {
		return os.ErrPermission
	}
	return key.DeleteValue(name)
}
