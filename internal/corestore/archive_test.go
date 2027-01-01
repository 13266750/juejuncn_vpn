package corestore

import (
	"archive/zip"
	"bytes"
	"debug/pe"
	"encoding/binary"
	"os"
	"strings"
	"testing"
)

func TestArchiveNames(t *testing.T) {
	for _, name := range []string{
		"../escape", "/root", "a/../../escape", "a/../b", "./app", "a//b", "a/./b",
		"C:/evil", "C:relative", `\\server\file`, `..\evil`, "file:stream", "x. ", "foo./file", "abc /file",
		"nul.txt", "aux", "COM1.txt", "conin$", "Lpt²", "PRN .log", "device?", "a\x00b", strings.Repeat("a/", 32) + "file",
	} {
		if safeName(name) {
			t.Error("unsafe Windows path accepted")
		}
	}
	for _, name := range []string{"bin/COM10", "语言/中文.qm", "plugin/data.bin"} {
		if !safeName(name) {
			t.Error("incorrect path classification")
		}
	}
}

func TestUnsafeZip(t *testing.T) {
	file := func(name string) entry { return entry{name, []byte("data"), 0600} }
	for _, tc := range []struct {
		name  string
		extra []entry
	}{
		{"traversal", []entry{file("../../../escape")}},
		{"absolute", []entry{file("/escape")}},
		{"drive", []entry{file("C:/escape")}},
		{"volume", []entry{file(`\\unc\escape`)}},
		{"symlink", []entry{{"link", []byte("../"), os.ModeSymlink | 0777}}},
		{"named pipe", []entry{{"pipe", nil, os.ModeNamedPipe}}},
		{"device", []entry{{"device", nil, os.ModeDevice}}},
		{"duplicate", []entry{file("data"), file("data")}},
		{"case collision", []entry{file("folder/Data"), file("folder/DATA")}},
		{"parent alias", []entry{file("folder/a"), file("FOLDER/b")}},
		{"dir as file", []entry{file("parent/x"), file("parent")}},
		{"file as dir", []entry{file("parent"), file("parent/x")}},
		{"reserved", []entry{file("a/NUL.log")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := manager(t)
			serve(t, m, baselineTag, makeZip(t, append(pair(t, ""), tc.extra...)...))
			_, i := m.Install(t.Context(), baselineTag, nil)
			if i.Code != UnsafeArchive && i.Code != InvalidArchive {
				t.Fatalf("unsafe archive got %q", i.Code)
			}
			noFiles(t, m, baselineTag)
		})
	}
}

func TestArchiveLimits(t *testing.T) {
	_, i := inspectArchive(make([]*zip.File, maxEntries+1))
	expect(t, i, TooLarge)
	fake := func(name string, n uint64) *zip.File {
		return &zip.File{FileHeader: zip.FileHeader{Name: name, UncompressedSize64: n}}
	}
	_, i = inspectArchive([]*zip.File{fake("a", maxExpanded), fake("b", 1)})
	expect(t, i, TooLarge)
	_, i = inspectArchive([]*zip.File{fake("a", ^uint64(0))})
	expect(t, i, TooLarge)
	reparse := fake("x", 0)
	reparse.ExternalAttrs = 0x400
	_, i = inspectArchive([]*zip.File{reparse})
	expect(t, i, UnsafeArchive)
	m := manager(t)
	data := fixture(t)
	// Advertise a huge first entry without allocating its claimed contents.
	start := bytes.Index(data, []byte("PK\x01\x02"))
	binary.LittleEndian.PutUint32(data[start+24:], maxExpanded+1)
	serve(t, m, baselineTag, data)
	_, i = m.Install(t.Context(), baselineTag, nil)
	expect(t, i, TooLarge)
	noFiles(t, m, baselineTag)
}

func TestArchiveIntegrityAndPair(t *testing.T) {
	entries := pair(t, "")
	corrupt := fixture(t)
	idx := bytes.Index(corrupt, []byte("plugin\x50"))
	if idx < 0 {
		t.Fatal("missing fixture data")
	}
	corrupt[idx] ^= 1
	withCore := func(b []byte) []byte {
		return makeZip(t, entries[0], entry{coreName, b, 0700})
	}
	dll := peFixture(t, pe.IMAGE_FILE_MACHINE_AMD64)
	binary.LittleEndian.PutUint16(dll[128+4+18:], pe.IMAGE_FILE_DLL|pe.IMAGE_FILE_EXECUTABLE_IMAGE)
	for _, tc := range []struct {
		name string
		data []byte
		want Code
	}{
		{"not ZIP", []byte("invalid"), InvalidArchive},
		{"crc", corrupt, InvalidArchive},
		{"missing core", makeZip(t, entries[0]), MissingPair},
		{"missing main", makeZip(t, entries[1]), MissingPair},
		{"split", makeZip(t, entries[0], pair(t, "sub/")[1]), MissingPair},
		{"ambiguous", makeZip(t, append(entries, pair(t, "sub/")...)...), MissingPair},
		{"invalid PE", withCore([]byte("MZ")), WrongBinary},
		{"wrong architecture", withCore(peFixture(t, pe.IMAGE_FILE_MACHINE_ARM64)), WrongBinary},
		{"DLL", withCore(dll), WrongBinary},
		{"truncated section", withCore(entries[1].data[:512]), WrongBinary},
		{"flat layout", makeZip(t, entries...), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := manager(t)
			serve(t, m, baselineTag, tc.data)
			_, i := m.Install(t.Context(), baselineTag, nil)
			expect(t, i, tc.want)
			if tc.want != "" {
				noFiles(t, m, baselineTag)
			}
		})
	}
}
