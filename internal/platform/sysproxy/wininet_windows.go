package sysproxy

import (
	"errors"
	"os"
	"runtime"
	"strconv"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var (
	wininet     = windows.NewLazySystemDLL("wininet.dll")
	queryOption = wininet.NewProc("InternetQueryOptionW")
	setOption   = wininet.NewProc("InternetSetOptionW")
	globalFree  = windows.NewLazySystemDLL("kernel32.dll").NewProc("GlobalFree")
	flushKey    = windows.NewLazySystemDLL("advapi32.dll").NewProc("RegFlushKey")
)

const (
	perConnection   = 75
	settingsChanged = 39
	refresh         = 37
	connFlags       = 1
	proxyServer     = 2
	proxyBypass     = 3
	autoURL         = 4
	discoveryFlags  = 5
	flagsUI         = 10
	proxyPAC        = 4
	proxyDetect     = 8
	alwaysDetect    = 2
	migrated        = 8
)

// INTERNET_PER_CONN_OPTIONW has a DWORD selector and a union of DWORD,
// LPWSTR and FILETIME. The union is eight bytes on both ABIs, aligned as a
// pointer. Do not use a Go pointer field for the overlapping numeric flags.
type option struct {
	key  uint32
	data [8 / unsafe.Sizeof(uintptr(0))]uintptr
}

func (o *option) number() *uint32 { return (*uint32)(unsafe.Pointer(&o.data[0])) }
func (o *option) ptr() **uint16   { return (**uint16)(unsafe.Pointer(&o.data[0])) }
func (o *option) stringValue() value {
	p := *o.ptr()
	if p == nil {
		return value{}
	}
	return explicit(windows.UTF16PtrToString(p))
}

type optionList struct {
	size          uint32
	connection    *uint16 // nil always means the current user's default LAN connection
	count, failed uint32
	options       *option
}

func newList(opts []option) optionList {
	return optionList{size: uint32(unsafe.Sizeof(optionList{})), count: uint32(len(opts)), options: &opts[0]}
}

type winBackend struct{}

func systemBackend() backend                  { return winBackend{} }
func (winBackend) kind() string               { return win }
func (winBackend) services() ([]string, Code) { return nil, "" }

func policyLocked() bool {
	const internet = `Software\Policies\Microsoft\Windows\CurrentVersion\Internet Settings`
	const control = `Software\Policies\Microsoft\Internet Explorer\Control Panel`
	for _, root := range []registry.Key{registry.LOCAL_MACHINE, registry.CURRENT_USER} {
		for _, path := range []string{internet, control} {
			k, err := registry.OpenKey(root, path, registry.QUERY_VALUE)
			if errors.Is(err, registry.ErrNotExist) {
				continue
			}
			if err != nil {
				return true
			}
			locked := keyLocked(k, path == internet)
			k.Close()
			if locked {
				return true
			}
		}
	}
	return false
}

type policyKey interface {
	GetIntegerValue(string) (uint64, uint32, error)
	GetValue(string, []byte) (int, uint32, error)
}

func keyLocked(k policyKey, settings bool) bool {
	if !settings {
		// Control Panel values are restrictions. A disabled restriction is
		// different from a policy that prescribes an actual proxy setting.
		for _, name := range []string{"Proxy", "AutoConfig", "ConnectionsTab"} {
			if !policyAllows(k, name, 0) {
				return true
			}
		}
		return false
	}
	if !policyAllows(k, "ProxySettingsPerUser", 1) {
		return true
	}
	for _, n := range []string{"ProxyEnable", "ProxyServer", "ProxyOverride", "AutoConfigURL", "AutoDetect"} {
		if _, _, err := k.GetValue(n, nil); !errors.Is(err, registry.ErrNotExist) {
			return true
		}
	}
	return false
}

func policyAllows(k policyKey, name string, allowed uint64) bool {
	v, kind, err := k.GetIntegerValue(name)
	return errors.Is(err, registry.ErrNotExist) || err == nil && kind == registry.DWORD && v == allowed
}

const userInternetSettings = `Software\Microsoft\Windows\CurrentVersion\Internet Settings`

// RegFlushKey persists the entire containing hive, including Connections.
// Use it only at transaction boundaries, never on status reads.
func (winBackend) flushSettings() Code {
	k, err := registry.OpenKey(registry.CURRENT_USER, userInternetSettings, registry.QUERY_VALUE)
	if err != nil {
		return WriteFailed
	}
	defer k.Close()
	if flushKey.Find() != nil {
		return UnsupportedPlatform
	}
	if status, _, _ := flushKey.Call(uintptr(k)); status != 0 {
		return WriteFailed
	}
	return ""
}

// A script saved by another settings writer can exist before WinINet's
// connection flags or cached options reflect it. Never copy its URL into a
// snapshot, even when the script is currently disabled.
func registryGuard() Code {
	if policyLocked() {
		return PolicyLocked
	}
	k, err := registry.OpenKey(registry.CURRENT_USER, userInternetSettings, registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return ""
	}
	if err != nil {
		return ReadFailed
	}
	defer k.Close()
	var first [2]byte // sufficient for an empty UTF-16 string
	n, kind, err := k.GetValue("AutoConfigURL", first[:])
	return storedPAC(n, kind, first, err)
}

func storedPAC(n int, kind uint32, first [2]byte, err error) Code {
	if errors.Is(err, registry.ErrNotExist) {
		return ""
	}
	if errors.Is(err, registry.ErrShortBuffer) {
		return PACConfigured
	}
	if err != nil || kind != registry.SZ && kind != registry.EXPAND_SZ || n%2 != 0 {
		return ReadFailed
	}
	if n > 2 || first != [2]byte{} {
		return PACConfigured
	}
	return ""
}

func winOwner() ([16]byte, Code) {
	var sid uint32
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil || windows.ProcessIdToSessionId(uint32(os.Getpid()), &sid) != nil || sid == 0 {
		return [16]byte{}, NoSession
	}
	return identity(user.User.Sid.String(), strconv.FormatUint(uint64(sid), 10)), ""
}

func (winBackend) read(_ []string) (snapshot, Code) {
	s := snapshot{Platform: win}
	owner, c := winOwner()
	if c != "" {
		return s, c
	}
	s.Owner = owner
	if c := registryGuard(); c != "" {
		return s, c
	}
	opts := []option{{key: flagsUI}, {key: connFlags}, {key: proxyServer}, {key: proxyBypass}, {key: autoURL}, {key: discoveryFlags}}
	list := newList(opts)
	n := list.size
	if queryOption.Find() != nil || globalFree.Find() != nil {
		return s, UnsupportedPlatform
	}
	ok, _, _ := queryOption.Call(0, perConnection, uintptr(unsafe.Pointer(&list)), uintptr(unsafe.Pointer(&n)))
	// WinINet allocates returned strings, including on some partial failures.
	defer func() {
		for i := 2; i <= 4; i++ {
			if p := *opts[i].ptr(); p != nil {
				globalFree.Call(uintptr(unsafe.Pointer(p)))
			}
		}
		runtime.KeepAlive(opts)
	}()
	if ok == 0 || n != list.size || list.count != uint32(len(opts)) {
		return s, ReadFailed
	}
	return readOptions(s, opts)
}
func readOptions(s snapshot, opts []option) (snapshot, Code) {
	ui, flags, auto := *opts[0].number(), *opts[1].number(), *opts[5].number()
	if c := winFlags(ui, flags, auto, opts[4].stringValue().Text != ""); c != "" {
		return s, c
	}
	e := entry{Mode: explicit(strconv.Itoa(int(ui))), Server: opts[2].stringValue(), Bypass: opts[3].stringValue()}
	if c := winServer(e.Server.Text); c != "" {
		return s, c
	}
	s.Items = []entry{e}
	return s, ""
}

func winFlags(ui, flags, auto uint32, pac bool) Code {
	if pac || (ui|flags)&proxyPAC != 0 {
		return PACConfigured
	}
	if (ui|flags)&proxyDetect != 0 || auto&(alwaysDetect|migrated) != 0 {
		return UnsupportedAutoAuth
	}
	if ui != flags || ui == 0 || ui & ^uint32(3) != 0 {
		return Irreversible
	}
	return ""
}

func (winBackend) write(ch change) Code {
	if c := registryGuard(); c != "" {
		return c
	}
	if setOption.Find() != nil {
		return UnsupportedPlatform
	}
	return setOptions(ch, func(key uint32, list *optionList, size uint32) bool {
		ok, _, _ := setOption.Call(0, uintptr(key), uintptr(unsafe.Pointer(list)), uintptr(size))
		return ok != 0
	})
}

func setOptions(ch change, set func(uint32, *optionList, uint32) bool) Code {
	if ch.index != 0 || ch.field != connection || winServer(ch.to.Server.Text) != "" {
		return WriteFailed
	}
	opts := []option{{key: proxyServer}, {key: connFlags}}
	flags, err := strconv.ParseUint(ch.to.Mode.Text, 10, 32)
	if err != nil || flags < 1 || flags > 3 {
		return WriteFailed
	}
	*opts[1].number() = uint32(flags)
	var pins runtime.Pinner
	defer pins.Unpin()
	if ch.to.Server.Set {
		p, err := windows.UTF16PtrFromString(ch.to.Server.Text)
		if err != nil {
			return WriteFailed
		}
		pins.Pin(p)
		*opts[0].ptr() = p
	}
	list := newList(opts)
	ok := set(perConnection, &list, list.size)
	runtime.KeepAlive(opts)
	if !ok {
		return WriteFailed
	}
	changed := set(settingsChanged, nil, 0)
	refreshed := set(refresh, nil, 0)
	if !changed || !refreshed {
		return WriteFailed
	}
	return ""
}
