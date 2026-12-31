package sysproxy

import (
	"golang.org/x/sys/windows"
	"testing"
	"unsafe"
)

func TestWindowsOptionABI(t *testing.T) {
	var o option
	var l optionList
	ptr := unsafe.Sizeof(uintptr(0))
	if unsafe.Offsetof(o.data) != ptr || unsafe.Sizeof(o) != ptr+8 || unsafe.Offsetof(l.connection) != ptr || unsafe.Offsetof(l.options) != 2*ptr+8 || unsafe.Sizeof(l) != 3*ptr+8 {
		t.Fatal("WinINet layout")
	}
	if o.stringValue().Set {
		t.Fatal("nil must stay absent")
	}
	empty, _ := windows.UTF16PtrFromString("")
	*o.ptr() = empty
	if o.stringValue() != explicit("") {
		t.Fatal("explicit empty option")
	}
	*o.number() = 3
	if *o.number() != 3 {
		t.Fatal("numeric flags")
	}
}
func TestWindowsFlags(t *testing.T) {
	for _, tc := range []struct {
		ui, f, a uint32
		pac      bool
		want     Code
	}{
		{1, 1, 0, false, ""}, {3, 3, 4, false, ""}, {2, 2, 0, false, ""}, {1, 1, 0, true, PACConfigured},
		{5, 1, 0, false, PACConfigured}, {1, 9, 0, false, UnsupportedAutoAuth}, {1, 1, 2, false, UnsupportedAutoAuth},
		{1, 1, 8, false, UnsupportedAutoAuth}, {1, 3, 0, false, Irreversible}, {16, 16, 0, false, Irreversible},
	} {
		if winFlags(tc.ui, tc.f, tc.a, tc.pac) != tc.want {
			t.Fatal("unsafe flag classification")
		}
	}
}
