package engine

import (
	"context"
	"testing"
)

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
	if s.Finished("current") != s.current.finished.done {
		t.Fatal("wrong completion")
	}
	select {
	case <-s.Finished("old"):
	default:
		t.Fatal("old generation still waiting")
	}
}
