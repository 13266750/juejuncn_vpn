package host

import (
	"context"
	"encoding/base64"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/catalog"
	"github.com/13266750/juejuncn_vpn/internal/engine"
	"github.com/13266750/juejuncn_vpn/internal/importer"
	"github.com/13266750/juejuncn_vpn/internal/render"
)

func TestManagedPreviewConstraints(t *testing.T) {
	h := newManagedHarness(t)
	plain := h.save()
	h.reg[engine.SingBox], h.reg[engine.Xray] = "", ""
	out, p := h.PreviewApply(t.Context(), h.current(), catalog.Auto)
	assertManaged(t, p, "version_unverified")
	if out.ID != "" || out.Summary.Kind != catalog.SingBox || p.Retryable {
		t.Fatal("missing release should require explicit installation")
	}
	h.reg[engine.Xray] = "2.3.4"
	if h.preview("").Summary.Kind != catalog.Xray {
		t.Fatal("ignored the only verified selection")
	}
	h.opts.Features = func(engine.Kind, string) render.Features { return 0 }
	_, p = h.PreviewApply(t.Context(), h.current(), "")
	assertManaged(t, p, "version_unverified")
	h.opts.Features = func(engine.Kind, string) render.Features { return ^render.Features(0) }
	h.core.check = func(string) engine.Code { return engine.PortInUse }
	_, p = h.PreviewApply(t.Context(), h.current(), "")
	assertManaged(t, p, "port_in_use")
	if !p.Retryable {
		t.Fatal("port check must allow a new preview after correction")
	}
	h.core.check = nil
	native := h.save(ManagedInput{Options: importer.Options{Format: catalog.SingBox}, Data: []byte(
		`{"outbounds":[{"type":"trojan","tag":"out","server":"test.example","server_port":443,"password":"synthetic","tls":{"enabled":true}}],"route":{"final":"out"}}`)})
	assertManaged(t, h.SelectNode(t.Context(), h.current(), native.ID, "", ""), "")
	_, p = h.PreviewApply(t.Context(), h.current(), catalog.Xray)
	assertManaged(t, p, "engine_conflict")
	assertManaged(t, h.SelectNode(t.Context(), h.current(), plain.ID, "", ""), "")
	// Seed the same validated shape that a future route editor would save.
	s, _ := h.store.Load()
	group := s.Profiles[0].Groups[0]
	n := catalog.Node{ID: catalog.NewID(), Alias: "udp", Connection: catalog.Connection{Protocol: "hysteria2", Transport: "udp",
		Server: "node.example", Port: 443, TLS: true, Auth: syntheticMarker}}
	ray := catalog.Node{ID: catalog.NewID(), Alias: "vision", Connection: catalog.Connection{Protocol: "vless", Transport: "tcp",
		Server: "other.example", Port: 443, TLS: true, Auth: strings.Repeat("1", 8) + strings.Repeat("-1111", 3) + "-" + strings.Repeat("1", 12),
		Flow: "xtls-rprx-vision", PublicKey: base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("z", 32))),
		SNI: "other.example", ShortID: "01", Fingerprint: "chrome"}}
	s.Profiles[0].Nodes = []catalog.Node{n, ray}
	group.Members, group.Selected = []string{n.ID, ray.ID}, n.ID
	s.Profiles[0].Groups[0] = group
	s.Profiles[0].Routes.Rules = []catalog.Rule{{Match: "domain", Value: "target.example", Target: ray.ID}}
	if s.Validate() != nil {
		t.Fatal("invalid mixed fixture")
	}
	h.store.graphs[s.Revision] = s
	_, p = h.PreviewApply(t.Context(), h.current(), "")
	assertManaged(t, p, "version_unverified")
	h.reg[engine.Mihomo] = "1.19.36"
	if h.preview("").Summary.Kind != catalog.Mihomo {
		t.Fatal("combined plan requires mihomo")
	}
	if !h.core.Idle() || len(h.core.starts) != 0 {
		t.Fatal("preview launched a process")
	}
}

func TestManagedPreviewBoundToCursorAndTarget(t *testing.T) {
	h := newManagedHarness(t)
	profile := h.save()
	c := h.current()
	out := h.preview("")
	if out.ExpiresAt.Sub(h.now) != time.Minute {
		t.Fatal("preview lifetime")
	}
	h.now = out.ExpiresAt
	assertManaged(t, h.Start(t.Context(), c, out.ID), "preview_expired")
	out = h.preview("")
	assertManaged(t, h.CancelPreview(out.ID), "")
	assertManaged(t, h.Start(t.Context(), c, out.ID), "preview_expired")
	out = h.preview("")
	assertManaged(t, h.SelectNode(t.Context(), c, profile.ID, "", ""), "")
	assertManaged(t, h.Start(t.Context(), c, out.ID), "revision_conflict")
	c = h.current()
	out = h.preview("")
	assertManaged(t, h.Stop(t.Context(), c.Generation), "")
	assertManaged(t, h.Start(t.Context(), c, out.ID), "stale_generation")
	c = h.current()
	out = h.preview("")
	h.reg[engine.SingBox] = "1.2.4"
	assertManaged(t, h.Start(t.Context(), c, out.ID), "revision_conflict")
	if c.Generation == h.current().Generation || len(h.core.starts) != 0 {
		t.Fatal("stale target launched or generation not invalidated")
	}
	assertManaged(t, h.Start(t.Context(), h.current(), out.ID), "preview_expired")
	out = h.preview("")
	out.Summary.Listeners[0].Port = 9999
	out.Summary.Version = "9.9.9"
	assertManaged(t, h.Start(t.Context(), h.current(), out.ID), "")
	if h.Snapshot().HTTP != 2080 || h.Snapshot().Version != "1.2.4" {
		t.Fatal("caller changed the bound plan")
	}
	before := h.Snapshot()
	assertManaged(t, h.ApplyPlan(t.Context(), h.current(), out.ID), "preview_expired")
	if h.Snapshot() != before {
		t.Fatal("replayed confirmation modified live state")
	}
}

func TestManagedStartSwitchAndStop(t *testing.T) {
	h := newManagedHarness(t)
	j := &faultJournal{managedJournal: h.journal}
	h.journal = j
	v := h.start()
	initial := h.Snapshot()
	checkManagedSafe(t, initial)
	if initial.Phase != engine.Ready || initial.LastGoodRevision != 1 || initial.HTTP != initial.SOCKS ||
		initial.Kind != engine.SingBox || initial.Stale || !initial.Capabilities.Verified ||
		initial.Host != "127.0.0.1" || initial.Mode != render.Manual || initial.RunningProfileID != v.ID {
		t.Fatal("first start not reflected in view")
	}
	out := h.preview(catalog.Xray)
	if !out.Disconnect || out.Impact == "" {
		t.Fatal("missing interruption impact")
	}
	assertManaged(t, h.Start(t.Context(), h.current(), out.ID), "busy")
	assertManaged(t, h.SelectNode(t.Context(), h.current(), v.ID, "", ""), "")
	if h.Snapshot().RunningRevision != 1 || h.current().Revision != 2 || h.Snapshot().LastGoodRevision != 1 {
		t.Fatal("candidate unexpectedly became active")
	}
	assertManaged(t, h.switchTo(catalog.Xray), "")
	s := h.Snapshot()
	if s.Kind != engine.Xray || s.LastGoodRevision != 2 || s.RunningRevision != 2 || s.Generation == initial.Generation ||
		s.HTTP != 2080 || s.SOCKS != 2081 || s.Phase != engine.Ready || s.Problem.Code != "" {
		t.Fatal("bad switch result")
	}
	if !slices.Equal(j.stages, []string{prepared, oldStopped, newReady, committed, prepared, oldStopped, newReady, committed}) {
		t.Fatal("unexpected transaction sequence")
	}
	r, err := h.journal.read()
	if err != nil || r.Stage != committed || r.Old.Revision != 1 || r.lastGood().Revision != 2 || r.Target.Kind != engine.Xray {
		t.Fatal("bad committed record")
	}
	checkManagedSafe(t, r)
	if h.preview("").Summary.Kind != catalog.Xray {
		t.Fatal("last good preference lost")
	}
	if _, err := os.Stat(h.core.starts[0].Config); !os.IsNotExist(err) {
		t.Fatal("old config retained")
	}
	assertManaged(t, h.Stop(t.Context(), s.Generation), "")
	if !slices.Equal(h.core.events, []string{"start", "restore", "stop", "verified", "start", "restore", "stop", "verified"}) {
		t.Fatal("unexpected shutdown order")
	}
	last := h.Snapshot()
	entries, err := os.ReadDir(h.runtime)
	if err != nil || len(entries) != 0 || last.Generation == s.Generation || last.HTTP != 0 || last.Kind != "" ||
		last.Phase != engine.Stopped || last.LastGoodRevision != 2 {
		t.Fatal("shutdown did not fully retire run")
	}
}

func TestManagedStartFailureAndInvalidEvidence(t *testing.T) {
	for _, wrong := range []bool{false, true} {
		h := newManagedHarness(t)
		h.save()
		h.core.wrongEvidence = wrong
		if !wrong {
			h.core.start = func(context.Context, int) engine.Code { return engine.ProbeTimeout }
		}
		out := h.preview("")
		assertManaged(t, h.Start(t.Context(), h.current(), out.ID), "probe_timeout")
		s := h.Snapshot()
		if !h.core.Idle() || s.Revision != 1 || s.LastGoodRevision != 0 || s.Kind != "" ||
			s.Problem.Code != "probe_timeout" || len(h.core.starts) != 1 {
			t.Fatal("launch failure lost the candidate or left a process")
		}
	}
}

func TestManagedRollbackOnce(t *testing.T) {
	for _, tc := range []struct {
		name       string
		wantStarts int
	}{
		{"success", 3}, {"failed", 3}, {"version", 2}, {"missing", 2}, {"port", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newManagedHarness(t)
			v := h.start()
			assertManaged(t, h.SelectNode(t.Context(), h.current(), v.ID, "", ""), "")
			h.core.start = func(_ context.Context, n int) engine.Code {
				if n == 2 {
					switch tc.name {
					case "version":
						h.reg[engine.SingBox] = "1.2.9"
					case "missing":
						delete(h.store.graphs, 1)
					case "port":
						h.core.check = func(string) engine.Code { return engine.PortInUse }
					}
					return engine.ConfigInvalid
				}
				if tc.name == "failed" {
					return engine.ProbeTimeout
				}
				return engine.OK
			}
			assertManaged(t, h.switchTo(catalog.Xray), "config_invalid")
			s := h.Snapshot()
			if len(h.core.starts) != tc.wantStarts || s.Revision != 2 || s.LastGoodRevision != 1 || s.Problem.Code != "config_invalid" {
				t.Fatal("wrong rollback count or pointers")
			}
			if tc.name == "success" {
				if !s.RolledBack || s.Phase != engine.Ready || s.Kind != engine.SingBox || s.RunningRevision != 1 ||
					h.core.starts[2].Config == h.core.starts[0].Config || s.Recovery.Code != "" {
					t.Fatal("did not restore original manual plan exactly once")
				}
			} else {
				if !h.core.Idle() || s.Phase != engine.RecoveryRequired || s.Recovery.Code != "rollback_failed" || s.Rollback.Code == "" {
					t.Fatal("failed rollback did not enter recovery")
				}
				_, p := h.PreviewApply(t.Context(), h.current(), "")
				assertManaged(t, p, "rollback_failed")
			}
		})
	}
}

func TestManagedRecoveryRetainsOldProcess(t *testing.T) {
	h := newManagedHarness(t)
	h.start()
	h.core.restore = func() engine.Code { return engine.ProxyRecoveryRequired }
	assertManaged(t, h.switchTo(catalog.Xray), "proxy_recovery_required")
	if h.Snapshot().Phase != engine.RecoveryRequired || h.core.Idle() || len(h.core.starts) != 1 {
		t.Fatal("proceeded past failed restoration")
	}
	if err := h.Close(); err == nil || h.Snapshot().Closed {
		t.Fatal("closed while recovery responsibility outstanding")
	}
	h.core.restore = nil
	assertManaged(t, h.Stop(t.Context(), h.current().Generation), "")
	if h.Snapshot().Phase != engine.Stopped || !h.core.Idle() {
		t.Fatal("explicit recovery failed")
	}
}

func TestManagedCrashRevokesGeneration(t *testing.T) {
	h := newManagedHarness(t)
	h.start()
	old := h.current()
	out := h.preview("")
	h.core.crash()
	deadline := time.Now().Add(5 * time.Second)
	for {
		h.mu.Lock()
		done := h.live == nil
		h.mu.Unlock()
		if done {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("crashed process not retired")
		}
		time.Sleep(time.Millisecond)
	}
	s := h.Snapshot()
	if s.Generation == old.Generation || s.HTTP != 0 || len(h.core.starts) != 1 || s.Problem.Code != "process_exited" {
		t.Fatal("crash did not revoke evidence")
	}
	assertManaged(t, h.ApplyPlan(t.Context(), old, out.ID), "stale_generation")
}

func TestManagedRechecksPortsAfterStop(t *testing.T) {
	h := newManagedHarness(t)
	h.start()
	var conflict bool
	h.core.check = func(gen string) engine.Code {
		if gen == "" && !conflict {
			conflict = true
			return engine.PortInUse
		}
		return engine.OK
	}
	assertManaged(t, h.switchTo(catalog.Xray), "port_in_use")
	if !conflict || !h.Snapshot().RolledBack || len(h.core.starts) != 2 || h.core.starts[1].Kind != engine.SingBox {
		t.Fatal("port occupied after stop should prevent new launch")
	}
}
