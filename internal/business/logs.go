package business

import (
	"context"
	"slices"
	"strings"

	"github.com/13266750/juejuncn_vpn/internal/sidecar"
	throne "github.com/throneproj/Throne-api"
)

const logCapacity = 400
const logPageSize = 200

type LogLine struct {
	Seq     int64  `json:"seq"`
	TimeSec int64  `json:"timeSec"`
	Level   string `json:"level"`
	Text    string `json:"text"`
}
type LogBuffer struct {
	Lines   []LogLine `json:"lines"`
	Dropped int64     `json:"dropped"` // upstream gap since local clear
	Evicted int64     `json:"evicted"` // local buffer overflow
	More    bool      `json:"more"`
}
type logState struct {
	query throne.LogQuery
	view  LogBuffer
}

// Core and application logs contain free-form addresses, URLs, paths and
// arbitrary provider text. Only emit locally generated categories. Bound both
// the bytes inspected and the size of the resulting text.
func summarize(l throne.LogLine) LogLine {
	text := strings.ToLower(l.Text[:min(len(l.Text), 1024)])
	line := LogLine{Seq: l.Seq, TimeSec: l.Time, Level: "info", Text: "日志内容已隐藏"}
	switch {
	case strings.Contains(text, "error"), strings.Contains(text, "failed"), strings.Contains(text, "fatal"):
		line.Level = "error"
	case strings.Contains(text, "warn"):
		line.Level = "warning"
	case strings.Contains(text, "debug"), strings.Contains(text, "trace"):
		line.Level = "debug"
	}
	switch {
	case strings.Contains(text, "timeout"), strings.Contains(text, "timed out"):
		line.Text = "操作超时"
	case strings.Contains(text, "subscription"):
		line.Text = "订阅记录"
	case strings.Contains(text, "import"):
		line.Text = "导入记录"
	case strings.Contains(text, "connection"), strings.Contains(text, "connect "):
		line.Text = "连接记录"
	case strings.Contains(text, "dns"):
		line.Text = "域名解析记录"
	case strings.Contains(text, "route"):
		line.Text = "路由记录"
	case strings.Contains(text, "core"):
		line.Text = "核心记录"
	}
	return line
}

// ClearLogs affects the local buffer only and retains the resume cursor.
func (s *Session) ClearLogs() {
	s.mu.Lock()
	s.logs.view = LogBuffer{}
	s.mu.Unlock()
}

func (s *Session) appendLogs(page *throne.Logs) (LogBuffer, Issue) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.life.Err() != nil {
		return LogBuffer{}, issue(sidecar.StaleGeneration)
	}
	q, b := &s.logs.query, &s.logs.view
	if page.Cursor < q.After || page.Dropped < 0 || page.More && page.Cursor == q.After || len(page.Lines) > logPageSize {
		return LogBuffer{}, issue(InvalidResponse)
	}
	last := q.After
	for _, l := range page.Lines {
		if l.Seq <= last || l.Seq > page.Cursor {
			return LogBuffer{}, issue(InvalidResponse)
		}
		last = l.Seq
	}
	if len(page.Lines) > 0 && last != page.Cursor {
		return LogBuffer{}, issue(InvalidResponse)
	}
	for _, l := range page.Lines {
		b.Lines = append(b.Lines, summarize(l))
	}
	if n := len(b.Lines) - logCapacity; n > 0 {
		b.Evicted += int64(n)
		b.Lines = slices.Delete(b.Lines, 0, n)
	}
	b.Dropped += page.Dropped
	b.More = page.More
	q.Instance, q.After = page.Instance, page.Cursor
	out := *b
	out.Lines = slices.Clone(b.Lines)
	return out, Issue{}
}

// Logs runs only for the lifetime of the caller's visible-page context.
// Cancel it when hidden. Reopening resumes with the same cursor and buffer.
func (s *Session) Logs(parent context.Context, emit func(LogBuffer)) Issue {
	if emit == nil {
		return issue(throne.CodeBadRequest)
	}
	if !s.startStream(&s.logging) {
		return issue(sidecar.Busy)
	}
	defer s.endStream(&s.logging)
	ctx, cancel := s.scope(parent)
	defer cancel()
	var first = true
	for {
		s.mu.Lock()
		q := s.logs.query
		more := s.logs.view.More
		s.mu.Unlock()
		q.Limit = logPageSize
		if !first && !more {
			q.Wait = longWait
		}
		page, p := poll(s, ctx, func(ctx context.Context) (*throne.Logs, error) { return s.api.Logs(ctx, q) })
		if p.Code != "" {
			return p
		}
		if p = s.observe(page.Instance); p.Code != "" {
			return p
		}
		b, p := s.appendLogs(page)
		if p.Code != "" {
			return p
		}
		if !s.valid() {
			return issue(sidecar.StaleGeneration)
		}
		if ctx.Err() != nil {
			return localIssue(ctx)
		}
		if first || len(page.Lines) > 0 || page.Dropped > 0 || more {
			emit(b)
		}
		first = false
	}
}
