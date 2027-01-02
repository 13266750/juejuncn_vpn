package tun

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

func (n Native) inspect(ctx context.Context, target Target) Snapshot {
	if !windows.GetCurrentProcessToken().IsElevated() {
		return Snapshot{}
	}
	s := Snapshot{Elevated: true}
	s.DriverReady = driverReady()
	exe, err := os.Executable()
	s.Protected = err == nil && n.protected(ctx, exe, protectedPath)
	// Collect the network independently, even when an earlier check failed.
	// Discard an incoherent read instead of accepting a partial baseline.
	if a, ok := readNetwork(target); ok && ctx.Err() == nil {
		if b, ok := readNetwork(target); ok && a == b {
			s.Baseline, s.OtherTun = a.Baseline, a.OtherTun
		}
	}
	return s
}

// Query the existing driver only. A DLL on the search path, a stopped
// service or a device with the right display name does not suffice.
func driverReady() bool {
	manager, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return false
	}
	defer windows.CloseServiceHandle(manager)
	name, _ := windows.UTF16PtrFromString("Wintun")
	service, err := windows.OpenService(manager, name, windows.SERVICE_QUERY_STATUS|windows.SERVICE_QUERY_CONFIG)
	if err != nil {
		return false
	}
	defer windows.CloseServiceHandle(service)
	var status windows.SERVICE_STATUS
	if windows.QueryServiceStatus(service, &status) != nil ||
		status.ServiceType != windows.SERVICE_KERNEL_DRIVER || status.CurrentState != windows.SERVICE_RUNNING {
		return false
	}
	var buf [8192]byte
	config := (*windows.QUERY_SERVICE_CONFIG)(unsafe.Pointer(&buf[0]))
	var needed uint32
	if windows.QueryServiceConfig(service, config, uint32(len(buf)), &needed) != nil ||
		config.ServiceType != windows.SERVICE_KERNEL_DRIVER || config.BinaryPathName == nil {
		return false
	}
	root, err := windows.GetSystemWindowsDirectory()
	if err != nil {
		return false
	}
	path := driverPath(root, windows.UTF16PtrToString(config.BinaryPathName))
	return path != "" && protectedPath(path, false)
}

func driverPath(root, path string) string {
	const prefix = `\SystemRoot\`
	if len(path) >= len(prefix) && strings.EqualFold(path[:len(prefix)], prefix) {
		path = root + `\` + path[len(prefix):]
	}
	path = strings.TrimPrefix(path, `\??\`)
	if filepath.Clean(path) != path || !strings.EqualFold(filepath.Base(path), "wintun.sys") {
		return ""
	}
	system := filepath.Join(root, "System32")
	dir := filepath.Dir(path)
	if strings.EqualFold(dir, filepath.Join(system, "drivers")) ||
		(strings.EqualFold(filepath.Dir(dir), filepath.Join(system, "DriverStore", "FileRepository")) &&
			strings.HasPrefix(strings.ToLower(filepath.Base(dir)), "wintun.inf_")) {
		return path
	}
	return ""
}
