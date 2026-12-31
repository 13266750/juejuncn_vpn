package sysproxy

import (
	"bytes"
	"io"
	"testing"
)

func TestOutputLimit(t *testing.T) {
	var b boundedOutput
	limit := 64 << 10
	if n, err := io.Copy(&b, io.LimitReader(bytes.NewReader(make([]byte, limit)), int64(limit))); err != nil || n != int64(limit) {
		t.Fatal("output budget")
	}
	if _, err := io.Copy(&b, io.LimitReader(bytes.NewReader([]byte{1}), 1)); err == nil || b.buf.Len() != limit {
		t.Fatal("unbounded output")
	}
}

func TestSameUnownedTarget(t *testing.T) {
	m, f, l, target := fixture(win)
	f.s, _ = build(f.s, target)
	if p, i := m.Preview(target); i.Code != ExternalChange || p.State().Reversible || l.r != nil || len(f.writes) != 0 {
		t.Fatal("unowned target")
	}
}

func TestConflictNotACrash(t *testing.T) {
	m, f, l, target := fixture(gnome)
	p := mustPlan(t, m, target)
	after, _ := build(p.before, target)
	forward := steps(p.before, after, false)
	f.onRead = func(n int) Code {
		if n == 5 {
			f.s = f.s.with(forward[1])
		}
		return ""
	}
	if v, i := m.Takeover(p); i.Code != ExternalChange || !v.Pending || l.r == nil || l.r.Phase != conflict || len(f.writes) != 1 {
		t.Fatal("expected pre-write conflict")
	}
	f.onRead = nil
	if _, i := m.Status(); i.Code != ExternalChange {
		t.Fatal("conflict status")
	}
	fresh := &Manager{os: f, store: l}
	if _, i := fresh.RecoverOnStartup(); i.Code != ExternalChange || len(f.writes) != 1 || l.r == nil {
		t.Fatal("claimed external change")
	}
	f.s = p.before.with(forward[0])
	reset(t, fresh, f, l, p.before)
}

func TestTransientReadBetweenSteps(t *testing.T) {
	m, f, l, target := fixture(gnome)
	p := mustPlan(t, m, target)
	f.onRead = func(n int) Code {
		if n == 5 {
			return ReadFailed
		}
		return ""
	}
	if _, i := m.Takeover(p); i.Code != ReadFailed || l.r != nil || !f.s.same(p.before) || len(f.writes) != 2 {
		t.Fatal("read failure should undo first change")
	}
}

func TestCompletionChecks(t *testing.T) {
	m, f, l, target := fixture(win)
	p := mustPlan(t, m, target)
	f.onRead = func(n int) Code {
		if n == 5 {
			return ReadFailed
		}
		return ""
	}
	if _, i := m.Takeover(p); i.Code != ReadbackFailed || l.r != nil || !f.s.same(p.before) {
		t.Fatal("final readback rollback")
	}
	f.onRead = nil
	take(t, m, target)
	duplicate := mustPlan(t, m, target)
	f.onRead = func(int) Code { return NoSession }
	if _, i := m.RecoverOnStartup(); i.Code != NoSession || !i.ConfirmExit || l.r == nil {
		t.Fatal("failed session")
	}
	f.onRead = nil
	reset(t, m, f, l, p.before)
	if _, i := m.Takeover(duplicate); i.Code != ExternalChange {
		t.Fatal("stale repeat")
	}
}

func TestLateGuardChanges(t *testing.T) {
	m, f, l, target := fixture(gnome)
	p := mustPlan(t, m, target)
	f.onRead = func(int) Code { return PolicyLocked }
	if _, i := m.Takeover(p); i.Code != PolicyLocked || l.r != nil || len(f.writes) != 0 {
		t.Fatal("policy changed")
	}
	f.onRead = nil
	take(t, m, target)
	orig := f.s
	l.onSave = func(r *record) {
		if r.Phase == restoring {
			f.s = f.s.with(change{to: entry{Mode: explicit("manual")}})
		}
	}
	n := len(f.writes)
	if _, i := m.Restore(); i.Code != ExternalChange || l.r == nil || len(f.writes) != n {
		t.Fatal("change during restore preparation")
	}
	l.onSave = nil
	f.s = orig
	reset(t, m, f, l, p.before)
}

func TestUnrestorableFields(t *testing.T) {
	for _, v := range []string{"", "a..b", "@", "bad/host", "-host", "host-", "::1%zone", "x y", "x:1"} {
		if validHost(v) {
			t.Fatal("ambiguous server")
		}
	}
	for _, v := range []string{"localhost", "host.invalid", "::1", "127.0.0.1"} {
		if !validHost(v) {
			t.Fatal("ordinary host")
		}
	}
	for _, mutate := range []func(*snapshot){
		func(s *snapshot) { s.Owner = [16]byte{} },
		func(s *snapshot) { s.Items[0].Name = "unexpected" },
		func(s *snapshot) { s.Items[0].Bypass = explicit("bad\nvalue") },
		func(s *snapshot) { s.Items[0].Mode = explicit("8") },
		func(s *snapshot) { s.Items[0].Server = value{"present", false} },
		func(s *snapshot) { s.Items[0].HTTP.On = true },
	} {
		m, f, _, target := fixture(win)
		mutate(&f.s)
		if _, i := m.Preview(target); i.Code != Irreversible {
			t.Fatal("unrestorable state")
		}
	}
}
