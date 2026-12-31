package business

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"slices"
	"testing"

	"github.com/13266750/juejuncn_vpn/internal/sidecar"
	throne "github.com/throneproj/Throne-api"
)

// Generate conspicuously artificial bytes at run time. Never put the stream,
// a digest, raw SDK objects or I/O errors in test output.
func syntheticArchive() []byte { return bytes.Repeat([]byte{'~'}, 13) }

type archiveFake struct {
	backups, probes, opens, puts, checks, applies, cancels int
	backupFn                                               func(context.Context, io.Writer, []string) (*throne.BackupInfo, error)
	probeFn                                                func(context.Context, int) error
	openFn                                                 func(context.Context, int64, [sha256.Size]byte) (*sidecar.RestoreStart, error)
	putFn                                                  func(context.Context, int, int64, []byte, bool) (*throne.RestoreUpload, error)
	checkFn                                                func(context.Context, int) (*throne.RestoreUpload, error)
	applyFn                                                func(context.Context, int, []string) (*throne.RestoreResult, error)
	cancelFn                                               func(context.Context, int) error
	upload                                                 *throne.RestoreUpload
}

func (f *archiveFake) Backup(ctx context.Context, w io.Writer, parts []string, _ ...throne.Option) (*throne.BackupInfo, error) {
	f.backups++
	return f.backupFn(ctx, w, parts)
}

func (f *archiveFake) ProbeBackup(ctx context.Context, id int) error {
	f.probes++
	return f.probeFn(ctx, id)
}

func (f *archiveFake) OpenRestore(ctx context.Context, size int64, sum [sha256.Size]byte) (*sidecar.RestoreStart, error) {
	f.opens++
	return f.openFn(ctx, size, sum)
}

func (f *archiveFake) PutRestore(ctx context.Context, id int, offset int64, data []byte, last bool) (*throne.RestoreUpload, error) {
	f.puts++
	return f.putFn(ctx, id, offset, data, last)
}

func (f *archiveFake) RestoreStatus(ctx context.Context, id int) (*throne.RestoreUpload, error) {
	f.checks++
	return f.checkFn(ctx, id)
}

func (f *archiveFake) ApplyRestore(ctx context.Context, id int, parts []string, _ ...throne.Option) (*throne.RestoreResult, error) {
	f.applies++
	return f.applyFn(ctx, id, parts)
}

func (f *archiveFake) CancelRestore(ctx context.Context, id int) error {
	f.cancels++
	return f.cancelFn(ctx, id)
}

func archiveFixture(t *testing.T) (*Session, *fake) {
	t.Helper()
	s, f := setup(t)
	data := syntheticArchive()
	size, sum := int64(len(data)), sha256.Sum256(data)
	f.backupFn = func(ctx context.Context, w io.Writer, parts []string) (*throne.BackupInfo, error) {
		for _, b := range [][]byte{data[:4], data[4:]} {
			if _, err := w.Write(b); err != nil {
				return nil, err
			}
		}
		return &throne.BackupInfo{ID: 3, Size: size, SHA256: hex.EncodeToString(sum[:]), Parts: parts}, nil
	}
	f.probeFn = func(ctx context.Context, id int) error {
		if id != 3 {
			t.Error("probed another backup")
		}
		return reject(throne.CodeNotFound, 404)
	}
	f.openFn = func(ctx context.Context, got int64, digest [sha256.Size]byte) (*sidecar.RestoreStart, error) {
		if got != size || digest != sum {
			t.Error("incorrect archive opening metadata")
		}
		f.upload = &throne.RestoreUpload{ID: 0, Size: size, State: throne.UploadUploading}
		return &sidecar.RestoreStart{ID: 0, ChunkLimit: 5}, nil
	}
	f.putFn = func(ctx context.Context, id int, offset int64, b []byte, last bool) (*throne.RestoreUpload, error) {
		end := offset + int64(len(b))
		if id != 0 || offset != f.upload.Received || len(b) == 0 || len(b) > 5 || end > size ||
			!bytes.Equal(b, data[offset:end]) || last != (end == size) {
			t.Error("bad chunk order, content, boundary or final flag")
			return nil, reject(throne.CodeBadOffset, 409)
		}
		f.upload.Received = end
		if !last {
			return &throne.RestoreUpload{ID: id, Size: size, Received: end}, nil
		}
		f.upload.State = throne.UploadComplete
		f.upload.Archive = &throne.Archive{Platform: "winnt", CreatedAt: "Fri Oct 16 15:04:05 2026",
			Parts: []string{throne.PartSettings, throne.PartProfiles, throne.PartRoutes}}
		return &throne.RestoreUpload{ID: id, State: throne.UploadInspecting}, nil
	}
	f.checkFn = func(ctx context.Context, id int) (*throne.RestoreUpload, error) {
		if id != 0 {
			t.Error("read another upload")
		}
		if f.upload == nil {
			return nil, reject(throne.CodeNotFound, 404)
		}
		return f.upload, nil
	}
	f.applyFn = func(ctx context.Context, id int, parts []string) (*throne.RestoreResult, error) {
		if id != 0 || !slices.Equal(parts, []string{throne.PartRoutes}) {
			t.Error("restore scope changed")
		}
		return &throne.RestoreResult{Restored: parts, SkippedRules: 2, Restarting: true}, nil
	}
	f.cancelFn = func(ctx context.Context, id int) error {
		if id != 0 {
			t.Error("deleted another upload")
		}
		f.upload = nil
		return nil
	}
	return s, f
}

func inspect(ctx context.Context, s *Session) (RestoreInspection, Issue) {
	b := syntheticArchive()
	return s.InspectRestore(ctx, bytes.NewReader(b), int64(len(b)), sha256.Sum256(b))
}

func inspected(t *testing.T, s *Session) string {
	t.Helper()
	out, p := inspect(t.Context(), s)
	check(t, p, "")
	if out.Archive == nil || out.RestoreID == "" || out.State != "complete" {
		t.Fatal("missing checked upload")
	}
	return out.RestoreID
}
