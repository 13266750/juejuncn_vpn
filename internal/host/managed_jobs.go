package host

import (
	"context"
	"slices"
	"time"
)

type TestKind string

const (
	TCPConnect      TestKind = "tcp_connect"
	ProxyHTTPS      TestKind = "proxy_https"
	maxTestTargets           = 20
	testConcurrency          = 4
)

type TestRequest struct {
	Kind    TestKind
	NodeIDs []string
}

type TestPreview struct {
	TestRequest
	ID, Generation  string
	RunningRevision uint64
	ExpiresAt       time.Time
	Privacy         string
}

type TestResult struct {
	NodeID, Scope, Stage, Code string
	ViaProxy                   bool
	LatencyMS                  *int64
}

type TestJob struct {
	ID, Generation  string
	RunningRevision uint64
	Kind            TestKind
	State           string
	Results         []TestResult
}

func (v TestJob) clone() TestJob {
	v.Results = slices.Clone(v.Results)
	for i, r := range v.Results {
		if r.LatencyMS != nil {
			n := *r.LatencyMS
			v.Results[i].LatencyMS = &n
		}
	}
	return v
}

type testEndpoint struct {
	server string
	port   int
	tcp    bool
}

// PreviewTest does no DNS or network I/O. Confirmation consumes the exact
// selection and privacy notice through the existing one-shot preview slot.
func (m *ManagedCoordinator) PreviewTest(ctx context.Context, cursor ManagedCursor, req TestRequest) (out TestPreview, issue Issue) {
	j, p := m.begin(ctx, cursor, "test_preview")
	if p.Code != "" {
		return out, p
	}
	defer m.finish(j, &issue)
	m.mu.Lock()
	r, p := m.readyLocked(cursor.Generation)
	m.mu.Unlock()
	if p.Code != "" {
		return out, p
	}

	switch req.Kind {
	case TCPConnect:
		if len(req.NodeIDs) == 0 || len(req.NodeIDs) > maxTestTargets {
			return out, managedIssue("input_limit")
		}
		seen := map[string]bool{}
		for _, id := range req.NodeIDs {
			n, ok := r.nodes[id]
			if !ok || seen[id] {
				return out, managedIssue("invalid_reference")
			}
			if !n.tcp {
				return out, managedIssue("test_unsupported")
			}
			seen[id] = true
		}
		out.Privacy = "将直接解析并连接所选公网节点的配置端口，解析服务和节点可能看到本机网络信息。仅测 TCP 建连，不验证代理可用性。"
	case ProxyHTTPS:
		if len(req.NodeIDs) != 0 {
			return out, managedIssue("invalid_reference")
		}
		out.Privacy = "将经本机 HTTP 入口向 Cloudflare 的固定连通性检查服务发送一次 HTTPS 请求。目标服务可见出口地址和时间，当前策略可能直连并暴露本机公网地址。"
	default:
		return out, managedIssue("test_unsupported")
	}
	out.Kind, out.NodeIDs = req.Kind, slices.Clone(req.NodeIDs)
	out.ID, out.Generation, out.RunningRevision = j.id, cursor.Generation, r.target.Revision
	out.ExpiresAt = m.opts.Now().Add(time.Minute)
	bound := out
	bound.NodeIDs = slices.Clone(out.NodeIDs)
	return out, m.publish(j, &managedPreview{expires: out.ExpiresAt, test: &bound})
}

// StartTest reserves the same operation slot as apply and save. The
// returned job remains cancelable by its ID, by ctx and by stop/exit.
func (m *ManagedCoordinator) StartTest(ctx context.Context, cursor ManagedCursor, previewID string) (TestJob, Issue) {
	j, p := m.begin(ctx, cursor, "test")
	if p.Code != "" {
		return TestJob{}, p
	}
	preview, p := m.consume(j, previewID)
	m.mu.Lock()
	defer m.mu.Unlock()
	if p.Code == "" {
		p = m.checkLocked(j)
	}
	var r *managedRun
	if p.Code == "" {
		r, p = m.readyLocked(cursor.Generation)
	}
	if p.Code == "" && r.target.Revision != preview.test.RunningRevision {
		p = managedIssue("stale_generation")
	}
	if p.Code != "" {
		m.finishLocked(j, &p)
		return TestJob{}, p
	}
	req := preview.test
	v := &TestJob{ID: j.id, Generation: cursor.Generation, RunningRevision: r.target.Revision, Kind: req.Kind, State: "running"}
	for _, id := range req.NodeIDs {
		v.Results = append(v.Results, TestResult{NodeID: id, Scope: "节点 TCP 建连", Stage: "queued"})
	}
	if req.Kind == ProxyHTTPS {
		v.Results = []TestResult{{Scope: "当前策略路径", Stage: "queued"}}
	}
	m.test = v
	go m.runTests(j, r, v)
	return v.clone(), Issue{}
}

func (m *ManagedCoordinator) Job(generation, id string) (TestJob, Issue) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.test == nil || m.test.ID != id || m.test.Generation != generation {
		return TestJob{}, managedIssue("stale_generation")
	}
	r, p := m.readyLocked(generation)
	if p.Code != "" || r.target.Revision != m.test.RunningRevision {
		return TestJob{}, managedIssue("stale_generation")
	}
	return m.test.clone(), Issue{}
}

func (m *ManagedCoordinator) CancelJob(ctx context.Context, generation, id string) (TestJob, Issue) {
	m.mu.Lock()
	if m.test == nil || m.test.Generation != generation || m.test.ID != id {
		m.mu.Unlock()
		return TestJob{}, managedIssue("stale_generation")
	}
	j := m.job
	active := j != nil && j.id == id && j.name == "test"
	if active {
		j.cancel()
	}
	m.mu.Unlock()
	if active {
		select {
		case <-j.done:
		case <-ctx.Done():
			return TestJob{}, managedIssue("canceled")
		}
	}
	return m.Job(generation, id)
}

type testCompletion struct {
	index  int
	result TestResult
}

// Only this goroutine can publish results. Detached completions can only
// reach the private buffered channel for their original job.
func (m *ManagedCoordinator) runTests(j *managedJob, r *managedRun, v *TestJob) {
	results := make(chan testCompletion, len(v.Results))
	next, done := 0, 0
	for done < len(v.Results) && j.ctx.Err() == nil {
		m.mu.Lock()
		if current, p := m.readyLocked(j.cursor.Generation); p.Code != "" || current != r || m.test != v {
			j.cancel()
		}
		for j.ctx.Err() == nil && next < len(v.Results) && next-done < testConcurrency {
			v.Results[next].Stage = string(v.Kind)
			go m.runOne(j.ctx, r, next, v.Results[next], results)
			next++
		}
		m.mu.Unlock()

		select {
		case <-j.ctx.Done():
		case c := <-results:
			m.mu.Lock()
			if j.ctx.Err() == nil && m.test == v {
				v.Results[c.index] = c.result
				done++
			}
			m.mu.Unlock()
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.checkLocked(j)
	if current, issue := m.readyLocked(j.cursor.Generation); issue.Code != "" || current != r {
		if m.test == v {
			m.test = nil
		}
		p = managedIssue("stale_generation")
	}
	v.State = "completed"
	if p.Code != "" {
		v.State = "canceled"
		for i, item := range v.Results {
			if item.Stage == "queued" || item.Code == "" && item.LatencyMS == nil {
				v.Results[i].Code = "canceled"
			}
		}
	}
	m.finishLocked(j, &p)
}

func (m *ManagedCoordinator) runOne(parent context.Context, r *managedRun, index int, item TestResult, results chan<- testCompletion) {
	budget := 3 * time.Second
	if item.NodeID == "" {
		budget = 8 * time.Second
	}
	ctx, cancel := context.WithTimeout(parent, budget)
	defer cancel()
	// Even a non-cooperative injected dialer cannot occupy the host slot
	// past its deadline or exceed the global bound after cancellation.
	done := make(chan TestResult, 1)
	select {
	case m.probeSlots <- struct{}{}:
		go func(result TestResult) {
			defer func() { <-m.probeSlots }()
			if ctx.Err() != nil {
				return
			}
			if result.NodeID == "" {
				m.verifyProxy(ctx, r, &result)
			} else {
				m.connectTCP(ctx, r, r.nodes[result.NodeID], &result)
			}
			done <- result
		}(item)
	case <-ctx.Done():
	}
	select {
	case item = <-done:
	case <-ctx.Done():
	}
	if ctx.Err() != nil {
		item.Code, item.LatencyMS = "timeout", nil
	}
	results <- testCompletion{index, item}
}

// Check the immutable run again immediately before each dial.
func (m *ManagedCoordinator) testReady(ctx context.Context, r *managedRun) bool {
	if ctx.Err() != nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	current, p := m.readyLocked(m.cursor.Generation)
	return ctx.Err() == nil && p.Code == "" && current == r
}

func (m *ManagedCoordinator) elapsed(start time.Time) *int64 {
	ms := max(int64(0), m.opts.Now().Sub(start).Milliseconds())
	return &ms
}
