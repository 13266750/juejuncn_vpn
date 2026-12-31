package business

import (
	"context"
	"slices"

	"github.com/13266750/juejuncn_vpn/internal/sidecar"
	throne "github.com/throneproj/Throne-api"
)

type RestoreChange struct {
	RestoreID         string   `json:"restoreId"`
	State             string   `json:"state"`
	Dispatched        bool     `json:"dispatched"`
	Restored          []string `json:"restored"`
	SkippedRules      int      `json:"skippedRules"`
	Restarting        bool     `json:"restarting"`
	NeedsVerification bool     `json:"needsVerification"`
	Readback          Issue    `json:"readback"`
}

// ApplyRestore consumes a checked selection exactly once. The host first
// obtains explicit consent and releases its system proxy. It owns restart,
// reauthentication and the independent inventory in the next generation.
func (s *Session) ApplyRestore(ctx context.Context, id string, parts []string, confirmed bool) (RestoreChange, Issue) {
	wanted, ok := selectedParts(parts)
	if !ok || id == "" {
		return RestoreChange{}, issue(throne.CodeBadRequest)
	}
	if !confirmed {
		p := issue(Confirm)
		p.Hint = restoreConfirmation
		return RestoreChange{}, p
	}
	// An intent made during upload must not become valid merely by waiting
	// in the queue. Let the queue handle in-flight duplicate submissions.
	if !s.valid() {
		return RestoreChange{}, issue(sidecar.StaleGeneration)
	}
	preview := s.currentRestore()
	if preview.RestoreID != id || preview.checked == nil && preview.barrier().Code == "" {
		return RestoreChange{}, issue(RestoreNotReady)
	}
	out, p := write(s, ctx, intent{op: "applyRestore"}, func(ctx context.Context) (RestoreChange, Issue) {
		r := s.currentRestore()
		if r.RestoreID != id || r.State != throne.UploadComplete || !r.checked.matches(preview.checked) {
			return RestoreChange{}, issue(RestoreNotReady)
		}
		for _, part := range wanted {
			if !slices.Contains(r.checked.Parts, part) {
				return RestoreChange{}, issue(PartUnavailable)
			}
		}
		// Refuse expired, changed or no longer complete previews. Do this
		// in the queue, then submit rechecks the host permission and lease.
		_, p := s.RestoreStatus(ctx, id)
		if p.Code != "" {
			return RestoreChange{RestoreID: id, Readback: p}, p
		}
		c := RestoreChange{RestoreID: id}
		reply, p := submit(s, ctx, func(ctx context.Context) (*throne.RestoreResult, error) {
			if !s.consumeRestore(&r) {
				return nil, nil
			}
			c.Dispatched = true
			return s.api.ApplyRestore(ctx, r.remoteID, slices.Clone(wanted))
		})
		if !c.Dispatched {
			if p.Code == InvalidResponse {
				return RestoreChange{}, issue(RestoreNotReady)
			}
			return RestoreChange{}, p
		}
		p = c.outcome(reply, wanted, p)
		r.State, r.updated = c.State, s.now()
		if p.Code == throne.CodeNotFound {
			r = restoreRecord{}
		}
		s.storeRestore(r)
		if c.NeedsVerification {
			// Status can report restarting, but even a ready old process
			// cannot prove what the replacement instance will actually load.
			check, cancel := s.verification()
			defer cancel()
			_, c.Readback = s.Status(check)
		}
		return c, p
	})
	// write normally preserves the local wait error. An interrupted
	// destructive submission needs a stronger, explicit no-replay result.
	if out.Dispatched && uncertain(p) {
		return out, unconfirmedRestore(p)
	}
	return out, p
}

// A simultaneous status read could invalidate the preview between preflight
// and dispatch. Atomically consume the exact selection before calling the SDK.
func (s *Session) consumeRestore(r *restoreRecord) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.life.Err() != nil || s.restore.RestoreID != r.RestoreID ||
		s.restore.State != throne.UploadComplete || !s.restore.checked.matches(r.checked) {
		return false
	}
	r.State, r.checked, r.updated = throne.StateApplying, nil, s.now()
	s.restore = *r
	return true
}

func unconfirmedRestore(p Issue) Issue {
	u := issue(Unconfirmed)
	u.Detail, u.Status = p.Code, p.Status
	return u
}

func (c *RestoreChange) outcome(reply *throne.RestoreResult, wanted []string, p Issue) Issue {
	c.NeedsVerification = true
	switch {
	case uncertain(p) || p.Code == InvalidResponse || p.Code == sidecar.Restarting ||
		p.Code == sidecar.Exiting || p.Code == sidecar.APIStarting || p.Code == sidecar.APIProblem:
		c.State = restoreUnknown
		return unconfirmedRestore(p)
	case p.Code != "":
		// A definitive rejection consumes this confirmation too. The
		// upload remains disposable but cannot silently be applied again.
		c.State, c.NeedsVerification = restoreRejected, false
		if p.Code == throne.CodeInternal {
			p.Code, p.Hint = ApplyFailed, hints[ApplyFailed]
		}
		return p
	case reply.State == throne.StateApplying:
		c.State = throne.StateApplying
		return issue(Pending)
	}
	parts, ok := selectedParts(reply.Restored)
	if reply.State != "" || !reply.Restarting || reply.SkippedRules < 0 ||
		!ok || !slices.Equal(parts, wanted) {
		c.State = restoreUnknown
		return unconfirmedRestore(issue(InvalidResponse))
	}
	c.State, c.Restarting, c.Restored, c.SkippedRules = restoreApplied, true, parts, reply.SkippedRules
	return Issue{}
}

type RestoreCancellation struct {
	RestoreID string `json:"restoreId"`
	Discarded bool   `json:"discarded"`
	Readback  Issue  `json:"readback"`
}

// CancelRestore can interrupt an in-flight upload locally. Only its own FIFO
// turn sends DELETE. Cancelling the caller's context alone never sends it.
func (s *Session) CancelRestore(ctx context.Context, id string) (RestoreCancellation, Issue) {
	if id == "" {
		return RestoreCancellation{}, issue(throne.CodeBadRequest)
	}
	if r := s.currentRestore(); r.RestoreID == id && r.stop != nil {
		if p := s.writable(ctx); p.Code != "" {
			return RestoreCancellation{}, p
		}
		r.stop()
	}
	return write(s, ctx, intent{op: "cancelRestore"}, func(ctx context.Context) (RestoreCancellation, Issue) {
		r := s.currentRestore()
		if r.RestoreID != id {
			return RestoreCancellation{}, issue(RestoreNotReady)
		}
		_, p := submit(s, ctx, func(ctx context.Context) (*struct{}, error) {
			r.State, r.checked, r.updated = restoreDiscarding, nil, s.now()
			s.storeRestore(r)
			return &struct{}{}, s.api.CancelRestore(ctx, r.remoteID)
		})
		if r.State != restoreDiscarding {
			return RestoreCancellation{}, p
		}
		out := RestoreCancellation{RestoreID: id}
		check, cancel := s.verification()
		defer cancel()
		_, rb := s.readUpload(check, r.remoteID)
		if rb.Code == throne.CodeNotFound && rb.Status == 404 {
			s.storeRestore(restoreRecord{})
			out.Discarded = p.Code == ""
			return out, p
		}
		// Even if DELETE failed, this ID is no longer eligible for apply.
		r.State = restoreInterrupted
		s.storeRestore(r)
		if rb.Code == "" {
			rb = issue(Unconfirmed)
		}
		out.Readback = rb
		return out, verified(p, rb)
	})
}
