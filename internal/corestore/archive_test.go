package corestore

import (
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
