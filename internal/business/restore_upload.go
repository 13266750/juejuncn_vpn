package business

import (
	"bytes"
	"context"
	"crypto/sha256"
	"hash/maphash"
	"io"
	"strconv"

	"github.com/13266750/juejuncn_vpn/internal/sidecar"
	throne "github.com/throneproj/Throne-api"
)

const MaxRestoreBytes int64 = 1 << 30
const maxRestoreChunk = 512 << 10 // SDK v0.4 cap before base64 encoding.

// InspectRestore consumes a bounded, single pass over src. The host hashes a
// stable file first, then rewinds the same handle. Neither the stream nor its
// digest is retained in session state. Poll RestoreStatus on pending.
func (s *Session) InspectRestore(ctx context.Context, src io.Reader, size int64, sum [sha256.Size]byte) (RestoreInspection, Issue) {
	if size > MaxRestoreBytes {
		return RestoreInspection{}, issue(ArchiveTooLarge)
	}
	if src == nil || size <= 0 {
		return RestoreInspection{}, issue(throne.CodeBadRequest)
	}
	progress, p := write(s, ctx, intent{op: "inspectRestore"}, func(ctx context.Context) (RestoreProgress, Issue) {
		if s.currentRestore().RestoreID != "" {
			return RestoreProgress{}, issue(sidecar.Busy)
		}
		open, p := submit(s, ctx, func(ctx context.Context) (*sidecar.RestoreStart, error) {
			return s.api.OpenRestore(ctx, size, sum)
		})
		if p.Code != "" {
			return RestoreProgress{}, p
		}
		if open.ID < 0 {
			return RestoreProgress{}, issue(InvalidResponse)
		}
		transfer, stop := context.WithCancel(ctx)
		defer stop()
		id := strconv.FormatUint(maphash.Comparable(s.seed, s.revision.Load()), 36)
		r := restoreRecord{remoteID: open.ID, stop: stop, updated: s.now(),
			RestoreProgress: RestoreProgress{RestoreID: id, State: throne.UploadUploading, SizeBytes: size}}
		s.storeRestore(r)
		p = s.sendArchive(transfer, &r, src, sum, open.ChunkLimit)
		r.stop, r.updated = nil, s.now()
		r.State = throne.UploadInspecting
		if p.Code != "" {
			// This attempt can no longer be applied, even if a late last
			// chunk succeeded. Keep the ID for explicit disposal only.
			r.State = restoreInterrupted
			if p.Code == InspectFailed {
				r.State = throne.UploadFailed
			}
		}
		s.storeRestore(r)
		return r.RestoreProgress, p
	})
	if p.Code != "" {
		return RestoreInspection{RestoreProgress: progress}, p
	}

	// Do not hold a write turn while the server inspects the archive. A
	// concurrent CancelRestore can discard it even during this first GET.
	check, cancel := s.verification()
	defer cancel()
	out, p := s.RestoreStatus(check, progress.RestoreID)
	if !s.valid() || p.Code == sidecar.StaleGeneration {
		return RestoreInspection{}, issue(sidecar.StaleGeneration)
	}
	if ctx.Err() != nil {
		return out, localIssue(ctx)
	}
	p.Retryable = false
	return out, p
}

func (s *Session) sendArchive(ctx context.Context, r *restoreRecord, src io.Reader, sum [sha256.Size]byte, limit int) Issue {
	if limit <= 0 {
		return issue(InvalidResponse)
	}
	buf := make([]byte, min(int64(min(maxRestoreChunk, limit)), r.SizeBytes))
	defer clear(buf)
	h := sha256.New()
	for r.ReceivedBytes < r.SizeBytes {
		if p := s.writable(ctx); p.Code != "" {
			return p
		}
		offset := r.ReceivedBytes
		chunk := buf[:min(int64(len(buf)), r.SizeBytes-offset)]
		end := offset + int64(len(chunk))
		last := end == r.SizeBytes
		if p := readRestoreChunk(ctx, src, chunk, last); p.Code != "" {
			return p
		}
		h.Write(chunk)
		// Detect replacement/truncation since the host's first pass before
		// any final PUT can trigger inspection.
		if last && !bytes.Equal(h.Sum(nil), sum[:]) {
			return issue(ArchiveInvalid)
		}
		up, p := submit(s, ctx, func(ctx context.Context) (*throne.RestoreUpload, error) {
			return s.api.PutRestore(ctx, r.remoteID, offset, chunk, last)
		})
		if p.Code != "" {
			return p
		}
		if p = chunkAccepted(up, r, end, last); p.Code != "" {
			return p
		}
		r.ReceivedBytes, r.updated = end, s.now()
		s.storeRestore(*r)
	}
	return s.writable(ctx)
}

// Read exactly the declared length. Reject extra input, short reads at EOF,
// non-progressing readers and source errors without echoing any I/O details.
func readRestoreChunk(ctx context.Context, src io.Reader, b []byte, last bool) Issue {
	for len(b) > 0 {
		if ctx.Err() != nil {
			return localIssue(ctx)
		}
		n, err := src.Read(b)
		if n < 0 || n > len(b) || n == 0 && err == nil || err != nil && err != io.EOF {
			return issue(UploadFailed)
		}
		b = b[n:]
		if err == io.EOF {
			if !last || len(b) != 0 {
				return issue(ArchiveInvalid)
			}
			return Issue{}
		}
	}
	if last {
		if ctx.Err() != nil {
			return localIssue(ctx)
		}
		var extra [1]byte
		n, err := src.Read(extra[:])
		if n != 0 {
			return issue(ArchiveInvalid)
		}
		if err != io.EOF {
			return issue(UploadFailed)
		}
	}
	return Issue{}
}

func chunkAccepted(up *throne.RestoreUpload, r *restoreRecord, end int64, last bool) Issue {
	if up.ID != r.remoteID {
		return issue(InvalidResponse)
	}
	if last && up.State == throne.UploadFailed {
		return issue(InspectFailed)
	}
	// A 202 is allowed to return just the ID and inspecting state.
	if last && up.State == throne.UploadInspecting && up.Size == 0 && up.Received == 0 && up.Archive == nil {
		return Issue{}
	}
	if up.Size != r.SizeBytes || up.Received != end {
		return issue(BadOffset)
	}
	if last {
		if up.State == throne.UploadInspecting && up.Archive == nil ||
			(up.State == "" || up.State == throne.UploadComplete) && up.Archive != nil {
			return Issue{}
		}
	} else if (up.State == "" || up.State == throne.UploadUploading) && up.Archive == nil {
		return Issue{}
	}
	return issue(InvalidResponse)
}
