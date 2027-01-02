package engine

import (
	"bytes"
	"strings"
	"time"
)

const maxLine = 8 << 10

// The only sink for arbitrary child output. It recognizes a version on the
// first stdout line only. Raw lines are never emitted, logged or retained.
type stream struct {
	kind      Kind
	version   string
	line      []byte
	lines     uint64
	oversized bool
	partial   bool
	matched   bool
}

func (w *stream) finish() {
	if w.lines == 0 && w.version != "" && !w.oversized {
		fields := strings.Fields(string(w.line))
		switch w.kind {
		case SingBox:
			w.matched = len(fields) == 3 && fields[0] == "sing-box" && fields[1] == "version" && fields[2] == w.version
		case Mihomo:
			w.matched = len(fields) >= 5 && fields[0] == "Mihomo" && fields[1] == "Meta" &&
				fields[2] == "v"+w.version && fields[3] == "windows" && fields[4] == "amd64"
		case Xray:
			w.matched = len(fields) >= 2 && fields[0] == "Xray" && fields[1] == w.version
		}
	}
	w.lines++
	clear(w.line)
	w.line = w.line[:0]
	w.oversized = false
	w.partial = false
}

func (w *stream) Write(data []byte) (int, error) {
	n := len(data)
	for len(data) > 0 {
		part, rest, more := bytes.Cut(data, []byte{'\n'})
		w.partial = true
		if w.version != "" && w.lines == 0 && !w.oversized {
			if len(w.line)+len(part) > maxLine {
				clear(w.line)
				w.line = nil
				w.oversized = true
			} else {
				w.line = append(w.line, part...)
			}
		}
		if more {
			w.finish()
		}
		data = rest
	}
	return n, nil
}
func (w *stream) flush() {
	if w.partial {
		w.finish()
	}
}

type Event struct {
	At    time.Time
	Kind  Kind
	Phase Phase
	Code  Code
	Lines uint64
}

const logSize = 1000

type eventLog struct {
	events      [logSize]Event
	start, size int
}

func (l *eventLog) append(e Event) {
	l.events[(l.start+l.size)%logSize] = e
	if l.size < logSize {
		l.size++
	} else {
		l.start = (l.start + 1) % logSize
	}
}
func (s *Supervisor) Events() []Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	entries := make([]Event, s.log.size)
	for i := range entries {
		entries[i] = s.log.events[(s.log.start+i)%logSize]
	}
	return entries
}

// ClearEvents only drops classified events. It never stops pipe drainage.
func (s *Supervisor) ClearEvents() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.log = eventLog{}
}
