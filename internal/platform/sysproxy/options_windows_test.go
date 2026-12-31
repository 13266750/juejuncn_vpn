package sysproxy

import (
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"os"
	"runtime"
	"slices"
	"testing"
	"unsafe"
)

type policySimulation struct {
	perUser uint64
	kind    uint32
	denied  bool
	name    string
}

func (k policySimulation) GetIntegerValue(string) (uint64, uint32, error) {
	if k.denied {
		return 0, 0, os.ErrPermission
	}
	if k.kind == 0 {
		return 0, 0, registry.ErrNotExist
	}
	return k.perUser, k.kind, nil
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
	if keyLocked(policySimulation{}, true) || keyLocked(policySimulation{}, false) || keyLocked(policySimulation{perUser: 1, kind: registry.DWORD}, true) {
		t.Fatal("per-user or unset")
	}
	for _, k := range []policySimulation{{denied: true}, {kind: registry.DWORD}, {kind: registry.QWORD, perUser: 1}, {name: "ProxyServer"}, {name: "AutoDetect"}, {name: "ProxyEnable"}} {
		if !keyLocked(k, true) {
			t.Fatal("missed policy")
		}
	}
	if !keyLocked(policySimulation{name: "Proxy"}, false) {
		t.Fatal("control panel restriction")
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
