package engine

import (
	"context"
	"crypto/sha256"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/corestore"
	"github.com/13266750/juejuncn_vpn/internal/local"
)

func TestRuntimeConfigIdentity(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal("temporary root")
	}
	d := local.Dirs{UI: filepath.Join(base, "ui"), State: filepath.Join(base, "state"), Data: filepath.Join(base, "运行 测试")}
	if d.Ensure() != nil {
		t.Fatal("private directories")
	}
	data := []byte("{}")
	p := Plan{Config: filepath.Join(d.Data, "config.json"), ConfigDigest: sha256.Sum256(data)}
	if os.WriteFile(p.Config, data, 0600) != nil {
		t.Fatal("fixture write")
	}
	f, err := local.OpenArchive(p.Config)
	if err != nil {
		t.Fatal("private input")
	}
	defer f.Close()
	if !immutableConfig(p, f) {
		t.Fatal("valid input refused")
	}
	p.ConfigDigest[0] ^= 1
	if immutableConfig(p, f) {
		t.Fatal("config substitution")
	}
}

func TestEarlyExitAndNoEvidenceReuse(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, b := harness(t, SingBox)
		ch := make(chan Problem, 1)
		go func() { ch <- s.Start(t.Context(), b.plan) }()
		time.Sleep(100 * time.Millisecond)
		generation := s.Snapshot().Generation
		b.active.end()
		check(t, <-ch, Exited)
		if len(b.dialHistory()) != 0 || s.CanOperate(generation) || !b.restored || s.Snapshot().Phase != Failed {
			t.Fatal("early exit not revoked")
		}
		check(t, s.Start(t.Context(), b.plan), OK)
		if !s.Snapshot().CanOperate() || s.CanOperate(generation) {
			t.Fatal("reused old generation")
		}
		check(t, s.Refresh(t.Context(), generation), StaleGeneration)
		check(t, s.Stop(t.Context()), OK)
	})
}

func TestStopWaitersAndCanceledRefresh(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, b := harness(t, Xray)
		check(t, s.Start(t.Context(), b.plan), OK)
		g := s.Snapshot().Generation
		b.active.ignoreBreak = true
		b.noResponse = true
		refreshed := make(chan Problem, 1)
		go func() { refreshed <- s.Refresh(t.Context(), g) }()
		synctest.Wait()
		short, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		start := time.Now()
		check(t, s.Stop(short), Canceled)
		check(t, <-refreshed, Canceled)
		if s.CanOperate(g) || s.Idle() {
			t.Fatal("stop released slot prematurely")
		}
		check(t, s.Start(t.Context(), b.plan), Busy)
		check(t, s.Stop(t.Context()), OK)
		if time.Since(start) != 5*time.Second || !slices.Equal(b.order, []string{"close", "close", "restore", "break", "job", "cleanup", "close", "release"}) {
			t.Fatal("stop was replayed or abandoned")
		}
	})
}

func TestAdmissionAndOneShotVersion(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, b := harness(t, Xray)
		b.plan.Observe = true
		check(t, s.Start(t.Context(), b.plan), Unsupported)
		if len(b.calls) != 0 {
			t.Fatal("unapproved observation")
		}
		b.plan.Observe = false
		check(t, s.begin(t.Context(), b.plan, &corestore.Program{}), OK)
		if len(b.calls) != 1 || !s.Idle() || s.Snapshot().Phase != Stopped {
			t.Fatal("selection started a foreground process")
		}
		check(t, s.Start(t.Context(), b.plan), OK)
		check(t, s.begin(t.Context(), b.plan, &corestore.Program{}), Busy)
		check(t, s.Stop(t.Context()), OK)
	})
	s := New(nil, Hooks{})
	if i := s.InspectVersion(t.Context(), corestore.Program{}); i.Code != corestore.InspectionFailed {
		t.Fatal("empty program accepted")
	}
	check(t, s.Start(t.Context(), Plan{Kind: Xray, Version: "1.2.3", Revision: 1}), InvalidPlan)
}

func TestProbeConsecutiveAndDetachedContext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, b := harness(t, Xray)
		ctx, cancel := context.WithCancel(t.Context())
		ch := make(chan Problem, 1)
		go func() { ch <- s.Start(ctx, b.plan) }()
		time.Sleep(1100 * time.Millisecond)
		synctest.Wait()
		if len(b.dialHistory()) != 2 || s.Snapshot().CanOperate() {
			t.Fatal("single probe accepted")
		}
		b.badHTTP.Store(true)
		time.Sleep(200 * time.Millisecond)
		synctest.Wait()
		b.badHTTP.Store(false)
		time.Sleep(400 * time.Millisecond)
		synctest.Wait()
		if s.Snapshot().CanOperate() {
			t.Fatal("nonconsecutive probes accepted")
		}
		check(t, <-ch, OK)
		cancel()
		time.Sleep(6 * time.Second)
		if !s.Snapshot().CanOperate() {
			t.Fatal("caller canceled committed run")
		}
		check(t, s.Stop(t.Context()), OK)
	})
}
