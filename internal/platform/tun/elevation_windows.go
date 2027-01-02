package tun

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc/mgr"
)

func (n Native) inspect(ctx context.Context, target Target) Snapshot {
	if !windows.GetCurrentProcessToken().IsElevated() {
		return Snapshot{}
	}
	s := Snapshot{Elevated: true, Driver: inspectDriver()}
	exe, err := os.Executable()
	s.Protected = err == nil && n.protected(ctx, exe, protectedPath) && protectedPath(n.StateRoot, true)
	// Collect the network independently, even when an earlier check failed.
	// Discard an incoherent read instead of accepting a partial baseline.
	if a, ok := readNetwork(target); ok && ctx.Err() == nil {
		if b, ok := readNetwork(target); ok && a == b {
			a.Elevated, a.Protected, a.Driver = s.Elevated, s.Protected, s.Driver
			return a
		}
	}
	return s
}

// Query the existing driver only. A DLL on the search path, a stopped
// service or a device with the right display name does not suffice.
func inspectDriver() DriverState {
	manager, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return DriverUnknown
	}
	defer windows.CloseServiceHandle(manager)
	name, _ := windows.UTF16PtrFromString("Wintun")
	service, err := windows.OpenService(manager, name, windows.SERVICE_QUERY_STATUS|windows.SERVICE_QUERY_CONFIG)
	if err == windows.ERROR_SERVICE_DOES_NOT_EXIST {
		return DriverAbsent
	}
	if err != nil {
		return DriverUnknown
	}
	defer windows.CloseServiceHandle(service)
	var status windows.SERVICE_STATUS
	if windows.QueryServiceStatus(service, &status) != nil {
		return DriverUnknown
	}
	root, err := windows.GetSystemWindowsDirectory()
	if err != nil {
		return DriverUnknown
	}
	existing := mgr.Service{Handle: service}
	return driverEvidence(status, existing.Config, root, inspectDriverImage)
}

func driverEvidence(status windows.SERVICE_STATUS, query func() (mgr.Config, error), root string, check func(string, string) pathProtection) DriverState {
	if status.ServiceType != windows.SERVICE_KERNEL_DRIVER {
		return DriverWrongType
	}
	if status.CurrentState != windows.SERVICE_RUNNING {
		return DriverInactive
	}
	config, err := query()
	if err != nil {
		return DriverUnknown
	}
	if config.ServiceType != windows.SERVICE_KERNEL_DRIVER {
		return DriverWrongType
	}
	path := driverPath(root, config.BinaryPathName)
	if path == "" {
		return DriverUntrusted
	}
	switch check(root, path) {
	case pathMultipleLinks:
		return DriverSharedImage
	case pathProtected:
		return DriverRunning
	default:
		return DriverUntrusted
	}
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
