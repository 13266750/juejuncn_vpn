//go:build windows && amd64

package host

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/13266750/juejuncn_vpn/internal/catalog"
	"github.com/13266750/juejuncn_vpn/internal/corestore"
	"github.com/13266750/juejuncn_vpn/internal/engine"
	"github.com/13266750/juejuncn_vpn/internal/importer"
	"github.com/13266750/juejuncn_vpn/internal/local"
	"github.com/13266750/juejuncn_vpn/internal/render"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// TestProductionVM uses the normal registry, HTTP clients, renderer and
// supervisor. The opt-in permits real downloads only in a fresh VMware guest
// test directory containing just this untagged test executable.
func TestProductionVM(t *testing.T) {
	type release struct{ kind, version, tun string }
	cases := []release{
		{catalog.SingBox, "1.14.13", "tun_permission"},
		{catalog.Xray, "26.12.31", "tun_unavailable"},
	}
	folder := "Release71"
	mihomo := os.Getenv("RELEASE72_VM") == "windows-amd64"
	if kind := os.Getenv("RELEASE81_VM"); kind != "" {
		switch kind {
		case catalog.SingBox:
			cases = []release{{kind, "1.14.12", "tun_unverified"}}
		case catalog.Xray:
			cases = []release{{kind, "26.12.22", "tun_unavailable"}}
		case catalog.Mihomo:
			cases = []release{{kind, "1.19.35", "tun_unavailable"}}
		default:
			t.Fatal("unknown VM case")
		}
		folder = "Release81-" + kind
		mihomo = kind == catalog.Mihomo
	} else if mihomo {
		cases = []release{{catalog.Mihomo, "1.19.36", "tun_unavailable"}}
		folder = "Release72"
	} else if os.Getenv("RELEASE71_VM") != "windows-amd64" {
		t.Skip("isolated VM only")
	}
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, "HARDWARE\\DESCRIPTION\\System\\BIOS", registry.QUERY_VALUE)
	if err != nil {
		t.Fatal("VM check")
	}
	defer key.Close()
	model, _, err := key.GetStringValue("SystemProductName")
	if err != nil || !strings.Contains(model, "VMware") || windows.GetCurrentProcessToken().IsElevated() {
		t.Fatal("standard VMware session required")
	}
	root := filepath.Join(os.Getenv("USERPROFILE"), folder)
	exe, err := os.Executable()
	if err != nil || !strings.EqualFold(filepath.Dir(exe), root) || !local.SafeArchivePath(root) {
		t.Fatal("unexpected VM directory")
	}
	files, err := os.ReadDir(root)
	if err != nil || len(files) != 1 || !strings.EqualFold(files[0].Name(), filepath.Base(exe)) || guestCores(t, "") != 0 {
		t.Fatal("guest not empty")
	}
	// Optional guest-only DNS for networks where the VM's default resolution
	// of github.com times out. No static answers, HTTP changes or OS writes.
	if os.Getenv("RELEASE71_DNS") == "223.5.5.5" || os.Getenv("RELEASE72_DNS") == "223.5.5.5" || os.Getenv("RELEASE81_DNS") == "223.5.5.5" {
		previous := net.DefaultResolver
		defer func() { net.DefaultResolver = previous }()
		net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, "223.5.5.5:53")
		}}
		t.Log("guest DNS")
	}
	manager, problem := corestore.NewForExecutable()
	if problem.Code != "" {
		t.Fatal(problem.Code)
	}
	app := filepath.Join(root, "app")
	m, p := OpenManaged(local.Dirs{State: filepath.Join(app, "state"), Data: filepath.Join(app, "managed")}, manager.Managed(), ManagedOptions{UDPAvailable: LocalUDPAvailable()})
	assertManaged(t, p, "")
	defer func() {
		if m.Close() != nil {
			t.Error("shutdown")
		}
	}()
	s := boundService(m)
	ctx := t.Context()
	c := m.Snapshot().ManagedCursor
	input := ManagedInput{Options: importer.Options{Format: catalog.Links}, Data: managedLink("offline", "one")}
	if mihomo {
		input = mihomoSample()
	}
	preview, p := m.PreviewImport(ctx, c, input)
	assertManaged(t, p, "")
	assertManaged(t, m.CommitImport(ctx, c, preview.ID), "")
	for _, tc := range cases {
		if !t.Run(tc.kind, func(t *testing.T) {
			wantTun := tc.kind == catalog.SingBox && tc.version == "1.14.13"
			r := requestFor(s)
			installProductionVM(t, s, tc.kind, tc.version)
			installed := bindingData(t, s.CoreList(ctx, r, tc.kind))
			if installed.Selected != "" || len(installed.Installed) != 1 || installed.Installed[0].Version != tc.version || installed.Installed[0].Capabilities != (CoreCapabilities{Verified: true, TUN: wantTun}) {
				t.Fatal("installed identity")
			}
			bindingData(t, s.CoreSetActive(ctx, r, tc.kind, tc.version, installed.Revision))
			t.Log("selected", tc.version)
			r = requestFor(s)
			plan := bindingData(t, s.PreviewApply(ctx, r, tc.kind))
			if mihomo && (plan.Nodes != 5 || plan.HTTP != engine.MihomoPort || plan.SOCKS != plan.HTTP || plan.Observe || plan.Compatible != uint8(catalog.Meta)) {
				t.Fatal("mihomo plan")
			}
			t.Log("preview", plan.Nodes, plan.HTTP, plan.SOCKS)
			bindingData(t, s.Start(ctx, r, plan.ID))
			r = requestFor(s)
			v := bindingData(t, s.Refresh(ctx, r))
			if v.Kind != tc.kind || v.Version != tc.version || v.Phase != string(engine.Ready) || v.Mode != render.Manual || v.Stale || v.Host != "127.0.0.1" || v.HTTP == 0 || v.SOCKS == 0 || !v.Verified || v.TUN != wantTun || v.ProxyActive || guestCores(t, tc.kind) != 1 {
				t.Fatal("missing ready evidence")
			}
			bindingError(t, s.PreviewTun(ctx, r, true), tc.tun)
			t.Log("ready", tc.tun)
			bindingData(t, s.Stop(ctx, r))
			if !m.engine.Idle() || m.Snapshot().HTTP != 0 || m.Snapshot().SOCKS != 0 || guestCores(t, "") != 0 {
				t.Fatal("process still present")
			}
			for _, port := range []uint16{v.HTTP, v.SOCKS} {
				conn, err := net.DialTimeout("tcp4", net.JoinHostPort(v.Host, strconv.Itoa(int(port))), 5*time.Second)
				if err == nil {
					conn.Close()
					t.Fatal("listener still present")
				}
				if !errors.Is(err, windows.WSAECONNREFUSED) {
					t.Fatal("listener exit unconfirmed")
				}
			}
			t.Log("stopped", tc.version)
		}) {
			return
		}
	}
}

// Simulate retrying the same explicit download on a transient network error.
// Every attempt goes through a new production offer lease and tag check.
func installProductionVM(t *testing.T, s *ManagedService, kind, version string) {
	ctx := t.Context()
	for attempt := 1; ; attempt++ {
		r := requestFor(s)
		list := s.CoreAvailable(ctx, r, kind)
		if attempt < 4 && (list.Issue.Code == string(corestore.TimedOut) || list.Issue.Code == string(corestore.Unavailable)) {
			t.Log("retry discovery", list.Issue.Code)
			continue
		}
		offers := bindingData(t, list)
		found := false
		for _, o := range offers.Items {
			if !o.Capabilities.Verified && o.Blocked.Code != "" {
				continue
			}
			// The other tested version may be visible too. Never substitute it.
			want := CoreCapabilities{Verified: true, TUN: kind == catalog.SingBox && o.Version == "1.14.13"}
			if productionFeatures(engine.Kind(kind), o.Version) == 0 || o.Capabilities != want || o.Blocked.Code != "" {
				t.Fatal("unexpected approval")
			}
			if o.Version == version {
				if found {
					t.Fatal("duplicate offer")
				}
				found = true
			}
		}
		if !found {
			t.Fatal("approved release absent")
		}
		t.Log("discovered", version, attempt)
		job := bindingData(t, s.CoreDownload(r, kind, "v"+version))
		for job.Active {
			select {
			case <-ctx.Done():
				t.Fatal("transfer timeout")
			case <-time.After(250 * time.Millisecond):
			}
			job = bindingData(t, s.CoreProgress(r))
		}
		if job.Phase == "done" && job.Issue.Code == "" && job.Warning.Code == "" {
			return
		}
		if attempt >= 4 || job.Warning.Code != "" || (job.Issue.Code != string(corestore.TimedOut) && job.Issue.Code != string(corestore.Unavailable)) {
			t.Fatal("install", job.Issue.Code, job.Warning.Code)
		}
		t.Log("retry", job.Issue.Code)
	}
}

func guestCores(t *testing.T, kind string) int {
	t.Helper()
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		t.Fatal("process snapshot")
	}
	defer windows.CloseHandle(snap)
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	n := 0
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		name := strings.ToLower(windows.UTF16ToString(e.ExeFile[:]))
		if name == "sing-box.exe" || name == "xray.exe" || name == "mihomo-windows-amd64.exe" {
			want := kind + ".exe"
			if kind == catalog.Mihomo {
				want = "mihomo-windows-amd64.exe"
			}
			if kind != "" && name != want {
				t.Fatal("unexpected core")
			}
			n++
		}
	}
	if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		t.Fatal("process enumeration")
	}
	return n
}
