package catalog

import (
	"bytes"
	"errors"
	"testing"
)

func TestBackupProtectionIsolation(t *testing.T) {
	s := sample()
	s.Profiles[0].Nodes[0].ShareLink = "trojan://fixture@offline.invalid:443?security=tls#demo"
	protect := testProtection(t)
	data, err := sealBackup(s, protect)
	if err != nil || bytes.Contains(data, []byte(marker)) || bytes.Contains(data, []byte("offline.invalid")) {
		t.Fatal("seal")
	}
	if _, err = openBackup(data, testProtection(t)); !errors.Is(err, ErrProtection) {
		t.Fatal("wrong protection scope")
	}
	restored, err := openBackup(data, protect)
	if err != nil || restored.Profiles[0].Nodes[0].Auth != marker || restored.Profiles[0].Nodes[0].ShareLink != s.Profiles[0].Nodes[0].ShareLink {
		t.Fatal("open")
	}
	plain, _ := encode(reference{1, NewID()}, s)
	foreign, _ := protect(plain, true)
	if _, err = openBackup(foreign, protect); !errors.Is(err, ErrIntegrity) {
		t.Fatal("revision treated as backup")
	}
}

func TestRestoreCommitBoundary(t *testing.T) {
	for _, mode := range []string{"cancel", "revert", "empty", "uncertain", "success"} {
		t.Run(mode, func(t *testing.T) {
			s := newStore(t)
			old := sample()
			next := Empty()
			next.Revision = 1
			if mode != "empty" {
				save(t, s, old)
				next.Revision = 2
			}
			next.Settings.LogLevel = "warning"
			orig := s.protect
			_, err := s.Restore(next, func() error {
				if mode == "cancel" {
					return ErrConflict
				}
				if mode != "success" {
					// Fail only after the pointer switch. Persistent failure
					// prevents proving or restoring the previous commit.
					s.protect = func(b []byte, seal bool) ([]byte, error) {
						if mode != "uncertain" {
							s.protect = orig
						}
						return nil, ErrStorage
					}
				}
				return nil
			})
			s.protect = orig
			got, readErr := s.Load()
			if readErr != nil {
				t.Fatal("unreadable commit")
			}
			switch mode {
			case "empty":
				if !errors.Is(err, ErrReverted) || got.Revision != 0 {
					t.Fatal("empty rollback")
				}
			case "uncertain":
				if !errors.Is(err, ErrUncertain) {
					t.Fatal("no uncertainty barrier")
				}
				next.Revision++
				if _, err = s.Save(next); !errors.Is(err, ErrUncertain) {
					t.Fatal("barrier lost")
				}
			case "success":
				prev, e := s.Revision(1)
				if err != nil || e != nil || got.Settings.LogLevel != "warning" || prev.Profiles[0].Nodes[0].Auth != marker {
					t.Fatal("lost previous protected snapshot")
				}
			default:
				want := ErrReverted
				if mode == "cancel" {
					want = ErrConflict
				}
				if !errors.Is(err, want) || got.Revision != old.Revision || got.Settings.LogLevel != "error" || got.Profiles[0].Nodes[0].Auth != marker {
					t.Fatal("original not preserved")
				}
				save(t, s, next)
			}
		})
	}
}
