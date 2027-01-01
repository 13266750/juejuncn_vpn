package engine

import (
	"testing"
	"testing/synctest"
	"time"
)

func TestEntryLostOncePerStalePeriod(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, b := harness(t, SingBox)
		var lost []string
		s.hooks.EntryLost = func(gen string) {
			if s.Snapshot().CanOperate() {
				t.Error("notification preceded evidence revocation")
			}
			lost = append(lost, gen)
		}
		check(t, s.Start(t.Context(), b.plan), OK)
		gen := s.Snapshot().Generation
		for n := 1; n <= 2; n++ {
			b.badHTTP.Store(true)
			time.Sleep(10 * time.Second)
			synctest.Wait()
			if len(lost) != n || lost[n-1] != gen || s.Snapshot().Phase != Ready {
				t.Fatal("lost entry callback missing or replayed")
			}
			b.badHTTP.Store(false)
			check(t, s.Refresh(t.Context(), gen), OK)
		}
		check(t, s.Stop(t.Context()), OK)
	})
}
