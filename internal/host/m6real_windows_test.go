//go:build windows && amd64 && m1real && m6real

package host

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/13266750/juejuncn_vpn/internal/backup"
	"github.com/13266750/juejuncn_vpn/internal/catalog"
	"github.com/13266750/juejuncn_vpn/internal/corestore"
	"github.com/13266750/juejuncn_vpn/internal/engine"
	"github.com/13266750/juejuncn_vpn/internal/importer"
	"github.com/13266750/juejuncn_vpn/internal/local"
	"github.com/13266750/juejuncn_vpn/internal/platform/sysproxy"
	"github.com/13266750/juejuncn_vpn/internal/platform/tun"
	"github.com/13266750/juejuncn_vpn/internal/render"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// The selected nodes are TCP probe targets only. No test credentials are sent.
// Requests to the policy probe and the in-VM fixture have explicit direct rules.
const m6InputBase = `proxies:
  - {name: A, type: trojan, server: cp.cloudflare.com, port: 443, password: synthetic-a}
  - {name: B, type: trojan, server: www.cloudflare.com, port: 443, password: synthetic-b}
proxy-groups:
  - {name: choice, type: select, proxies: [A, B]}
rules:
  - DOMAIN,unused.invalid,choice
  - DOMAIN,cp.cloudflare.com,DIRECT
  - IP-CIDR,127.0.0.0/8,DIRECT
`

const m6Input = m6InputBase + "  - MATCH,REJECT"

// The proxy fixture's catch-all must not reject the probe's own CRL fetches.
// This exact host is not added to user policies or to the other VM fixtures.
const m6ProxyInput = m6InputBase + `  - DOMAIN,` + m6CRLHost + `,DIRECT
  - MATCH,REJECT`

func m6Guard(t *testing.T) string {
	t.Helper()
	k, e := registry.OpenKey(registry.LOCAL_MACHINE, `HARDWARE\DESCRIPTION\System\BIOS`, registry.QUERY_VALUE)
	if e != nil {
		t.Fatal("VM check")
	}
	defer k.Close()
	model, _, e := k.GetStringValue("SystemProductName")
	exe, _ := os.Executable()
	root := filepath.Join(os.Getenv("USERPROFILE"), "M6B-Bin")
	if e != nil || !strings.Contains(model, "VMware") || os.Getenv("M6_REAL") != "M6B-VM" || !strings.EqualFold(filepath.Dir(exe), root) {
		t.Fatal("VM guard")
	}
	return root
}

func m6Check(t *testing.T, stage string, issue Issue) {
	t.Helper()
	if issue.Code != "" {
		t.Fatalf("M6 %s FAIL %s %s %s", stage, issue.Code, issue.Cause, issue.Detail)
	}
}

func TestM6Gate(t *testing.T) {
	m6Guard(t)
	op := catalog.NewID()
	s, err := (tun.Native{}).Inspect(t.Context(), tun.Target{Operation: op, Name: render.TunName(op)}, "")
	if err != nil {
		t.Fatal("M6 GATE FAIL inspect")
	}
	p := tunRequirements(s)
	t.Logf("M6 GATE elevated=%t protected=%t driver=%q baseline=%t ownership=%t code=%s",
		s.Elevated, s.Protected, s.Driver, s.Baseline.Valid(), s.OwnershipReady, p.Code)
	if s.Baseline.Valid() {
		t.Logf("M6 observed=%+v", s.Observed)
	}
	want := "tun_permission"
	if s.Elevated {
		want = "tun_driver_missing"
		if s.Driver == tun.DriverRunning {
			want = "tun_unprotected" // standalone probe has no pinned managed inputs
		}
	}
	if s.Elevated != (s.Driver != "") || s.Protected || s.OwnershipReady || s.Owner != "" || s.CreatorGeneration != "" ||
		s.Proven != (tun.Objects{}) || s.Traffic != (tun.TrafficProof{}) || p.Code != want || p.Hint == "" {
		t.Fatal("M6 GATE FAIL result")
	}
}

func TestM6LoginChild(t *testing.T) {
	m6Guard(t)
	if os.Getenv("M6_LOGIN") != "child" {
		t.Fatal("guard")
	}
	f, e := os.OpenFile("login-marker", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		t.Fatal("marker")
	}
	f.Close()
}

func m6Login(t *testing.T, m *ManagedCoordinator) {
	ctx, c := t.Context(), m.Snapshot().ManagedCursor
	state, p := m.AutostartStatus(ctx, c)
	m6Check(t, "login-baseline", p)
	if state.Present {
		t.Fatal("M6 LOGIN BLOCKED existing")
	}
	defer func() {
		s, p := m.SetAutostart(context.Background(), c, false)
		if s.Present || p.Code != "" {
			t.Error("M6 LOGIN FAIL cleanup")
		}
	}()
	state, p = m.SetAutostart(ctx, c, true)
	m6Check(t, "login-write", p)
	if !state.Enabled {
		t.Fatal("M6 LOGIN FAIL disabled")
	}
	key, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Run`, registry.QUERY_VALUE)
	if err != nil {
		t.Fatal("M6 LOGIN FAIL read")
	}
	defer key.Close()
	line, typ, err := key.GetStringValue("juejuncn_vpn")
	exe, _ := os.Executable()
	if err != nil || typ != registry.SZ || line != "\""+exe+"\"" {
		t.Fatal("M6 LOGIN FAIL mismatch")
	}
	cmd := exec.CommandContext(ctx, line[1:len(line)-1], "-test.run=^TestM6LoginChild$")
	cmd.Env = append(os.Environ(), "M6_LOGIN=child")
	if cmd.Run() != nil || os.Remove("login-marker") != nil {
		t.Fatal("M6 LOGIN FAIL launch")
	}
	state, p = m.SetAutostart(ctx, c, false)
	m6Check(t, "login-delete", p)
	if state.Present {
		t.Fatal("M6 LOGIN FAIL retained")
	}
	t.Log("M6 LOGIN PASS read execute delete")
}

func m6Open(t *testing.T, root string, vm *corestore.M1VM, archive *string) *ManagedCoordinator {
	t.Helper()
	d := local.Dirs{State: filepath.Join(root, "state"), Data: filepath.Join(root, "managed")}
	opts := ManagedOptions{Features: func(engine.Kind, string) render.Features {
		return render.Trojan | render.TLS | render.Routing | render.Reject
	},
		ConfirmObservation: true, ControlIsolated: func(k engine.Kind, v string) bool { return k == engine.SingBox && v == "1.14.13" },
		ChooseArchive: func(context.Context, string) (string, error) { return *archive, nil }}
	m, p := OpenManaged(d, vm.Registry, opts)
	m6Check(t, "open", p)
	return m
}

func m6Import(t *testing.T, m *ManagedCoordinator) catalog.ProfileView {
	return m6ImportProfile(t, m, m6Input)
}

func m6ImportProfile(t *testing.T, m *ManagedCoordinator, input string) catalog.ProfileView {
	t.Helper()
	c := m.Snapshot().ManagedCursor
	pre, p := m.PreviewImport(t.Context(), c, ManagedInput{Options: importer.Options{Format: catalog.Clash}, Data: []byte(input)})
	m6Check(t, "import", p)
	m6Check(t, "commit-import", m.CommitImport(t.Context(), c, pre.ID))
	if len(pre.Profile.Groups) != 1 || len(pre.Profile.Nodes) != 2 {
		t.Fatal("M6 IMPORT FAIL shape")
	}
	m6Check(t, "select", m.SelectNode(t.Context(), m.Snapshot().ManagedCursor, pre.Profile.ID, pre.Profile.Groups[0].ID, pre.Profile.Nodes[0].ID))
	s := boundService(m)
	r := requestFor(s)
	cfg := bindingData(t, s.Settings(r))
	cfg.Observe = true
	bindingData(t, s.SaveSettings(t.Context(), r, cfg))
	return pre.Profile
}

func m6Archive(t *testing.T, m *ManagedCoordinator, path *string, root string) {
	s := boundService(m)
	ctx := t.Context()
	for _, mode := range []string{backup.Redacted, backup.Local} {
		*path = filepath.Join(root, catalog.NewID()+".jvbackup")
		r := requestFor(s)
		bindingData(t, s.ExportArchive(ctx, r, mode))
		b, err := os.ReadFile(*path)
		if err != nil || bytes.Contains(b, []byte("synthetic-")) || bytes.Contains(b, []byte("www.cloudflare.com")) {
			t.Fatal("M6 ARCHIVE FAIL privacy")
		}
		good := *path
		*path = filepath.Join(root, catalog.NewID()+".jvbackup")
		if os.WriteFile(*path, b[:len(b)/2], 0600) != nil {
			t.Fatal("M6 ARCHIVE FAIL fixture")
		}
		if s.PreviewRestore(ctx, r).Issue.Code == "" || requestFor(s).ExpectedRevision != r.ExpectedRevision {
			t.Fatal("M6 ARCHIVE FAIL corrupt")
		}
		*path = good
		preview := bindingData(t, s.PreviewRestore(ctx, r))
		if preview.Mode != mode || preview.After.Nodes != 2 {
			t.Fatal("M6 ARCHIVE FAIL counts")
		}
		if mode == backup.Redacted {
			if preview.After.MissingNodes != 2 {
				t.Fatal("M6 ARCHIVE FAIL redaction")
			}
			m6Check(t, "cancel", m.CancelPreview(preview.ID))
		} else {
			bindingData(t, s.RestoreArchive(ctx, r, preview.ID))
			after := requestFor(s)
			if after.ExpectedRevision != r.ExpectedRevision+1 || after.Generation == r.Generation || !bindingData(t, s.BackupPreview(after)).Restored {
				t.Fatal("M6 ARCHIVE FAIL readback")
			}
		}
		t.Logf("M6 ARCHIVE PASS %s", mode)
	}
}

func m6Start(t *testing.T, m *ManagedCoordinator, k engine.Kind, apply bool) ManagedSnapshot {
	t.Helper()
	ctx, c := t.Context(), m.Snapshot().ManagedCursor
	plan, p := m.PreviewApply(ctx, c, string(k))
	m6Check(t, "preview", p)
	if k == engine.Xray && plan.Observation.Code != "stats_unavailable" {
		t.Fatal("M6 STATS FAIL fallback")
	}
	if apply {
		p = m.ApplyPlan(ctx, c, plan.ID)
	} else {
		p = m.Start(ctx, c, plan.ID)
	}
	m6Check(t, "start", p)
	v, p := m.Refresh(ctx, m.Snapshot().Generation)
	m6Check(t, "refresh", p)
	if v.Kind != k || v.Phase != engine.Ready || v.Stale || v.Host != "127.0.0.1" || v.HTTP == 0 || v.SOCKS == 0 || v.RunningRevision != c.Revision {
		t.Fatal("M6 READY FAIL evidence")
	}
	return v
}

func m6Stop(t *testing.T, m *ManagedCoordinator, v ManagedSnapshot) {
	t.Helper()
	m6Check(t, "stop", m.Stop(t.Context(), v.Generation))
	if !m.engine.Idle() || m.Snapshot().HTTP != 0 {
		t.Fatal("M6 STOP FAIL engine")
	}
	for _, port := range []uint16{v.HTTP, v.SOCKS} {
		c, e := net.DialTimeout("tcp4", fmt.Sprintf("127.0.0.1:%d", port), time.Second)
		if e == nil {
			c.Close()
			t.Fatal("M6 STOP FAIL listener")
		}
	}
}

func m6Job(t *testing.T, m *ManagedCoordinator, r TestRequest) {
	c := m.Snapshot().ManagedCursor
	plan, p := m.PreviewTest(t.Context(), c, r)
	m6Check(t, "job-preview", p)
	job, p := m.StartTest(t.Context(), c, plan.ID)
	m6Check(t, "job-start", p)
	for end := time.Now().Add(12 * time.Second); time.Now().Before(end) && job.State == "running"; {
		time.Sleep(100 * time.Millisecond)
		job, p = m.Job(c.Generation, job.ID)
		m6Check(t, "job-read", p)
	}
	if job.State != "completed" || len(job.Results) != 1 {
		t.Fatalf("M6 JOB FAIL state %s", job.State)
	}
	a := job.Results[0]
	if a.Code != "" || a.LatencyMS == nil || r.Kind == ProxyHTTPS && !a.ViaProxy {
		t.Errorf("M6 %s FAIL %s %s", r.Kind, a.Stage, a.Code)
		return
	}
	t.Logf("M6 %s PASS %d ms", r.Kind, *a.LatencyMS)
}

func m6Observe(t *testing.T, m *ManagedCoordinator, v ManagedSnapshot) {
	if !v.ObservationEnabled {
		t.Fatal("M6 STATS FAIL unavailable")
	}
	m6Check(t, "sampling", m.SetSamplingVisible(v.Generation, true))
	defer m.SetSamplingVisible(v.Generation, false)
	l, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal("M6 STATS FAIL target")
	}
	defer l.Close()
	c, e := net.DialTimeout("tcp4", fmt.Sprintf("127.0.0.1:%d", v.HTTP), time.Second)
	if e != nil {
		t.Fatal("M6 STATS FAIL dial")
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(7 * time.Second))
	fmt.Fprintf(c, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", l.Addr(), l.Addr())
	res, e := http.ReadResponse(bufio.NewReader(c), &http.Request{Method: "CONNECT"})
	if e != nil || res.StatusCode != 200 {
		t.Fatal("M6 STATS FAIL connect")
	}
	l.(*net.TCPListener).SetDeadline(time.Now().Add(2 * time.Second))
	peer, e := l.Accept()
	if e != nil {
		t.Fatal("M6 STATS FAIL accept")
	}
	defer peer.Close()
	peer.SetDeadline(time.Now().Add(5 * time.Second))
	c.Write([]byte("fixture\n"))
	if b, e := bufio.NewReader(peer).ReadString('\n'); e != nil || b != "fixture\n" {
		t.Fatal("M6 STATS FAIL transfer")
	}
	time.Sleep(2400 * time.Millisecond)
	a, p := m.Traffic(v.Generation)
	m6Check(t, "traffic", p)
	page, p := m.Connections(v.Generation, 0, 10)
	m6Check(t, "connections", p)
	b, _ := json.Marshal(page)
	if !a.Available || a.Stale || !page.Available || page.Total < 1 || bytes.Contains(b, []byte("127.0.0.1")) || bytes.Contains(b, []byte("cloudflare.com")) || bytes.Contains(b, []byte("synthetic-")) {
		t.Fatalf("M6 STATS FAIL %s %s %d", a.Code, page.Code, page.Total)
	}
	t.Logf("M6 STATS PASS rows %d", page.Total)
}

const (
	m6Preconfig = 0 // INTERNET_OPEN_TYPE_PRECONFIG
	m6Direct    = 1 // Only for the CRL reachability control.
)

func m6SystemRequest(target string, access uintptr) (uint32, uintptr) {
	dll := windows.NewLazySystemDLL("wininet.dll")
	closeHandle := dll.NewProc("InternetCloseHandle")
	a, _ := windows.UTF16PtrFromString("M6B")
	h, _, openErr := dll.NewProc("InternetOpenW").Call(uintptr(unsafe.Pointer(a)), access, 0, 0, 0)
	if h == 0 {
		return 0, uintptr(openErr.(windows.Errno))
	}
	defer closeHandle.Call(h)
	ms := uint32(6000)
	for _, opt := range []uintptr{2, 5, 6} {
		dll.NewProc("InternetSetOptionW").Call(h, opt, uintptr(unsafe.Pointer(&ms)), 4)
	}
	url, _ := windows.UTF16PtrFromString(target)
	r, _, requestErr := dll.NewProc("InternetOpenUrlW").Call(h, uintptr(unsafe.Pointer(url)), 0, 0, 0x84280000, 0)
	if r == 0 {
		return 0, uintptr(requestErr.(windows.Errno))
	}
	defer closeHandle.Call(r)
	var status uint32
	size := uint32(4)
	ok, _, queryErr := dll.NewProc("HttpQueryInfoW").Call(r, 19|0x20000000, uintptr(unsafe.Pointer(&status)), uintptr(unsafe.Pointer(&size)), 0)
	if ok == 0 {
		return 0, uintptr(queryErr.(windows.Errno))
	}
	return status, 0
}

func m6Install(t *testing.T, vm *corestore.M1VM, k engine.Kind) bool {
	ctx := t.Context()
	v, i := vm.M6Install(ctx, k)
	if i.Code != "" {
		t.Errorf("M6 INSTALL FAIL %s %s %s", k, v, i.Code)
		return false
	}
	s, i := vm.Installed(ctx, k)
	if i.Code != "" {
		t.Errorf("M6 LIST FAIL %s %s", k, i.Code)
		return false
	}
	eng := engine.New(vm.Registry, engine.Hooks{})
	if _, i = vm.SetActive(ctx, k, v, s.Revision, corestore.SelectionGate{Ready: eng.Idle, InspectVersion: eng.InspectVersion}); i.Code != "" {
		t.Errorf("M6 SELECT FAIL %s %s", k, i.Code)
		return false
	}
	t.Logf("M6 INSTALL PASS %s %s", k, v)
	return true
}

func m6CrashCore(t *testing.T, m *ManagedCoordinator, v ManagedSnapshot) {
	eng := m.engine.(*engine.Supervisor)
	if !eng.M6CrashCore(eng.Snapshot().Generation) {
		t.Fatal("M6 CORE FAIL ownership")
	}
	for end := time.Now().Add(8 * time.Second); time.Now().Before(end); {
		a := m.Snapshot()
		if a.Generation != v.Generation && a.HTTP == 0 && eng.Idle() && a.Problem.Code == "process_exited" {
			m.mu.Lock()
			clean := m.live == nil
			m.mu.Unlock()
			if clean {
				t.Logf("M6 CRASH PASS %s process_exited", v.Kind)
				return
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	a := m.Snapshot()
	t.Fatalf("M6 CRASH FAIL %s %s %s", a.Phase, a.Problem.Code, a.Recovery.Code)
}

func m6Take(t *testing.T, m *ManagedCoordinator, v ManagedSnapshot) {
	ctx := t.Context()
	plan, p := m.ProxyPreview(ctx, v.ManagedCursor)
	m6Check(t, "proxy-preview", p)
	m6Check(t, "proxy-take", m.ProxyTakeover(ctx, v.ManagedCursor, plan.ID))
	status, p := m.ProxyStatus(ctx, v.ManagedCursor)
	m6Check(t, "proxy-status", p)
	if !status.Active || status.Host != "127.0.0.1" || status.Port != v.HTTP {
		t.Fatal("M6 PROXY FAIL readback")
	}
}

func m6Proxy(t *testing.T, m *ManagedCoordinator, k engine.Kind) {
	m6ImportProfile(t, m, m6ProxyInput)
	baseline, code := sysproxy.M6Baseline()
	if code != "" {
		t.Fatalf("M6 PROXY BLOCKED %s", code)
	}
	defer func() {
		if !baseline() {
			t.Error("M6 PROXY FAIL baseline")
		}
	}()
	v := m6Start(t, m, k, false)
	m6Take(t, m, v)
	if !sysproxy.M6ExternalEdit(v.HTTP, func() bool {
		return m.ProxyRestore(t.Context(), v.ManagedCursor).Code == "proxy_recovery_required"
	}) {
		t.Error("M6 EXTERNAL FAIL edit")
	} else {
		t.Log("M6 EXTERNAL PASS unchanged")
	}
	m6Check(t, "proxy-restore", m.ProxyRestore(t.Context(), m.Snapshot().ManagedCursor))
	if !baseline() {
		t.Fatal("M6 PROXY FAIL external restore")
	}
	m6Take(t, m, v)
	if v.ObservationEnabled {
		m6Check(t, "sample", m.SetSamplingVisible(v.Generation, true))
		time.Sleep(1200 * time.Millisecond)
	}
	before, _ := m.Traffic(v.Generation)
	httpsStatus, httpsErr := m6SystemRequest("https://cp.cloudflare.com/generate_204", m6Preconfig)
	t.Logf("M6 HTTPS status %d error %d", httpsStatus, httpsErr)
	httpStatus, httpErr := m6SystemRequest("http://cp.cloudflare.com/generate_204", m6Preconfig)
	t.Logf("M6 HTTP status %d error %d", httpStatus, httpErr)
	time.Sleep(1300 * time.Millisecond)
	after, _ := m.Traffic(v.Generation)
	if httpsStatus != 204 {
		t.Errorf("M6 HTTPS FAIL %s", m6HTTPSFailure(httpsErr))
	}
	// Only probe distribution points after WinINet and traffic sampling.
	// Diagnostic requests must not warm caches or count as proxy evidence.
	m6CheckCRL(t, v.HTTP)
	m6Stop(t, m, v)
	if !baseline() {
		t.Fatal("M6 PROXY FAIL stop")
	}
	t.Log("M6 PROXY PASS stop restored")
	counters := before.Available && after.Available && after.DownloadTotal > before.DownloadTotal
	if httpStatus != 204 || !counters {
		t.Errorf("M6 WININET FAIL http204=%t counters=%t", httpStatus == 204, counters)
	} else {
		t.Log("M6 WININET PASS http204 counters")
	}
	v = m6Start(t, m, k, false)
	m6Take(t, m, v)
	m6Check(t, "proxy-exit", m.Exit(t.Context(), v.Generation))
	if !baseline() {
		t.Fatal("M6 PROXY FAIL exit")
	}
	t.Log("M6 PROXY PASS exit restored")
}

type m6Journal struct {
	managedJournal
	stage     string
	interrupt bool
}

func (j *m6Journal) write(r managedRecord) error {
	if r.Stage == j.stage {
		j.stage = ""
		if j.interrupt {
			if err := j.managedJournal.write(r); err != nil {
				return err
			}
			windows.TerminateProcess(windows.CurrentProcess(), 83)
		}
		return os.ErrPermission
	}
	return j.managedJournal.write(r)
}

func m6Switch(t *testing.T, m *ManagedCoordinator, p catalog.ProfileView, k engine.Kind) {
	ctx := t.Context()
	v := m6Start(t, m, k, false)
	t.Run("observe", func(t *testing.T) { m6Observe(t, m, v) })
	t.Run("tcp", func(t *testing.T) { m6Job(t, m, TestRequest{Kind: TCPConnect, NodeIDs: []string{p.Nodes[0].ID}}) })
	t.Run("https", func(t *testing.T) { m6Job(t, m, TestRequest{Kind: ProxyHTTPS}) })
	selectMember := func(i int) {
		m6Check(t, "select", m.SelectNode(ctx, m.Snapshot().ManagedCursor, p.ID, p.Groups[0].ID, p.Nodes[i].ID))
	}
	selectMember(1)
	next := m6Start(t, m, k, true)
	m.mu.Lock()
	_, ok := m.live.nodes[p.Nodes[1].ID]
	_, old := m.live.nodes[p.Nodes[0].ID]
	m.mu.Unlock()
	if !ok || old || next.Generation == v.Generation || next.RunningRevision <= v.RunningRevision {
		t.Fatal("M6 SWITCH FAIL active")
	}
	selectMember(0)
	c := m.Snapshot().ManagedCursor
	plan, problem := m.PreviewApply(ctx, c, string(k))
	m6Check(t, "switch-preview", problem)
	m.journal = &m6Journal{managedJournal: m.journal, stage: newReady}
	issue := m.ApplyPlan(ctx, c, plan.ID)
	a := m.Snapshot()
	if issue.Code == "" || !a.RolledBack || a.RunningRevision != next.RunningRevision || a.Phase != engine.Ready || a.Recovery.Code != "" {
		t.Fatalf("M6 ROLLBACK FAIL %s %s %s", issue.Code, a.Rollback.Code, a.Recovery.Code)
	}
	t.Logf("M6 SWITCH PASS rollback %s", issue.Code)
	m6Stop(t, m, a)
}

func m6VM(t *testing.T) *corestore.M1VM {
	t.Helper()
	root := m6Guard(t)
	if os.Getenv("M1_REAL_ROOT") != filepath.Join(root, "vmstore") {
		t.Fatal("M6 VM FAIL root")
	}
	vm, i := corestore.OpenM1VM()
	if i.Code != "" {
		t.Fatalf("M6 VM FAIL %s", i.Code)
	}
	return vm
}

func TestM6Interrupt(t *testing.T) {
	vm := m6VM(t)
	if os.Getenv("M6_INTERRUPT") != "child" || !m6Install(t, vm, engine.SingBox) {
		t.Fatal("guard")
	}
	dir := os.Getenv("M6_DIR")
	if filepath.Dir(dir) != vm.Private {
		t.Fatal("guard")
	}
	archive := ""
	m := m6Open(t, dir, vm, &archive)
	defer m.Close()
	m6Import(t, m)
	v := m6Start(t, m, engine.SingBox, false)
	m6Take(t, m, v)
	m.journal = &m6Journal{managedJournal: m.journal, stage: prepared, interrupt: true}
	m6Start(t, m, engine.SingBox, true)
	t.Fatal("M6 INTERRUPT FAIL alive")
}

func m6Recovery(t *testing.T, vm *corestore.M1VM, dir string) {
	baseline, code := sysproxy.M6Baseline()
	if code != "" {
		t.Fatalf("M6 RECOVER BLOCKED %s", code)
	}
	exe, _ := os.Executable()
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestM6Interrupt$")
	cmd.Env = append(os.Environ(), "M6_INTERRUPT=child", "M6_DIR="+dir)
	_ = cmd.Run()
	changed := !baseline()
	journal := filepath.Join(dir, "state", "proxy-transaction.json")
	_, err := os.Stat(journal)
	archive := ""
	m := m6Open(t, dir, vm, &archive)
	defer m.Close()
	v := m.Snapshot()
	_, gone := os.Stat(journal)
	if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 83 || !changed || err != nil || !baseline() || !os.IsNotExist(gone) || v.ProxyActive || v.HTTP != 0 || v.LastGoodRevision == 0 || v.Problem.Code != "apply_interrupted" || v.Recovery.Code != "cleanup_pending" {
		t.Fatalf("M6 RECOVER FAIL changed=%t base=%t %s %s", changed, baseline(), v.Problem.Code, v.Recovery.Code)
	}
	t.Log("M6 RECOVER PASS exit83 proxy restored interrupted cleanup_pending")
}

func TestM6VM(t *testing.T) {
	root := m6Guard(t)
	if windows.GetCurrentProcessToken().IsElevated() {
		t.Fatal("M6 VM FAIL elevated")
	}
	vm := m6VM(t)
	run := func(name string, fn func(*testing.T, *ManagedCoordinator, *string)) {
		t.Run(name, func(t *testing.T) {
			var archive string
			m := m6Open(t, filepath.Join(vm.Private, catalog.NewID()), vm, &archive)
			defer func() {
				if m.Close() != nil {
					t.Error("M6 CLOSE FAIL")
				}
			}()
			m6Check(t, "startup", m.Snapshot().Recovery)
			fn(t, m, &archive)
		})
	}
	if os.Getenv("M6_ONLY") == "proxy" {
		if m6Install(t, vm, engine.SingBox) {
			run("proxy", func(t *testing.T, m *ManagedCoordinator, _ *string) { m6Proxy(t, m, engine.SingBox) })
		}
		return
	}
	run("login", func(t *testing.T, m *ManagedCoordinator, _ *string) { m6Login(t, m) })
	run("archive", func(t *testing.T, m *ManagedCoordinator, path *string) { m6Import(t, m); m6Archive(t, m, path, root) })
	if os.Getenv("M6_PLATFORM") == "only" {
		return
	}
	for _, k := range []engine.Kind{engine.SingBox, engine.Xray} {
		if !m6Install(t, vm, k) {
			continue
		}
		ready := false
		run(string(k), func(t *testing.T, m *ManagedCoordinator, path *string) {
			m6Import(t, m)
			v := m6Start(t, m, k, false)
			t.Logf("M6 READY PASS %s %s", k, v.Version)
			ready = true
			_, p := m.PreviewTun(t.Context(), v.ManagedCursor, true)
			if k == engine.Xray && p.Code != "tun_unavailable" || k == engine.SingBox && p.Code != "tun_unverified" {
				t.Errorf("M6 TUN FAIL %s", p.Code)
			} else {
				t.Logf("M6 TUN PASS denied %s", p.Code)
			}
			m6Stop(t, m, v)
			m6Archive(t, m, path, root)
			v = m6Start(t, m, k, false)
			t.Log("M6 RESTORED PASS ready")
			m6CrashCore(t, m, v)
		})
		if !ready {
			continue
		}
		run("cycles-"+string(k), func(t *testing.T, m *ManagedCoordinator, _ *string) {
			m6Import(t, m)
			for i := 0; i < 10; i++ {
				m6Start(t, m, k, false)
				v := m6Start(t, m, k, true)
				m6Stop(t, m, v)
			}
			t.Logf("M6 CYCLES PASS %s start10 apply10 stop10", k)
		})
		if k == engine.SingBox {
			run("switch", func(t *testing.T, m *ManagedCoordinator, _ *string) { p := m6Import(t, m); m6Switch(t, m, p, k) })
			run("proxy", func(t *testing.T, m *ManagedCoordinator, _ *string) { m6Proxy(t, m, k) })
			t.Run("recover", func(t *testing.T) { m6Recovery(t, vm, filepath.Join(vm.Private, catalog.NewID())) })
		}
	}
}
