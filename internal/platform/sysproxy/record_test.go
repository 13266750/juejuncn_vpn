//go:build windows || darwin || linux

package sysproxy

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/13266750/juejuncn_vpn/internal/local"
)

func privateDir(t *testing.T, root string) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal("private test root")
	}
	d := local.Dirs{UI: filepath.Join(root, "ui"), State: filepath.Join(root, "state"), Data: filepath.Join(root, "data")}
	if d.Ensure() != nil {
		t.Fatal("private dirs")
	}
	return d.State
}
func testDisk(t *testing.T) disk {
	t.Helper()
	return disk{privateDir(t, t.TempDir())}
}

func TestPrivateRecord(t *testing.T) {
	for _, kind := range []string{win, mac, gnome} {
		d := testDisk(t)
		m, f, _, target := fixture(kind)
		orig := f.s
		m.store = d
		p := mustPlan(t, m, target)
		if children, err := os.ReadDir(d.dir); err != nil || len(children) != 0 {
			t.Fatal("preview wrote to disk")
		}
		f.onWrite = func(n int) Code {
			r, c := d.load()
			if c != "" || r == nil || n == 1 && r.Phase != prepared || r.Forward != n-1 || local.CheckPrivate(d.path(), false) != nil {
				t.Fatal("write without private verified journal")
			}
			return ""
		}
		take(t, m, target)
		f.onWrite = nil
		info, err := os.Lstat(d.path())
		if err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
			t.Fatal("record mode")
		}
		r, c := d.load()
		if c != "" || r == nil || !r.Before.same(p.before) || !r.After.same(f.s) || r.Phase != active {
			t.Fatal("persistent readback")
		}
		if d.clear([16]byte{}) != ExternalChange {
			t.Fatal("foreign clear")
		}
		release, c := d.lock()
		if c != "" {
			t.Fatal("first lock")
		}
		if _, i := m.Restore(); i.Code != Busy {
			t.Fatal("concurrent restore")
		}
		release()
		fresh := &Manager{os: f, store: d}
		if v, i := fresh.RecoverOnStartup(); i.Code != "" || v.Pending || !f.s.same(orig) {
			t.Fatalf("disk recovery %s", i.Code)
		}
		if _, err := os.Lstat(d.path()); !os.IsNotExist(err) {
			t.Fatal("journal retained")
		}
		files, err := os.ReadDir(d.dir)
		if err != nil || len(files) != 1 || files[0].Name() != "proxy-transaction.lock" {
			t.Fatal("temporary file retained")
		}
	}
}

func TestDiskCrashAfterOSWrite(t *testing.T) {
	d := testDisk(t)
	m, f, _, target := fixture(gnome)
	m.store = d
	orig := f.s
	f.onWrite = func(n int) Code {
		if n == 3 {
			f.s = f.s.with(f.writes[2])
			panic("simulated interruption")
		}
		return ""
	}
	interrupted(t, func() { take(t, m, target) })
	r, c := d.load()
	if c != "" || r == nil || r.Forward != 2 {
		t.Fatal("expected last durable boundary")
	}
	f.onWrite = nil
	fresh := &Manager{os: f, store: d}
	if _, i := fresh.RecoverOnStartup(); i.Code != "" || !f.s.same(orig) {
		t.Fatal("persistent crash window")
	}
}

func TestCorruptionPreserved(t *testing.T) {
	m, f, l, target := fixture(win)
	p := mustPlan(t, m, target)
	take(t, m, target)
	good := encode(l.r)
	damaged := bytes.Replace(good, []byte("8181"), []byte("8182"), 1)
	if bytes.Equal(good, damaged) {
		t.Fatal("corruption setup")
	}
	for _, change := range []func(*record){
		func(r *record) { r.Target.Host = "other.invalid" },
		func(r *record) { r.Version++ },
		func(r *record) { r.Phase = "future" },
		func(r *record) { r.Forward = 99999 },
		func(r *record) { r.Undone = 1 },
		func(r *record) { r.Target.Port = 9095 },
		func(r *record) { r.ID = [16]byte{} },
		func(r *record) { r.Before.Items = nil },
		func(r *record) { r.After.Items = nil },
	} {
		r := *l.r
		change(&r)
		if r.valid() {
			t.Fatal("accepted invalid record semantics")
		}
	}
	for _, raw := range [][]byte{nil, []byte("{}"), good[:len(good)/2], append(good, ' '), damaged, make([]byte, maxRecord+1)} {
		d := testDisk(t)
		m.store = d
		if os.WriteFile(d.path(), raw, 0600) != nil {
			t.Fatal("corrupt fixture")
		}
		n := len(f.writes)
		if _, i := m.RecoverOnStartup(); i.Code != RecordCorrupt || !i.ConfirmExit {
			t.Fatal("corrupt recovery")
		}
		if _, i := m.Takeover(p); i.Code != RecordCorrupt {
			t.Fatal("overwrite corrupt")
		}
		data, err := os.ReadFile(d.path())
		if err != nil || !bytes.Equal(data, raw) || len(f.writes) != n {
			t.Fatal("corrupt evidence lost")
		}
	}
}

func TestUntrustedStorage(t *testing.T) {
	m, f, _, target := fixture(win)
	p := mustPlan(t, m, target)
	for _, d := range []disk{{"relative"}, testDisk(t)} {
		if filepath.IsAbs(d.dir) && os.Mkdir(d.path(), 0700) != nil {
			t.Fatal("blocked file setup")
		}
		m.store = d
		if _, i := m.Takeover(p); i.Code != RecordFailed || len(f.writes) != 0 {
			t.Fatal("unsafe storage")
		}
	}
	d := testDisk(t)
	if os.WriteFile(d.path(), nil, 0600) != nil {
		t.Fatal("link fixture")
	}
	if os.Link(d.path(), filepath.Join(d.dir, "other")) == nil {
		if _, c := d.load(); c != RecordFailed {
			t.Fatal("hard link accepted")
		}
	}
	if runtime.GOOS != "windows" {
		d = testDisk(t)
		if os.Chmod(d.dir, 0755) != nil {
			t.Fatal("directory mode setup")
		}
		if _, c := d.lock(); c != RecordFailed {
			t.Fatal("shared directory")
		}
	}
}

func TestNoRecordNoSystemRead(t *testing.T) {
	m := New(testDisk(t).dir)
	if v, i := m.RecoverOnStartup(); v.Pending || i.Code != "" {
		t.Fatal("no-op recovery")
	}
	if v, i := m.Status(); v.Scope == "" || i.Code != "" {
		t.Fatal("OS scope")
	}
}
