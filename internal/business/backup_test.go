package business

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/13266750/juejuncn_vpn/internal/sidecar"
	throne "github.com/throneproj/Throne-api"
)

type writerFunc func([]byte) (int, error)

func (fn writerFunc) Write(b []byte) (int, error) { return fn(b) }

func TestBackupPartsAndExplicitSelection(t *testing.T) {
	s, f := archiveFixture(t)
	catalog := BackupParts()
	want := []string{"profiles", "routes", "settings", "otp", "ip_lists", "icons"}
	if len(catalog) != len(want) {
		t.Fatal("wrong part count")
	}
	for i, part := range catalog {
		if part.ID != want[i] || part.Name == "" || part.Description == "" || part.Sensitive != (i != 5) {
			t.Fatal("missing part metadata or warning")
		}
	}
	catalog[0].ID = ""
	if BackupParts()[0].ID != throne.PartProfiles {
		t.Fatal("mutable part catalogue")
	}
	for _, parts := range [][]string{nil, {}, {"unknown"}, {"profiles", "profiles"}, {"routes", " "}, append(want, "")} {
		_, p := s.CreateBackup(t.Context(), io.Discard, parts)
		check(t, p, throne.CodeBadRequest)
	}
	_, p := s.CreateBackup(t.Context(), nil, want)
	check(t, p, throne.CodeBadRequest)
	if f.backups != 0 || f.probes != 0 {
		t.Fatal("invalid selection reached server")
	}

	selected := []string{throne.PartIcons, throne.PartProfiles}
	backup := f.backupFn
	f.backupFn = func(ctx context.Context, w io.Writer, parts []string) (*throne.BackupInfo, error) {
		if !slices.Equal(parts, []string{throne.PartProfiles, throne.PartIcons}) {
			t.Fatal("implicit backup scope")
		}
		parts[1] = ""
		return backup(ctx, w, parts[:1])
	}
	var dst bytes.Buffer
	out, p := s.CreateBackup(t.Context(), &dst, selected)
	check(t, p, "")
	data := syntheticArchive()
	if f.backups != 1 || f.probes != 1 || !out.Verified || out.SizeBytes != int64(len(data)) ||
		!slices.Equal(out.Parts, []string{throne.PartProfiles}) || selected[0] != throne.PartIcons ||
		!bytes.Equal(dst.Bytes(), data) || out.Cleanup.Code != "" {
		t.Fatal("stream, verified metadata, omitted icons or cleanup")
	}
	sum := sha256.Sum256(data)
	private(t, string(data), out, p)
	private(t, hex.EncodeToString(sum[:]), out, p)
}

func TestBackupRejectsPartialOutputAndInvalidMetadata(t *testing.T) {
	for mode, want := range map[string]sidecar.Code{
		"short": BackupWriteFailed, "disk": BackupWriteFailed, "interrupt": BackupFailed,
		"cancel": sidecar.Canceled, "size": ArchiveInvalid, "checksum": ArchiveInvalid,
		"foreign": InvalidResponse, "missing": InvalidResponse, "duplicate": InvalidResponse, "nil": InvalidResponse,
		"forbidden": sidecar.Forbidden, "generation": sidecar.StaleGeneration, "revoked": sidecar.StaleGeneration,
		"after": sidecar.StaleGeneration,
	} {
		t.Run(mode, func(t *testing.T) {
			s, f := archiveFixture(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			data := syntheticArchive()
			var dst bytes.Buffer
			w := writerFunc(func(b []byte) (int, error) {
				switch mode {
				case "short":
					return dst.Write(b[:1])
				case "disk":
					return 0, errors.New(string(data))
				case "cancel":
					cancel()
				case "generation":
					f.view.Generation++
				case "revoked":
					f.allowed = false
				}
				return dst.Write(b)
			})
			backup := f.backupFn
			f.backupFn = func(ctx context.Context, w io.Writer, parts []string) (*throne.BackupInfo, error) {
				switch mode {
				case "interrupt":
					_, _ = w.Write(data[:1])
					return nil, errors.New(string(data))
				case "forbidden":
					return nil, &throne.APIError{Status: 403, Code: string(data), Message: string(data)}
				case "nil":
					return nil, nil
				}
				info, err := backup(ctx, w, parts)
				if err != nil {
					return nil, err
				}
				switch mode {
				case "size":
					info.Size++
				case "checksum":
					info.SHA256 = string(data)
				case "foreign":
					info.Parts = []string{string(data)}
				case "missing":
					info.Parts = parts[:1]
				case "duplicate":
					info.Parts[1] = info.Parts[0]
				case "after":
					f.allowed = false
				}
				return info, nil
			}
			result, p := s.CreateBackup(ctx, w, []string{"profiles", "routes"})
			check(t, p, want)
			private(t, string(data), result, p)
			if result.Verified || result.SizeBytes != 0 || result.Parts != nil || p.Retryable || f.backups != 1 || f.probes != 0 {
				t.Fatal("published partial backup, replayed or issued unexpected probe")
			}
			if (mode == "generation" || mode == "revoked" || mode == "cancel") && dst.Len() != 4 {
				t.Fatal("wrote after revocation")
			}
		})
	}
}

func TestBackupCleanupFailureDoesNotLoseVerifiedFile(t *testing.T) {
	for mode, detail := range map[string]sidecar.Code{"present": "", "denied": sidecar.Forbidden, "timeout": sidecar.TimedOut} {
		t.Run(mode, func(t *testing.T) {
			s, f := archiveFixture(t)
			f.probeFn = func(ctx context.Context, id int) error {
				if _, bounded := ctx.Deadline(); !bounded {
					t.Fatal("unbounded cleanup readback")
				}
				switch mode {
				case "denied":
					return reject(throne.CodeForbidden, 403)
				case "timeout":
					return context.DeadlineExceeded
				}
				return nil
			}
			result, p := s.CreateBackup(t.Context(), io.Discard, []string{"otp", "ip_lists"})
			check(t, p, "")
			check(t, result.Cleanup, BackupCleanupUnconfirmed)
			if !result.Verified || result.Cleanup.Detail != detail || result.Cleanup.Retryable ||
				f.backups != 1 || f.probes != 1 || !strings.Contains(result.Cleanup.LocalHint(), "临时") {
				t.Fatal("repeated mutation or cleanup uncertainty lost")
			}
		})
	}
}
