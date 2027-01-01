package host

import (
	"context"
	"strconv"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/engine"
)

type classifiedEvents interface {
	Events() []engine.Event
	ClearEvents()
}
type ManagedLogEvent struct {
	At    time.Time `json:"at"`
	Kind  string    `json:"kind"`
	Phase string    `json:"phase"`
	Code  string    `json:"code"`
	Lines string    `json:"lines"`
}
type DiagnosticView struct {
	Runtime       RuntimeView `json:"runtime"`
	CatalogOpen   bool        `json:"catalogOpen"`
	RegistryOpen  bool        `json:"registryOpen"`
	LogsAvailable bool        `json:"logsAvailable"`
}

func (s *ManagedService) Diagnostics(r ManagedRequest) ManagedResult[DiagnosticView] {
	return managedRead(s, r, func(m *ManagedCoordinator) (DiagnosticView, Issue) {
		_, ok := m.engine.(classifiedEvents)
		return DiagnosticView{m.runtimeView(), m.store != nil, m.registry != nil, ok}, Issue{}
	})
}
func (s *ManagedService) GetLogs(r ManagedRequest) ManagedResult[[]ManagedLogEvent] {
	return managedRead(s, r, func(m *ManagedCoordinator) ([]ManagedLogEvent, Issue) {
		log, ok := m.engine.(classifiedEvents)
		if !ok {
			return nil, Issue{Code: "unavailable"}
		}
		events := log.Events()
		out := make([]ManagedLogEvent, 0, len(events))
		for _, e := range events {
			code := managedIssue(string(e.Code)).Code
			if code != string(e.Code) || safePhase(e.Phase) != string(e.Phase) || safeKind(e.Kind) != string(e.Kind) {
				continue
			}
			out = append(out, ManagedLogEvent{e.At, string(e.Kind), string(e.Phase), code, strconv.FormatUint(e.Lines, 10)})
		}
		return out, Issue{}
	})
}
func (s *ManagedService) ClearLogs(ctx context.Context, r ManagedRequest) ManagedResult[bool] {
	return managedChange(s, r, func(m *ManagedCoordinator) (issue Issue) {
		log, ok := m.engine.(classifiedEvents)
		if !ok {
			return Issue{Code: "unavailable"}
		}
		j, p := m.begin(ctx, r.cursor(), "clear_logs")
		if p.Code != "" {
			return p
		}
		defer m.finish(j, &issue)
		m.mu.Lock()
		p = m.checkLocked(j)
		j.sealed = p.Code == ""
		m.mu.Unlock()
		if p.Code == "" {
			log.ClearEvents()
		}
		return p
	})
}

// M6 only. No dialogs, paths, export data, legacy archive parts or uploads.
func (s *ManagedService) unavailable(r ManagedRequest) ManagedResult[bool] {
	return managedChange(s, r, func(*ManagedCoordinator) Issue { return Issue{Code: "unavailable"} })
}
func (s *ManagedService) ExportDiagnostics(r ManagedRequest) ManagedResult[bool] {
	return s.unavailable(r)
}
func (s *ManagedService) BackupPreview(r ManagedRequest) ManagedResult[bool] { return s.unavailable(r) }
func (s *ManagedService) CreateBackup(r ManagedRequest) ManagedResult[bool]  { return s.unavailable(r) }
func (s *ManagedService) RestoreChooseFile(r ManagedRequest) ManagedResult[bool] {
	return s.unavailable(r)
}
func (s *ManagedService) RestoreProgress(r ManagedRequest) ManagedResult[bool] {
	return s.unavailable(r)
}
func (s *ManagedService) RestoreCancel(r ManagedRequest) ManagedResult[bool] { return s.unavailable(r) }
func (s *ManagedService) ApplyRestore(r ManagedRequest) ManagedResult[bool]  { return s.unavailable(r) }
func (s *ManagedService) RestoreStatus(r ManagedRequest) ManagedResult[bool] { return s.unavailable(r) }
