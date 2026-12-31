package host

import (
	"slices"
	"strconv"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/business"
	"github.com/13266750/juejuncn_vpn/internal/sidecar"
)

type BackupPart struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Sensitive   bool   `json:"sensitive"`
}
type BackupResult struct {
	Saved       bool     `json:"saved"`
	Verified    bool     `json:"verified"`
	SizeBytes   int64    `json:"sizeBytes"`
	Parts       []string `json:"parts"`
	Cleanup     Issue    `json:"cleanup"`
	FileCleanup Issue    `json:"fileCleanup"`
}
type RestoreProgress struct {
	RestoreID     string `json:"restoreId"`
	State         string `json:"state"`
	SizeBytes     int64  `json:"sizeBytes"`
	ReceivedBytes int64  `json:"receivedBytes"`
}
type RestoreArchive struct {
	Platform  string   `json:"platform"`
	CreatedAt string   `json:"createdAt"`
	Parts     []string `json:"parts"`
}
type RestoreInspection struct {
	RestoreProgress
	Archive  *RestoreArchive `json:"archive,omitempty"`
	Readback Issue           `json:"readback"`
}
type RestoreCancellation struct {
	RestoreID string `json:"restoreId"`
	Discarded bool   `json:"discarded"`
	Readback  Issue  `json:"readback"`
}
type RestoreChange struct {
	RestoreID         string   `json:"restoreId"`
	State             string   `json:"state"`
	Dispatched        bool     `json:"dispatched"`
	Restored          []string `json:"restored"`
	SkippedRules      int      `json:"skippedRules"`
	Restarting        bool     `json:"restarting"`
	NeedsVerification bool     `json:"needsVerification"`
	Readback          Issue    `json:"readback"`
}
type RestoreRecovery struct {
	State             string `json:"state"`
	Outcome           string `json:"outcome"`
	WriteBlocked      bool   `json:"writeBlocked"`
	NeedsVerification bool   `json:"needsVerification"`
	Issue             Issue  `json:"issue"`
}

func archiveIssue(code sidecar.Code) Issue { return businessIssue(business.Issue{Code: code}) }

func validParts(parts []string) bool {
	catalog := business.BackupParts()
	if len(parts) == 0 || len(parts) > len(catalog) {
		return false
	}
	for i, id := range parts {
		if slices.Contains(parts[:i], id) || !slices.ContainsFunc(catalog, func(item business.BackupPart) bool { return item.ID == id }) {
			return false
		}
	}
	return true
}
func covers(available, parts []string) bool {
	for _, part := range parts {
		if !slices.Contains(available, part) {
			return false
		}
	}
	return true
}

// M4-A uses a base-36 local reference. No free-form identifier or status
// from the transport is accepted as a page value.
func progressView(v business.RestoreProgress) (RestoreProgress, Issue) {
	if v == (business.RestoreProgress{}) {
		return RestoreProgress{}, Issue{}
	}
	n, err := strconv.ParseUint(v.RestoreID, 36, 64)
	if err != nil || strconv.FormatUint(n, 36) != v.RestoreID || v.SizeBytes <= 0 || v.SizeBytes > business.MaxRestoreBytes ||
		v.ReceivedBytes < 0 || v.ReceivedBytes > v.SizeBytes {
		return RestoreProgress{}, archiveIssue(business.InvalidResponse)
	}
	switch v.State {
	case "uploading", "discarding", "failed", "interrupted", "rejected":
	case "inspecting", "complete", "applying", "applied", "unconfirmed":
		if v.ReceivedBytes != v.SizeBytes {
			return RestoreProgress{}, archiveIssue(business.InvalidResponse)
		}
	default:
		return RestoreProgress{}, archiveIssue(business.InvalidResponse)
	}
	return RestoreProgress(v), Issue{}
}

func inspectionView(in business.RestoreInspection, p business.Issue) (RestoreInspection, Issue) {
	out := RestoreInspection{Readback: businessIssue(in.Readback)}
	v, problem := progressView(in.RestoreProgress)
	if problem.Code != "" {
		return out, problem
	}
	out.RestoreProgress = v
	if p.Code != "" {
		return out, businessIssue(p)
	}
	if out.Readback.Code != "" {
		return out, out.Readback
	}
	a := in.Archive
	if v.State != "complete" || a == nil || !validParts(a.Parts) {
		return out, archiveIssue(business.InvalidResponse)
	}
	summary := &RestoreArchive{Platform: "unknown", Parts: slices.Clone(a.Parts)}
	switch a.Platform {
	case "linux", "darwin", "winnt":
		summary.Platform = a.Platform
	}
	if t, err := time.Parse(time.DateTime, a.CreatedAt); err == nil {
		summary.CreatedAt = t.Format(time.DateTime)
	}
	out.Archive = summary
	return out, Issue{}
}

func (v RestoreInspection) matches(other *RestoreInspection) bool {
	a := v.Archive
	return other != nil && a != nil && other.Archive != nil && v.RestoreProgress == other.RestoreProgress &&
		a.Platform == other.Archive.Platform && a.CreatedAt == other.Archive.CreatedAt && slices.Equal(a.Parts, other.Archive.Parts)
}
func (v RestoreInspection) copy() *RestoreInspection {
	if v.Archive != nil {
		a := *v.Archive
		a.Parts = slices.Clone(a.Parts)
		v.Archive = &a
	}
	return &v
}

func restoreChangeView(in business.RestoreChange, p business.Issue, id string, wanted []string) (RestoreChange, Issue) {
	out := RestoreChange{RestoreID: id, Dispatched: in.Dispatched, Readback: businessIssue(in.Readback),
		Restarting: in.Restarting, NeedsVerification: in.NeedsVerification || in.Restarting}
	problem := businessIssue(p)
	switch {
	case in.RestoreID == id && in.Dispatched && in.State == "applied" && in.Restarting && p.Code == "" &&
		in.SkippedRules >= 0 && validParts(in.Restored) && len(in.Restored) == len(wanted) && covers(wanted, in.Restored):
		out.State, out.Restored, out.SkippedRules = "applied", slices.Clone(in.Restored), in.SkippedRules
	case in.RestoreID == id && in.Dispatched && in.State == "applying" && p.Code == business.Pending:
		out.State, out.NeedsVerification = "applying", true
	case in.RestoreID == id && in.State == "rejected" && p.Code != "" && !out.NeedsVerification && !uncertainRestore(p.Code):
		out.State = "rejected"
	case in.Dispatched || out.NeedsVerification || p.Code == "" || uncertainRestore(p.Code):
		out.State, out.NeedsVerification = "unconfirmed", true
		if p.Code != business.Unconfirmed && p.Code != sidecar.StaleGeneration {
			problem = businessIssue(business.Issue{Code: business.Unconfirmed, Detail: p.Code})
		}
	}
	return out, problem
}

func uncertainRestore(code sidecar.Code) bool {
	switch code {
	case business.Unconfirmed, sidecar.StaleGeneration, sidecar.TimedOut, sidecar.Unreachable, sidecar.Canceled,
		sidecar.Restarting, sidecar.Exiting, business.Pending:
		return true
	}
	return false
}
