//go:build windows && amd64 && m1real

package engine

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"github.com/13266750/juejuncn_vpn/internal/corestore"
	"github.com/13266750/juejuncn_vpn/internal/local"
	"golang.org/x/sys/windows"
)

// Observe the actual supervisor-owned children. Do not launch a second copy
// or read their raw output. The supervisor remains the only waiter.
type acceptanceBackend struct {
	native
	t               *testing.T
	started, closed int
}
type measuredProcess struct {
	process
	backend *acceptanceBackend
	stage   string
	began   time.Time
}

func (b *acceptanceBackend) launch(ctx context.Context, cmd command) (process, Code) {
	stage := "run"
	if len(cmd.args) == 1 {
		stage = "version"
	} else if cmd.args[0] == "check" || len(cmd.args) > 1 && cmd.args[1] == "-test" {
		stage = "check"
	}
	start := time.Now()
	p, code := b.native.launch(ctx, cmd)
	if p == nil {
		b.t.Logf("stage=%s launch=%s", stage, code)
		return nil, code
	}
	b.started++
	return &measuredProcess{p, b, stage, start}, code
}
func (p *measuredProcess) wait() (uint32, bool) {
	exit, ok := p.process.wait()
	p.backend.t.Logf("stage=%s exit=%d reaped=%t elapsed=%s", p.stage, exit, ok, time.Since(p.began))
	return exit, ok
}
func (p *measuredProcess) terminateJob() bool {
	ok := p.process.terminateJob()
	p.backend.t.Logf("stage=%s forced_job_stop=%t", p.stage, ok)
	return ok
}
func (p *measuredProcess) close() {
	// JOBOBJECT_BASIC_ACCOUNTING_INFORMATION includes ActiveProcesses after
	// the four time counters, page-fault count and total process count.
	type accounting struct {
		Times                             [4]int64
		Faults, Total, Active, Terminated uint32
	}
	var info accounting
	w, ok := p.process.(*winProcess)
	clean := false
	if ok && w.job != 0 {
		until := time.Now().Add(time.Second)
		for {
			err := windows.QueryInformationJobObject(w.job, 1, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)), nil)
			if err != nil {
				break
			}
			if info.Active == 0 && info.Total == 1 {
				clean = true
				break
			}
			if time.Now().After(until) {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	p.process.close()
	p.backend.closed++
	if !clean {
		p.backend.t.Errorf("stage=%s job_cleanup_unconfirmed active=%d", p.stage, info.Active)
	}
}

func TestM1RealEngine(t *testing.T) {
	if os.Getenv("M1_REAL_ROOT") == "" {
		t.Skip("M1_REAL_ROOT unset")
	}
	vm, i := corestore.OpenM1VM()
	if i.Code != "" {
		t.Fatalf("stage=isolated_root code=%s", i.Code)
	}
	if i = vm.Recover(t.Context()); i.Code != "" {
		t.Fatalf("stage=recovery code=%s", i.Code)
	}
	noop := func(context.Context, string) error { return nil }
	s := New(vm.Registry, Hooks{BeforeStop: noop, AfterStop: noop})
	for _, k := range []Kind{SingBox, Xray} {
		versions, i := vm.OpenPair(k)
		if i.Code != "" {
			t.Errorf("stage=verified_pair kind=%s code=%s run store first under same VM account", k, i.Code)
			continue
		}
		for _, v := range versions {
			t.Run(string(k)+"/"+v, func(t *testing.T) {
				b := &acceptanceBackend{t: t}
				s.backend = b
				view, i := vm.Installed(t.Context(), k)
				if i.Code != "" {
					t.Fatalf("stage=inventory code=%s", i.Code)
				}
				result, i := vm.SetActive(t.Context(), k, v, view.Revision, corestore.SelectionGate{Ready: s.Idle, InspectVersion: s.InspectVersion})
				if i.Code != "" || result.Warning.Code != "" {
					t.Fatalf("stage=selection code=%s warning=%s", i.Code, result.Warning.Code)
				}
				exerciseCore(t, vm, s, b, k, v)
			})
			if !s.Idle() {
				t.Fatal("stage=recovery unresolved process, refusing next launch")
			}
		}
	}
}

func highListener(t *testing.T) net.Listener {
	t.Helper()
	for range 20 {
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal("stage=loopback_bind")
		}
		if l.Addr().(*net.TCPAddr).Port >= 10000 {
			return l
		}
		l.Close()
	}
	t.Fatal("stage=no_high_port")
	return nil
}

func configFor(k Kind, ports Ports) []byte {
	if k == SingBox {
		return fmt.Appendf(nil, "{\"log\":{\"level\":\"error\"},\"inbounds\":[{\"type\":\"mixed\",\"listen\":\"127.0.0.1\",\"listen_port\":%d}],\"outbounds\":[{\"type\":\"direct\",\"tag\":\"direct\"}]}", ports.HTTP)
	}
	return fmt.Appendf(nil, "{\"log\":{\"loglevel\":\"error\"},\"inbounds\":[{\"protocol\":\"http\",\"listen\":\"127.0.0.1\",\"port\":%d,\"settings\":{}},{\"protocol\":\"socks\",\"listen\":\"127.0.0.1\",\"port\":%d,\"settings\":{\"auth\":\"noauth\",\"udp\":false}}],\"outbounds\":[{\"protocol\":\"freedom\",\"settings\":{}}]}", ports.HTTP, ports.SOCKS)
}

func exerciseCore(t *testing.T, vm *corestore.M1VM, s *Supervisor, b *acceptanceBackend, k Kind, v string) {
	ctx := t.Context()
	target := highListener(t)
	var hits atomic.Int32
	srv := &http.Server{ReadHeaderTimeout: 3 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/m1" {
			w.WriteHeader(404)
			return
		}
		hits.Add(1)
		w.WriteHeader(http.StatusNoContent)
	})}
	go func() { _ = srv.Serve(target) }()
	defer srv.Close()
	held := highListener(t)
	defer held.Close()
	second := highListener(t)
	defer second.Close()
	ports := Ports{HTTP: held.Addr().(*net.TCPAddr).Port, SOCKS: second.Addr().(*net.TCPAddr).Port}
	listeners, p := ports.Listeners(k, false)
	if p.Code != "" {
		t.Fatal("stage=plan")
	}
	// Only the HTTP port should be occupied. Windows need not enumerate
	// simultaneous listeners in the order in which they were created.
	second.Close()
	if p = s.CheckPorts(ctx, k, ports, false); p.Code != PortInUse || int(p.Port) != ports.HTTP {
		t.Fatalf("stage=occupied_table code=%s", p.Code)
	}
	if p = b.reserve(ctx, listeners); p.Code != PortInUse {
		t.Fatalf("stage=exclusive_bind code=%s", p.Code)
	}
	held.Close()
	t.Log("stage=occupied rejected=true")
	dir, err := os.MkdirTemp(vm.Private, "runtime-")
	if err != nil || local.CheckPrivate(dir, true) != nil {
		t.Fatal("stage=private_runtime")
	}
	config := filepath.Join(dir, "config.json")
	defer func() {
		if !s.Idle() {
			stop, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			if p := s.Stop(stop); p.Code != "" {
				t.Errorf("stage=emergency_stop code=%s", p.Code)
				return
			}
		}
		if os.Remove(config) != nil || os.Remove(dir) != nil {
			t.Error("stage=runtime_cleanup")
		}
	}()
	plan := Plan{Kind: k, Version: v, Ports: ports, Config: config}
	write := func(data []byte) {
		if os.WriteFile(config, data, 0600) != nil || local.CheckPrivate(config, false) != nil {
			t.Fatal("stage=config_write")
		}
		plan.ConfigDigest = sha256.Sum256(data)
		plan.Revision++
	}
	write([]byte("{"))
	before := b.started
	if p = s.Start(ctx, plan); p.Code != ConfigInvalid || !s.Idle() || b.started-before != 2 || b.closed != b.started {
		t.Fatalf("stage=negative_preflight code=%s", p.Code)
	}
	t.Log("stage=negative_preflight rejected=true")
	for round := 1; round <= 3; round++ {
		write(configFor(k, ports))
		began := time.Now()
		if p = s.Start(ctx, plan); p.Code != "" {
			t.Fatalf("stage=start round=%d code=%s purpose=%s port=%d elapsed=%s", round, p.Code, p.Purpose, p.Port, time.Since(began))
		}
		view := s.Snapshot()
		if !view.CanOperate() || view.Version != v || view.Kind != k || view.Evidence.HTTP != uint16(ports.HTTP) ||
			k == Xray && view.Evidence.SOCKS != uint16(ports.SOCKS) || k == SingBox && view.Evidence.SOCKS != view.Evidence.HTTP {
			t.Fatal("stage=ready_evidence")
		}
		t.Logf("stage=ready round=%d elapsed=%s http=%d socks=%d", round, time.Since(began), view.Evidence.HTTP, view.Evidence.SOCKS)
		for _, route := range []struct {
			scheme string
			port   uint16
		}{{"http", view.Evidence.HTTP}, {"socks5", view.Evidence.SOCKS}} {
			if p = s.Refresh(ctx, view.Generation); p.Code != "" {
				t.Fatalf("stage=refresh code=%s", p.Code)
			}
			count := hits.Load()
			if !forwardLocal(ctx, route.scheme, route.port, target.Addr().String()) || hits.Load() != count+1 {
				t.Fatalf("stage=loopback_forward protocol=%s", route.scheme)
			}
		}
		began = time.Now()
		if p = s.Stop(ctx); p.Code != "" {
			t.Fatalf("stage=stop code=%s elapsed=%s", p.Code, time.Since(began))
		}
		elapsed := time.Since(began)
		if !s.Idle() || s.CanOperate(view.Generation) || b.closed != b.started || s.Snapshot().Phase != Stopped {
			t.Fatal("stage=process_cleanup")
		}
		if p = s.CheckPorts(ctx, k, ports, false); p.Code != "" {
			t.Fatalf("stage=listener_cleanup code=%s port=%d", p.Code, p.Port)
		}
		t.Logf("stage=stop round=%d elapsed=%s forwards=2 listeners=0 jobs_closed=%d processes=0", round, elapsed, b.closed)
	}
}

// Force even loopback HTTP traffic through the explicit proxy. The transport
// can dial only the supervisor's verified IPv4 endpoint. No redirects or DNS.
func forwardLocal(ctx context.Context, scheme string, port uint16, target string) bool {
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	tr := &http.Transport{Proxy: http.ProxyURL(&url.URL{Scheme: scheme, Host: addr}), DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, address string) (net.Conn, error) {
			if address != addr {
				return nil, net.ErrClosed
			}
			return (&net.Dialer{}).DialContext(ctx, "tcp4", addr)
		}}
	defer tr.CloseIdleConnections()
	client := http.Client{Timeout: 5 * time.Second, Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, "GET", "http://"+target+"/m1", nil)
	if err != nil {
		return false
	}
	res, err := client.Do(req)
	if err != nil {
		return false
	}
	res.Body.Close()
	return res.StatusCode == http.StatusNoContent
}
