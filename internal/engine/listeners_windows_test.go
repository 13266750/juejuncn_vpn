package engine

import (
	"encoding/binary"
	"net/netip"
	"testing"
)

func TestOwnerTableLayout(t *testing.T) {
	for _, v6 := range []bool{false, true} {
		stride, offset, port, pid := 24, 4, 8, 20
		addr := localIP
		if v6 {
			stride, offset, port, pid = 56, 0, 20, 52
			addr = netip.MustParseAddr("::1")
		}
		table := make([]byte, 4+stride)
		binary.LittleEndian.PutUint32(table, 1)
		row := table[4:]
		copy(row[offset:], addr.AsSlice())
		binary.BigEndian.PutUint16(row[port:], 2091)
		binary.LittleEndian.PutUint32(row[pid:], 93)
		rows, code := parseListeners(table, v6)
		if code != OK || len(rows) != 1 || rows[0] != (socket{93, addr, 2091}) {
			t.Fatal("wrong owner, address or port")
		}
		if _, code := parseListeners(table[:len(table)-1], v6); code != OwnerUnknown {
			t.Fatal("truncated table accepted")
		}
		binary.LittleEndian.PutUint32(table, ^uint32(0))
		if _, code := parseListeners(table, v6); code != OwnerUnknown {
			t.Fatal("oversized table accepted")
		}
	}
}
