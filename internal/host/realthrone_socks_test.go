//go:build windows && amd64 && throneadmin

package host

import (
	"bytes"
	"context"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Accept SOCKS5 CONNECT, but terminate the stream here. Never resolve or
// dial the requested destination, even if the VM sends unrelated traffic.
func startThroneSOCKS(t *testing.T, parent context.Context) *net.TCPAddr {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal("cannot bind loopback SOCKS listener")
	}
	ctx, cancel := context.WithCancel(parent)
	var workers sync.WaitGroup
	var connected atomic.Int64
	context.AfterFunc(ctx, func() { ln.Close() })
	workers.Go(func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				if ctx.Err() == nil {
					t.Error("unexpected SOCKS listener failure")
				}
				return
			}
			workers.Go(func() {
				defer c.Close()
				defer context.AfterFunc(ctx, func() { c.Close() })()
				if c.SetDeadline(time.Now().Add(10*time.Second)) != nil || !acceptThroneSOCKS(c) {
					return
				}
				connected.Add(1)
				_, _ = io.Copy(c, c)
			})
		}
	})
	t.Cleanup(func() {
		cancel()
		workers.Wait()
		t.Logf("local SOCKS stopped: otherConnects=%d", connected.Load())
	})
	// An idle profile may open no connections. Prove the fixture works
	// independently and exclude this exchange from the observed count.
	checkThroneSOCKS(t, ln.Addr().String())
	connected.Add(-1)
	t.Log("local SOCKS self-check: noAuth=true connect=true echo=true")
	return ln.Addr().(*net.TCPAddr)
}

func checkThroneSOCKS(t *testing.T, listener string) {
	t.Helper()
	c, err := net.DialTimeout("tcp4", listener, 3*time.Second)
	if err != nil {
		t.Fatal("local SOCKS listener unreachable")
	}
	defer c.Close()
	if c.SetDeadline(time.Now().Add(3*time.Second)) != nil {
		t.Fatal("cannot bound SOCKS self-check")
	}
	// The test server echoes locally without forwarding even this request.
	request := []byte{5, 1, 0, 5, 1, 0, 1, 127, 0, 0, 1, 0, 7, 'o', 'k'}
	want := []byte{5, 0, 5, 0, 0, 1, 127, 0, 0, 1, 0, 0, 'o', 'k'}
	if _, err := c.Write(request); err != nil {
		t.Fatal("SOCKS self-check write failed")
	}
	reply := make([]byte, len(want))
	if _, err := io.ReadFull(c, reply); err != nil || !bytes.Equal(reply, want) {
		t.Fatal("SOCKS no-auth CONNECT or local echo failed")
	}
}

func acceptThroneSOCKS(c net.Conn) bool {
	var buf [255]byte
	read := func(n int) bool {
		_, err := io.ReadFull(c, buf[:n])
		return err == nil
	}
	if !read(2) || buf[0] != 5 {
		return false
	}
	methods := int(buf[1])
	if !read(methods) || !bytes.Contains(buf[:methods], []byte{0}) {
		_, _ = c.Write([]byte{5, 255})
		return false
	}
	if _, err := c.Write([]byte{5, 0}); err != nil || !read(4) || buf[0] != 5 || buf[1] != 1 || buf[2] != 0 {
		return false
	}
	var size int
	switch buf[3] {
	case 1:
		size = net.IPv4len
	case 3:
		if !read(1) || buf[0] == 0 {
			return false
		}
		size = int(buf[0])
	case 4:
		size = net.IPv6len
	default:
		return false
	}
	if !read(size) || !read(2) {
		return false
	}
	_, err := c.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 0})
	return err == nil
}
