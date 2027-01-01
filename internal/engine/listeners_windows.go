package engine

import (
	"context"
	"encoding/binary"
	"net"
	"net/netip"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var tcpTable = windows.NewLazySystemDLL("iphlpapi.dll").NewProc("GetExtendedTcpTable")

// TCP_TABLE_OWNER_PID_LISTENER. The IPv6 table has two 16-byte addresses
// and two scope IDs. Only the two port fields use network byte order.
func parseListeners(data []byte, v6 bool) ([]socket, Code) {
	stride, port, pid := 24, 8, 20
	if v6 {
		stride, port, pid = 56, 20, 52
	}
	if len(data) < 4 {
		return nil, OwnerUnknown
	}
	count := binary.LittleEndian.Uint32(data)
	data = data[4:]
	if uint64(count)*uint64(stride) > uint64(len(data)) {
		return nil, OwnerUnknown
	}
	out := make([]socket, 0, count)
	for range count {
		var ip netip.Addr
		if v6 {
			ip = netip.AddrFrom16([16]byte(data[:16]))
		} else {
			ip = netip.AddrFrom4([4]byte(data[4:8]))
		}
		out = append(out, socket{binary.LittleEndian.Uint32(data[pid:]), ip, binary.BigEndian.Uint16(data[port:])})
		data = data[stride:]
	}
	return out, OK
}

func listeners(ctx context.Context, family uint32) ([]socket, Code) {
	const ownerPIDListener = 3
	size := uint32(16 << 10)
	for range 4 {
		if ctx.Err() != nil {
			return nil, ProbeTimeout
		}
		if size == 0 || size > 16<<20 {
			return nil, OwnerUnknown
		}
		buf := make([]byte, size)
		status, _, _ := tcpTable.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)), 0, uintptr(family), ownerPIDListener, 0)
		if status == uintptr(windows.ERROR_INSUFFICIENT_BUFFER) {
			continue
		}
		if status != 0 || size > uint32(len(buf)) {
			return nil, OwnerUnknown
		}
		return parseListeners(buf[:size], family == windows.AF_INET6)
	}
	return nil, OwnerUnknown
}

func (native) sockets(ctx context.Context) ([]socket, Code) {
	v4, code := listeners(ctx, windows.AF_INET)
	if code != "" {
		return nil, code
	}
	v6, code := listeners(ctx, windows.AF_INET6)
	if code != "" {
		return nil, code
	}
	return append(v4, v6...), OK
}

func (native) reserve(ctx context.Context, want []Listener) Problem {
	cfg := net.ListenConfig{Control: func(_, _ string, c syscall.RawConn) error {
		var err error
		if e := c.Control(func(fd uintptr) {
			// Winsock SO_EXCLUSIVEADDRUSE is defined as ~SO_REUSEADDR.
			err = windows.SetsockoptInt(windows.Handle(fd), windows.SOL_SOCKET, ^windows.SO_REUSEADDR, 1)
		}); e != nil {
			return e
		}
		return err
	}}
	for _, l := range want {
		listener, err := cfg.Listen(ctx, "tcp4", l.Address())
		if ctx.Err() != nil {
			if listener != nil {
				listener.Close()
			}
			return problem(Canceled)
		}
		if err != nil {
			return l.problem(PortInUse)
		}
		defer listener.Close()
	}
	return Problem{}
}
