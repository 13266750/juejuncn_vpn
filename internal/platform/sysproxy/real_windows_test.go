//go:build windows && sysproxyreal

package sysproxy

import (
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"testing"
	"time"
)

// This file is deliberately excluded from every ordinary test invocation.
func directOnly(t *testing.T) snapshot {
	t.Helper()
	s, c := (winBackend{}).read(nil)
	if c != "" {
		if c == ReadFailed {
			t.Fatal("read-only WinINet query failed; no write")
		}
		t.Skipf("read-only guard: %s; no write", c)
	}
	if len(s.Items) != 1 || s.Items[0].Mode != explicit("1") || s.Items[0].Server.Text != "" {
		t.Skip("read-only guard: not a clean direct connection; no write")
	}
	if _, c = build(s, Target{Host: "127.0.0.1", Port: 8181}); c != "" {
		t.Skipf("read-only guard: %s; no write", c)
	}
	return s
}

func TestWindowsRealPreflight(t *testing.T) {
	directOnly(t)
	t.Log("read-only direct connection verified; no write")
}

func TestWindowsRealRoundTrip(t *testing.T) {
	before := directOnly(t)
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal("loopback listener unavailable; no write")
	}
	defer listener.Close()
	port := listener.Addr().(*net.TCPAddr).Port
	if port == 9095 {
		t.Skip("reserved test port; no write")
	}
	target := Target{Host: "127.0.0.1", Port: port}

	// A fixed, exclusive directory survives a process failure. Never let the
	// testing framework delete an unresolved recovery record during cleanup.
	root, err := filepath.Abs(filepath.Join("..", "..", "..", "bin", "sysproxyreal"))
	if err != nil || os.Mkdir(root, 0700) != nil {
		t.Fatal("isolated directory unavailable or previous run pending; no write")
	}
	d := disk{privateDir(t, root)}
	defer func() {
		if _, err := os.Lstat(d.path()); !os.IsNotExist(err) {
			t.Error("journal retained for manual review")
			return
		}
		if err := os.Remove(filepath.Join(d.dir, "proxy-transaction.lock")); err != nil && !os.IsNotExist(err) {
			t.Error("test lock cleanup")
		}
		for _, sub := range []string{"ui", "data", "state", ""} {
			if os.Remove(filepath.Join(root, sub)) != nil {
				t.Error("test directory cleanup")
			}
		}
	}()
	m := New(d.dir)
	p, i := m.Preview(target)
	if i.Code != "" || !p.State().Reversible || !p.before.same(before) {
		t.Skip("preflight changed; no write")
	}
	expected, c := build(before, target)
	if c != "" {
		t.Skip("target unavailable; no write")
	}

	// Suppress default Ctrl+C termination only for the transaction. The normal
	// code path already goes directly from readback to restore, without waits.
	interrupt := make(chan os.Signal, 1)
	signal.Notify(interrupt, os.Interrupt)
	defer signal.Stop(interrupt)
	restored := false
	defer func() {
		if !restored {
			if _, issue := m.RecoverOnStartup(); issue.Code != "" {
				t.Errorf("fallback recovery: %s", issue.Code)
			}
			actual, code := (winBackend{}).read(nil)
			if code != "" || !actual.same(before) {
				t.Error("fallback original equality=false")
			}
		}
	}()
	start := time.Now()
	got, i := m.Takeover(p)
	if i.Code != "" || !got.Active {
		t.Fatalf("transaction failed: %s", i.Code)
	}
	actual, c := (winBackend{}).read(nil)
	matched := c == "" && expected.same(actual)
	_, i = m.Restore()
	if i.Code != "" {
		t.Fatalf("restore failed: %s", i.Code)
	}
	final, c := (winBackend{}).read(nil)
	elapsed := time.Since(start)
	if c != "" || !final.same(before) {
		t.Fatal("original equality=false")
	}
	if _, err := os.Lstat(d.path()); !os.IsNotExist(err) {
		t.Fatal("journal not removed")
	}
	restored = true
	if !matched {
		t.Fatal("takeover equality=false")
	}
	t.Logf("takeover equality=true, original equality=true, journal removed=true, elapsed=%v", elapsed)
	if elapsed >= 2*time.Second {
		t.Error("test window exceeded two seconds")
	}
}
