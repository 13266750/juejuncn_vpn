//go:build windows && amd64 && sysproxyreal

package sysproxy

import (
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/local"
	"golang.org/x/sys/windows"
)

// Pause after the real write, flush and readback but before publishing
// applying. On timeout, fail the save to invoke the normal rollback.
type powerCutJournal struct {
	disk
	t *testing.T
}

func (d powerCutJournal) save(r *record) Code {
	if r.Phase != applying {
		return d.disk.save(r)
	}
	got, c := d.load()
	now, read := (winBackend{}).read(nil)
	if c != "" || got == nil || got.ID != r.ID || got.Phase != prepared || read != "" || !now.same(got.After) {
		return RecordFailed
	}
	d.t.Log("M80 prepared, target verified, awaiting power cut")
	time.Sleep(3 * time.Minute)
	return RecordFailed
}

// Run only inside the disposable guest. After a cut start the m1smoke
// desktop next to this executable. Never remove a pending transaction.
func TestPowerCutVM(t *testing.T) {
	if os.Getenv("M80_POWER") != "isolated-guest" {
		t.Skip("dedicated VM only")
	}
	dir, err := os.Getwd()
	if err != nil || dir != filepath.Join(os.TempDir(), "M80-Verify") || windows.GetCurrentProcessToken().IsElevated() {
		t.Fatal("unexpected desktop")
	}
	before := directOnly(t)
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal("listener")
	}
	defer listener.Close()
	root := filepath.Join(dir, "juejuncn_vpn")
	if _, err = os.Lstat(root); !os.IsNotExist(err) {
		t.Fatal("existing app state")
	}
	dirs := local.Dirs{UI: filepath.Join(root, "ui"), State: filepath.Join(root, "state"), Data: filepath.Join(root, "managed")}
	if dirs.Ensure() != nil {
		t.Fatal("private directories")
	}
	lock, err := local.Acquire(dirs.State)
	if err != nil {
		t.Fatal("instance lock")
	}
	defer lock.Close()
	d := disk{dir: dirs.State}
	m := &Manager{os: winBackend{}, store: powerCutJournal{d, t}}
	p := mustPlan(t, m, Target{Host: "127.0.0.1", Port: listener.Addr().(*net.TCPAddr).Port})
	if !p.before.same(before) {
		t.Fatal("baseline changed")
	}
	_, issue := m.TakeoverChecked(p, func() bool { return listener.Addr() != nil })
	if _, i := m.RecoverOnStartup(); i.Code != "" {
		t.Fatal("retain recovery record")
	}
	t.Fatalf("power cut did not occur, rolled back: %s", issue.Code)
}
