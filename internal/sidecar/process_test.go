package sidecar

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/local"
	throne "github.com/throneproj/Throne-api"
)

// Use a copy of this test image as a real, offline child. No executable
// lookup, shell interpreter, additional Go toolchain or installed Throne.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && sameName(filepath.Base(os.Args[0]), mainName) {
		os.Exit(fakeCLI(os.Args[1:]))
	}
	os.Exit(m.Run())
}

func fakeCLI(args []string) int {
	if len(args) != 8 || args[1] != "--data-dir" || !filepath.IsAbs(args[2]) || args[3] != "--api-listen" || args[4] != "127.0.0.1:9095" ||
		args[5] != "--restart-mode" || args[6] != "exit" || args[7] != "--no-resume" {
		return 64
	}
	data := args[2]
	marker := filepath.Join(data, "owner")
	fmt.Fprintln(os.Stderr, canary)
	switch args[0] {
	case checkMode:
		pid, err := os.ReadFile(marker)
		if os.IsNotExist(err) {
			fmt.Print(cleanCheck + "[WARN] Tun: " + canary + "\n")
			return 0
		}
		owner, err := strconv.Atoi(string(pid))
		if err != nil {
			return 1
		}
		fmt.Print(ownedCheck(owner))
		return 0
	case healthMode:
		if _, err := os.Stat(marker); err != nil {
			return 2
		}
		fmt.Println(healthy)
		return 0
	case runMode:
		config := filepath.Join(data, "config")
		if os.Mkdir(config, 0700) != nil {
			return 78
		}
		if !generateTestMaterial(config) {
			return 78
		}
		if os.WriteFile(marker, []byte(strconv.Itoa(os.Getpid())), 0600) != nil {
			return 1
		}
		fmt.Println(canary)
		defer os.Remove(marker)
		for until := time.Now().Add(15 * time.Second); time.Now().Before(until); {
			if _, err := os.Stat(filepath.Join(data, "stop")); err == nil {
				return 0
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	return 64
}

func generateTestMaterial(config string) bool {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return false
	}
	material := base64.RawURLEncoding.EncodeToString(b[:])
	return os.WriteFile(filepath.Join(config, "api.key"), []byte(material), 0600) == nil
}

func tempLayout(t *testing.T) local.Dirs {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal("temporary root")
	}
	root := filepath.Join(dir, "用户 目录", "juejuncn_vpn")
	d := local.Dirs{UI: filepath.Join(root, "ui"), State: filepath.Join(root, "state"), Data: filepath.Join(root, "throne")}
	if d.Ensure() != nil {
		t.Fatal("temp layout")
	}
	return d
}

func copyImage(t *testing.T, path string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal("test image")
	}
	in, err := os.Open(exe)
	if err != nil {
		t.Fatal("open test image")
	}
	defer in.Close()
	out, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0700)
	if err != nil {
		t.Fatal("create fake binary")
	}
	_, err = io.Copy(out, in)
	if out.Close() != nil || err != nil {
		t.Fatal("copy fake binary")
	}
}

func installTestImage(t *testing.T, dir string) string {
	path := filepath.Join(dir, mainName)
	copyImage(t, path)
	copyImage(t, filepath.Join(dir, coreName))
	return path
}

func TestDiscovery(t *testing.T) {
	d := tempLayout(t)
	a := filepath.Join(d.UI, mainName)
	b := filepath.Join(d.State, mainName)
	if got := discover("", []string{a, b}, ""); got.State != Missing || got.Reason != NotInstalled {
		t.Fatal("missing")
	}
	for _, p := range []string{mainName, "." + string(filepath.Separator) + mainName, filepath.Join(d.UI, "other")} {
		if discover(p, nil, "").State != Rejected {
			t.Fatal("unverified name")
		}
	}
	copyImage(t, a)
	if got := discover(a, nil, ""); got.State != Rejected || got.Reason != MissingCore {
		t.Fatalf("missing core: %s", got.Reason)
	}
	copyImage(t, filepath.Join(d.UI, coreName))
	installTestImage(t, d.State)
	if got := discover("", []string{a, b}, ""); got.State != Multiple || len(got.Candidates) != 2 {
		t.Fatal("multiple")
	}
	if got := discover("", []string{a, b}, b); got.State != Found || got.Candidates[0].Path != b {
		t.Fatal("picker disambiguation")
	}
	if got := discover(a, []string{b}, b); got.State != Found || got.Candidates[0].Path != a {
		t.Fatal("configured priority")
	}
	if got := discover("", []string{a, a}, b); got.State != Found || got.Candidates[0].Path != a {
		t.Fatal("standard discovery")
	}
	got := discover("", nil, a)
	if got.State != Found || got.Candidates[0].verify() != OK {
		t.Fatal("selected")
	}
	before := time.Now().Add(-time.Hour)
	if os.Chtimes(a, before, before) != nil || got.Candidates[0].verify() != InstallChanged {
		t.Fatal("unconfirmed change")
	}
	if os.WriteFile(a, []byte("not an executable"), 0600) != nil {
		t.Fatal("replace test image")
	}
	if got.Candidates[0].verify() != WrongBinary || discover(a, nil, "").State != Rejected {
		t.Fatal("binary replacement")
	}
}

func TestArgumentsAndEnvironment(t *testing.T) {
	d := tempLayout(t)
	s := New(Config{DataDir: d.Data})
	if s.startup != 45*time.Second || s.addr != "127.0.0.1:9095" {
		t.Fatal("default configuration")
	}
	cmd := newCommands(Config{DataDir: d.Data, Port: 23456})
	for _, mode := range []string{runMode, checkMode, healthMode} {
		want := []string{mode, "--data-dir", d.Data, "--api-listen", "127.0.0.1:23456", "--restart-mode", "exit", "--no-resume"}
		if !reflect.DeepEqual(cmd.arguments(mode), want) {
			t.Fatal("unexpected arguments")
		}
	}
	env := childEnvironment(func(name string) (string, bool) {
		if name == "HOME" {
			return d.UI, true
		}
		switch name {
		case "THRONE_API_LISTEN", "THRONE_API_ADMIN_LAN", "THRONE_DATA_DIR", "THRONE_RESUME", "STATE_DIRECTORY", "PATH", "LD_PRELOAD":
			return canary, true
		}
		return "", false
	})
	if len(env) != 1 || env[0] != "HOME="+d.UI {
		t.Fatal("inherited overrides")
	}
	var out limitedOutput
	if _, err := io.Copy(&out, strings.NewReader(strings.Repeat("x", maxProbeBytes+1))); err != nil || !out.overflow || out.buf.Len() != maxProbeBytes {
		t.Fatal("probe output limit")
	}
}

func TestKeyChecks(t *testing.T) {
	d := tempLayout(t)
	c := newCommands(Config{DataDir: d.Data})
	if _, code := c.connect(); code != KeyMissing {
		t.Fatal("missing key")
	}
	config := filepath.Join(d.Data, "config")
	name := filepath.Join(config, "api.key")
	if os.Mkdir(config, 0700) != nil || os.WriteFile(name, nil, 0600) != nil {
		t.Fatal("empty file")
	}
	if _, code := c.connect(); code != KeyInvalid {
		t.Fatal("empty key")
	}
	if !generateTestMaterial(config) {
		t.Fatal("runtime material")
	}
	if api, code := c.connect(); code != OK || api == nil {
		t.Fatalf("SDK construction %s", code)
	}
	if os.Link(name, filepath.Join(d.UI, "unexpected")) == nil {
		if _, code := c.connect(); code != KeyUnsafe {
			t.Fatal("shared file")
		}
	}
}

// Keep real process, filesystem and SDK key loading. Replace only the SDK
// calls so the integration test cannot dial anything.
type offline struct{ commands }

func (o offline) connect() (client, Code) {
	if _, code := o.commands.connect(); code != OK {
		return nil, code
	}
	return o, OK
}
func (o offline) Status(context.Context) (*throne.Status, error) { return goodStatus(), nil }
func (o offline) Shutdown(context.Context) error {
	if os.WriteFile(filepath.Join(o.data, "stop"), nil, 0600) != nil {
		return errors.New("stop marker")
	}
	return nil
}

func TestOfflineProcess(t *testing.T) {
	d := tempLayout(t)
	lock, err := local.Acquire(d.State)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	path := installTestImage(t, d.UI)
	found := discover("", nil, path)
	if found.State != Found {
		t.Fatalf("fake installation %s", found.Reason)
	}
	cfg := Config{Installation: found.Candidates[0], DataDir: d.Data, StartupTimeout: 10 * time.Second, ShutdownTimeout: 5 * time.Second}
	s := New(cfg)
	backend := offline{newCommands(cfg)}
	s.backend = backend
	defer func() {
		if s.Snapshot().ProcessAlive {
			_ = backend.Shutdown(context.Background())
			await(t, s, func(v Snapshot) bool { return !v.ProcessAlive })
		}
	}()
	if err := s.Start(t.Context()); err != nil {
		t.Fatalf("start code %s detail %s", problemCode(err), s.Snapshot().Problem.Detail)
	}
	v := s.Snapshot()
	if v.Phase != Ready || !v.CanOperate() || v.Preflight.Warnings != 1 || !v.Health.Ready || v.Node.Running {
		t.Fatal("offline readiness")
	}
	assertClean(t, v)
	if err := s.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := s.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
	if now := s.Snapshot(); now.Generation <= v.Generation || now.ProcessAlive || now.Phase != Stopped {
		t.Fatal("process retirement")
	}
	if _, err := os.Stat(filepath.Join(d.Data, "owner")); !os.IsNotExist(err) {
		t.Fatal("child still running")
	}
}
