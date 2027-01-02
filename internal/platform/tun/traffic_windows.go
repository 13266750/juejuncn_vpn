package tun

import (
	"bytes"
	"context"
	"crypto/rand"
	"net"
	"strings"
	"time"

	"golang.org/x/sys/windows"
)

// Send a synthetic localhost question through each tunnel family. A route
// lookup, successful write or unrelated interface counter alone is insufficient.
func probeTraffic(ctx context.Context, s Snapshot) TrafficProof {
	proof := TrafficProof{Generation: s.CreatorGeneration, Objects: s.Present}
	proof.IPv4 = exchange(ctx, s.device, "udp4", "172.19.0.1", "192.0.2.1:53", 1)
	proof.IPv6 = exchange(ctx, s.device, "udp6", "fdfe:dcba:9876::1", "[2001:db8::1]:53", 28)
	return proof
}

func (d deviceIdentity) counters() (windows.MibIfRow2, bool) {
	row := windows.MibIfRow2{InterfaceLuid: d.luid}
	ok := windows.GetIfEntry2Ex(windows.MibIfTableNormal, &row) == nil && row.InterfaceLuid == d.luid &&
		strings.EqualFold(row.InterfaceGuid.String(), d.guid) && row.OperStatus == windows.IfOperStatusUp
	return row, ok
}

func exchange(ctx context.Context, d deviceIdentity, network, source, addr string, qtype byte) bool {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	dialer := net.Dialer{LocalAddr: &net.UDPAddr{IP: net.ParseIP(source)}}
	conn, err := dialer.DialContext(ctx, network, addr)
	if err != nil {
		return false
	}
	defer conn.Close()
	deadline, _ := ctx.Deadline()
	if conn.SetDeadline(deadline) != nil {
		return false
	}
	before, ok := d.counters()
	if !ok {
		return false
	}
	q := []byte{0, 0, 1, 0, 0, 1, 0, 0, 0, 0, 0, 0, 9, 'l', 'o', 'c', 'a', 'l', 'h', 'o', 's', 't', 0, 0, qtype, 0, 1}
	rand.Read(q[:2])
	if _, err = conn.Write(q); err != nil {
		return false
	}
	var buf [2048]byte
	size, err := conn.Read(buf[:])
	if err != nil || size < len(q) || !bytes.Equal(buf[:2], q[:2]) || buf[2]&0xf8 != 0x80 ||
		buf[4] != 0 || buf[5] != 1 || !bytes.Equal(buf[12:len(q)], q[12:]) {
		return false
	}
	after, ok := d.counters()
	return ok && ctx.Err() == nil && after.InOctets > before.InOctets && after.OutOctets > before.OutOctets
}
