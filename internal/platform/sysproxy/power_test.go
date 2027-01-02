//go:build windows || linux || darwin

package sysproxy

import "testing"

// Separate the visible settings from the hive that survives a power cut.
type cachedSettings struct {
	*fakeOS
	durable     snapshot
	beforeFlush func() Code
}

func (f *cachedSettings) flushSettings() Code {
	if f.beforeFlush != nil {
		if c := f.beforeFlush(); c != "" {
			return c
		}
	}
	f.durable = f.s
	return ""
}

func TestPowerCutDuringUndo(t *testing.T) {
	for _, reboot := range []bool{true, false} {
		m, f, _, target := fixture(win)
		d := testDisk(t)
		original := f.s
		cache := &cachedSettings{fakeOS: f, durable: original}
		m.os, m.store = cache, d
		take(t, m, target)
		if cache.durable.same(original) || !cache.durable.same(f.s) {
			t.Fatal("takeover was not persisted")
		}
		cache.beforeFlush = func() Code { panic("simulated interruption") }
		interrupted(t, func() { m.Restore() })
		r, c := d.load()
		if c != "" || r == nil || r.Phase != restoring || r.Undone != 0 || !f.s.same(original) {
			t.Fatal("journal advanced ahead of registry")
		}
		if reboot {
			f.s = cache.durable
		}
		cache.beforeFlush = nil
		fresh := &Manager{os: cache, store: d}
		if v, i := fresh.RecoverOnStartup(); i.Code != "" || v.Pending || !cache.durable.same(original) {
			t.Fatal("startup did not persist undo")
		}
		writes := len(f.writes)
		cache.beforeFlush = func() Code { t.Fatal("flushed without journal"); return "" }
		if v, i := fresh.RecoverOnStartup(); i.Code != "" || v.Pending || len(f.writes) != writes {
			t.Fatal("second startup changed settings")
		}
	}
}

func TestPowerCutPreparedAndRollback(t *testing.T) {
	for _, block := range []Code{"", PolicyLocked, PACConfigured, ExternalChange} {
		t.Run("interrupted-"+string(block), func(t *testing.T) {
			m, f, _, target := fixture(win)
			d := testDisk(t)
			original := f.s
			cache := &cachedSettings{fakeOS: f, durable: original}
			m.os, m.store = cache, d
			cache.beforeFlush = func() Code {
				cache.durable = f.s
				panic("simulated interruption")
			}
			interrupted(t, func() { take(t, m, target) })
			cache.beforeFlush = nil
			r, c := d.load()
			if c != "" || r == nil || r.Phase != prepared || !cache.durable.same(r.After) {
				t.Fatal("expected prepared journal and applied proxy")
			}
			f.s = cache.durable
			fresh := &Manager{os: cache, store: d}
			if block != "" {
				if block == ExternalChange {
					f.s.Items = append([]entry(nil), f.s.Items...)
					f.s.Items[0].Server = explicit("http=127.0.0.1:8199")
				} else {
					f.onRead = func(int) Code { return block }
				}
				if v, i := fresh.RecoverOnStartup(); i.Code != block || !v.Pending || len(f.writes) != 1 {
					t.Fatal("overwrote external settings")
				}
				f.onRead = nil
				f.s = cache.durable
			}
			if v, i := fresh.RecoverOnStartup(); i.Code != "" || v.Pending || !cache.durable.same(original) {
				t.Fatal("prepared recovery failed")
			}
		})
	}
}

func TestFlushFailureRetainsRollback(t *testing.T) {
	m, f, l, target := fixture(win)
	original := f.s
	cache := &cachedSettings{fakeOS: f, durable: original}
	m.os = cache
	cache.beforeFlush = func() Code { return WriteFailed }
	if v, i := m.Takeover(mustPlan(t, m, target)); i.Code != WriteFailed || !v.Pending || !i.ConfirmExit || l.r == nil || l.r.Undone != 0 || !f.s.same(original) {
		t.Fatal("failed flush discarded recovery evidence")
	}
	cache.beforeFlush = nil
	reset(t, m, f, l, original)
}

func TestPowerRecoveryWithoutJournalCannotClaimLoopback(t *testing.T) {
	m, f, l, target := fixture(win)
	external, c := build(f.s, target)
	if c != "" {
		t.Fatal("external fixture")
	}
	f.s = external
	if v, i := m.RecoverOnStartup(); i.Code != "" || v.Pending || v.Active || f.reads != 0 {
		t.Fatal("inferred ownership without evidence")
	}
	if _, i := m.Preview(target); i.Code != ExternalChange || len(f.writes) != 0 || l.r != nil || !f.s.same(external) {
		t.Fatal("claimed matching external proxy")
	}
}
