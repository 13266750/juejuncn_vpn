package sysproxy

import (
	"os"
	"runtime"
	"slices"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

type policySimulation struct {
	name   string
	value  uint64
	kind   uint32
	denied bool
}

func (k policySimulation) GetIntegerValue(name string) (uint64, uint32, error) {
	if k.denied {
		return 0, 0, os.ErrPermission
	}
	if k.name != name {
		return 0, 0, registry.ErrNotExist
	}
	if k.kind != registry.DWORD && k.kind != registry.QWORD {
		return 0, k.kind, registry.ErrUnexpectedType
	}
	return k.value, k.kind, nil
}

func (k policySimulation) GetValue(n string, _ []byte) (int, uint32, error) {
	if k.denied {
		return 0, 0, os.ErrPermission
	}
	if k.name == n {
		return 0, registry.SZ, nil
	}
	return 0, 0, registry.ErrNotExist
}

func TestWindowsPolicy(t *testing.T) {
	const perUser = "ProxySettingsPerUser"
	if keyLocked(policySimulation{}, true) || keyLocked(policySimulation{}, false) || keyLocked(policySimulation{name: perUser, value: 1, kind: registry.DWORD}, true) {
		t.Fatal("per-user or unset")
	}
	for _, k := range []policySimulation{
		{denied: true}, {name: perUser, kind: registry.DWORD}, {name: perUser, kind: registry.QWORD, value: 1},
		{name: "ProxyServer"}, {name: "AutoDetect"}, {name: "ProxyEnable"}, {name: "ProxyOverride"}, {name: "AutoConfigURL"},
	} {
		if !keyLocked(k, true) {
			t.Fatal("missed policy")
		}
	}
	for _, name := range []string{"Proxy", "AutoConfig", "ConnectionsTab"} {
		if keyLocked(policySimulation{name: name, kind: registry.DWORD}, false) {
			t.Fatal("disabled restriction", name)
		}
		for _, k := range []policySimulation{{name: name, kind: registry.SZ}, {name: name, kind: registry.DWORD, value: 1},
			{name: name, kind: registry.QWORD}, {denied: true}} {
			if !keyLocked(k, false) {
				t.Fatal("missed control panel restriction", name)
			}
		}
	}
}

func TestWindowsStoredPAC(t *testing.T) {
	for _, tc := range []struct {
		n     int
		kind  uint32
		first [2]byte
		err   error
		want  Code
	}{
		{0, 0, [2]byte{}, registry.ErrNotExist, ""},
		{0, registry.SZ, [2]byte{}, nil, ""},
		{2, registry.SZ, [2]byte{}, nil, ""},
		{2, registry.EXPAND_SZ, [2]byte{'x'}, nil, PACConfigured},
		{48, registry.SZ, [2]byte{}, registry.ErrShortBuffer, PACConfigured},
		{2, registry.BINARY, [2]byte{}, nil, ReadFailed},
		{0, 0, [2]byte{}, os.ErrPermission, ReadFailed},
	} {
		if got := storedPAC(tc.n, tc.kind, tc.first, tc.err); got != tc.want {
			t.Fatalf("stored PAC guard: got %s, want %s", got, tc.want)
		}
	}
}

func TestWindowsListAndNotifications(t *testing.T) {
	_, f, _, target := fixture(win)
	before := f.s
	after, _ := build(before, target)
	for _, s := range []snapshot{before, after} {
		for _, fail := range []uint32{0, perConnection, settingsChanged, refresh} {
			var calls []uint32
			set := func(key uint32, list *optionList, size uint32) bool {
				calls = append(calls, key)
				if key == perConnection {
					if list.connection != nil || list.count != 2 || uintptr(size) != unsafe.Sizeof(*list) || list.size != size {
						t.Fatal("unexpected connection")
					}
					opts := unsafe.Slice(list.options, list.count)
					if opts[0].key != proxyServer || opts[1].key != connFlags || opts[0].stringValue() != s.Items[0].Server {
						t.Fatal("unexpected options")
					}
					if *opts[1].number() != 1 && *opts[1].number() != 3 {
						t.Fatal("unexpected flags")
					}
				} else if list != nil || size != 0 {
					t.Fatal("notification arguments")
				}
				return key != fail
			}
			c := setOptions(change{field: connection, to: s.Items[0]}, set)
			expected := []uint32{perConnection, settingsChanged, refresh}
			if fail == perConnection {
				expected = expected[:1]
			}
			if !slices.Equal(calls, expected) || (c == "") != (fail == 0) {
				t.Fatal("set and refresh sequence")
			}
		}
	}
	if setOptions(change{field: mode}, nil) != WriteFailed {
		t.Fatal("wrong field")
	}
}

func TestWindowsQueryProjection(t *testing.T) {
	opts := make([]option, 6)
	*opts[0].number() = 3
	*opts[1].number() = 3
	p, _ := windows.UTF16PtrFromString("http=old.invalid:80")
	b, _ := windows.UTF16PtrFromString("localhost")
	*opts[2].ptr() = p
	*opts[3].ptr() = b
	s, c := readOptions(snapshot{Platform: win}, opts)
	if c != "" || len(s.Items) != 1 || s.Items[0].Server != explicit("http=old.invalid:80") || s.Items[0].Bypass != explicit("localhost") {
		t.Fatal("query fields")
	}
	*opts[4].ptr() = b
	if s, c = readOptions(snapshot{Platform: win}, opts); c != PACConfigured || len(s.Items) > 0 {
		t.Fatal("PAC guard")
	}
	*opts[4].ptr() = nil
	*opts[2].ptr() = b
	if _, c = readOptions(snapshot{Platform: win}, opts); c != Irreversible {
		t.Fatal("multi-protocol guard")
	}
	runtime.KeepAlive(p)
	runtime.KeepAlive(b)
}
