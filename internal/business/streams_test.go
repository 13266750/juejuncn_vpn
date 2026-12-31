package business

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/sidecar"
	throne "github.com/throneproj/Throne-api"
)

func instance(i int) string { return fmt.Sprintf("%016x", i) }

func TestEventSnapshotInterruptedByWriteReacquiresCursor(t *testing.T) {
	s, f := setup(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	f.connect = func(_ context.Context, id int, _ ...throne.Option) (*throne.Status, error) {
		f.status = running(id, 0)
		return f.status, nil
	}
	f.groupsFn = func() ([]throne.Group, error) {
		if f.groupReads == 1 {
			_, p := s.Connect(ctx, 9, false)
			check(t, p, "")
		}
		return f.groups, nil
	}
	starts := 0
	f.events = func(_ context.Context, q throne.EventsQuery) (*throne.Events, error) {
		if q.Instance == "" {
			starts++
		}
		return &throne.Events{Instance: instance(1), Cursor: int64(starts)}, nil
	}
	p := s.Events(ctx, func(e Event) {
		if !e.Full || starts != 2 || e.Node.ProfileID != 9 {
			t.Fatal("old snapshot won the race")
		}
		cancel()
	})
	check(t, p, sidecar.Canceled)
}

func TestEventsCursorSnapshotCatchupAndMapping(t *testing.T) {
	s, f := setup(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	f.groups = []throne.Group{{ID: 1, Name: "初次"}}
	f.jobs = []throne.Job{{ID: 6, State: throne.JobRunning, Kind: throne.TestLatency}}
	polls, emitted := 0, 0
	f.events = func(ctx context.Context, q throne.EventsQuery) (*throne.Events, error) {
		polls++
		if _, ok := ctx.Deadline(); !ok {
			t.Fatal("unbounded long poll")
		}
		switch polls {
		case 1:
			if q != (throne.EventsQuery{}) || f.groupReads != 0 || f.profileReads != 0 || f.statusReads != 0 {
				t.Fatal("snapshot ran before acquiring cursor")
			}
			return &throne.Events{Instance: instance(1), Cursor: 10}, nil
		case 2:
			if q.After != 10 || q.Instance != instance(1) || q.Wait != 0 || f.groupReads != 1 || f.profileReads != 1 || f.statusReads != 1 {
				t.Fatal("no immediate catch-up")
			}
			f.groups[0].Name = "追平"
			return &throne.Events{Instance: instance(1), Cursor: 12, Changes: []string{throne.TopicGroups, throne.TopicGroups}}, nil
		case 3:
			if q.After != 12 || q.Instance != instance(1) || q.Wait != 25*time.Second {
				t.Fatal("invalid long poll cursor")
			}
			return &throne.Events{Instance: instance(1), Cursor: 12}, nil
		case 4:
			if emitted != 1 || q.After != 12 {
				t.Fatal("empty timeout emitted")
			}
			return &throne.Events{Instance: instance(1), Cursor: 14, Changes: []string{throne.TopicStatus, throne.TopicTests}}, nil
		case 5:
			return &throne.Events{Instance: instance(1), Cursor: 15, Changes: []string{throne.TopicProfiles, throne.TopicSettings}}, nil
		default:
			t.Fatal("unexpected extra poll")
			return nil, nil
		}
	}
	p := s.Events(ctx, func(e Event) {
		emitted++
		switch emitted {
		case 1:
			if !e.Full || e.Generation != f.view.Generation || e.Node == nil || e.Groups[0].Name != "追平" || e.Profiles == nil || e.Jobs[0].ID != 6 || !e.Refresh.Warp || !e.Refresh.Settings {
				t.Fatal("incomplete full event")
			}
			if f.groupReads != 2 || f.profileReads != 1 {
				t.Fatal("duplicate topic not merged")
			}
		case 2:
			if e.Full || e.Groups != nil || e.Profiles != nil || e.Node == nil || e.Jobs == nil || !e.Refresh.Routes || !e.Refresh.RouteDetail || !e.Refresh.Warp || e.Refresh.Settings {
				t.Fatal("wrong status invalidations")
			}
		case 3:
			if e.Profiles == nil || e.Node != nil || !e.Refresh.Warp || !e.Refresh.Settings || e.Refresh.Routes || e.Jobs != nil {
				t.Fatal("wrong settings invalidations")
			}
			cancel()
		}
	})
	check(t, p, sidecar.Canceled)
	if polls != 5 || emitted != 3 || f.groupReads != 2 || f.profileReads != 2 || f.statusReads != 2 {
		t.Fatal("unexpected poll counts")
	}
}

func TestInstanceChangeClearsBothCursorsAndJobReferences(t *testing.T) {
	s, f := setup(t)
	life, cancel := context.WithCancel(t.Context())
	f.logs = func(context.Context, throne.LogQuery) (*throne.Logs, error) {
		return &throne.Logs{Instance: instance(1), Cursor: 3, Lines: []throne.LogLine{{Seq: 3}}}, nil
	}
	check(t, s.Logs(life, func(LogBuffer) { cancel() }), sidecar.Canceled)
	f.jobs = []throne.Job{{ID: 3, State: throne.JobRunning}}
	f.events = func(_ context.Context, q throne.EventsQuery) (*throne.Events, error) {
		id := 1
		if q.Instance != "" {
			id = 2
		}
		return &throne.Events{Instance: instance(id), Cursor: 9}, nil
	}
	check(t, s.Events(t.Context(), func(Event) { t.Fatal("old snapshot published after restart") }), sidecar.StaleGeneration)
	if !f.reset || s.life.Err() == nil {
		t.Fatal("supervisor not invalidated")
	}
	s.mu.Lock()
	empty := s.instance == "" && s.logs.query.Instance == "" && len(s.logs.view.Lines) == 0
	s.mu.Unlock()
	if !empty {
		t.Fatal("old log state survived")
	}
	jobs, p := s.Jobs(t.Context())
	check(t, p, sidecar.StaleGeneration)
	if jobs != nil {
		t.Fatal("old job references survived")
	}
	_, p = s.CancelJob(t.Context(), 3)
	check(t, p, sidecar.StaleGeneration)
}

func TestStreamsSingleConsumerAndIndependentCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, f := setup(t)
		f.events = func(ctx context.Context, q throne.EventsQuery) (*throne.Events, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		f.logs = func(ctx context.Context, q throne.LogQuery) (*throne.Logs, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		ctx, cancel := context.WithCancel(t.Context())
		events, logs := make(chan Issue, 1), make(chan Issue, 1)
		go func() { events <- s.Events(t.Context(), func(Event) {}) }()
		go func() { logs <- s.Logs(ctx, func(LogBuffer) {}) }()
		synctest.Wait()
		check(t, s.Events(t.Context(), func(Event) {}), sidecar.Busy)
		check(t, s.Logs(t.Context(), func(LogBuffer) {}), sidecar.Busy)
		cancel()
		check(t, <-logs, sidecar.Canceled)
		check(t, s.Events(t.Context(), func(Event) {}), sidecar.Busy)
		s.Close()
		check(t, <-events, sidecar.StaleGeneration)
	})
}

func TestLogsDrainPauseResumeAndGap(t *testing.T) {
	s, f := setup(t)
	m := marker()
	raw := sourceURL(m)
	polls := 0
	f.logs = func(ctx context.Context, q throne.LogQuery) (*throne.Logs, error) {
		polls++
		if q.Limit != 200 {
			t.Fatal("page size")
		}
		if polls == 1 {
			if q.Instance != "" || q.After != 0 || q.Wait != 0 {
				t.Fatal("logs reused events cursor")
			}
		} else if q.Instance != instance(1) || q.After != int64(min(polls-1, 3))*200 {
			t.Fatal("lost log cursor")
		}
		if polls <= 3 && q.Wait != 0 {
			t.Fatal("delayed backlog")
		}
		if polls == 4 {
			if q.Wait != longWait {
				t.Fatal("unbounded polling")
			}
			return nil, reject(throne.CodeForbidden, 403)
		}
		if polls == 5 {
			if q.Wait != 0 {
				t.Fatal("resume blocked")
			}
			return &throne.Logs{Instance: instance(1), Cursor: 601, Lines: []throne.LogLine{{Seq: 601, Time: 900, Text: raw}}}, nil
		}
		page := &throne.Logs{Instance: instance(1), Cursor: int64(polls) * 200, More: polls < 3}
		if polls == 2 {
			page.Dropped = 4
		}
		for i := q.After + page.Dropped + 1; i <= page.Cursor; i++ {
			page.Lines = append(page.Lines, throne.LogLine{Seq: i, Time: 800, Text: "ERROR subscription " + raw + strings.Repeat(m, 120)})
		}
		return page, nil
	}
	stopCtx, stop := context.WithCancel(t.Context())
	stop()
	check(t, s.Logs(stopCtx, func(LogBuffer) {}), sidecar.Canceled)
	if polls != 0 {
		t.Fatal("read on hidden page")
	}
	batches := 0
	p := s.Logs(t.Context(), func(b LogBuffer) {
		batches++
		private(t, m, b)
		l := b.Lines[0]
		if l.TimeSec != 800 || l.Level != "error" || len(l.Text) > 64 {
			t.Fatal("log projection")
		}
		if batches == 3 && (b.More || b.Dropped != 4 || b.Evicted != 196 || len(b.Lines) != logCapacity || b.Lines[0].Seq != 197) {
			t.Fatal("log gap or bound")
		}
		b.Lines[0].TimeSec = 0
	})
	check(t, p, sidecar.Forbidden)
	if polls != 4 || batches != 3 {
		t.Fatal("forbidden loop retried")
	}
	s.ClearLogs()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	check(t, s.Logs(ctx, func(b LogBuffer) {
		if len(b.Lines) != 1 || b.Dropped != 0 || b.Evicted != 0 || b.Lines[0].Seq != 601 {
			t.Fatal("clear did not preserve cursor")
		}
		private(t, m, b)
		cancel()
	}), sidecar.Canceled)
}

func TestUnknownInstanceAndNonadvancingCursor(t *testing.T) {
	s, f := setup(t)
	f.events = func(context.Context, throne.EventsQuery) (*throne.Events, error) {
		return &throne.Events{Instance: marker() + "!"}, nil
	}
	check(t, s.Events(t.Context(), func(Event) {}), InvalidResponse)
	f.logs = func(context.Context, throne.LogQuery) (*throne.Logs, error) {
		return &throne.Logs{Instance: instance(1), More: true}, nil
	}
	check(t, s.Logs(t.Context(), func(LogBuffer) {}), InvalidResponse)
	f.logs = func(context.Context, throne.LogQuery) (*throne.Logs, error) {
		return &throne.Logs{Instance: instance(2)}, nil
	}
	check(t, s.Logs(t.Context(), func(LogBuffer) {}), sidecar.StaleGeneration)
}
