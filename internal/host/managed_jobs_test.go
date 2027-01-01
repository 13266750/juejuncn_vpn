package host

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/catalog"
	"github.com/13266750/juejuncn_vpn/internal/engine"
)

func batchPlan(t *testing.T, h *managedHarness, count int) (ids []string, unused, udp string) {
	t.Helper()
	h.save()
	s, _ := h.store.Load()
	p := &s.Profiles[0]
	ids = append(ids, p.Nodes[0].ID)
	for i := 1; i < count+2; i++ {
		n := p.Nodes[0]
		n.ID = catalog.NewID()
		n.Server = fmt.Sprintf("target%d.example", i)
		n.Port = 443 + i
		if i == count {
			n.Transport, n.Protocol = "udp", "hysteria2"
			udp = n.ID
		}
		if i == count+1 {
			unused = n.ID
		}
		p.Nodes = append(p.Nodes, n)
		p.Groups[0].Members = append(p.Groups[0].Members, n.ID)
		if i <= count {
			p.Routes.Rules = append(p.Routes.Rules, catalog.Rule{Target: n.ID, Match: "domain", Value: n.Server})
		}
		if i < count {
			ids = append(ids, n.ID)
		}
	}
	if s.Validate() != nil {
		t.Fatal("invalid synthetic profile")
	}
	h.store.graphs[s.Revision] = s
	out := h.preview(catalog.SingBox)
	assertManaged(t, h.Start(t.Context(), h.current(), out.ID), "")
	return ids, unused, udp
}

func startManagedTest(t *testing.T, h *managedHarness, req TestRequest) TestJob {
	t.Helper()
	c := h.current()
	notice, p := h.PreviewTest(t.Context(), c, req)
	assertManaged(t, p, "")
	if notice.Privacy == "" || notice.Generation != c.Generation || notice.RunningRevision == 0 {
		t.Fatal("missing external request notice")
	}
	checkManagedSafe(t, notice)
	job, p := h.StartTest(t.Context(), c, notice.ID)
	assertManaged(t, p, "")
	if job.State != "running" || job.ID == "" || job.Generation != c.Generation {
		t.Fatal("job not started")
	}
	checkManagedSafe(t, job)
	return job
}

func finishedTest(t *testing.T, h *managedHarness, job TestJob) TestJob {
	t.Helper()
	h.mu.Lock()
	j := h.job
	h.mu.Unlock()
	if j != nil && j.id == job.ID {
		awaitManaged(t, j.done)
	}
	v, p := h.Job(job.Generation, job.ID)
	assertManaged(t, p, "")
	if v.State == "running" {
		t.Fatal("job did not finish")
	}
	checkManagedSafe(t, v)
	return v
}

func fakePublic(context.Context, string, string) ([]netip.Addr, error) {
	return []netip.Addr{netip.MustParseAddr("1.1.1.1")}, nil
}

func connectedPipe() net.Conn {
	c, other := net.Pipe()
	other.Close()
	return c
}

func TestManagedTestAdmission(t *testing.T) {
	h := newManagedHarness(t)
	_, p := h.PreviewTest(t.Context(), h.current(), TestRequest{Kind: ProxyHTTPS})
	assertManaged(t, p, "probe_timeout")
	ids, unused, udp := batchPlan(t, h, maxTestTargets+1)
	c := h.current()
	for _, tc := range []struct {
		req  TestRequest
		code string
	}{
		{TestRequest{Kind: TestKind(syntheticMarker)}, "test_unsupported"},
		{TestRequest{TCPConnect, nil}, "input_limit"},
		{TestRequest{TCPConnect, ids}, "input_limit"},
		{TestRequest{TCPConnect, []string{ids[0], ids[0]}}, "invalid_reference"},
		{TestRequest{TCPConnect, []string{unused}}, "invalid_reference"},
		{TestRequest{TCPConnect, []string{udp}}, "test_unsupported"},
		{TestRequest{TCPConnect, []string{"https://target.example/" + syntheticMarker}}, "invalid_reference"},
		{TestRequest{ProxyHTTPS, ids[:1]}, "invalid_reference"},
	} {
		got, p := h.PreviewTest(t.Context(), c, tc.req)
		assertManaged(t, p, tc.code)
		if got.ID != "" {
			t.Fatal("invalid target received preview")
		}
		checkManagedSafe(t, []any{got, p})
	}
	preview, p := h.PreviewTest(t.Context(), c, TestRequest{Kind: ProxyHTTPS})
	assertManaged(t, p, "")
	assertManaged(t, h.CommitImport(t.Context(), c, preview.ID), "preview_expired")
	assertManaged(t, h.Start(t.Context(), c, preview.ID), "preview_expired")
	h.now = preview.ExpiresAt
	_, p = h.StartTest(t.Context(), c, preview.ID)
	assertManaged(t, p, "preview_expired")
	out := h.preview("")
	_, p = h.StartTest(t.Context(), c, out.ID)
	assertManaged(t, p, "preview_expired")
	_, p = h.StartTest(t.Context(), c, "")
	assertManaged(t, p, "preview_expired")
	preview, p = h.PreviewTest(t.Context(), c, TestRequest{Kind: ProxyHTTPS})
	assertManaged(t, p, "")
	h.core.mu.Lock()
	good := h.core.view
	h.core.view.Evidence.HTTP++
	h.core.mu.Unlock()
	_, p = h.StartTest(t.Context(), c, preview.ID)
	assertManaged(t, p, "probe_timeout")
	h.core.mu.Lock()
	h.core.view = good
	h.core.view.Stale = true
	h.core.mu.Unlock()
	_, p = h.PreviewTest(t.Context(), c, TestRequest{Kind: ProxyHTTPS})
	assertManaged(t, p, "busy")
	h.core.mu.Lock()
	h.core.view = good
	h.core.mu.Unlock()
	if len(h.core.starts) != 1 {
		t.Fatal("new process started by test")
	}
}

func TestManagedBatchTCP(t *testing.T) {
	h := newManagedHarness(t)
	ids, _, _ := batchPlan(t, h, 20)
	var active, started, lookups atomic.Int32
	firstFour := make(chan struct{}, 4)
	release := make(chan struct{})
	h.network.lookup = func(ctx context.Context, network, host string) ([]netip.Addr, error) {
		lookups.Add(1)
		if network != "ip" || !strings.HasSuffix(host, ".example.") {
			t.Error("resolver did not use exact host")
		}
		return fakePublic(ctx, network, host)
	}
	h.network.dial = func(ctx context.Context, network, address string) (net.Conn, error) {
		if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > 3*time.Second {
			t.Error("wrong TCP deadline")
		}
		if active.Add(1) > 4 {
			t.Error("over concurrency bound")
		}
		defer active.Add(-1)
		if started.Add(1) <= 4 {
			firstFour <- struct{}{}
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-release:
			}
		}
		host, port, err := net.SplitHostPort(address)
		if err != nil || host != "1.1.1.1" || network != "tcp" {
			t.Error("dial was not pinned")
		}
		switch port {
		case "443":
			return nil, errors.New(syntheticMarker)
		case "444":
			return nil, context.DeadlineExceeded
		default:
			return connectedPipe(), nil
		}
	}
	c := h.current()
	notice, p := h.PreviewTest(t.Context(), c, TestRequest{TCPConnect, ids})
	assertManaged(t, p, "")
	notice.NodeIDs[0] = syntheticMarker
	if started.Load() != 0 || lookups.Load() != 0 {
		t.Fatal("preview initiated network request")
	}
	job, p := h.StartTest(t.Context(), c, notice.ID)
	assertManaged(t, p, "")
	if len(job.Results) != 20 || job.Results[0].NodeID != ids[0] {
		t.Fatal("preview selection mutable")
	}
	job.Results[0].NodeID = syntheticMarker
	for range 4 {
		awaitManaged(t, firstFour)
	}
	_, p = h.StartTest(t.Context(), c, notice.ID)
	assertManaged(t, p, "busy")
	_, p = h.PreviewApply(t.Context(), c, "")
	assertManaged(t, p, "busy")
	_, p = h.CancelJob(t.Context(), c.Generation, "old")
	assertManaged(t, p, "stale_generation")
	if h.Snapshot().Operation != "test" || active.Load() != 4 {
		t.Fatal("test blocked host view or lost execution slot")
	}
	close(release)
	v := finishedTest(t, h, job)
	if v.State != "completed" || started.Load() != 20 || lookups.Load() != 20 {
		t.Fatal("batch did not complete")
	}
	for i, r := range v.Results {
		if r.NodeID != ids[i] || r.Stage != "tcp_connect" || r.ViaProxy || (i > 1) != (r.LatencyMS != nil) {
			t.Fatal("unsafe or unordered TCP result")
		}
		if i == 0 && r.Code != "connect_failed" || i == 1 && r.Code != "timeout" || i > 1 && r.Code != "" {
			t.Fatal("bad TCP classification")
		}
	}
	*v.Results[2].LatencyMS = 55
	v, p = h.Job(c.Generation, job.ID)
	assertManaged(t, p, "")
	if *v.Results[2].LatencyMS != 0 {
		t.Fatal("mutable job view")
	}
	_, p = h.StartTest(t.Context(), c, notice.ID)
	assertManaged(t, p, "preview_expired")
}

func TestManagedTCPAddressPolicy(t *testing.T) {
	for _, r := range []string{"127.0.0.1", "10.0.0.1", "169.254.169.254", "168.63.129.16", "192.0.2.1", "100.64.0.1", "224.0.0.1", "::1", "::ffff:127.0.0.1", "fe80::1", "fd00::1", "2001:db8::1", "64:ff9b::1"} {
		n := probeNetwork{lookup: func(context.Context, string, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("1.1.1.1"), netip.MustParseAddr(r)}, nil
		}}
		for _, host := range []string{r, "target.example"} {
			if a, c := n.address(t.Context(), testEndpoint{host, 443, true}); a != "" || c != "unsafe_address" {
				t.Fatal("non-public literal or mixed answer accepted")
			}
		}
	}
	n := probeNetwork{lookup: func(context.Context, string, string) ([]netip.Addr, error) { return nil, errors.New(syntheticMarker) }}
	if _, code := n.address(t.Context(), testEndpoint{"target.example", 443, true}); code != "resolve_failed" {
		t.Fatal("resolver error was not classified")
	}
	if a, code := n.address(t.Context(), testEndpoint{"2606:4700:4700::1111", 8443, true}); a != "[2606:4700:4700::1111]:8443" || code != "" {
		t.Fatal("failed literal IPv6 pinning")
	}
}

func TestManagedCancelAndLateTCP(t *testing.T) {
	h := newManagedHarness(t)
	ids, _, _ := batchPlan(t, h, 8)
	h.network.lookup = fakePublic
	in := make(chan struct{}, 8)
	late := make(chan struct{})
	returned := make(chan struct{}, 8)
	var calls atomic.Int32
	h.network.dial = func(context.Context, string, string) (net.Conn, error) {
		if calls.Add(1) <= 4 {
			in <- struct{}{}
			<-late
			returned <- struct{}{}
			return nil, errors.New(syntheticMarker)
		}
		return connectedPipe(), nil
	}
	job := startManagedTest(t, h, TestRequest{TCPConnect, ids})
	for range 4 {
		awaitManaged(t, in)
	}
	canceled, p := h.CancelJob(t.Context(), job.Generation, job.ID)
	assertManaged(t, p, "")
	if canceled.State != "canceled" || calls.Load() != 4 {
		t.Fatal("cancellation did not interrupt queue")
	}
	for _, r := range canceled.Results {
		if r.Code != "canceled" || r.LatencyMS != nil {
			t.Fatal("missing cancellation classification")
		}
	}
	next := startManagedTest(t, h, TestRequest{TCPConnect, ids[:1]})
	close(late)
	for range 4 {
		awaitManaged(t, returned)
	}
	v := finishedTest(t, h, next)
	if v.State != "completed" || v.Results[0].Code != "" || v.Results[0].LatencyMS == nil {
		t.Fatal("late response crossed job identity")
	}
	_, p = h.Job(job.Generation, job.ID)
	assertManaged(t, p, "stale_generation")
}

func TestManagedTCPDeadline(t *testing.T) {
	h := newManagedHarness(t)
	ids, _, _ := batchPlan(t, h, 1)
	synctest.Test(t, func(t *testing.T) {
		h.network.lookup = fakePublic
		h.network.dial = func(ctx context.Context, _, _ string) (net.Conn, error) {
			<-ctx.Done()
			return connectedPipe(), nil
		}
		start := time.Now()
		job := startManagedTest(t, h, TestRequest{TCPConnect, ids})
		synctest.Wait()
		time.Sleep(3 * time.Second)
		synctest.Wait()
		v := finishedTest(t, h, job)
		if time.Since(start) != 3*time.Second || v.Results[0].Code != "timeout" || v.Results[0].LatencyMS != nil {
			t.Fatal("deadline accepted late success")
		}
	})
}

func TestManagedTCPLatencyExcludesDNS(t *testing.T) {
	h := newManagedHarness(t)
	id := h.start().Nodes[0].ID
	var elapsed atomic.Int64
	h.opts.Now = func() time.Time { return h.now.Add(time.Duration(elapsed.Load())) }
	h.network.lookup = func(ctx context.Context, n, host string) ([]netip.Addr, error) {
		elapsed.Add(int64(80 * time.Millisecond))
		return fakePublic(ctx, n, host)
	}
	h.network.dial = func(context.Context, string, string) (net.Conn, error) {
		elapsed.Add(int64(17 * time.Millisecond))
		return connectedPipe(), nil
	}
	j := startManagedTest(t, h, TestRequest{TCPConnect, []string{id}})
	r := finishedTest(t, h, j).Results[0]
	if r.LatencyMS == nil || *r.LatencyMS != 17 || r.ViaProxy {
		t.Fatal("TCP latency included DNS or reported a proxy result")
	}
}

func TestManagedStopRevokesTestBeforeLateDial(t *testing.T) {
	for _, crash := range []bool{false, true} {
		t.Run(fmt.Sprint(crash), func(t *testing.T) {
			h := newManagedHarness(t)
			id := h.start().Nodes[0].ID
			h.network.lookup = fakePublic
			started, release, returned := make(chan struct{}), make(chan struct{}), make(chan struct{})
			h.network.dial = func(context.Context, string, string) (net.Conn, error) {
				close(started)
				<-release
				close(returned)
				return connectedPipe(), nil
			}
			job := startManagedTest(t, h, TestRequest{TCPConnect, []string{id}})
			awaitManaged(t, started)
			if crash {
				h.core.crash()
				waitTestCondition(t, func() bool {
					h.mu.Lock()
					defer h.mu.Unlock()
					return h.live == nil && h.job == nil
				})
			} else {
				assertManaged(t, h.Stop(t.Context(), job.Generation), "")
			}
			assertManaged(t, h.switchTo(catalog.Xray), "")
			close(release)
			awaitManaged(t, returned)
			_, p := h.Job(job.Generation, job.ID)
			assertManaged(t, p, "stale_generation")
			_, p = h.CancelJob(t.Context(), h.current().Generation, job.ID)
			assertManaged(t, p, "stale_generation")
			if state := h.Snapshot(); state.Phase != engine.Ready || state.Kind != engine.Xray || state.Problem.Code != "" || len(h.core.starts) != 2 {
				t.Fatal("stale dial affected new process")
			}
		})
	}
}

func TestManagedTestsUseRunningSelection(t *testing.T) {
	h := newManagedHarness(t)
	ids, unused, _ := batchPlan(t, h, 1)
	s, _ := h.store.Load()
	p := s.Profiles[0]
	assertManaged(t, h.SelectNode(t.Context(), h.current(), p.ID, p.Groups[0].ID, unused), "")
	_, issue := h.PreviewTest(t.Context(), h.current(), TestRequest{TCPConnect, []string{unused}})
	assertManaged(t, issue, "invalid_reference")
	preview, issue := h.PreviewTest(t.Context(), h.current(), TestRequest{TCPConnect, ids})
	assertManaged(t, issue, "")
	if preview.RunningRevision != s.Revision || preview.RunningRevision == h.current().Revision {
		t.Fatal("tested candidate instead of live plan")
	}
}
