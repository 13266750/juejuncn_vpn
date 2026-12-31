package host

import (
	"context"
	"slices"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/business"
	"github.com/13266750/juejuncn_vpn/internal/sidecar"
)

func (s *Service) ApplyRestore(ctx context.Context, generation string, requestID uint64, parts []string, confirmed bool) Result[RestoreChange] {
	return invokeHost(s, ctx, generation, requestID, applyRestore, func(ctx context.Context, b *businessRun) (RestoreChange, Issue) {
		if !confirmed {
			return RestoreChange{}, Issue{Code: string(business.Confirm), Hint: "请先备份现有数据。确认替换所选部分后，当前连接可能断开，Throne 将重启。"}
		}
		if !validParts(parts) {
			return RestoreChange{}, archiveIssue("bad_request")
		}
		s.mu.Lock()
		preview := b.inspection
		s.mu.Unlock()
		if preview == nil || preview.Archive == nil || preview.State != "complete" {
			return RestoreChange{}, archiveIssue(business.RestoreNotReady)
		}
		if !covers(preview.Archive.Parts, parts) {
			return RestoreChange{}, archiveIssue(business.PartUnavailable)
		}
		// The sole confirmation is bound to the inspection published in this
		// epoch. Consume it before any platform change or destructive submission.
		s.mu.Lock()
		if preview != b.inspection {
			s.mu.Unlock()
			return RestoreChange{}, superseded
		}
		b.invalidateInspection()
		s.mu.Unlock()
		if p := s.checkWrite(ctx, b); p.Code != "" {
			return RestoreChange{}, p
		}
		checked, p := inspectionView(b.api.RestoreStatus(ctx, preview.RestoreID))
		if p.Code != "" {
			return RestoreChange{Readback: p}, p
		}
		if !checked.matches(preview) {
			return RestoreChange{}, archiveIssue(business.RestoreNotReady)
		}
		if p = s.releaseEntry(ctx, b); p.Code != "" {
			return RestoreChange{}, p
		}
		change, problem := b.api.ApplyRestore(ctx, preview.RestoreID, slices.Clone(parts), true)
		result, p := restoreChangeView(change, problem, preview.RestoreID, parts)
		s.mu.Lock()
		defer s.mu.Unlock()
		b.invalidateInspection()
		v := s.current()
		if !s.matches(b, v) || s.closing != "" || problem.Code == sidecar.StaleGeneration {
			// The business queue intentionally drops all evidence on lease loss.
			// There is no way to infer that dispatch did not happen.
			result = RestoreChange{State: "unconfirmed", NeedsVerification: true}
			p = outdated
		}
		if result.NeedsVerification {
			s.awaitRestart(b.generation, result.State, p, v)
		}
		return result, p
	})
}

// This warning belongs to the desktop, not the retiring lease. Never infer
// application from a responsive process, or attempt a second submission.
type restoreRecovery struct {
	source string
	view   RestoreRecovery
	stop   chan struct{}
}

func (s *Service) restoreBlocked() bool { return s.recovery != nil && s.recovery.view.WriteBlocked }

func (r *restoreRecovery) barrier() Issue {
	switch r.view.Outcome {
	case "applied":
		return archiveIssue(business.RestoreAlreadyApplied)
	case "applying":
		return archiveIssue(business.Pending)
	default:
		return archiveIssue(business.Unconfirmed)
	}
}

func (s *Service) awaitRestart(g, outcome string, p Issue, v sidecar.Snapshot) {
	if p.Code == outdated.Code {
		p = archiveIssue(business.Unconfirmed)
	}
	r := &restoreRecovery{source: g, stop: make(chan struct{}), view: RestoreRecovery{
		State: "reconnecting", Outcome: outcome, WriteBlocked: true, NeedsVerification: true, Issue: p}}
	s.recovery = r
	s.syncBusiness(v)
	if s.restoreBlocked() && s.closing == "" {
		go s.waitRestart(r)
	}
}

func (s *Service) checkRecovery(v sidecar.Snapshot) {
	if !s.restoreBlocked() {
		return
	}
	b, r := s.business, s.recovery
	if b == nil || b.generation == r.source || !s.matches(b, v) || !b.view.Ready || b.problem.Code != "" || !s.canOpen(b.generation, v) {
		return
	}
	// A fresh Full permits new intents. It cannot prove what was restored.
	r.view.WriteBlocked = false
	r.view.State = "verify"
	r.stopWaiting()
}

func (r *restoreRecovery) stopWaiting() {
	if r != nil && r.stop != nil {
		close(r.stop)
		r.stop = nil
	}
}

// Observe M1's own restart policy. Refresh is read-only and bounded by
// the supervisor. Loss of a live client then follows the ordinary M2
// reverify -> Open -> Full sequence. No forced restart or process adoption.
func (s *Service) waitRestart(r *restoreRecovery) {
	s.mu.Lock()
	stop := r.stop
	s.mu.Unlock()
	if stop == nil {
		return
	}
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	until := time.Now().Add(2 * time.Minute)
	next := time.Now().Add(15 * time.Second)
	for {
		select {
		case <-stop:
			return
		case now := <-tick.C:
			s.mu.Lock()
			if s.recovery != r || r.stop == nil || s.closed || s.closing != "" {
				s.mu.Unlock()
				return
			}
			v := s.current()
			s.syncBusiness(v)
			if !s.restoreBlocked() {
				s.mu.Unlock()
				return
			}
			if !now.Before(until) {
				r.view.State = "verification_pending"
				r.view.Issue = archiveIssue(sidecar.TimedOut)
				r.stopWaiting()
				s.mu.Unlock()
				return
			}
			if !now.Before(next) && s.generation(v) == r.source && v.Phase == sidecar.Ready && s.job == nil && !s.ops.exclusive && s.canRefresh(v) {
				next = now.Add(15 * time.Second)
				s.begin("refresh", s.supervisor.Refresh)
			}
			s.mu.Unlock()
		}
	}
}
