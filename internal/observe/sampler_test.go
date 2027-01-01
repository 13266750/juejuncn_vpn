package observe

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/engine"
)

type fakeSource func(context.Context) (Sample, error)

func (f fakeSource) Snapshot(ctx context.Context) (Sample, error) { return f(ctx) }

func verifyPrivate(t *testing.T, v any) {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal("cannot encode statistics")
	}
	for _, marker := range []string{"synthetic-marker", ".example", "192.0.2.", "Bearer", "out-", "rule", "processPath", "sourceIP", "destinationIP"} {
		if strings.Contains(string(b), marker) {
			t.Fatal("unsafe field in view")
		}
	}
}

func requireUnavailable(t *testing.T, v TrafficView) {
	t.Helper()
	if !v.Stale || v.Available || v.Code != "stats_unavailable" || v.UploadBPS != "" || v.DownloadBPS != "" || v.UploadTotal != "" || v.DownloadTotal != "" {
		t.Fatal("missing traffic disguised as active sample")
	}
}

func TestVisibilityBaselineAndRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		now := time.Unix(100, 0)
		var n atomic.Int32
		var next atomic.Pointer[Counters]
		var clock atomic.Value
		clock.Store(now)
		src := fakeSource(func(ctx context.Context) (Sample, error) {
			n.Add(1)
			if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) != interval {
				t.Error("missing sampling deadline")
			}
			value := next.Load()
			if value == nil {
				return Sample{}, errors.New("synthetic-marker")
			}
			return Sample{Totals: value, Rows: []Record{}}, nil
		})
		s := New("gen", 7, engine.SingBox, src, func() time.Time { return clock.Load().(time.Time) })
		requireUnavailable(t, s.Traffic())
		time.Sleep(4 * time.Second)
		if n.Load() != 0 {
			t.Fatal("started before visibility")
		}
		for i, x := range []struct {
			step     time.Duration
			count    *Counters
			up, down string
		}{
			{0, &Counters{20, 40}, "", ""},
			{1500 * time.Millisecond, &Counters{35, 70}, "10", "20"},
			{500 * time.Millisecond, &Counters{35, 71}, "0", "2"},
			{time.Second, &Counters{0, 100}, "", ""},
			{time.Second, &Counters{2, 102}, "2", "2"},
			{time.Second, nil, "", ""},
			{time.Second, &Counters{400, 1000}, "", ""},
			{time.Second, &Counters{403, 1000}, "3", "0"},
			{0, &Counters{410, 1000}, "", ""},
			{-time.Second, &Counters{415, 1010}, "", ""},
			{maxAge + 1, &Counters{420, 2000}, "", ""},
			{time.Second, &Counters{math.MaxUint64, math.MaxUint64}, "18446744073709551195", "18446744073709549615"},
			{time.Second, &Counters{1, 0}, "", ""},
		} {
			next.Store(x.count)
			now = now.Add(x.step)
			clock.Store(now)
			s.SetSamplingVisible(true)
			if i > 0 {
				time.Sleep(interval)
			}
			synctest.Wait()
			if n.Load() != int32(i+1) {
				t.Fatalf("wrong poll count at step %d", i)
			}
			v := s.Traffic()
			verifyPrivate(t, v)
			if x.count == nil {
				requireUnavailable(t, v)
				if s.Connections(0, 1).Available {
					t.Fatal("failed snapshot retained old connections")
				}
				continue
			}
			if !v.Available || v.Stale || v.At != now || v.Source != engine.SingBox || v.Revision != 7 || v.Generation != "gen" ||
				v.UploadTotal != decimal(x.count.Upload) || v.DownloadTotal != decimal(x.count.Download) || v.UploadBPS != x.up || v.DownloadBPS != x.down {
				t.Fatalf("wrong counter or rate at step %d", i)
			}
			if p := s.Connections(0, 0); !p.Available || p.Items == nil || len(p.Items) != 0 {
				t.Fatal("verified empty list missing")
			}
		}
		now = now.Add(maxAge + 1)
		clock.Store(now)
		requireUnavailable(t, s.Traffic())
		if s.Connections(0, 1).Available {
			t.Fatal("stale list")
		}
		s.SetSamplingVisible(false)
		old := n.Load()
		time.Sleep(10 * time.Second)
		synctest.Wait()
		if n.Load() != old {
			t.Fatal("hidden ticker still polling")
		}
		requireUnavailable(t, s.Traffic())
		s.SetSamplingVisible(true)
		synctest.Wait()
		if s.Traffic().UploadBPS != "" {
			t.Fatal("baseline crossed visibility interval")
		}
		s.SetSamplingVisible(false)
	})
	if _, ok := perSecond(math.MaxUint64, time.Nanosecond); ok {
		t.Fatal("rate overflow")
	}
}

func TestLateSnapshotDoesNotCrossSession(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		late := make(chan struct{})
		var count atomic.Int32
		s := New("a", 1, engine.SingBox, fakeSource(func(ctx context.Context) (Sample, error) {
			n := count.Add(1)
			if n == 1 {
				<-late
			}
			return Sample{Totals: &Counters{uint64(n), 1}}, nil
		}), nil)
		s.SetSamplingVisible(true)
		synctest.Wait()
		s.SetSamplingVisible(false)
		s.SetSamplingVisible(true)
		synctest.Wait()
		close(late)
		synctest.Wait()
		if got := s.Traffic(); got.UploadTotal != "2" || got.UploadBPS != "" {
			t.Fatal("late session polluted new totals")
		}
		s.SetSamplingVisible(false)
	})
}

type streamingSource struct {
	fakeSource
	frames chan *Counters
}

func (f streamingSource) Stream(ctx context.Context, publish func(Counters)) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case c := <-f.frames:
			if c == nil {
				return errUnavailable
			}
			publish(*c)
		}
	}
}

func TestRateOnlyAndDisconnectedStream(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var totals atomic.Pointer[Counters]
		src := streamingSource{fakeSource: func(context.Context) (Sample, error) { return Sample{Totals: totals.Load()}, nil }, frames: make(chan *Counters)}
		s := New("a", 3, engine.SingBox, src, nil)
		s.SetSamplingVisible(true)
		src.frames <- &Counters{23, 60}
		synctest.Wait()
		if v := s.Traffic(); !v.Available || v.UploadBPS != "23" || v.DownloadBPS != "60" || v.UploadTotal != "" || v.DownloadTotal != "" {
			t.Fatal("invented total")
		}
		totals.Store(&Counters{45, 80})
		time.Sleep(time.Second)
		synctest.Wait()
		src.frames <- nil
		synctest.Wait()
		requireUnavailable(t, s.Traffic())
		totals.Store(&Counters{90, 110})
		time.Sleep(time.Second)
		synctest.Wait()
		if v := s.Traffic(); v.UploadBPS != "" || v.UploadTotal != "90" {
			t.Fatal("stream gap bridged")
		}
		src.frames <- &Counters{21, 7}
		synctest.Wait()
		if s.Traffic().DownloadBPS != "7" {
			t.Fatal("stream did not recover")
		}
		s.SetSamplingVisible(false)
	})
}

func TestDisabledSources(t *testing.T) {
	for _, kind := range []engine.Kind{engine.SingBox, engine.Xray} {
		s := New("g", 1, kind, nil, nil)
		s.SetSamplingVisible(true)
		v := s.Traffic()
		requireUnavailable(t, v)
		if v.Reason == "" || kind == engine.Xray && v.Reason != "xray_unverified" || s.Connections(0, 1).Available {
			t.Fatal("ambiguous disabled state")
		}
	}
}

func TestUnavailableStreamKeepsSnapshotDeltas(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var n uint64
		frames := make(chan *Counters)
		close(frames)
		src := streamingSource{fakeSource: func(context.Context) (Sample, error) {
			n += 12
			return Sample{Totals: &Counters{Upload: n}}, nil
		}, frames: frames}
		s := New("g", 1, engine.SingBox, src, nil)
		s.SetSamplingVisible(true)
		synctest.Wait()
		time.Sleep(3 * time.Second)
		synctest.Wait()
		if v := s.Traffic(); v.UploadBPS != "12" || v.UploadTotal != "48" {
			t.Fatal("unavailable stream invalidated snapshots")
		}
		s.SetSamplingVisible(false)
	})
}
