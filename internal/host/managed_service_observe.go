package host

import (
	"context"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/observe"
)

type TestPlanView struct {
	ID              string    `json:"id"`
	Kind            string    `json:"kind"`
	NodeIDs         []string  `json:"nodeIds"`
	RunningRevision uint64    `json:"runningRevision"`
	ExpiresAt       time.Time `json:"expiresAt"`
	Privacy         string    `json:"privacy"`
}
type TestItemView struct {
	NodeID    string `json:"nodeId"`
	Scope     string `json:"scope"`
	Stage     string `json:"stage"`
	Code      string `json:"code"`
	ViaProxy  bool   `json:"viaProxy"`
	LatencyMS *int64 `json:"latencyMs"`
}
type TestJobView struct {
	ID              string         `json:"id"`
	RunningRevision uint64         `json:"runningRevision"`
	Kind            string         `json:"kind"`
	State           string         `json:"state"`
	Results         []TestItemView `json:"results"`
}

func testJobView(v TestJob, p Issue) (TestJobView, Issue) {
	out := TestJobView{ID: v.ID, RunningRevision: v.RunningRevision, Kind: string(v.Kind), State: v.State}
	for _, item := range v.Results {
		out.Results = append(out.Results, TestItemView(item))
	}
	return out, p
}

func (s *ManagedService) PreviewTest(ctx context.Context, r ManagedRequest, kind string, nodeIDs []string) ManagedResult[TestPlanView] {
	return managedCall(s, r, func(m *ManagedCoordinator) (TestPlanView, Issue) {
		v, p := m.PreviewTest(ctx, r.cursor(), TestRequest{Kind: TestKind(kind), NodeIDs: nodeIDs})
		return TestPlanView{v.ID, string(v.Kind), v.NodeIDs, v.RunningRevision, v.ExpiresAt, v.Privacy}, p
	})
}
func (s *ManagedService) StartTest(r ManagedRequest, previewID string) ManagedResult[TestJobView] {
	return managedCall(s, r, func(m *ManagedCoordinator) (TestJobView, Issue) {
		// Wails ends the request as soon as it returns the job ID.
		return testJobView(m.StartTest(context.Background(), r.cursor(), previewID))
	})
}
func (s *ManagedService) Job(r ManagedRequest, jobID string) ManagedResult[TestJobView] {
	return managedCall(s, r, func(m *ManagedCoordinator) (TestJobView, Issue) { return testJobView(m.Job(r.Generation, jobID)) })
}
func (s *ManagedService) CancelJob(ctx context.Context, r ManagedRequest, jobID string) ManagedResult[TestJobView] {
	return managedCall(s, r, func(m *ManagedCoordinator) (TestJobView, Issue) {
		return testJobView(m.CancelJob(ctx, r.Generation, jobID))
	})
}

type SampleStatus struct {
	Revision  uint64    `json:"revision"`
	Source    string    `json:"source"`
	At        time.Time `json:"at"`
	Available bool      `json:"available"`
	Stale     bool      `json:"stale"`
	Code      string    `json:"code"`
	Reason    string    `json:"reason"`
}
type TrafficView struct {
	Status        SampleStatus `json:"status"`
	UploadTotal   string       `json:"uploadTotal"`
	DownloadTotal string       `json:"downloadTotal"`
	UploadBPS     string       `json:"uploadBps"`
	DownloadBPS   string       `json:"downloadBps"`
}
type ConnectionView struct {
	Protocol   string `json:"protocol"`
	Outbound   string `json:"outbound"`
	DurationMS string `json:"durationMs"`
	Upload     string `json:"upload"`
	Download   string `json:"download"`
}
type ConnectionPage struct {
	Status    SampleStatus     `json:"status"`
	Offset    int              `json:"offset"`
	Total     int              `json:"total"`
	Truncated bool             `json:"truncated"`
	Items     []ConnectionView `json:"items"`
}

func sampleStatus(v observe.Status) SampleStatus {
	return SampleStatus{v.Revision, safeKind(v.Source), v.At, v.Available, v.Stale, v.Code, v.Reason}
}
func (s *ManagedService) SetSamplingVisible(r ManagedRequest, visible bool) ManagedResult[bool] {
	return managedChange(s, r, func(m *ManagedCoordinator) Issue { return m.SetSamplingVisible(r.Generation, visible) })
}
func (s *ManagedService) Traffic(r ManagedRequest) ManagedResult[TrafficView] {
	return managedCall(s, r, func(m *ManagedCoordinator) (TrafficView, Issue) {
		v, p := m.Traffic(r.Generation)
		return TrafficView{sampleStatus(v.Status), v.UploadTotal, v.DownloadTotal, v.UploadBPS, v.DownloadBPS}, p
	})
}
func (s *ManagedService) Connections(r ManagedRequest, offset, limit int) ManagedResult[ConnectionPage] {
	return managedCall(s, r, func(m *ManagedCoordinator) (ConnectionPage, Issue) {
		v, p := m.Connections(r.Generation, offset, limit)
		out := ConnectionPage{Status: sampleStatus(v.Status), Offset: v.Offset, Total: v.Total, Truncated: v.Truncated}
		for _, row := range v.Items {
			out.Items = append(out.Items, ConnectionView(row))
		}
		return out, p
	})
}
