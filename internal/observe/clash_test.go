package observe

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/engine"
)

func fakeClash(t *testing.T, h http.HandlerFunc, owns func(context.Context) bool) *clash {
	t.Helper()
	secret := rand.Text()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.RawQuery != "" || (r.URL.Path != "/connections" && r.URL.Path != "/traffic") ||
			r.Header.Get("Authorization") != "Bearer "+secret || r.Header.Get("Cookie") != "" || r.Header.Get("Referer") != "" {
			t.Error("unexpected request, headers or authentication")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		h(w, r)
	}))
	t.Cleanup(s.Close)
	if owns == nil {
		owns = func(context.Context) bool { return true }
	}
	port := uint16(s.Listener.Addr().(*net.TCPAddr).Port)
	src := NewClash(port, secret, map[string]int{"out-local": 7}, owns).(*clash)
	b, _ := json.Marshal(src)
	if strings.Contains(string(b)+fmt.Sprintf("%#v", src), secret) {
		t.Fatal("source formatting leaked auth")
	}
	return src
}

const row = `{"metadata":{"network":"tcp","sourceIP":"192.0.2.1","destinationIP":"192.0.2.2","host":"private.example","processPath":"synthetic-marker"},"chains":["out-local"],"start":"2026-01-01T00:00:00.123Z","rule":"synthetic-marker","upload":9007199254740993,"download":8}`

func TestClashSnapshotAndPagination(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://invalid.example")
	body := `{"uploadTotal":18446744073709551615,"downloadTotal":100,"connections":[` + strings.Repeat(row+",", MaxConnections) + row + "]}"
	src := fakeClash(t, func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, body) }, nil)
	sample, err := src.Snapshot(t.Context())
	if err != nil || !sample.Truncated || len(sample.Rows) != MaxConnections {
		t.Fatal("list cap")
	}
	synctest.Test(t, func(t *testing.T) {
		now := time.Date(2026, 1, 1, 0, 0, 2, 0, time.UTC)
		s := New("g", 2, engine.SingBox, fakeSource(func(context.Context) (Sample, error) { return sample, nil }), func() time.Time { return now })
		s.SetSamplingVisible(true)
		defer s.SetSamplingVisible(false)
		synctest.Wait()
		if v := s.Traffic(); v.UploadTotal != "18446744073709551615" || v.DownloadTotal != "100" {
			t.Fatal("large total rounded")
		}
		p := s.Connections(-1, 10000)
		verifyPrivate(t, p)
		if !p.Available || !p.Truncated || p.Total != MaxConnections || p.Offset != 0 || len(p.Items) != MaxPage {
			t.Fatal("page cap")
		}
		c := p.Items[0]
		if c.Protocol != "tcp" || c.DurationMS != "1877" || c.Outbound != "节点 7" || c.Upload != "9007199254740993" || c.Download != "8" {
			t.Fatal("wrong safe connection")
		}
		p.Items[0].Upload = "changed"
		if s.Connections(0, 1).Items[0] != c || len(s.Connections(MaxConnections-1, 30).Items) != 1 ||
			len(s.Connections(int(^uint(0)>>1), 0).Items) != 0 {
			t.Fatal("pagination or detached copy")
		}
	})
}

func TestClashRejectsUntrustedResponses(t *testing.T) {
	for _, status := range []int{301, 302, 401, 403, 404, 500} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			var calls atomic.Int32
			src := fakeClash(t, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.Header().Set("Location", "/unexpected")
				w.WriteHeader(status)
				io.WriteString(w, "synthetic-marker")
			}, nil)
			if _, err := src.Snapshot(t.Context()); err != errUnavailable {
				t.Fatal("unsafe snapshot error")
			}
			if err := src.Stream(t.Context(), func(Counters) { t.Error("published error") }); err != errUnavailable || calls.Load() != 2 {
				t.Fatal("redirect or raw error")
			}
		})
	}
	for i, body := range []string{
		"", "null", "{}", `{"uploadTotal":1}`, `{"connections":[{}]}`, `{"connections":{}}`,
		`{"uploadTotal":1,"downloadTotal":-1}`, `{"uploadTotal":1,"downloadTotal":18446744073709551616}`,
		`{"connections":[],"Connections":[]}`, `{"connections":[],"m":{"x":1,"x":1}}`,
		`{"connections":[]}{}`, `{"connections":[],"m":` + strings.Repeat("[", 33) + strings.Repeat("]", 33) + "}",
		`{"connections":[],"m":"` + strings.Repeat("a", 16385) + `"}`,
		`{"connections":[],"m":"` + strings.Repeat("a", maxSnapshot) + `"}`,
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			src := fakeClash(t, func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, body) }, nil)
			if _, err := src.Snapshot(t.Context()); err != errUnavailable {
				t.Fatal("malformed snapshot accepted")
			}
		})
	}
}

func TestClashUnknownLabelsNeverReachView(t *testing.T) {
	body := strings.NewReplacer("out-local", "synthetic-marker", "tcp", "private.example", "2026-01-01", "invalid").Replace(row)
	src := fakeClash(t, func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, `{"connections":[`+body+"]}") }, nil)
	s, err := src.Snapshot(t.Context())
	if err != nil || len(s.Rows) != 1 || s.Rows[0].Protocol != "" || s.Rows[0].Outbound != 0 || !s.Rows[0].Started.IsZero() {
		t.Fatal("untrusted metadata")
	}
	verifyPrivate(t, s)
}

func TestClashChecksOwnerBeforeSending(t *testing.T) {
	if NewClash(0, rand.Text(), nil, func(context.Context) bool { return true }) != nil ||
		NewClash(2090, "", nil, func(context.Context) bool { return true }) != nil || NewClash(2090, rand.Text(), nil, nil) != nil {
		t.Fatal("unguarded source")
	}
	for _, lostAt := range []int32{1, 2} {
		var checks atomic.Int32
		src := fakeClash(t, func(http.ResponseWriter, *http.Request) { t.Error("sent credentials without owner evidence") }, func(context.Context) bool { return checks.Add(1) < lostAt })
		if _, err := src.Snapshot(t.Context()); err != errUnavailable || checks.Load() != lostAt {
			t.Fatal("missing ownership check")
		}
	}
}

func TestClashTrafficDisconnectAndRecovery(t *testing.T) {
	var req atomic.Int32
	closed := make(chan struct{})
	src := fakeClash(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/traffic" {
			t.Error("unexpected path")
			return
		}
		switch req.Add(1) {
		case 1:
			fmt.Fprintln(w, `{"up":1,"down":2}`)
		case 2:
			fmt.Fprintln(w, `{"up":1,"up":2,"down":1}`)
		case 3:
			fmt.Fprintln(w, strings.Repeat("a", maxFrame+2))
		case 4:
			fmt.Fprintln(w, `{"up":-1,"down":3}`)
		case 5:
			fmt.Fprintln(w, `{"up":1}`)
		default:
			fmt.Fprintln(w, `{"up":9,"down":0}`)
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			close(closed)
		}
	}, nil)
	var frames []Counters
	for range 5 {
		if err := src.Stream(t.Context(), func(c Counters) { frames = append(frames, c) }); err != errUnavailable {
			t.Fatal("stream errors must be sanitized")
		}
	}
	if len(frames) != 1 || frames[0] != (Counters{1, 2}) {
		t.Fatal("invalid frame accepted")
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	src.Stream(ctx, func(c Counters) {
		if c != (Counters{9, 0}) {
			t.Error("bad frame")
		}
		cancel()
	})
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		t.Fatal("stream did not close on cancellation")
	}
}
