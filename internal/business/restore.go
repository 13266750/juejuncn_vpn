package business

import (
	"context"
	"slices"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/sidecar"
	throne "github.com/throneproj/Throne-api"
)

// RestoreID is a local reference to the current lease, never the server's ID.
type RestoreProgress struct {
	RestoreID     string `json:"restoreId"`
	State         string `json:"state"`
	SizeBytes     int64  `json:"sizeBytes"`
	ReceivedBytes int64  `json:"receivedBytes"`
}

type RestoreArchive struct {
	Platform  string   `json:"platform"`
	CreatedAt string   `json:"createdAt"` // Source-local wall time, no inferred zone.
	Parts     []string `json:"parts"`
}

type RestoreInspection struct {
	RestoreProgress
	Archive  *RestoreArchive `json:"archive,omitempty"`
	Readback Issue           `json:"readback"`
}

// Keep one outstanding upload per session. Only a write turn may start,
// discard or consume it. Reads publish only against the same pending state.
// The checked summary is immutable and never shared with a caller.
type restoreRecord struct {
	RestoreProgress
	remoteID int
	updated  time.Time
	stop     context.CancelFunc
	checked  *RestoreArchive
}

const (
	restoreApplied     = "applied"
	restoreUnknown     = "unconfirmed"
	restoreDiscarding  = "discarding"
	restoreInterrupted = "interrupted"
	restoreRejected    = "rejected"
)

func (r restoreRecord) barrier() Issue {
	switch r.State {
	case restoreApplied:
		return issue(RestoreAlreadyApplied)
	case throne.StateApplying:
		return issue(Pending)
	case restoreUnknown:
		return issue(Unconfirmed)
	}
	return Issue{}
}

func (s *Session) restoreBarrier() Issue {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.restore.barrier()
}

func (s *Session) currentRestore() restoreRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.restore
	if r.RestoreID != "" && r.stop == nil && r.barrier().Code == "" && s.now().Sub(r.updated) >= 10*time.Minute {
		s.restore = restoreRecord{}
	}
	return s.restore
}

// Only called under the write queue. The lock is never held over I/O.
func (s *Session) storeRestore(r restoreRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.life.Err() == nil {
		s.restore = r
	}
}

// RestoreProgress is local and non-blocking, including while a chunk is in
// flight. An empty ID means there is currently no upload to address.
func (s *Session) RestoreProgress() (RestoreProgress, Issue) {
	if !s.valid() {
		return RestoreProgress{}, issue(sidecar.StaleGeneration)
	}
	return s.currentRestore().RestoreProgress, Issue{}
}

func archiveSummary(a *throne.Archive) *RestoreArchive {
	if a == nil {
		return nil
	}
	parts, ok := selectedParts(a.Parts)
	if !ok {
		return nil
	}
	out := &RestoreArchive{Platform: "unknown", Parts: parts}
	switch a.Platform {
	case "winnt", "darwin", "linux":
		out.Platform = a.Platform
	}
	// Never echo free-form metadata. v0.4 uses Qt's local text date.
	if len(a.CreatedAt) <= 32 {
		if t, err := time.Parse(time.ANSIC, a.CreatedAt); err == nil {
			out.CreatedAt = t.Format(time.DateTime)
		}
	}
	return out
}

func (a *RestoreArchive) matches(b *RestoreArchive) bool {
	return a != nil && b != nil && a.Platform == b.Platform && a.CreatedAt == b.CreatedAt && slices.Equal(a.Parts, b.Parts)
}

func (s *Session) readUpload(ctx context.Context, remoteID int) (*throne.RestoreUpload, Issue) {
	return read(s, ctx, func(ctx context.Context) (*throne.RestoreUpload, error) {
		return s.api.RestoreStatus(ctx, remoteID)
	})
}

// RestoreStatus follows inspection without replaying any upload. Only a
// complete, independently read archive grants permission to select parts.
func (s *Session) RestoreStatus(ctx context.Context, id string) (RestoreInspection, Issue) {
	if !s.valid() {
		return RestoreInspection{}, issue(sidecar.StaleGeneration)
	}
	if ctx.Err() != nil {
		return RestoreInspection{}, localIssue(ctx)
	}
	r := s.currentRestore()
	if id == "" || r.RestoreID != id {
		return RestoreInspection{}, issue(RestoreNotReady)
	}
	if p := r.barrier(); p.Code != "" {
		return RestoreInspection{}, p
	}
	out := RestoreInspection{RestoreProgress: r.RestoreProgress}
	switch r.State {
	case throne.UploadUploading, restoreDiscarding:
		return out, issue(Pending)
	case throne.UploadFailed:
		return out, issue(InspectFailed)
	case restoreInterrupted, restoreRejected:
		return out, issue(RestoreNotReady)
	}

	up, p := s.readUpload(ctx, r.remoteID)
	s.mu.Lock()
	defer s.mu.Unlock()
	// Cancel/apply can race the GET, as can another, newer status read.
	if s.life.Err() != nil || p.Code == sidecar.StaleGeneration {
		return RestoreInspection{}, issue(sidecar.StaleGeneration)
	}
	if s.restore.RestoreID != id || s.restore.State != r.State || s.restore.checked != r.checked {
		return RestoreInspection{}, issue(throne.CodeSuperseded)
	}
	if p.Code != "" {
		if p.Code == throne.CodeNotFound {
			s.restore = restoreRecord{}
		}
		out.Readback = p
		return out, p
	}
	s.restore.updated = s.now()
	if up == nil || up.ID != r.remoteID || up.Size != r.SizeBytes || up.Received != r.SizeBytes {
		p = issue(InvalidResponse)
	} else {
		switch up.State {
		case throne.UploadInspecting:
			if r.checked == nil && up.Archive == nil {
				return out, issue(Pending)
			}
			p = issue(InvalidResponse)
		case throne.UploadFailed:
			p = issue(InspectFailed)
		case throne.UploadComplete:
			a := archiveSummary(up.Archive)
			if a == nil || up.Error != "" || r.checked != nil && !r.checked.matches(a) {
				p = issue(InvalidResponse)
				break
			}
			s.restore.State, s.restore.checked = throne.UploadComplete, a
			view := *a
			view.Parts = slices.Clone(a.Parts)
			out.State, out.Archive = throne.UploadComplete, &view
			return out, Issue{}
		default:
			p = issue(InvalidResponse)
		}
	}
	out.State = restoreInterrupted
	if p.Code == InspectFailed {
		out.State = throne.UploadFailed
	}
	s.restore.State, s.restore.checked = out.State, nil
	return out, p
}
