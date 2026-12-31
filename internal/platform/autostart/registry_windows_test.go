package autostart

import (
	"encoding/binary"
	"os"
	"testing"
	"unicode/utf16"

	"golang.org/x/sys/windows/registry"
)

type fakeKey struct {
	data          []byte
	typ           uint32
	write, create bool
	closes, edits int
}

func (k *fakeKey) open(write, create bool) (runAccess, error) {
	k.write, k.create = write, create
	return k, nil
}
func (k *fakeKey) GetValue(n string, dst []byte) (int, uint32, error) {
	if n != name {
		return 0, 0, os.ErrInvalid
	}
	if k.data == nil {
		return 0, 0, registry.ErrNotExist
	}
	if len(k.data) > len(dst) {
		return 0, k.typ, registry.ErrShortBuffer
	}
	return copy(dst, k.data), k.typ, nil
}
func (k *fakeKey) SetStringValue(n, v string) error {
	if n != name || !k.write || !k.create {
		return os.ErrPermission
	}
	k.data = nil
	for _, c := range utf16.Encode([]rune(v + "\x00")) {
		k.data = binary.LittleEndian.AppendUint16(k.data, c)
	}
	k.typ = registry.SZ
	k.edits++
	return nil
}
func (k *fakeKey) DeleteValue(n string) error {
	if n != name || !k.write || k.create {
		return os.ErrPermission
	}
	k.data = nil
	k.edits++
	return nil
}
func (k *fakeKey) Close() error { k.closes++; return nil }

func TestRegistryAdapter(t *testing.T) {
	k := &fakeKey{}
	v := runValue{k.open}
	m := system(`C:\本地 UI\Test.exe`)
	m.entry = v
	if s, i := m.Status(); s.Present || i.Code != "" || k.write || k.create {
		t.Fatal("read-only access")
	}
	if s, i := m.Enable(); !s.Enabled || i.Code != "" || k.edits != 1 {
		t.Fatal("registry enable")
	}
	if v.install("another") == nil || v.remove("another") == nil || k.edits != 1 {
		t.Fatal("external change before mutation")
	}
	if s, i := m.Disable(); s.Present || i.Code != "" || k.edits != 2 || k.closes != 9 {
		t.Fatal("registry disable or key lifetime")
	}
	for _, data := range [][]byte{{1}, {1, 2}, make([]byte, 600)} {
		k.data = data
		if _, i := m.Disable(); i.Code != ExternalChange {
			t.Fatal("malformed value")
		}
	}
	k.typ = registry.EXPAND_SZ
	k.data = []byte{0, 0}
	if _, i := m.Enable(); i.Code != ExternalChange || k.edits != 2 {
		t.Fatal("foreign type")
	}
	v.open = func(bool, bool) (runAccess, error) { return nil, registry.ErrNotExist }
	if _, found, err := v.read(); err != nil || found {
		t.Fatal("missing Run key")
	}
	v.open = func(bool, bool) (runAccess, error) { return nil, os.ErrPermission }
	if _, _, err := v.read(); err == nil || v.install("x") == nil || v.remove("x") == nil {
		t.Fatal("permission failure")
	}
}
