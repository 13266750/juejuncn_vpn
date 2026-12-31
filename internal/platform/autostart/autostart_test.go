package autostart

import (
	"encoding/xml"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

type memoryRun struct {
	value                       string
	writes                      int
	failRead, failWrite, ignore bool
}

func (r *memoryRun) read() (string, bool, error) {
	if r.failRead {
		return "", false, os.ErrPermission
	}
	return r.value, r.value != "", nil
}
func (r *memoryRun) install(s string) error {
	r.writes++
	if r.failWrite {
		return os.ErrPermission
	}
	if !r.ignore {
		r.value = s
	}
	return nil
}
func (r *memoryRun) remove(string) error { return r.install("") }

func TestRunSwitch(t *testing.T) {
	run := &memoryRun{}
	m := &Manager{entry: run, expected: windowsCommand(`C:\应用 目录\UI.exe`)}
	if v, i := m.Status(); v.Present || v.Enabled || i.Code != "" || run.writes != 0 {
		t.Fatal("must start disabled")
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if v, i := m.Enable(); i.Code != "" || !v.Enabled {
				t.Error("enable")
			}
		})
	}
	wg.Wait()
	if run.value != `"C:\应用 目录\UI.exe"` || run.writes != 1 {
		t.Fatal("Run command or duplicate")
	}
	for range 2 {
		if v, i := m.Disable(); v.Present || i.Code != "" {
			t.Fatal("disable")
		}
	}
	if run.writes != 2 {
		t.Fatal("duplicate delete")
	}
	run.value = "other"
	for _, call := range []func() (State, Issue){m.Status, m.Disable, m.Enable} {
		if v, i := call(); !v.Present || v.Enabled || i.Code != ExternalChange || i.Hint == "" || run.writes != 2 {
			t.Fatal("foreign value")
		}
	}
}

func TestRegisterErrors(t *testing.T) {
	run := &memoryRun{}
	m := &Manager{entry: run}
	if _, i := m.Enable(); i.Code != InvalidExecutable {
		t.Fatal("empty path")
	}
	m.expected = "ui"
	run.failRead = true
	if _, i := m.Enable(); i.Code != ReadFailed || run.writes != 0 {
		t.Fatal("failed read")
	}
	run.failRead = false
	run.failWrite = true
	if _, i := m.Enable(); i.Code != RegisterFailed {
		t.Fatal("install error")
	}
	run.value = "ui"
	if _, i := m.Disable(); i.Code != UnregisterFailed {
		t.Fatal("remove error")
	}
	run.failWrite = false
	run.ignore = true
	if _, i := m.Disable(); i.Code != ReadbackFailed {
		t.Fatal("must verify")
	}
	if _, i := (&Manager{expected: "ui"}).Status(); i.Code != ReadFailed {
		t.Fatal("missing directory")
	}
}

func TestCommands(t *testing.T) {
	for _, bad := range []string{"", "ui.exe", `C:\a.exe" --extra`, `\\share\ui.exe`, `C:\..\u.exe`, "C:\\u\n.exe", `C:\a:ui.exe`, `C:\` + strings.Repeat("x", 256) + ".exe"} {
		if windowsCommand(bad) != "" {
			t.Fatal("unsafe Run command")
		}
	}
	for _, bad := range []string{"", "relative", "/", "/a/../b", "/a\nb", "/a\x00b"} {
		if launchAgent(bad) != "" || desktopEntry(bad) != "" {
			t.Fatal("unsafe unix path")
		}
	}
	exe := "/安装 目录/应用 & <ui> \""
	var plist struct {
		Dict struct {
			Label   string    `xml:"string"`
			Args    []string  `xml:"array>string"`
			Enabled *struct{} `xml:"true"`
		} `xml:"dict"`
	}
	if xml.Unmarshal([]byte(launchAgent(exe)), &plist) != nil || plist.Dict.Label != name || len(plist.Dict.Args) != 1 || plist.Dict.Args[0] != exe || plist.Dict.Enabled == nil {
		t.Fatal("launch agent arguments")
	}
	entry := desktopEntry("/app dir/test%u$\\`\"")
	if !strings.Contains(entry, `Exec="/app dir/test%%u\\$\\\\\\`+"\u0060"+`\\"`+`"`) || strings.Count(entry, "Exec=") != 1 || desktopEntry("/a=b") != "" {
		t.Fatal("desktop escaping")
	}
}

func TestFileSwitches(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal("temp directory")
	}
	cfg := filepath.Join(root, "自定义 配置")
	exe := "/App Folder/ui"
	if desktopPath(root, "relative") != filepath.Join(root, ".config", "autostart", name+".desktop") {
		t.Fatal("XDG fallback")
	}
	for _, tc := range []struct{ path, data string }{
		{agentPath(root), launchAgent(exe)}, {desktopPath(root, cfg), desktopEntry(exe)},
	} {
		e := fileEntry{tc.path}
		m := &Manager{entry: e, expected: tc.data}
		if v, i := m.Status(); i.Code != "" || v.Enabled {
			t.Fatal("initial status")
		}
		if _, err := os.Stat(filepath.Dir(e.path)); !os.IsNotExist(err) {
			t.Fatal("side effects during read")
		}
		if v, i := m.Enable(); !v.Enabled || i.Code != "" {
			t.Fatal("install file")
		}
		st, err := os.Stat(e.path)
		if err != nil || runtime.GOOS != "windows" && st.Mode().Perm() != 0600 {
			t.Fatal("file mode")
		}
		if e.install("changed") == nil {
			t.Fatal("clobbered existing entry")
		}
		if v, i := m.Disable(); v.Present || i.Code != "" {
			t.Fatal("remove file")
		}
		if os.WriteFile(e.path, []byte("other"), 0600) != nil {
			t.Fatal("foreign entry")
		}
		if _, i := m.Disable(); i.Code != ExternalChange {
			t.Fatal("unexpected removal")
		}
		if v, found, err := e.read(); err != nil || !found || v != "other" {
			t.Fatal("foreign entry changed")
		}
	}
	link := filepath.Join(root, "link")
	if os.Symlink(cfg, link) == nil {
		if _, _, err := (fileEntry{desktopPath(root, link)}).read(); err == nil {
			t.Fatal("symlink ancestor")
		}
	}
	if (fileEntry{"relative"}).install("ui") == nil {
		t.Fatal("relative parent")
	}
	if _, _, err := (fileEntry{cfg}).read(); err == nil {
		t.Fatal("directory as entry")
	}
}
