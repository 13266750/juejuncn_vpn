package tun

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc/mgr"
)

func TestProtectedEvidence(t *testing.T) {
	for _, tc := range []struct {
		sddl string
		ok   bool
	}{
		{"O:SYD:(A;;FA;;;SY)(A;;FR;;;BU)", true},
		{"O:BAD:(A;;FA;;;BA)(A;;FW;;;BU)", false},
		{"O:BUD:(A;;FA;;;SY)", false},
		{"O:SYD:(A;;0x40;;;AU)", false}, // parent can delete a child
		{"O:SYD:(A;;WD;;;BU)", false},
		{"O:SYD:NO_ACCESS_CONTROL", false},
	} {
		sd, err := windows.SecurityDescriptorFromString(tc.sddl)
		if err != nil || protectedACL(sd, false) != tc.ok {
			t.Errorf("unexpected synthetic ACL result for %s", tc.sddl)
		}
	}

	root := t.TempDir()
	input := filepath.Join(root, "runtime", "config.json")
	for _, dir := range []string{"catalog", "runtime"} {
		if err := os.Mkdir(filepath.Join(root, dir), 0700); err != nil {
			t.Fatal("fixture directory")
		}
	}
	if os.WriteFile(input, nil, 0600) != nil {
		t.Fatal("fixture input")
	}
	n := Native{ManagedRoot: root, CheckCore: func(ctx context.Context, check func(string) bool) bool {
		return check("core") && check("dependency")
	}}
	for _, unsafePath := range []string{"host", "core", "dependency", input, filepath.Dir(input), ""} {
		ok := n.protected(t.Context(), "host", func(path string, dir bool) bool {
			return path != unsafePath
		})
		if ok != (unsafePath == "") {
			t.Error("replaceable resource or missing positive control")
		}
	}
	for _, files := range [][]string{nil, {""}, {"rejected", "core"}} {
		n.CheckCore = func(ctx context.Context, check func(string) bool) bool {
			for _, file := range files {
				check(file)
			}
			return true
		}
		if n.protected(t.Context(), "host", func(path string, dir bool) bool { return path != "rejected" }) {
			t.Error("accepted incomplete core inventory")
		}
	}
}

func TestDriverImageEvidence(t *testing.T) {
	const root = `C:\Windows`
	if driverPath(root, `\SystemRoot\System32\drivers\wintun.sys`) == "" ||
		driverPath(root, `\??\C:\Windows\System32\DriverStore\FileRepository\wintun.inf_amd64_test\wintun.sys`) == "" {
		t.Fatal("expected system driver location")
	}
	for _, path := range []string{"", "wintun.sys", `C:\Temp\wintun.sys`, `\SystemRoot\System32\drivers\..\wintun.sys`, `\SystemRoot\System32\drivers\other.sys`} {
		if driverPath(root, path) != "" {
			t.Error("unverified driver location")
		}
	}
}

func TestDriverImageHardLinks(t *testing.T) {
	dir := t.TempDir()
	file, alias := filepath.Join(dir, "sample.sys"), filepath.Join(dir, "second.sys")
	if err := os.WriteFile(file, nil, 0600); err != nil {
		t.Fatal("create test file")
	}
	if err := os.Link(file, alias); err != nil {
		t.Fatal("create test hard link")
	}
	for _, name := range []string{file, alias} {
		if protectedEntry(name, false, false) != pathMultipleLinks || protectedPath(name, false) {
			t.Fatal("both names must fail the single-link check")
		}
	}
	if err := os.Remove(alias); err != nil || protectedEntry(file, false, false) == pathMultipleLinks {
		t.Fatal("stale link count")
	}
}

func TestDriverState(t *testing.T) {
	const root = `C:\Windows`
	const image = `\SystemRoot\System32\drivers\wintun.sys`
	const kernel = windows.SERVICE_KERNEL_DRIVER
	const running = windows.SERVICE_RUNNING
	for _, tc := range []struct {
		kind, state, configKind uint32
		path                    string
		queryErr                error
		protection              pathProtection
		want                    DriverState
	}{
		{kernel, running, kernel, image, nil, pathProtected, DriverRunning},
		{kernel, windows.SERVICE_STOPPED, kernel, image, nil, pathProtected, DriverInactive},
		{kernel, windows.SERVICE_START_PENDING, kernel, image, nil, pathProtected, DriverInactive},
		{0, running, kernel, image, nil, pathProtected, DriverWrongType},
		{kernel, running, 0, image, nil, pathProtected, DriverWrongType},
		{kernel, running, kernel, image, windows.ERROR_ACCESS_DENIED, pathProtected, DriverUnknown},
		{kernel, running, kernel, "", nil, pathProtected, DriverUntrusted},
		{kernel, running, kernel, image, nil, pathUnverified, DriverUntrusted},
		{kernel, running, kernel, image, nil, pathMissing, DriverUntrusted},
		{kernel, running, kernel, image, nil, pathMultipleLinks, DriverSharedImage},
		{kernel, running, kernel, image, nil, pathProtection(255), DriverUntrusted},
	} {
		status := windows.SERVICE_STATUS{ServiceType: tc.kind, CurrentState: tc.state}
		query := func() (mgr.Config, error) {
			if tc.kind != kernel || tc.state != running {
				t.Fatal("queried configuration of an inactive or unrelated service")
			}
			return mgr.Config{ServiceType: tc.configKind, BinaryPathName: tc.path}, tc.queryErr
		}
		check := func(systemRoot, p string) pathProtection {
			if systemRoot != root || p != `C:\Windows\System32\drivers\wintun.sys` {
				t.Fatal("unexpected driver image path")
			}
			return tc.protection
		}
		if got := driverEvidence(status, query, root, check); got != tc.want {
			t.Errorf("driver state %q, want %q", got, tc.want)
		}
	}
}

func TestNetworkEvidence(t *testing.T) {
	// All rows and resolver addresses are synthetic. Never invoke the OS
	// enumerators or the real service manager in this test.
	server := func(last byte) *windows.IpAdapterDnsServerAdapter {
		addr := &syscall.RawSockaddrAny{}
		v := (*syscall.RawSockaddrInet4)(unsafe.Pointer(addr))
		v.Family, v.Addr = windows.AF_INET, [4]byte{192, 0, 2, last}
		return &windows.IpAdapterDnsServerAdapter{Address: windows.SocketAddress{Sockaddr: addr, SockaddrLength: int32(unsafe.Sizeof(*v))}}
	}
	one, two := server(1), server(2)
	one.Next = two
	name, _ := windows.BytePtrFromString("synthetic")
	alias, _ := windows.UTF16PtrFromString("test-interface")
	a := &windows.IpAdapterAddresses{Luid: 3, IfIndex: 4, Ipv6IfIndex: 5, AdapterName: name,
		FriendlyName: alias, OperStatus: windows.IfOperStatusUp, IfType: windows.IF_TYPE_ETHERNET_CSMACD, FirstDnsServerAddress: one}
	row := func(family uint16, index uint32) windows.MibIpForwardRow2 {
		ip := windows.RawSockaddrInet{Family: family}
		return windows.MibIpForwardRow2{InterfaceLuid: a.Luid, InterfaceIndex: index, ValidLifetime: 30,
			NextHop: ip, DestinationPrefix: windows.IpAddressPrefix{Prefix: ip}}
	}
	v4, v6 := row(windows.AF_INET, 4), row(windows.AF_INET6, 5)
	best := func(dst windows.Sockaddr, index *uint32) error {
		switch dst.(type) {
		case *windows.SockaddrInet4:
			*index = a.IfIndex
		case *windows.SockaddrInet6:
			*index = a.Ipv6IfIndex
		default:
			t.Fatal("unexpected address family")
		}
		return nil
	}
	observe := func(rows ...windows.MibIpForwardRow2) Snapshot {
		s, _ := networkSnapshot(Target{Name: "TEST-INTERFACE"}, a, rows, best)
		return s
	}
	base := observe(v4, v6)
	both := Observation{Default4: true, Default6: true, Candidate: true, Up: true, DNS: true,
		Route4: true, Route6: true, Chosen4: true, Chosen6: true}
	if !base.Baseline.Valid() || !base.OtherTun || base.Observed != both || base.OwnershipReady || base.Owner != "" ||
		base.Present != (Objects{}) || base.Proven != (Objects{}) || base.Traffic != (TrafficProof{}) {
		t.Fatal("matching both route lookups must never attest to ownership or traffic")
	}
	if o := observe(v4).Observed; !o.Chosen4 || o.Default6 || o.Route6 || o.Chosen6 {
		t.Fatal("missing IPv6 evidence was inferred")
	}
	miss, _ := networkSnapshot(Target{Name: "other"}, a, []windows.MibIpForwardRow2{v4, v6}, nil)
	if miss.OtherTun || miss.Observed != (Observation{Default4: true, Default6: true}) {
		t.Fatal("unrelated interface counted as a candidate")
	}
	changed, _ := networkSnapshot(Target{Name: "test-interface"}, a, []windows.MibIpForwardRow2{v4, v6},
		func(dst windows.Sockaddr, index *uint32) error {
			*index = a.IfIndex
			if _, ok := dst.(*windows.SockaddrInet4); ok {
				return windows.ERROR_NOT_FOUND
			}
			return nil
		})
	if changed.Observed.Chosen4 || changed.Observed.Chosen6 || changed.Baseline != base.Baseline {
		t.Fatal("failed lookup or wrong family index counted as selected")
	}
	v4.Age++
	v4.ValidLifetime--
	if observe(v6, v4) != base || observe(v4, v4).Baseline.Valid() || observe().Baseline.Valid() {
		t.Fatal("unstable or ambiguous default route")
	}
	v6.Metric++
	if observe(v4, v6).Baseline.Routes == base.Baseline.Routes {
		t.Fatal("IPv6 route change missed")
	}
	one.Next, two.Next, a.FirstDnsServerAddress = nil, one, two
	if observe(v4, v6).Baseline.DNS == base.Baseline.DNS {
		t.Fatal("resolver precedence change missed")
	}
	a.FirstDnsServerAddress = nil
	if observe(v4, v6).Baseline.Valid() {
		t.Fatal("missing resolver evidence")
	}
}
