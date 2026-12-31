package local

import (
	"bufio"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func privateDirs(t *testing.T) Dirs {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal("temporary root")
	}
	d := layout(filepath.Join(root, "本地 测试"))
	if err := d.Ensure(); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestPathsAndProtection(t *testing.T) {
	d := privateDirs(t)
	if err := d.Ensure(); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{d.UI, d.State, d.Data} {
		if err := CheckPrivate(path, true); err != nil {
			t.Fatal(err)
		}
		if filepath.Base(filepath.Dir(path)) != appDir {
			t.Fatal("layout")
		}
	}
	if _, err := os.Stat(filepath.Join(d.Data, "config")); !os.IsNotExist(err) {
		t.Fatal("upstream owns config")
	}
	if (Dirs{UI: "relative", State: d.State, Data: d.Data}).Ensure() != ErrUnsafe {
		t.Fatal("relative path")
	}
	regular := filepath.Join(d.UI, "regular")
	if os.WriteFile(regular, nil, 0600) != nil {
		t.Fatal("create")
	}
	if CheckPrivate(regular, true) != ErrUnsafe || CheckPrivate(d.Data, false) != ErrUnsafe {
		t.Fatal("file types")
	}
	link := filepath.Join(d.State, "link")
	if os.Symlink(d.UI, link) == nil && CheckPrivate(filepath.Join(link, "regular"), false) != ErrUnsafe {
		t.Fatal("link")
	}
	if os.Link(regular, filepath.Join(d.UI, "other")) == nil && CheckPrivate(regular, false) != ErrUnsafe {
		t.Fatal("hard link")
	}
	if runtime.GOOS != "windows" {
		if os.Chmod(d.Data, 0755) != nil || d.Ensure() != ErrUnsafe {
			t.Fatal("shared permissions")
		}
	}
}

func TestXDG(t *testing.T) {
	home := privateDirs(t).UI
	config := filepath.Join(home, "custom")
	d := xdgDirs(home, func(key string) string {
		switch key {
		case "XDG_CONFIG_HOME":
			return config
		case "XDG_DATA_HOME":
			return "relative"
		}
		return ""
	})
	if d.UI != filepath.Join(config, appDir) || d.State != filepath.Join(home, ".local/state", appDir) || d.Data != filepath.Join(home, ".local/share", appDir, "throne") {
		t.Fatal("XDG layout")
	}
}

func TestLongPrivatePathAndBlockedParent(t *testing.T) {
	d := privateDirs(t)
	root := d.UI
	for range 8 {
		root = filepath.Join(root, strings.Repeat("a", 36))
	}
	long := layout(root)
	if err := long.Ensure(); err != nil {
		t.Fatal(err)
	}
	lock, err := Acquire(long.State)
	if err != nil {
		t.Fatal(err)
	}
	if lock.Close() != nil {
		t.Fatal("long path lock close")
	}
	file := filepath.Join(d.State, "file")
	if os.WriteFile(file, nil, 0600) != nil {
		t.Fatal("blocked parent setup")
	}
	if err := layout(file).Ensure(); err == nil {
		t.Fatal("accepted nondirectory parent")
	}
	if _, err := Acquire(file); err == nil {
		t.Fatal("accepted nondirectory lock path")
	}
	if _, err := Acquire("relative"); err == nil {
		t.Fatal("relative state")
	}
}

func TestLock(t *testing.T) {
	d := privateDirs(t)
	lock, err := Acquire(d.State)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if _, err = Acquire(d.State); !errors.Is(err, ErrLocked) {
		t.Fatal("expected lock conflict")
	}
	if lock.Close() != nil || lock.Close() != nil {
		t.Fatal("idempotent close")
	}
	second, err := Acquire(d.State)
	if err != nil {
		t.Fatal(err)
	}
	second.Close()
}

func TestLockProcess(t *testing.T) {
	// The helper exits without closing the file. Keep it alive until the parent
	// has checked that it cannot acquire the same lock.
	if len(os.Args) > 2 && os.Args[len(os.Args)-2] == "--lock-helper" {
		l, err := Acquire(os.Args[len(os.Args)-1])
		if err != nil {
			os.Exit(2)
		}
		os.Stdout.WriteString("locked\n")
		os.Stdin.Read(make([]byte, 1))
		runtime.KeepAlive(l)
		os.Exit(0)
	}
	d := privateDirs(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal("test executable")
	}
	cmd := exec.Command(exe, "-test.run=^TestLockProcess$", "--", "--lock-helper", d.State)
	in, _ := cmd.StdinPipe()
	out, _ := cmd.StdoutPipe()
	if cmd.Start() != nil {
		t.Fatal("start helper")
	}
	defer in.Close()
	line, _ := bufio.NewReader(out).ReadString('\n')
	if strings.TrimSpace(line) != "locked" {
		in.Close()
		cmd.Wait()
		t.Fatal("helper lock")
	}
	_, err = Acquire(d.State)
	in.Close()
	if cmd.Wait() != nil || !errors.Is(err, ErrLocked) {
		t.Fatal("process conflict")
	}
	// On Windows closing a process can release file locks asynchronously.
	deadline := time.Now().Add(time.Second)
	for {
		lock, err := Acquire(d.State)
		if err == nil {
			lock.Close()
			break
		}
		if !errors.Is(err, ErrLocked) || time.Now().After(deadline) {
			t.Fatal("process lock not released")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
