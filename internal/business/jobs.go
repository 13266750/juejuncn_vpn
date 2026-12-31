package business

import (
	"context"
	"slices"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/sidecar"
	throne "github.com/throneproj/Throne-api"
)

type Job struct {
	ID            int       `json:"id"`
	Kind          string    `json:"kind"`
	State         string    `json:"state"`
	ProfileIDs    []int     `json:"profileIds"`
	StartedAtSec  int64     `json:"startedAtSec"`
	FinishedAtSec int64     `json:"finishedAtSec"`
	Results       []Profile `json:"results,omitempty"`
}

func projectJob(j *throne.Job, detail bool) (Job, Issue) {
	if j == nil || j.ID < 0 || (j.State != throne.JobRunning && j.State != throne.JobDone && j.State != throne.JobCancelled) {
		return Job{}, issue(InvalidResponse)
	}
	out := Job{ID: j.ID, Kind: "unknown", State: j.State, ProfileIDs: slices.Clone(j.ProfileIDs), StartedAtSec: j.StartedAt, FinishedAtSec: j.FinishedAt}
	switch j.Kind {
	case throne.TestLatency, throne.TestIP, throne.TestSpeed:
		out.Kind = string(j.Kind)
	}
	if detail && j.State != throne.JobRunning {
		out.Results = profilesOf(j.Results)
	}
	return out, Issue{}
}

func (s *Session) Jobs(ctx context.Context) ([]Job, Issue) {
	raw, p := read(s, ctx, s.api.Jobs)
	if p.Code != "" {
		return nil, p
	}
	out := make([]Job, 0, min(32, len(raw)))
	for i := range min(32, len(raw)) {
		job, p := projectJob(&raw[i], false)
		if p.Code != "" {
			return nil, p
		}
		out = append(out, job)
	}
	return out, Issue{}
}

func (s *Session) Job(ctx context.Context, id int) (Job, Issue) {
	if id < 0 {
		return Job{}, issue(throne.CodeBadRequest)
	}
	j, p := read(s, ctx, func(ctx context.Context) (*throne.Job, error) { return s.api.Job(ctx, id) })
	if p.Code == throne.CodeNotFound {
		jobs, r := s.Jobs(ctx)
		return Job{}, notFound(p, slices.ContainsFunc(jobs, func(v Job) bool { return v.ID == id }), r)
	}
	if p.Code != "" {
		return Job{}, p
	}
	if j == nil || j.ID != id {
		return Job{}, issue(InvalidResponse)
	}
	return projectJob(j, true)
}

func (s *Session) runningJob(ctx context.Context) (Job, Issue) {
	jobs, p := s.Jobs(ctx)
	for _, job := range jobs {
		if job.State == throne.JobRunning {
			return job, issue(sidecar.Busy)
		}
	}
	return Job{}, p
}

// StartTest starts only latency tests. Resolve the selection before dispatch
// to avoid broadening it if the group changes, and exclude auto selectors.
func (s *Session) StartTest(ctx context.Context, f Filter) (Job, Issue) {
	sel, p := f.target()
	if p.Code != "" {
		return Job{}, p
	}
	return write(s, ctx, intent{op: "test"}, func(ctx context.Context) (Job, Issue) {
		if j, p := s.runningJob(ctx); p.Code != "" {
			return j, p
		}
		items, p := s.Profiles(ctx, f)
		if p.Code != "" {
			return Job{}, p
		}
		ids := make([]int, 0, len(items))
		if sel.IDs != nil {
			types := make(map[int]string, len(items))
			for _, item := range items {
				types[item.ID] = item.Type
			}
			for _, id := range sel.IDs {
				kind, found := types[id]
				if !found {
					return Job{}, issue(throne.CodeNotFound)
				}
				if kind != "autoselector" {
					ids = append(ids, id)
				}
			}
		} else {
			for _, item := range items {
				if item.Type != "autoselector" {
					ids = append(ids, item.ID)
				}
			}
		}
		if len(ids) == 0 {
			return Job{}, issue(throne.CodeNoProfiles)
		}
		raw, p := submit(s, ctx, func(ctx context.Context) (*throne.Job, error) {
			return s.api.StartTest(ctx, throne.TestLatency, throne.Selection{IDs: ids})
		})
		if p.Code == sidecar.StaleGeneration {
			return Job{}, p
		}
		check, cancel := s.verification()
		defer cancel()
		if p.Code != "" {
			current, _ := s.runningJob(check)
			return current, p
		}
		if raw.ID < 0 {
			return Job{}, issue(InvalidResponse)
		}
		job, p := s.Job(check, raw.ID)
		if p.Code != "" {
			// Keep the ID for an explicit subsequent check, even if the read failed.
			last, _ := projectJob(raw, true)
			return last, p
		}
		return job, p
	})
}

// WaitJob polls a job by state. Cancelling ctx stops local polling only.
func (s *Session) WaitJob(ctx context.Context, id int) (Job, Issue) {
	ctx, cancel := s.scope(ctx)
	defer cancel()
	return s.followJob(ctx, id, -1)
}

func (s *Session) followJob(ctx context.Context, id, limit int) (Job, Issue) {
	var last Job
	for n := 0; ; n++ {
		j, p := s.Job(ctx, id)
		if p.Code != "" {
			if p.Code == sidecar.StaleGeneration {
				return Job{}, p
			}
			return last, p
		}
		if j.State != throne.JobRunning {
			return j, p
		}
		if n == limit {
			return j, issue(Pending)
		}
		last = j
		if !s.pause(ctx, 500*time.Millisecond) {
			if !s.valid() {
				return Job{}, issue(sidecar.StaleGeneration)
			}
			return j, localIssue(ctx)
		}
	}
}

func (s *Session) CancelJob(ctx context.Context, id int) (Job, Issue) {
	if id < 0 {
		return Job{}, issue(throne.CodeBadRequest)
	}
	return write(s, ctx, intent{op: "cancel", id: id}, func(ctx context.Context) (Job, Issue) {
		before, p := s.Job(ctx, id)
		if p.Code != "" || before.State != throne.JobRunning {
			return before, p
		}
		_, p = submit(s, ctx, func(ctx context.Context) (*throne.Job, error) { return s.api.CancelJob(ctx, id) })
		if p.Code == sidecar.StaleGeneration {
			return Job{}, p
		}
		check, cancel := s.verification()
		defer cancel()
		latest, r := s.followJob(check, id, 3)
		if p.Code != "" {
			return latest, p
		}
		return latest, r
	})
}
