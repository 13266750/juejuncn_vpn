//go:build windows && amd64 && m1real && m6real

package host

import (
	"net"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/13266750/juejuncn_vpn/internal/local"
	"github.com/13266750/juejuncn_vpn/internal/platform/sysproxy"
	"golang.org/x/sys/windows"
)

// Only the dedicated VM supplies the external settings. The refusal cases
// never issue a write, even if detection regresses. The other cases exercise
// the real WinINet transaction with a synthetic core and a live local socket.
func TestM77ProxyVM(t *testing.T) {
	phase := os.Getenv("M77_PROXY")
	if phase == "" {
		t.Skip("dedicated proxy VM only")
	}
	root := filepath.Join(os.TempDir(), "M77-Verify")
	wd, err := os.Getwd()
	if err != nil || wd != root || os.Getenv("M6_REAL") != "M6B-VM" || windows.GetCurrentProcessToken().IsElevated() {
		t.Fatal("unexpected VM context")
	}
	dirs := local.Dirs{UI: filepath.Join(root, "ui"), Data: filepath.Join(root, "data"), State: filepath.Join(root, "state")}
	if dirs.Ensure() != nil {
		t.Fatal("private directories")
	}
	noJournal := func() {
		t.Helper()
		if _, err := os.Lstat(filepath.Join(dirs.State, "proxy-transaction.json")); !os.IsNotExist(err) {
			t.Fatal("transaction pending, retain state")
		}
	}
	noJournal()
	h := newManagedHarness(t)
	h.platform.proxy = nativeProxy{sysproxy.New(dirs.State)}
	h.start()
	s := boundService(h.ManagedCoordinator)
	ctx, r := t.Context(), requestFor(s)
	switch phase {
	case "pac_configured", "policy_locked":
		status := s.ProxyStatus(ctx, r, nil)
		bindingError(t, status, phase)
		preview := s.ProxyPreview(ctx, r, nil)
		bindingError(t, preview, phase)
		if status.Data == nil || status.Data.Active || status.Data.Pending || status.Data.Host != "" ||
			status.Data.External != (phase == "pac_configured") || preview.Data == nil || preview.Data.ID != "" {
			t.Fatal("unexpected proxy ownership or preview")
		}
	case "stop", "exit", "external":
		baseline, code := sysproxy.M6Baseline()
		if code != "" {
			t.Fatalf("direct baseline: %s", code)
		}
		v := h.Snapshot()
		listener, err := net.Listen("tcp4", net.JoinHostPort(managedLoopback, strconv.Itoa(int(v.HTTP))))
		if err != nil {
			t.Fatal("loopback unavailable")
		}
		defer listener.Close()
		m6Take(t, h.ManagedCoordinator, v)
		switch phase {
		case "stop":
			assertManaged(t, h.Stop(ctx, v.Generation), "")
		case "exit":
			assertManaged(t, h.Exit(ctx, v.Generation), "")
		case "external":
			if !sysproxy.M6ExternalEdit(v.HTTP, func() bool {
				return h.ProxyRestore(ctx, h.current()).Code == "proxy_recovery_required"
			}) {
				t.Fatal("external edit not preserved")
			}
			assertManaged(t, h.ProxyRestore(ctx, h.current()), "")
		}
		if !baseline() {
			t.Fatal("original settings not restored")
		}
	default:
		t.Fatal("unknown VM phase")
	}
	noJournal()
	t.Logf("M77 %s verified, no transaction", phase)
}
