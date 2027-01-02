package sysproxy

import (
	"crypto/rand"
	"slices"
	"time"
)

const (
	prepared  = "prepared"
	applying  = "applying"
	active    = "active"
	restoring = "restoring"
	conflict  = "conflict"
)

type journal interface {
	load() (*record, Code)
	save(*record) Code
	clear(id [16]byte) Code
	lock() (func(), Code)
}

// A WinINet read can observe changes still in the registry's lazy-write
// cache. Order the durable OS state before advancing or retiring the log.
func (m *Manager) flushSettings() Code {
	if b, ok := m.os.(interface{ flushSettings() Code }); ok {
		return b.flushSettings()
	}
	return ""
}

type record struct {
	Version        int
	ID             [16]byte
	ConfirmedAtSec int64
	Target         Target
	Before, After  snapshot
	Phase          string
	// Forward counts verified takeover changes. Undone counts verified restore
	// commands, which need not have a one-to-one correspondence with Forward.
	Forward, Undone int
}

func (r *record) view() State {
	v := summary(r.Before, r.Target)
	v.Phase = r.Phase
	v.Completed = r.Forward
	if r.Phase == restoring {
		v.Completed = r.Undone
	}
	v.Pending = true
	return v
}
func (r *record) matches(t Target) bool {
	return r.Target.Host == t.Host && r.Target.Port == t.Port && slices.Equal(r.Target.Services, t.Services)
}

func (m *Manager) current(r *record) (snapshot, Code) {
	if r.Before.Platform != m.os.kind() {
		return snapshot{}, ExternalChange
	}
	s, c := m.os.read(r.Target.Services)
	if c != "" {
		return snapshot{}, c
	}
	if s.Platform != r.Before.Platform || s.Owner != r.Before.Owner || len(s.Items) != len(r.Before.Items) {
		return snapshot{}, ExternalChange
	}
	for i, e := range s.Items {
		if e.Name != r.Before.Items[i].Name || e.ID != r.Before.Items[i].ID {
			return snapshot{}, ExternalChange
		}
	}
	return s, ""
}

func (m *Manager) Takeover(p Plan) (State, Issue) {
	return m.takeover(p, nil)
}

// TakeoverChecked is for a new managed run. Never adopt a pre-existing
// transaction or replace a manual proxy. Check the local listener at each
// forward write boundary. The callback must not re-enter the manager.
func (m *Manager) TakeoverChecked(p Plan, check func() bool) (State, Issue) {
	if check == nil || p.view.Active || p.view.Manual {
		return State{}, problem(InvalidTarget, false)
	}
	return m.takeover(p, check)
}

func (m *Manager) refusedBeforeWrite(r *record, cause Code) (State, Issue) {
	if err := m.store.clear(r.ID); err != "" {
		return r.view(), problem(err, true)
	}
	return State{}, problem(cause, false)
}

func (m *Manager) takeover(p Plan, check func() bool) (State, Issue) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p.manager != m || !p.view.Reversible || !validTarget(m.os.kind(), p.target) {
		return State{}, problem(InvalidTarget, false)
	}
	unlock, c := m.store.lock()
	if c != "" {
		return State{}, problem(c, c != Busy)
	}
	defer unlock()
	old, c := m.store.load()
	if c != "" {
		return State{Pending: true}, problem(c, true)
	}
	if old != nil {
		if check != nil {
			return old.view(), problem(RecoveryRequired, true)
		}
		v, issue := m.status(old)
		if issue.Code != "" {
			return v, issue
		}
		if !old.matches(p.target) {
			return v, problem(AlreadyOwned, false)
		}
		return v, Issue{}
	}
	if p.view.Active {
		return State{}, problem(ExternalChange, false)
	}
	after, c := build(p.before, p.target)
	if c != "" {
		return State{}, problem(c, false)
	}
	if p.before.same(after) {
		return State{}, problem(ExternalChange, false)
	}
	r := &record{Version: 1, ConfirmedAtSec: time.Now().Unix(), Target: p.target, Before: p.before, After: after, Phase: prepared}
	rand.Read(r.ID[:])
	cur, c := m.current(r)
	if c != "" {
		return State{}, problem(c, false)
	}
	if !cur.same(r.Before) {
		return State{}, problem(ExternalChange, false)
	}
	if c = m.store.save(r); c != "" {
		if latest, check := m.store.load(); check == "" && latest == nil {
			return State{}, problem(c, false)
		}
		return r.view(), problem(c, true)
	}
	expected := r.Before
	for _, step := range steps(r.Before, r.After, false) {
		valid := check == nil || check()
		cur, c = m.current(r)
		if !valid && c == "" && cur.same(expected) {
			c = InvalidTarget
		}
		if c != "" || !cur.same(expected) {
			if c == "" {
				c = ExternalChange
			}
			// A stale preview before the first write conveys no ownership at all.
			if r.Forward == 0 {
				return m.refusedBeforeWrite(r, c)
			}
			if c == ReadFailed {
				return m.rollback(r, c)
			}
			// This is a known pre-write conflict. Even if the other writer
			// happened to select our next value, it is not our crash window.
			r.Phase = conflict
			if err := m.store.save(r); err != "" {
				return r.view(), problem(err, true)
			}
			if c == InvalidTarget && !valid {
				return m.rollback(r, c)
			}
			return r.view(), problem(c, true)
		}
		code := m.os.write(step)
		// The platform can still refuse at its final guard. Do not run
		// rollback against a setting that belongs entirely to another writer.
		if r.Forward == 0 && (code == PACConfigured || code == PolicyLocked) {
			return m.refusedBeforeWrite(r, code)
		}
		cur, c = m.current(r)
		expected = expected.with(step)
		if code != "" {
			return m.rollback(r, code)
		}
		if c != "" || !cur.same(expected) {
			return m.rollback(r, ReadbackFailed)
		}
		if c = m.flushSettings(); c != "" {
			return m.rollback(r, c)
		}
		r.Phase = applying
		r.Forward++
		if c = m.store.save(r); c != "" {
			return m.rollback(r, c)
		}
	}
	cur, c = m.current(r)
	if c != "" || !cur.same(r.After) {
		return m.rollback(r, ReadbackFailed)
	}
	r.Phase = active
	if c = m.store.save(r); c != "" {
		return m.rollback(r, c)
	}
	v := r.view()
	v.Active = true
	v.Pending = false
	v.Reversible = true
	return v, Issue{}
}

// Even a failed command may have applied its change. Re-enter through the
// durable journal and verify the complete group before attempting any undo.
func (m *Manager) rollback(r *record, cause Code) (State, Issue) {
	persisted, c := m.store.load()
	if c != "" || persisted == nil || persisted.ID != r.ID {
		if c == "" {
			c = RecordFailed
		}
		issue := problem(c, true)
		issue.Cause = cause
		return r.view(), issue
	}
	v, issue := m.restore(persisted)
	if issue.Code != "" {
		issue.Cause = cause
		return v, issue
	}
	return v, problem(cause, false)
}

func (m *Manager) Restore() (State, Issue) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, c := m.store.load()
	if c != "" {
		return State{Pending: true}, problem(c, true)
	}
	if r == nil {
		return State{}, Issue{}
	}
	unlock, c := m.store.lock()
	if c != "" {
		return r.view(), problem(c, true)
	}
	defer unlock()
	latest, c := m.store.load()
	if c != "" {
		return r.view(), problem(c, true)
	}
	if latest == nil {
		return State{}, Issue{}
	}
	if latest.ID != r.ID {
		return latest.view(), problem(ExternalChange, true)
	}
	return m.restore(latest)
}

func (m *Manager) RecoverOnStartup() (State, Issue) { return m.Restore() }

func prefix(s snapshot, changes []change, n int) snapshot {
	for _, ch := range changes[:n] {
		s = s.with(ch)
	}
	return s
}

// Accept only the recorded boundary or its immediate successor. This closes
// the write-before-journal crash window without accepting arbitrary mixtures.
func (r *record) resume(cur snapshot) ([]change, bool) {
	forward := steps(r.Before, r.After, false)
	at := prefix(r.Before, forward, r.Forward)
	if r.Phase != restoring {
		if !at.same(cur) {
			if r.Phase == conflict || r.Forward == len(forward) || !at.with(forward[r.Forward]).same(cur) {
				return nil, false
			}
			r.Forward++
			at = cur
		}
		r.Phase = restoring
	}
	undo := steps(at, r.Before, true)
	expected := prefix(at, undo, r.Undone)
	if !cur.same(expected) {
		if r.Undone == len(undo) || !cur.same(expected.with(undo[r.Undone])) {
			return nil, false
		}
		r.Undone++
	}
	return undo[r.Undone:], true
}

func (m *Manager) restore(r *record) (State, Issue) {
	cur, c := m.current(r)
	if c != "" {
		return r.view(), problem(c, true)
	}
	if cur.same(r.Before) {
		// The previous process may have died after undo but before flushing.
		if c = m.flushSettings(); c != "" {
			return r.view(), problem(c, true)
		}
	} else {
		undo, ok := r.resume(cur)
		if !ok {
			return r.view(), problem(ExternalChange, true)
		}
		// An existing durable record already contains all originals. If the disk
		// fills while undoing, still attempt verified rollback using that record.
		if c = m.store.save(r); c != "" && c != RecordFailed {
			return r.view(), problem(c, true)
		}
		for _, ch := range undo {
			now, c := m.current(r)
			if c != "" {
				return r.view(), problem(c, true)
			}
			if !now.same(cur) {
				return r.view(), problem(ExternalChange, true)
			}
			result := m.os.write(ch)
			now, c = m.current(r)
			cur = cur.with(ch)
			if c != "" || !now.same(cur) || result != "" {
				issue := problem(RestoreFailed, true)
				issue.Cause = result
				if result == "" {
					issue.Cause = ReadbackFailed
				}
				return r.view(), issue
			}
			if c = m.flushSettings(); c != "" {
				return r.view(), problem(c, true)
			}
			r.Undone++
			if c = m.store.save(r); c != "" && c != RecordFailed {
				return r.view(), problem(c, true)
			}
		}
	}
	cur, c = m.current(r)
	if c != "" {
		return r.view(), problem(c, true)
	}
	if !cur.same(r.Before) {
		return r.view(), problem(ExternalChange, true)
	}
	if c = m.store.clear(r.ID); c != "" {
		return r.view(), problem(c, true)
	}
	return State{Scope: r.Before.Platform}, Issue{}
}

func (r *record) valid() bool {
	if r.Version != 1 || r.ID == [16]byte{} || r.ConfirmedAtSec <= 0 || r.Forward < 0 || r.Undone < 0 {
		return false
	}
	after, c := build(r.Before, r.Target)
	if c != "" || !after.same(r.After) || r.Before.same(r.After) {
		return false
	}
	all := steps(r.Before, r.After, false)
	if r.Forward > len(all) {
		return false
	}
	switch r.Phase {
	case prepared:
		return r.Forward == 0 && r.Undone == 0
	case applying:
		return r.Forward > 0 && r.Undone == 0
	case conflict:
		return r.Forward > 0 && r.Forward < len(all) && r.Undone == 0
	case active:
		return r.Forward == len(all) && r.Undone == 0
	case restoring:
		at := prefix(r.Before, all, r.Forward)
		return r.Forward > 0 && r.Undone <= len(steps(at, r.Before, true))
	}
	return false
}
