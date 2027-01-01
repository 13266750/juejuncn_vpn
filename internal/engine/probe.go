package engine

import (
	"bufio"
	"context"
	"io"
	"net/netip"
	"strings"
)

type socket struct {
	pid  uint32
	ip   netip.Addr
	port uint16
}

var localIP = netip.MustParseAddr(loopback)

// Any additional listener owned by this job is a violation, including IPv6.
// Optional monitoring services may be unavailable but never foreign-owned.
func ownership(ctx context.Context, b backend, c *child, want []Listener) Problem {
	if !c.owns() {
		return problem(OwnerUnknown)
	}
	rows, code := b.sockets(ctx)
	if code != OK {
		return problem(code)
	}
	found := map[uint16]bool{}
	for _, row := range rows {
		expected := false
		for _, l := range want {
			if row.port != l.Port {
				continue
			}
			expected = true
			if row.pid != c.id.pid || row.ip != localIP || found[l.Port] {
				return l.problem(ListenerReplaced)
			}
			found[l.Port] = true
		}
		if row.pid == c.id.pid && !expected {
			return problem(UnauthorizedListener)
		}
	}
	if !c.owns() {
		return problem(OwnerUnknown)
	}
	for _, l := range want {
		if !found[l.Port] && (l.Purpose == HTTP || l.Purpose == Mixed || l.Purpose == SOCKS) {
			return l.problem(MissingListener)
		}
	}
	return Problem{}
}

const httpProbe = "GET / HTTP/1.1\r\nConnection: close\r\n\r\n"

func handshake(ctx context.Context, b backend, l Listener, socks bool) bool {
	conn, err := b.dial(ctx, l.Address())
	if err != nil {
		return false
	}
	defer conn.Close()
	end, ok := ctx.Deadline()
	if !ok || conn.SetDeadline(end) != nil {
		return false
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	if socks {
		if _, err = conn.Write([]byte{5, 1, 0}); err != nil {
			return false
		}
		var reply [2]byte
		_, err = io.ReadFull(conn, reply[:])
		return err == nil && reply == [2]byte{5, 0}
	}
	if _, err = io.WriteString(conn, httpProbe); err != nil {
		return false
	}
	// Fixed local protocol rejection. No Host, URL, credential or remote target.
	reader := bufio.NewReader(io.LimitReader(conn, maxLine))
	line, err := reader.ReadString('\n')
	if err != nil || line != "HTTP/1.1 400 Bad Request\r\n" {
		return false
	}
	for {
		line, err = reader.ReadString('\n')
		if err != nil || !strings.HasSuffix(line, "\r\n") {
			return false
		}
		if line == "\r\n" {
			return true
		}
		name, _, ok := strings.Cut(line, ":")
		if !ok || name == "" || strings.ContainsAny(name, " \t\r\n") {
			return false
		}
	}
}

func (common) Probe(ctx context.Context, b backend, c *child, want []Listener) Problem {
	for _, l := range want {
		for _, socks := range []bool{false, true} {
			if l.Purpose != Mixed && !(socks && l.Purpose == SOCKS || !socks && l.Purpose == HTTP) {
				continue
			}
			if i := ownership(ctx, b, c, want); i.Code != "" {
				return i
			}
			matched := handshake(ctx, b, l, socks)
			if i := ownership(ctx, b, c, want); i.Code != "" {
				return i
			}
			if !matched {
				return l.problem(ProtocolFailed)
			}
		}
	}
	return Problem{}
}

func fatal(code Code) bool {
	return code == OwnerUnknown || code == ListenerReplaced || code == UnauthorizedListener || code == Exited || code == IntegrityFailed
}
