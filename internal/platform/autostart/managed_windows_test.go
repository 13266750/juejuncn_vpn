package autostart

import (
	"os"
	"testing"
)

func TestManagedLoginDeniedAndSpoofedRunValue(t *testing.T) {
	key := &fakeKey{}
	m := system(`C:\Application\Desktop.exe`)
	m.entry = runValue{open: func(write, create bool) (runAccess, error) {
		if write {
			return nil, os.ErrPermission
		}
		return key.open(write, create)
	}}
	if s, i := m.Enable(); s.Enabled || i.Code != RegisterFailed || key.edits != 0 {
		t.Fatal("write denied but registration reported enabled")
	}
	if err := (runValue{key.open}).install(m.expected + " --connect"); err != nil {
		t.Fatal("synthetic foreign value")
	}
	for _, op := range []func() (State, Issue){m.Status, m.Enable, m.Disable} {
		if s, i := op(); !s.Present || s.Enabled || i.Code != ExternalChange || key.edits != 1 {
			t.Fatal("accepted or replaced altered command line")
		}
	}
	key.data = nil
	if err := (runValue{key.open}).install(m.expected); err != nil {
		t.Fatal("synthetic current value")
	}
	if s, i := m.Disable(); !s.Enabled || i.Code != UnregisterFailed || key.edits != 2 {
		t.Fatal("write denied but registration reported removed")
	}
}
