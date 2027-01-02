package sysproxy

import "testing"

func TestManagedInspectUnownedScope(t *testing.T) {
	for _, scope := range []string{win, gnome, mac} {
		m, f, l, target := fixture(scope)
		f.s, _ = build(f.s, target)
		v, i := m.Inspect(target.Services)
		if i.Code != "" || v.Scope != scope || v.Active || !v.Manual || v.Host != "" || v.Port != 0 ||
			v.ServiceCount != len(target.Services) || len(f.writes) != 0 || l.r != nil {
			t.Fatal("inspection must only summarize unowned settings")
		}
		if _, i := m.Inspect([]string{"-invalid"}); i.Code != InvalidTarget {
			t.Fatal("unvalidated scope")
		}
		f.onRead = func(int) Code { return PACConfigured }
		if _, i := m.Inspect(target.Services); i.Code != PACConfigured {
			t.Fatal("lost platform guard")
		}
	}
}

func TestManagedCheckedTakeover(t *testing.T) {
	valid := func() bool { return true }
	t.Run("do not adopt", func(t *testing.T) {
		m, f, l, target := fixture(win)
		plan := mustPlan(t, m, target)
		if _, i := m.TakeoverChecked(plan, nil); i.Code != InvalidTarget || l.r != nil {
			t.Fatal("missing guard accepted")
		}
		take(t, m, target)
		if v, i := m.TakeoverChecked(plan, valid); i.Code != RecoveryRequired || !v.Pending || len(f.writes) != 1 {
			t.Fatal("adopted a different transaction")
		}
		if v, i := m.Inspect(nil); i.Code != "" || !v.Active {
			t.Fatal("recorded target not reported")
		}
		reset(t, m, f, l, plan.before)
	})
	t.Run("manual", func(t *testing.T) {
		m, f, l, target := fixture(win)
		f.s, _ = build(f.s, target)
		target.Port++
		p := mustPlan(t, m, target)
		if _, i := m.TakeoverChecked(p, valid); i.Code != InvalidTarget || l.r != nil || len(f.writes) != 0 {
			t.Fatal("replaced external manual proxy")
		}
	})
	t.Run("lost before first write", func(t *testing.T) {
		m, f, l, target := fixture(win)
		p := mustPlan(t, m, target)
		after, _ := build(f.s, target)
		_, i := m.TakeoverChecked(p, func() bool {
			if l.r == nil || l.r.Phase != prepared {
				t.Fatal("guard ran without durable originals")
			}
			f.s = after // an external writer selected the same endpoint
			return false
		})
		if i.Code != ExternalChange || len(f.writes) != 0 || !f.s.same(after) || l.r != nil {
			t.Fatal("undid an unowned change")
		}
	})
	t.Run("reverse on lost listener", func(t *testing.T) {
		m, f, l, target := fixture(gnome)
		p := mustPlan(t, m, target)
		_, i := m.TakeoverChecked(p, func() bool { return len(f.writes) < 2 })
		if i.Code != InvalidTarget || len(f.writes) != 4 || !f.s.same(p.before) || l.r != nil ||
			f.writes[0].field != f.writes[3].field || f.writes[1].field != f.writes[2].field {
			t.Fatal("partial write not rolled back in reverse")
		}
	})
	t.Run("readback", func(t *testing.T) {
		m, f, l, target := fixture(win)
		p := mustPlan(t, m, target)
		f.onRead = func(int) Code {
			if len(f.writes) == 1 {
				f.onRead = nil
				return ReadFailed
			}
			return ""
		}
		if _, i := m.TakeoverChecked(p, valid); i.Code != ReadbackFailed || !f.s.same(p.before) || len(f.writes) != 2 || l.r != nil {
			t.Fatal("unverified takeover did not restore")
		}
	})
	t.Run("external after write", func(t *testing.T) {
		m, f, l, target := fixture(win)
		p := mustPlan(t, m, target)
		if v, i := m.TakeoverChecked(p, valid); i.Code != "" || !v.Active {
			t.Fatal("checked takeover failed")
		}
		f.s.Items[0].Bypass = explicit("external.invalid")
		if v, i := m.Restore(); i.Code != ExternalChange || !v.Pending || l.r == nil || len(f.writes) != 1 {
			t.Fatal("external modification overwritten")
		}
	})
}

func TestManagedProxyRefusalBoundaries(t *testing.T) {
	for _, reason := range []Code{PACConfigured, PolicyLocked} {
		t.Run(string(reason), func(t *testing.T) {
			m, f, log, target := fixture(win)
			plan := mustPlan(t, m, target)
			deny := func(int) Code { return reason }
			f.onRead = deny
			if _, i := m.TakeoverChecked(plan, func() bool { return true }); i.Code != reason || i.ConfirmExit || log.saves != 0 || len(f.writes) != 0 {
				t.Fatal("guard changed before confirmation")
			}
			f.onRead = nil
			if _, i := m.TakeoverChecked(plan, func() bool {
				f.onRead = deny
				return true
			}); i.Code != reason || i.ConfirmExit || log.r != nil || len(f.writes) != 0 {
				t.Fatal("guard changed after journal preparation")
			}
			f.onRead = nil
			f.onWrite = func(int) Code {
				// Simulate an external change at the backend's final guard.
				// A rollback must not claim even a matching external endpoint.
				f.s, _ = build(plan.before, target)
				return reason
			}
			if _, i := m.TakeoverChecked(plan, func() bool { return true }); i.Code != reason || i.ConfirmExit ||
				log.r != nil || len(f.writes) != 1 || f.s.same(plan.before) {
				t.Fatal("refusal rolled back unowned settings or left a recovery obligation")
			}
			f.s, f.onWrite = plan.before, nil
			take(t, m, target)
			writes := len(f.writes)
			f.onRead = deny
			if v, i := m.Restore(); i.Code != reason || !i.ConfirmExit || !v.Pending || log.r == nil || len(f.writes) != writes {
				t.Fatal("blocked recovery overwrote settings or lost its journal")
			}
			f.onRead = nil
			reset(t, m, f, log, plan.before)
		})
	}
}
