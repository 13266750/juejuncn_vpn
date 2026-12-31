package sysproxy

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
)

type fakeOS struct {
	s       snapshot
	reads   int
	writes  []change
	onRead  func(int) Code
	onWrite func(int) Code
}

func (f *fakeOS) kind() string { return f.s.Platform }
func (f *fakeOS) services() ([]string, Code) {
	var names []string
	if f.kind() == mac {
		for _, e := range f.s.Items {
			names = append(names, e.Name)
		}
	}
	return names, ""
}
func (f *fakeOS) read(_ []string) (snapshot, Code) {
	f.reads++
	if f.onRead != nil {
		if c := f.onRead(f.reads); c != "" {
			return snapshot{}, c
		}
	}
	return f.s, ""
}
func (f *fakeOS) write(ch change) Code {
	f.writes = append(f.writes, ch)
	if f.onWrite != nil {
		if c := f.onWrite(len(f.writes)); c != "" {
			return c
		}
	}
	f.s = f.s.with(ch)
	return ""
}

type memoryLog struct {
	r                                *record
	saves                            int
	failAt, failFrom                 int
	loadError, clearError, lockError Code
	onSave                           func(*record)
}

func (l *memoryLog) lock() (func(), Code) { return func() {}, l.lockError }
func (l *memoryLog) load() (*record, Code) {
	if l.loadError != "" {
		return nil, l.loadError
	}
	if l.r == nil {
		return nil, ""
	}
	r := *l.r
	return &r, ""
}
func (l *memoryLog) save(r *record) Code {
	l.saves++
	if l.saves == l.failAt || l.failFrom > 0 && l.saves >= l.failFrom {
		return RecordFailed
	}
	if !r.valid() {
		return RecordCorrupt
	}
	copy := *r
	l.r = &copy
	if l.onSave != nil {
		l.onSave(&copy)
	}
	return ""
}
func (l *memoryLog) clear(id [16]byte) Code {
	if l.clearError != "" {
		return l.clearError
	}
	if l.r == nil || id != l.r.ID {
		return ExternalChange
	}
	l.r = nil
	return ""
}

func fixture(kind string) (*Manager, *fakeOS, *memoryLog, Target) {
	e := entry{Mode: explicit("1")}
	target := Target{Host: "127.0.0.1", Port: 8181}
	items := []entry{e}
	switch kind {
	case gnome:
		items = []entry{{
			Mode:   value{"none", false},
			HTTP:   endpoint{Host: explicit(""), Port: value{"8080", false}},
			HTTPS:  endpoint{Host: value{}, Port: explicit("0")},
			Bypass: value{"['localhost']", false},
		}}
	case mac:
		items = nil
		for _, name := range []string{"Sample A", "Sample B"} {
			items = append(items, entry{Name: name, ID: identity(name), HTTP: endpoint{explicit("old.invalid"), explicit("8111"), false}, HTTPS: endpoint{explicit("old.invalid"), explicit("8112"), true}})
			target.Services = append(target.Services, name)
		}
	}
	os := &fakeOS{s: snapshot{Platform: kind, Owner: identity("test"), Items: items}}
	log := &memoryLog{}
	return &Manager{os: os, store: log}, os, log, target
}

func mustPlan(t *testing.T, m *Manager, target Target) Plan {
	t.Helper()
	p, i := m.Preview(target)
	if i.Code != "" || !p.State().Reversible {
		t.Fatalf("preview %s", i.Code)
	}
	return p
}
func take(t *testing.T, m *Manager, target Target) State {
	t.Helper()
	v, i := m.Takeover(mustPlan(t, m, target))
	if i.Code != "" || !v.Active || v.Pending || v.Phase != active {
		t.Fatalf("takeover %s", i.Code)
	}
	return v
}
func reset(t *testing.T, m *Manager, f *fakeOS, l *memoryLog, orig snapshot) {
	t.Helper()
	if v, i := m.RecoverOnStartup(); i.Code != "" || v.Pending || v.Active || l.r != nil || !f.s.same(orig) {
		t.Fatalf("recovery %s", i.Code)
	}
	n := len(f.writes)
	if _, i := m.Restore(); i.Code != "" || len(f.writes) != n {
		t.Fatal("duplicate restore")
	}
}

func TestManualAndEmptyOptions(t *testing.T) {
	for _, e := range []entry{
		{Mode: explicit("1")}, {Mode: explicit("1"), Server: explicit(""), Bypass: explicit("")},
		{Mode: explicit("2"), Server: explicit("http=old.invalid:8123;https=old.invalid:8124"), Bypass: explicit("<local>;*.invalid")},
		{Mode: explicit("3"), Server: explicit("HTTPS=[::1]:1234;")},
	} {
		m, f, l, target := fixture(win)
		f.s.Items[0] = e
		orig := f.s
		p := mustPlan(t, m, target)
		if l.r != nil || len(f.writes) != 0 || p.State().Manual != (e.Mode.Text != "1") || !p.State().PreserveBypass || p.State().HasBypass != (e.Bypass.Text != "") {
			t.Fatal("preview side effects or summary")
		}
		data, _ := json.Marshal(p)
		if string(data) != "{}" || strings.Contains(fmt.Sprintf("%+v %#v", p, p), "invalid") {
			t.Fatal("preview exposed private fields")
		}
		take(t, m, target)
		if !l.r.Before.same(orig) || f.s.Items[0].Bypass != e.Bypass || !f.s.same(l.r.After) {
			t.Fatal("lost original, bypass or readback")
		}
		if v, i := m.Status(); i.Code != "" || !v.Active {
			t.Fatal("status")
		}
		id := l.r.ID
		if _, i := m.Takeover(p); i.Code != "" {
			t.Fatal("repeat original plan")
		}
		take(t, m, target)
		if l.r.ID != id || !l.r.Before.same(orig) || len(f.writes) != 1 {
			t.Fatal("duplicate replaced original")
		}
		target.Port++
		if _, i := m.Preview(target); i.Code != AlreadyOwned {
			t.Fatal("other target")
		}
		reset(t, m, f, l, orig)
		if v, i := m.Status(); i.Code != "" || v.Active || v.Pending {
			t.Fatal("unowned")
		}
	}
}
func TestTargetsAndGuards(t *testing.T) {
	m, f, l, target := fixture(win)
	for _, bad := range []Target{{"localhost", 0, nil}, {"localhost", -1, nil}, {"localhost", 65536, nil}, {"::1", 9095, nil}, {"0.0.0.0", 1080, nil}, {"other.invalid", 1, nil}, {"127.0.0.1 ", 123, nil}, {"localhost", 1, []string{"x"}}} {
		if p, i := m.Preview(bad); i.Code != InvalidTarget || i.Hint == "" || p.State().Reversible {
			t.Fatal("invalid target")
		}
	}
	for _, valid := range []Target{{"localhost", 1, nil}, {"::1", 65535, nil}} {
		p := mustPlan(t, m, valid)
		if _, i := m.Takeover(p); i.Code != "" {
			t.Fatal("valid target")
		}
		if _, i := m.Restore(); i.Code != "" {
			t.Fatal("restore")
		}
	}
	if _, i := m.Takeover(Plan{}); i.Code != InvalidTarget {
		t.Fatal("forged plan")
	}
	f.writes = nil
	l.saves = 0
	for _, reason := range []Code{PACConfigured, PolicyLocked, UnsupportedAutoAuth, Irreversible, NoSession, ReadFailed, UnsupportedPlatform} {
		f.onRead = func(int) Code { return reason }
		p, i := m.Preview(target)
		if i.Code != reason || i.Hint == "" || p.State().Reversible {
			t.Fatal("unavailable state")
		}
		if _, i = m.Takeover(p); i.Code == "" {
			t.Fatal("denied plan")
		}
	}
	f.onRead = nil
	for _, s := range []string{"other.invalid:80", "socks=other.invalid:80", "http=@", "http=a:0", "https=a:8080;ftp=b:80", "http=a:80;http=b:80", "http=a:80;https=bad value:80"} {
		f.s.Items[0].Server = explicit(s)
		if _, i := m.Preview(target); i.Code == "" {
			t.Fatal("unsafe protocol")
		}
	}
	if len(f.writes) != 0 || l.saves != 0 {
		t.Fatal("rejection wrote state")
	}
}

func TestStaleAndConcurrent(t *testing.T) {
	m, f, l, target := fixture(win)
	p := mustPlan(t, m, target)
	other := target
	other.Port++
	q := mustPlan(t, m, other)
	f.s.Items = slices.Clone(f.s.Items)
	f.s.Items[0].Bypass = explicit("changed")
	if _, i := m.Takeover(p); i.Code != ExternalChange || l.saves != 0 {
		t.Fatal("stale preview")
	}
	f.s = p.before
	l.onSave = func(*record) { f.s.Items = slices.Clone(f.s.Items); f.s.Items[0].Bypass = explicit("changed") }
	if _, i := m.Takeover(p); i.Code != ExternalChange || l.r != nil || len(f.writes) != 0 {
		t.Fatal("changed while saving")
	}
	f.s = p.before
	l.onSave = nil
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(func() {
			if v, i := m.Takeover(p); i.Code != "" || !v.Active {
				t.Error("serialized takeover")
			}
		})
	}
	wg.Wait()
	if _, i := m.Takeover(q); i.Code != AlreadyOwned || len(f.writes) != 1 {
		t.Fatal("competing targets")
	}
	reset(t, m, f, l, p.before)
}

func TestRecordFailures(t *testing.T) {
	for _, n := range []int{1, 2, 3, 4, 5, 6, 7} {
		m, f, l, target := fixture(gnome)
		l.failFrom = n
		orig := f.s
		_, i := m.Takeover(mustPlan(t, m, target))
		if i.Code != RecordFailed || !f.s.same(orig) || n == 1 && len(f.writes) != 0 || l.r != nil {
			t.Fatalf("save boundary %d", n)
		}
	}
	m, f, l, target := fixture(win)
	p := mustPlan(t, m, target)
	l.lockError = Busy
	if _, i := m.Takeover(p); i.Code != Busy {
		t.Fatal("writer lock")
	}
	l.lockError = ""
	l.loadError = RecordCorrupt
	for _, op := range []func() (State, Issue){m.Status, m.Restore, func() (State, Issue) { return m.Takeover(p) }} {
		if _, i := op(); i.Code != RecordCorrupt || !i.ConfirmExit || !i.OpenSettings || !i.Retry {
			t.Fatal("unresolved record")
		}
	}
	if _, i := m.Preview(target); i.Code != RecordCorrupt || len(f.writes) != 0 {
		t.Fatal("corruption")
	}
	l.loadError = ""
	take(t, m, target)
	l.clearError = RecordFailed
	if v, i := m.Restore(); i.Code != RecordFailed || !v.Pending || l.r == nil || !f.s.same(p.before) {
		t.Fatal("clear failure")
	}
	l.clearError = ""
	reset(t, m, f, l, p.before)
}

func TestExternalChangeAndIdentity(t *testing.T) {
	for _, mutate := range []func(*snapshot){
		func(s *snapshot) { s.Items[0].HTTP.Port = explicit("9988") },
		func(s *snapshot) { s.Items[0].HTTP.On = false },
		func(s *snapshot) { s.Items[0].ID = identity("replacement") },
		func(s *snapshot) { s.Items[0].Name = "Changed" },
		func(s *snapshot) { s.Owner = identity("other") },
		func(s *snapshot) { s.Items = s.Items[:1] },
	} {
		m, f, l, target := fixture(mac)
		take(t, m, target)
		f.s.Items = slices.Clone(f.s.Items)
		mutate(&f.s)
		external := f.s
		n := len(f.writes)
		for _, op := range []func() (State, Issue){m.Status, m.Restore, m.RecoverOnStartup} {
			if v, i := op(); i.Code != ExternalChange || !v.Pending || !i.ConfirmExit || !i.OpenSettings || !i.Retry || i.Hint == "" {
				t.Fatal("expected manual check")
			}
		}
		if len(f.writes) != n || !f.s.same(external) || l.r == nil {
			t.Fatal("external state overwritten")
		}
		f.s = l.r.Before
		reset(t, m, f, l, l.r.Before)
		if len(f.writes) != n {
			t.Fatal("original already restored")
		}
	}
}

func TestReverseRollback(t *testing.T) {
	m, f, l, target := fixture(mac)
	orig := f.s
	f.onWrite = func(n int) Code {
		if n == 4 {
			return WriteFailed
		}
		return ""
	}
	if _, i := m.Takeover(mustPlan(t, m, target)); i.Code != WriteFailed || i.ConfirmExit || !orig.same(f.s) || l.r != nil {
		t.Fatal("rollback")
	}
	var order []string
	for _, ch := range f.writes {
		order = append(order, strconv.Itoa(ch.index)+ch.field)
	}
	if !slices.Equal(order, []string{"0web", "0secureweb", "1web", "1secureweb", "1web", "1webstate", "0secureweb", "0web", "0webstate"}) {
		t.Fatal("service order or original disabled state")
	}
}

func TestWriteAndReadbackErrors(t *testing.T) {
	for _, kind := range []string{win, gnome, mac} {
		m, f, l, target := fixture(kind)
		orig := f.s
		p := mustPlan(t, m, target)
		f.onRead = func(n int) Code {
			if n == 4 {
				return ReadFailed
			}
			return ""
		}
		if _, i := m.Takeover(p); i.Code != ReadbackFailed || !f.s.same(orig) || l.r != nil {
			t.Fatal("readback rollback")
		}
		f.onRead = nil
		f.writes = nil
		f.onWrite = func(n int) Code {
			if n == 1 {
				f.s = f.s.with(f.writes[0])
				return WriteFailed
			}
			if n == 2 {
				return WriteFailed
			}
			return ""
		}
		if v, i := m.Takeover(p); i.Code != RestoreFailed || i.Cause != WriteFailed || !i.ConfirmExit || !v.Pending || l.r == nil {
			t.Fatal("ambiguous write and failed rollback")
		}
		if _, i := m.Preview(target); i.Code != RecoveryRequired {
			t.Fatal("new transaction over failed restore")
		}
		reset(t, m, f, l, orig)
		take(t, m, target)
		f.onWrite = func(int) Code { return WriteFailed }
		if _, i := m.Restore(); i.Code != RestoreFailed || l.r == nil {
			t.Fatal("failed restore lost record")
		}
		f.onWrite = nil
		reset(t, m, f, l, orig)
	}
}

func interrupted(t *testing.T, op func()) {
	t.Helper()
	defer func() {
		if recover() != "simulated interruption" {
			t.Fatal("crash not reached")
		}
	}()
	op()
}

func TestEveryCrashBoundary(t *testing.T) {
	for _, kind := range []string{win, mac, gnome} {
		for _, undo := range []bool{false, true} {
			for _, applied := range []bool{false, true} {
				for boundary := 1; ; boundary++ {
					m, f, l, target := fixture(kind)
					p := mustPlan(t, m, target)
					after, _ := build(f.s, target)
					count := len(steps(f.s, after, false))
					if undo {
						count = len(steps(after, f.s, true))
					}
					if boundary > count {
						break
					}
					if undo {
						take(t, m, target)
						f.writes = nil
					}
					f.onWrite = func(n int) Code {
						if n == boundary {
							if applied {
								f.s = f.s.with(f.writes[n-1])
							}
							panic("simulated interruption")
						}
						return ""
					}
					interrupted(t, func() {
						if undo {
							m.Restore()
						} else {
							m.Takeover(p)
						}
					})
					if l.r == nil {
						t.Fatal("system write without journal")
					}
					f.onWrite = nil
					fresh := &Manager{os: f, store: l}
					reset(t, fresh, f, l, p.before)
				}
			}
		}
	}
}
