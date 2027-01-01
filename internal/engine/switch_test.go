package engine

import (
	"context"
	"net/netip"
	"testing"
)

func TestVerifyListenerRequiresCurrentOwner(t *testing.T) {
	s := New(nil, Hooks{})
	p := &fakeProcess{id: identity{pid: 7, created: 9, image: "fixture"}}
	l := Listener{ClashAPI, 2090}
	s.current = &run{generation: "current", child: &child{process: p, id: p.id, done: make(chan struct{})}, listeners: []Listener{l}}
	s.view = Snapshot{Generation: "current", Phase: Ready, Evidence: EntryEvidence{Generation: "current"}}
	own := socket{7, localIP, l.Port}
	check := func(want bool, rows ...socket) {
		t.Helper()
		s.backend = switchSockets{rows: rows}
		if s.VerifyListener(t.Context(), "current", l) != want {
			t.Fatal("listener verification mismatch")
		}
	}
	check(false)
	check(false, own, own)
	check(false, socket{8, localIP, l.Port})
	check(false, socket{7, netip.IPv4Unspecified(), l.Port})
	check(true, own)
	if s.VerifyListener(t.Context(), "stale", l) || s.VerifyListener(t.Context(), "current", Listener{HTTP, l.Port}) {
		t.Fatal("wrong purpose or generation")
	}
	p.changed.Store(true)
	check(false, own)
	p.changed.Store(false)
	s.view.Stale = true
	check(false, own)
}

type switchSockets struct {
	backend
	rows []socket
}

func (b switchSockets) sockets(context.Context) ([]socket, Code) { return b.rows, OK }

func TestSwitchPortsOnlyReusesCurrentListeners(t *testing.T) {
	s := New(nil, Hooks{})
	s.current = &run{generation: "current", child: &child{id: identity{pid: 7}},
		listeners: []Listener{{Mixed, 2080}}, finished: &completion{done: make(chan struct{})}}
	s.view = Snapshot{Generation: "current", Phase: Ready, Evidence: EntryEvidence{Generation: "current"}}
	own := socket{7, localIP, 2080}
	foreign := socket{8, localIP, 2081}
	test := func(gen string, want Code, rows ...socket) {
		t.Helper()
		s.backend = switchSockets{rows: rows}
		check(t, s.CheckSwitchPorts(t.Context(), gen, Xray, DefaultPorts(), false), want)
	}
	test("current", OK, own)
	test("old", StaleGeneration, own)
	test("", PortInUse, own)
	test("current", PortInUse, own, foreign)
	test("current", PortInUse, own, own)
	test("current", MissingListener)
	test("current", PortInUse, socket{8, localIP, 2080})
	s.current.listeners = append(s.current.listeners, Listener{ClashAPI, 2090})
	test("current", OK, own)
	test("current", MissingListener, socket{7, localIP, 2090})
	if s.Finished("current") != s.current.finished.done {
		t.Fatal("wrong completion")
	}
	select {
	case <-s.Finished("old"):
	default:
		t.Fatal("old generation still waiting")
	}
}
