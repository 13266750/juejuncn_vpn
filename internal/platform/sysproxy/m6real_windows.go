//go:build windows && amd64 && m1real && m6real

package sysproxy

import (
	"net"
	"os"
)

// M6Baseline never exports the original settings. Only a clean direct
// connection in the dedicated VM can be used in the destructive tests.
func M6Baseline() (func() bool, Code) {
	before, c := (winBackend{}).read(nil)
	if c != "" {
		return nil, c
	}
	if os.Getenv("M6_REAL") != "M6B-VM" || len(before.Items) != 1 || before.Items[0].Mode != explicit("1") || before.Items[0].Server.Text != "" {
		return nil, Irreversible
	}
	return func() bool { now, c := (winBackend{}).read(nil); return c == "" && now.same(before) }, ""
}

// M6ExternalEdit models a second settings writer using another private
// loopback listener. Undo only this precise edit after checking ownership.
func M6ExternalEdit(port uint16, restore func() bool) bool {
	if os.Getenv("M6_REAL") != "M6B-VM" {
		return false
	}
	b := winBackend{}
	before, c := b.read(nil)
	if c != "" || len(before.Items) != 1 {
		return false
	}
	expected, c := build(before, Target{Host: "127.0.0.1", Port: int(port)})
	if c != "" || !before.same(expected) {
		return false
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return false
	}
	defer l.Close()
	external, c := build(before, Target{Host: "127.0.0.1", Port: l.Addr().(*net.TCPAddr).Port})
	if c != "" {
		return false
	}
	matches := func(want snapshot) bool { got, c := b.read(nil); return c == "" && got.same(want) }
	if !matches(before) {
		return false
	}
	changed := b.write(change{0, connection, external.Items[0]}) == "" && matches(external)
	blocked := changed && restore()
	if !matches(external) {
		return false
	}
	return b.write(change{0, connection, before.Items[0]}) == "" && matches(before) && blocked
}
