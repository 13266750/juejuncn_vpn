package tun

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Keep only stable change markers. No address, server or adapter name
// crosses the platform boundary, and no digest serves as ownership proof.
func marker(records []string) uint64 {
	slices.Sort(records)
	h := sha256.New()
	for _, record := range records {
		fmt.Fprintf(h, "%d:%s", len(record), record)
	}
	return binary.LittleEndian.Uint64(h.Sum(nil))
}

func readNetwork(target Target) (Snapshot, bool) {
	const flags = windows.GAA_FLAG_INCLUDE_ALL_INTERFACES | windows.GAA_FLAG_SKIP_ANYCAST |
		windows.GAA_FLAG_SKIP_MULTICAST
	size := uint32(15 << 10)
	var first *windows.IpAdapterAddresses
	for tries := 0; tries < 3 && size <= 4<<20; tries++ {
		buf := make([]byte, size)
		p := (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0]))
		err := windows.GetAdaptersAddresses(windows.AF_UNSPEC, flags, 0, p, &size)
		if err == windows.ERROR_BUFFER_OVERFLOW && size > uint32(len(buf)) {
			continue
		}
		if err != nil {
			return Snapshot{}, false
		}
		first = p
		break
	}
	var table *windows.MibIpForwardTable2
	if first == nil || windows.GetIpForwardTable2(windows.AF_UNSPEC, &table) != nil || table == nil {
		return Snapshot{}, false
	}
	defer windows.FreeMibTable(unsafe.Pointer(table))
	s, ok := networkSnapshot(target, first, table.Rows(), windows.GetBestInterfaceEx)
	if !ok || !target.valid() {
		return s, ok
	}
	device, err := openWintun("")
	if err == nil && device == nil && s.Observed.Candidate && !s.Observed.Up && target.Recorded.Complete() {
		device, err = openWintun(s.device.guid)
	}
	if err != nil {
		return Snapshot{}, false
	}
	if device != nil {
		defer device.set.Close()
	}
	if device == nil && !s.Observed.Candidate {
		return s, true
	}
	if device == nil || !strings.EqualFold(device.guid, s.device.guid) {
		s.OtherTun = true
		return s, true
	}
	s.device.instance = device.instance
	if s.Present.Interface != 0 {
		s.Present.Interface = marker([]string{device.instance, fmt.Sprint(s.Present.Interface)})
	}
	return s, true
}

func routeAddress(raw *windows.RawSockaddrInet) (netip.Addr, uint32) {
	switch raw.Family {
	case windows.AF_INET:
		return netip.AddrFrom4((*windows.RawSockaddrInet4)(unsafe.Pointer(raw)).Addr), 0
	case windows.AF_INET6:
		v := (*windows.RawSockaddrInet6)(unsafe.Pointer(raw))
		return netip.AddrFrom16(v.Addr), v.Scope_id
	default:
		return netip.Addr{}, 0
	}
}

func validTunAddresses(addrs []string) bool {
	if !slices.Contains(addrs, "172.19.0.1/30") || !slices.Contains(addrs, "fdfe:dcba:9876::1/126") {
		return false
	}
	for _, a := range addrs {
		if a != "172.19.0.1/30" && a != "fdfe:dcba:9876::1/126" && !strings.HasPrefix(a, "fe80:") {
			return false
		}
	}
	return true
}

type bestInterface func(windows.Sockaddr, *uint32) error

func networkSnapshot(target Target, first *windows.IpAdapterAddresses, rows []windows.MibIpForwardRow2, best bestInterface) (Snapshot, bool) {
	var s Snapshot
	var interfaces, routes, dns, owned4, owned6 []string
	var candidate *windows.IpAdapterAddresses
	adapters := make(map[uint64]*windows.IpAdapterAddresses)
	for a := first; a != nil; a = a.Next {
		if a.Luid == 0 || a.AdapterName == nil || adapters[a.Luid] != nil {
			return Snapshot{}, false
		}
		adapters[a.Luid] = a
		alias := windows.UTF16PtrToString(a.FriendlyName)
		description := strings.ToLower(windows.UTF16PtrToString(a.Description))
		match := target.Name != "" && strings.EqualFold(target.Name, alias)
		managed := match && target.valid() && target.Name == alias
		if match {
			if candidate != nil {
				return Snapshot{}, false
			}
			candidate = a
			s.OtherTun = s.OtherTun || !managed
			s.Observed.Candidate = true
			s.Observed.Up = a.OperStatus == windows.IfOperStatusUp
			s.Observed.DNS = a.FirstDnsServerAddress != nil
		}
		if !managed && (strings.Contains(description, "wintun") || a.OperStatus == windows.IfOperStatusUp &&
			(a.IfType == windows.IF_TYPE_TUNNEL || a.IfType == windows.IF_TYPE_PPP)) {
			s.OtherTun = true
		}
		var addresses []string
		for u := a.FirstUnicastAddress; u != nil; u = u.Next {
			if u.Address.Sockaddr == nil || u.Address.SockaddrLength <= 0 {
				return Snapshot{}, false
			}
			ip, ok := netip.AddrFromSlice(u.Address.IP())
			if !ok || int(u.OnLinkPrefixLength) > ip.BitLen() {
				return Snapshot{}, false
			}
			addresses = append(addresses, netip.PrefixFrom(ip, int(u.OnLinkPrefixLength)).String())
		}
		slices.Sort(addresses)
		guid := windows.BytePtrToString(a.AdapterName)
		id := fmt.Sprintf("%d %d %d %q %q %q %d %d %q", a.Luid, a.IfIndex, a.Ipv6IfIndex, guid, alias, description, a.IfType, a.Mtu, addresses)
		if managed {
			s.device = deviceIdentity{luid: a.Luid, guid: guid}
			if validTunAddresses(addresses) || !s.Observed.Up && len(addresses) == 0 && target.Recorded.Complete() {
				// A phantom device loses its operational indices, MTU and unicast addresses. Bind the same PnP arrival below.
				s.Present.Interface = marker([]string{fmt.Sprintf("%d %q %q", a.Luid, guid, alias)})
			}
		} else {
			interfaces = append(interfaces, fmt.Sprintf("%s %d", id, a.OperStatus))
		}
		// Preserve resolver order within each interface. Only the enumeration
		// order of independent interfaces and route rows is insignificant.
		var servers []string
		for d := a.FirstDnsServerAddress; d != nil; d = d.Next {
			if d.Address.Sockaddr == nil || d.Address.SockaddrLength <= 0 {
				return Snapshot{}, false
			}
			ip, ok := netip.AddrFromSlice(d.Address.IP())
			if !ok {
				return Snapshot{}, false
			}
			scope := uint32(0)
			if ip.Is6() {
				scope = (*windows.RawSockaddrInet6)(unsafe.Pointer(d.Address.Sockaddr)).Scope_id
			}
			servers = append(servers, fmt.Sprintf("%s%%%d", ip, scope))
		}
		resolvers := fmt.Sprintf("%d %q %q %q", a.Luid, guid, windows.UTF16PtrToString(a.DnsSuffix), servers)
		if managed {
			if len(servers) == 2 && slices.Contains(servers, "172.19.0.2%0") && slices.Contains(servers, "fdfe:dcba:9876::2%0") {
				s.Present.DNS = marker([]string{resolvers})
			}
		} else {
			dns = append(dns, resolvers)
		}
	}
	var uplink *windows.IpAdapterAddresses
	defaults := make(map[uint16]bool)
	for i := range rows {
		r := &rows[i]
		a := adapters[r.InterfaceLuid]
		dest, zone := routeAddress(&r.DestinationPrefix.Prefix)
		hop, scope := routeAddress(&r.NextHop)
		bits := r.DestinationPrefix.PrefixLength
		if a == nil || !dest.IsValid() || dest.BitLen() != hop.BitLen() || int(bits) > dest.BitLen() ||
			r.InterfaceIndex == 0 || r.ValidLifetime == 0 {
			return Snapshot{}, false
		}
		index, metric := a.IfIndex, a.Ipv4Metric
		if dest.Is6() {
			index, metric = a.Ipv6IfIndex, a.Ipv6Metric
		}
		if index != r.InterfaceIndex {
			return Snapshot{}, false
		}
		if a == candidate {
			if dest.Is4() {
				s.Observed.Route4 = true
			} else {
				s.Observed.Route6 = true
			}
		}
		// Age and remaining lifetimes count down without a route change.
		row := fmt.Sprintf("%d %d %d %s%%%d/%d %s%%%d %d %d %d %d %d %d %d %d",
			r.InterfaceLuid, index, metric, dest, zone, bits, hop, scope, r.Metric, r.Protocol,
			r.Origin, r.SitePrefixLength, r.Loopback, r.AutoconfigureAddress, r.Publish, r.Immortal)
		if r.InterfaceLuid == s.device.luid {
			if dest.Is4() {
				owned4 = append(owned4, row)
			} else {
				owned6 = append(owned6, row)
			}
			continue
		}
		routes = append(routes, row)
		if bits == 0 {
			family := r.DestinationPrefix.Prefix.Family
			if !dest.IsUnspecified() || defaults[family] || uplink != nil && uplink != a {
				return Snapshot{}, false
			}
			defaults[family], uplink = true, a
		}
	}
	if uplink == nil || uplink.OperStatus != windows.IfOperStatusUp || uplink.FirstDnsServerAddress == nil ||
		(uplink.IfType != windows.IF_TYPE_ETHERNET_CSMACD && uplink.IfType != windows.IF_TYPE_IEEE80211) {
		return Snapshot{}, false
	}
	s.Observed.Default4, s.Observed.Default6 = defaults[windows.AF_INET], defaults[windows.AF_INET6]
	if candidate != nil && s.Observed.Up {
		// Ask the routing table about documentation destinations without
		// opening a socket or sending a packet. Never populate Traffic here.
		var i4, i6 uint32
		s.Observed.Chosen4 = s.Observed.Route4 &&
			best(&windows.SockaddrInet4{Addr: [4]byte{192, 0, 2, 1}}, &i4) == nil && i4 == candidate.IfIndex
		s.Observed.Chosen6 = s.Observed.Route6 &&
			best(&windows.SockaddrInet6{Addr: [16]byte{0x20, 1, 0x0d, 0xb8, 15: 1}}, &i6) == nil && i6 == candidate.Ipv6IfIndex
	}
	id := fmt.Sprintf("%d %d %d %q %v %d %d", uplink.Luid, uplink.IfIndex, uplink.Ipv6IfIndex,
		windows.BytePtrToString(uplink.AdapterName), uplink.NetworkGuid, uplink.IfType, uplink.Mtu)
	if len(owned4) > 0 {
		s.Present.IPv4 = marker(owned4)
	}
	if len(owned6) > 0 {
		s.Present.IPv6 = marker(owned6)
	}
	s.Baseline = Baseline{Uplink: marker(append(interfaces, id)), Routes: marker(routes), DNS: marker(dns)}
	return s, s.Baseline.Valid()
}
