package main

import (
	"errors"
	"testing"
)

func TestArchiveDialogResult(t *testing.T) {
	cancel := errors.New("cancelled by user")
	failure := errors.New("open failed: cancelled by user")
	for _, tc := range []struct {
		name, path string
		err, want  error
	}{
		{"native cancel", "", cancel, nil},
		{"empty selection", "", nil, nil},
		{"save", "diagnostics.json", nil, nil},
		{"other error", "", failure, failure},
		{"ambiguous result", "backup.jvbackup", cancel, cancel},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path, err := archiveDialogResult(tc.path, tc.err)
			if path != tc.path || err != tc.want {
				t.Fatal("unexpected selection or error")
			}
		})
	}
}
