package tun

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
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
	observe := func(rows ...windows.MibIpForwardRow2) Snapshot {
		s, _ := networkSnapshot(Target{Name: "TEST-INTERFACE"}, a, rows)
		return s
	}
	base := observe(v4, v6)
	if !base.Baseline.Valid() || !base.OtherTun || base.OwnershipReady || base.Owner != "" || base.Proven != (Objects{}) {
		t.Fatal("alias must only identify a conflict")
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
