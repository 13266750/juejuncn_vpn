package business

import (
	"context"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/sidecar"
	throne "github.com/throneproj/Throne-api"
)

func TestLatencySelectionBusyAndCancel(t *testing.T) {
	s, f := setup(t)
	m := marker()
	f.profiles = []throne.Profile{{ID: 2, Type: "autoselector"}, {ID: 5, Type: "vless"}, {ID: 9, Type: "vmess"}}
	calls := 0
	f.start = func(kind throne.TestKind, sel throne.Selection) (*throne.Job, error) {
		calls++
		if kind != throne.TestLatency || !slices.Equal(sel.IDs, []int{9, 5}) || sel.Group != nil || sel.Name != "" {
			t.Fatal("incorrect latency target")
		}
		f.jobs = []throne.Job{{ID: 6, Kind: kind, State: throne.JobRunning, ProfileIDs: sel.IDs, StartedAt: 125,
			Results: []throne.Profile{{ID: 5, Address: m, Name: sourceURL(m)}}}}
		return &f.jobs[0], nil
	}
	f.job = func(id int) (*throne.Job, error) {
		if id != 6 {
			t.Fatal("job ID changed")
		}
		return &f.jobs[0], nil
	}
	selection := Filter{IDs: []int{9, 2, 5, 5}}
	job, p := s.StartTest(t.Context(), selection)
	check(t, p, "")
	if job.ID != 6 || job.State != "running" || job.Kind != "latency" || job.StartedAtSec != 125 || job.Results != nil {
		t.Fatal("200 running treated as done")
	}
	second, p := s.StartTest(t.Context(), selection)
	check(t, p, sidecar.Busy)
	if second.ID != 6 || calls != 1 {
		t.Fatal("second test launched")
	}
	ctx, stop := context.WithCancel(t.Context())
	stop()
	_, p = s.WaitJob(ctx, 6)
	check(t, p, sidecar.Canceled)
	cancels := 0
	f.cancel = func(int) (*throne.Job, error) { cancels++; return &f.jobs[0], nil }
	job, p = s.CancelJob(t.Context(), 6)
	check(t, p, Pending)
	if job.State != "running" || cancels != 1 {
		t.Fatal("accepted cancel treated as stopped")
	}
	f.jobs[0].State = throne.JobCancelled
	f.jobs[0].FinishedAt = 126
	job, p = s.WaitJob(t.Context(), 6)
	check(t, p, "")
	if job.State != "cancelled" || job.FinishedAtSec != 126 || len(job.Results) != 1 {
		t.Fatal("lost terminal state")
	}
	jobs, p := s.Jobs(t.Context())
	check(t, p, "")
	if len(jobs) != 1 || jobs[0].Results != nil {
		t.Fatal("list exposed results")
	}
	_, p = s.CancelJob(t.Context(), 6)
	check(t, p, "")
	if cancels != 1 {
		t.Fatal("replayed cancellation")
	}
	private(t, m, job, jobs)
}

func TestJobReadbackCancelRacesCompletion(t *testing.T) {
	s, f := setup(t)
	group := 0
	f.profiles = []throne.Profile{{ID: 1, Type: "autoselector"}}
	_, p := s.StartTest(t.Context(), Filter{GroupID: &group})
	check(t, p, throne.CodeNoProfiles)
	_, p = s.StartTest(t.Context(), Filter{IDs: []int{1, 2}})
	check(t, p, throne.CodeNotFound)
	f.profiles = append(f.profiles, throne.Profile{ID: 4})
	j := throne.Job{ID: 9, State: throne.JobRunning}
	f.start = func(kind throne.TestKind, q throne.Selection) (*throne.Job, error) {
		if !slices.Equal(q.IDs, []int{4}) || f.selection.Name != "线路" {
			t.Fatal("selection filter dropped")
		}
		return &j, nil
	}
	f.job = func(int) (*throne.Job, error) { return &j, nil }
	_, p = s.StartTest(t.Context(), Filter{GroupID: &group, Name: "线路"})
	check(t, p, "")
	f.cancel = func(int) (*throne.Job, error) {
		reads := 0
		f.job = func(int) (*throne.Job, error) {
			reads++
			if reads == 2 {
				j.State = throne.JobDone
			}
			return &j, nil
		}
		return &j, nil
	}
	result, p := s.CancelJob(t.Context(), 9)
	check(t, p, "")
	if result.State != "done" {
		t.Fatal("cancel replaced completed job")
	}
}

func TestWaitingStopsOnGenerationChange(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, f := setup(t)
		s.pause = pause
		reads := 0
		f.job = func(id int) (*throne.Job, error) {
			reads++
			return &throne.Job{ID: id, State: throne.JobRunning}, nil
		}
		type result struct {
			job Job
			p   Issue
		}
		wait := func(ctx context.Context) <-chan result {
			ch := make(chan result, 1)
			go func() { j, p := s.WaitJob(ctx, 5); ch <- result{j, p} }()
			synctest.Wait()
			return ch
		}
		ctx, cancel := context.WithCancel(t.Context())
		ch := wait(ctx)
		cancel()
		r := <-ch
		check(t, r.p, sidecar.Canceled)
		if r.job.State != "running" {
			t.Fatal("local cancellation changed job")
		}

		// synctest.Wait orders the first poll before the generation change.
		// Advancing fake time alone doesn't order the change before the next poll.
		changed := make(chan struct{})
		s.pause = func(ctx context.Context, d time.Duration) bool {
			elapsed := pause(ctx, d)
			<-changed
			return elapsed
		}
		ch = wait(t.Context())
		f.view.Generation++
		close(changed)
		r = <-ch
		check(t, r.p, sidecar.StaleGeneration)
		if reads != 2 {
			t.Fatal("expected one running job read per wait")
		}
		if r.job.State != "" || r.job.ID != 0 {
			t.Fatal("old job retained")
		}
		_, p := s.CancelJob(t.Context(), 5)
		check(t, p, sidecar.StaleGeneration)
	})
}

func TestRemoteBusyAndJobListLimit(t *testing.T) {
	s, f := setup(t)
	f.profiles = []throne.Profile{{ID: 1}}
	f.start = func(throne.TestKind, throne.Selection) (*throne.Job, error) {
		f.jobs = make([]throne.Job, 34)
		for i := range f.jobs {
			f.jobs[i] = throne.Job{ID: 34 - i, State: throne.JobDone}
		}
		f.jobs[0].State = throne.JobRunning
		return nil, reject(throne.CodeBusy, 409)
	}
	current, p := s.StartTest(t.Context(), Filter{IDs: []int{1}})
	check(t, p, sidecar.Busy)
	if current.ID != 34 {
		t.Fatal("remote busy missing current job")
	}
	jobs, p := s.Jobs(t.Context())
	check(t, p, "")
	if len(jobs) != 32 {
		t.Fatal("job limit")
	}
}
