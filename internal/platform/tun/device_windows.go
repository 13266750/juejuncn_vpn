package tun

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// A software device may be recreated with the same requested GUID. Pin its
// PnP instance and last arrival as well as the network-layer identities.
type wintunDevice struct {
	set            windows.DevInfo
	info           *windows.DevInfoData
	guid, instance string
}

var getDeviceProperty = windows.NewLazySystemDLL("setupapi.dll").NewProc("SetupDiGetDevicePropertyW")

func readDevice(set windows.DevInfo, info *windows.DevInfoData) (*wintunDevice, error) {
	id, err := set.DeviceInstanceID(info)
	if err != nil || id == "" {
		return nil, windows.ERROR_INVALID_DATA
	}
	h, err := set.OpenDevRegKey(info, windows.DICS_FLAG_GLOBAL, 0, windows.DIREG_DRV, windows.KEY_QUERY_VALUE)
	if err != nil {
		return nil, err
	}
	key := registry.Key(h)
	defer key.Close()
	guid, _, err := key.GetStringValue("NetCfgInstanceId")
	if err != nil {
		return nil, err
	}
	if _, err = windows.GUIDFromString(guid); err != nil {
		return nil, err
	}
	// DEVPKEY_Device_LastArrivalDate (DEVPROP_TYPE_FILETIME).
	arrival := windows.DEVPROPKEY{FmtID: windows.DEVPROPGUID{Data1: 0x83da6326, Data2: 0x97a6, Data3: 0x4088, Data4: [8]byte{0x94, 0x53, 0xa1, 0x92, 0x3f, 0x57, 0x3b, 0x29}}, PID: 102}
	var date uint64
	var kind, size uint32
	ok, _, _ := getDeviceProperty.Call(uintptr(set), uintptr(unsafe.Pointer(info)), uintptr(unsafe.Pointer(&arrival)), uintptr(unsafe.Pointer(&kind)), uintptr(unsafe.Pointer(&date)), 8, uintptr(unsafe.Pointer(&size)), 0)
	if ok == 0 || kind != 16 || size != 8 || date == 0 {
		return nil, windows.ERROR_INVALID_DATA
	}
	return &wintunDevice{set, info, guid, fmt.Sprintf("%s/%d", id, date)}, nil
}

// Include disconnected Wintun devices even if IP Helper cannot see them.
// Never select a device by friendly name or enumerate for bulk removal.
func openWintun(guid string) (*wintunDevice, error) {
	class := windows.GUID{Data1: 0x4d36e972, Data2: 0xe325, Data3: 0x11ce, Data4: [8]byte{0xbf, 0xc1, 0x08, 0, 0x2b, 0xe1, 0x03, 0x18}}
	flags := windows.DIGCF_PRESENT
	if guid != "" {
		flags = 0
	}
	set, err := windows.SetupDiGetClassDevsEx(&class, "", 0, flags, 0, "")
	if err != nil {
		return nil, err
	}
	keep := false
	defer func() {
		if !keep {
			set.Close()
		}
	}()
	var found *wintunDevice
	for i := 0; ; i++ {
		info, err := set.EnumDeviceInfo(i)
		if err == windows.ERROR_NO_MORE_ITEMS {
			keep = found != nil
			return found, nil
		}
		if err != nil {
			return nil, err
		}
		service, err := set.DeviceRegistryProperty(info, windows.SPDRP_SERVICE)
		if err == windows.ERROR_INVALID_DATA {
			continue
		}
		if err != nil {
			return nil, err
		}
		name, ok := service.(string)
		if !ok {
			return nil, windows.ERROR_INVALID_DATA
		}
		if !strings.EqualFold(name, "Wintun") {
			continue
		}
		d, err := readDevice(set, info)
		if err != nil {
			return nil, err
		}
		if guid != "" && !strings.EqualFold(guid, d.guid) {
			continue
		}
		if found != nil {
			return nil, windows.ERROR_DUP_NAME
		}
		found = d
	}
}

func (n Native) RemoveOwned(ctx context.Context, target Target, expected Snapshot) error {
	if !expected.removable(target) {
		return errors.ErrUnsupported
	}
	d, err := openWintun(expected.device.guid)
	if err != nil || d == nil {
		return errors.ErrUnsupported
	}
	defer d.set.Close()
	if d.instance != expected.device.instance || !strings.EqualFold(d.guid, expected.device.guid) {
		return errors.ErrUnsupported
	}
	// DIF_REMOVE targets one device instance. Windows retires its interface-
	// scoped DNS and route rows with it. Never flush a route table or reset DNS.
	fresh, err := n.Inspect(ctx, target, "")
	if err != nil || fresh != expected || ctx.Err() != nil {
		return errors.ErrUnsupported
	}
	return d.set.CallClassInstaller(windows.DIF_REMOVE, d.info)
}

func (s Snapshot) removable(t Target) bool {
	return t.valid() && s.ready() && s.Observed.Candidate && !s.Observed.Up && s.device.instance != "" &&
		s.CreatorGeneration == "" && s.Traffic == (TrafficProof{}) && s.Present.Interface != 0 && s.Proves(t.Operation, t.Recorded)
}
