package host

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/catalog"
	"github.com/13266750/juejuncn_vpn/internal/corestore"
	"github.com/13266750/juejuncn_vpn/internal/engine"
	"github.com/13266750/juejuncn_vpn/internal/observe"
)

type statsRegistry struct{ managedVersions }

func (r statsRegistry) Installed(ctx context.Context, k engine.Kind) (corestore.Snapshot, corestore.Issue) {
	s, p := r.managedVersions.Installed(ctx, k)
	for i := range s.Installed {
		s.Installed[i].Capabilities.Observation = true
	}
	return s, p
}

func TestManagedObservationGates(t *testing.T) {
	for _, tc := range []struct {
		name                                      string
		kind                                      string
		preference, confirm, capability, isolated bool
	}{
		{"disabled", catalog.SingBox, false, true, true, true},
		{"not-confirmed", catalog.SingBox, true, false, true, true},
		{"release", catalog.SingBox, true, true, false, true},
		{"isolation", catalog.SingBox, true, true, true, false},
		{"xray", catalog.Xray, true, true, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newManagedHarness(t)
			h.save()
			s, _ := h.store.Load()
			s.Settings.Observe = tc.preference
			h.store.graphs[s.Revision] = s
			if tc.capability {
				h.registry = statsRegistry{h.reg}
			}
			h.opts.ConfirmObservation = tc.confirm
			h.opts.ControlIsolated = func(engine.Kind, string) bool { return tc.isolated }
			out := h.preview(tc.kind)
			if out.Summary.Observe || (out.Observation.Code == "stats_unavailable") != tc.preference {
				t.Fatal("optional capability improperly selected")
			}
			assertManaged(t, h.Start(t.Context(), h.current(), out.ID), "")
			gen := h.current().Generation
			assertManaged(t, h.SetSamplingVisible(gen, true), "stats_unavailable")
			v, p := h.Traffic(gen)
			assertManaged(t, p, "stats_unavailable")
			if v.Available || !v.Stale || v.UploadTotal != "" || v.Reason == "" || tc.kind == catalog.Xray && v.Reason != "xray_unverified" {
				t.Fatal("disabled traffic not explicit")
			}
			page, p := h.Connections(gen, 0, 100)
			assertManaged(t, p, "stats_unavailable")
			if !page.Stale || page.Available || len(page.Items) > 0 {
				t.Fatal("unavailable list")
			}
			state := h.Snapshot()
			if state.Phase != engine.Ready || state.Stale || state.Problem.Code != "" || state.ObservationEnabled {
				t.Fatal("missing telemetry affected main service")
			}
			checkManagedSafe(t, []any{v, page, state, out})
		})
	}
}

func readController(t *testing.T, p engine.Plan) string {
	t.Helper()
	b, err := os.ReadFile(p.Config)
	var config struct {
		Experimental struct {
			Clash struct {
				Controller string `json:"external_controller"`
				Secret     string
			} `json:"clash_api"`
		}
	}
	if err != nil || json.Unmarshal(b, &config) != nil || !p.Observe || config.Experimental.Clash.Secret == "" ||
		config.Experimental.Clash.Controller != fmt.Sprintf("127.0.0.1:%d", p.Ports.ClashAPI) {
		t.Fatal("wrong controller configuration")
	}
	return config.Experimental.Clash.Secret
}

func waitTestCondition(t *testing.T, ok func() bool) {
	t.Helper()
	until := time.Now().Add(5 * time.Second)
	for !ok() {
		if time.Now().After(until) {
			t.Fatal("timed out waiting for managed state")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestManagedObservationBoundToPlan(t *testing.T) {
	var auth atomic.Value
	var denied, served atomic.Bool
	streamClosed := make(chan struct{}, 4)
	var id string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != auth.Load() || r.Method != http.MethodGet || r.URL.RawQuery != "" {
			t.Error("unexpected controller request")
			w.WriteHeader(403)
			return
		}
		served.Store(true)
		if denied.Load() {
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case "/connections":
			fmt.Fprintf(w, `{"uploadTotal":100,"downloadTotal":2,"connections":[{"metadata":{"network":"tcp","host":"private.example"},"chains":["out-%s"],"upload":10,"download":20}]}`, id)
		case "/traffic":
			io.WriteString(w, "{\"up\":10,\"down\":20}\n")
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			streamClosed <- struct{}{}
		default:
			t.Error("unexpected control path")
		}
	}))
	t.Cleanup(server.Close)
	h := newManagedHarness(t)
	id = h.save().Nodes[0].ID
	s, _ := h.store.Load()
	s.Settings.Observe = true
	port := server.Listener.Addr().(*net.TCPAddr).Port
	s.Settings.Ports.ClashAPI = port
	h.store.graphs[s.Revision] = s
	h.registry = statsRegistry{h.reg}
	h.opts.ConfirmObservation = true
	h.opts.ControlIsolated = func(k engine.Kind, version string) bool { return k == engine.SingBox && version == "1.2.3" }
	h.core.allowObservation = true
	h.core.verify = func(gen string, l engine.Listener) bool { return l.Purpose == engine.ClashAPI && int(l.Port) == port }
	out := h.preview("")
	if !out.Summary.Observe || len(out.Summary.Listeners) != 2 {
		t.Fatal("controller not in approved preview")
	}
	assertManaged(t, h.Start(t.Context(), h.current(), out.ID), "")
	gen := h.current().Generation
	first := readController(t, h.core.starts[0])
	auth.Store("Bearer " + first)
	v, p := h.Traffic(gen)
	assertManaged(t, p, "stats_unavailable")
	if served.Load() || !v.Stale || v.Reason != "hidden" {
		t.Fatal("sampling before visibility")
	}
	assertManaged(t, h.SetSamplingVisible(gen, true), "")
	waitTestCondition(t, func() bool { v, _ := h.Traffic(gen); return v.UploadTotal == "100" && v.DownloadBPS == "20" })
	page, p := h.Connections(gen, 0, 1)
	assertManaged(t, p, "")
	if len(page.Items) != 1 || page.Items[0].Outbound != "节点 1" || page.Revision != s.Revision || page.Generation != gen {
		t.Fatal("wrong local outbound mapping")
	}
	checkManagedSafe(t, []any{page, out, h.Snapshot()})
	assertManaged(t, h.SetSamplingVisible("old", false), "stale_generation")
	assertManaged(t, h.switchTo(catalog.SingBox), "")
	awaitManaged(t, streamClosed)
	second := readController(t, h.core.starts[1])
	if first == second || h.current().Generation == gen {
		t.Fatal("controller identity reused on restart")
	}
	v, p = h.Traffic(gen)
	assertManaged(t, p, "stale_generation")
	if v.Available || v.UploadTotal != "" {
		t.Fatal("old view visible after restart")
	}
	gen = h.current().Generation
	auth.Store("Bearer " + second)
	denied.Store(true)
	served.Store(false)
	assertManaged(t, h.SetSamplingVisible(gen, true), "")
	waitTestCondition(t, served.Load)
	v, p = h.Traffic(gen)
	assertManaged(t, p, "stats_unavailable")
	if !v.Stale || h.Snapshot().Problem.Code != "" || h.Snapshot().Stale {
		t.Fatal("auth failure affected entry")
	}
	assertManaged(t, h.SetSamplingVisible(gen, false), "")
	denied.Store(false)
	assertManaged(t, h.SetSamplingVisible(gen, true), "")
	waitTestCondition(t, func() bool { v, _ := h.Traffic(gen); return v.UploadTotal == "100" && v.DownloadBPS == "20" })
	h.core.crash()
	awaitManaged(t, streamClosed)
	waitTestCondition(t, func() bool { return h.current().Generation != gen })
	_, p = h.Connections(gen, 0, 1)
	assertManaged(t, p, "stale_generation")
}

type lateObservation struct {
	started  chan struct{}
	release  chan struct{}
	returned chan struct{}
}

func (l lateObservation) Snapshot(context.Context) (observe.Sample, error) {
	close(l.started)
	<-l.release
	close(l.returned)
	return observe.Sample{Totals: &observe.Counters{Upload: 900}}, nil
}

func TestManagedObservationLateAfterSwitch(t *testing.T) {
	h := newManagedHarness(t)
	h.start()
	gen := h.current().Generation
	l := lateObservation{make(chan struct{}), make(chan struct{}), make(chan struct{})}
	h.mu.Lock()
	h.live.source = l
	h.mu.Unlock()
	assertManaged(t, h.SetSamplingVisible(gen, true), "")
	awaitManaged(t, l.started)
	assertManaged(t, h.switchTo(catalog.Xray), "")
	close(l.release)
	awaitManaged(t, l.returned)
	v, p := h.Traffic(h.current().Generation)
	assertManaged(t, p, "stats_unavailable")
	if v.Available || v.Source != engine.Xray || v.UploadTotal != "" {
		t.Fatal("late response crossed core generation")
	}
}

func TestManagedOptionalPortAndRollback(t *testing.T) {
	h := newManagedHarness(t)
	h.save()
	s, _ := h.store.Load()
	s.Settings.Observe = true
	h.store.graphs[s.Revision] = s
	h.registry = statsRegistry{h.reg}
	h.opts.ConfirmObservation = true
	h.opts.ControlIsolated = func(engine.Kind, string) bool { return true }
	h.core.observationConflict = true
	out := h.preview(catalog.SingBox)
	if out.Observation.Code != "stats_unavailable" || out.Summary.Observe || len(out.Summary.Listeners) != 1 {
		t.Fatal("optional port blocked mandatory plan")
	}
	assertManaged(t, h.Start(t.Context(), h.current(), out.ID), "")
	h.core.observationConflict = false
	h.core.allowObservation = true
	assertManaged(t, h.switchTo(catalog.SingBox), "")
	if !h.Snapshot().ObservationEnabled {
		t.Fatal("confirmed controller missing")
	}
	h.core.start = func(_ context.Context, n int) engine.Code {
		if n == 3 {
			return engine.ConfigInvalid
		}
		return engine.OK
	}
	assertManaged(t, h.switchTo(catalog.Xray), "config_invalid")
	v := h.Snapshot()
	if !v.RolledBack || v.Kind != engine.SingBox || v.ObservationEnabled || v.Stale || len(h.core.starts) != 4 || h.core.starts[3].Observe {
		t.Fatal("rollback did not restore just the verified manual entry")
	}
}
