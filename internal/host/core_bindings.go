package host

import (
	"context"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/13266750/juejuncn_vpn/internal/corestore"
	"github.com/13266750/juejuncn_vpn/internal/sidecar"
)

// Explicit DTOs keep installation paths and private release metadata out of
// Wails even if the storage types change.
type CoreInstalled struct {
	Version          string `json:"version"`
	Tag              string `json:"tag"`
	AssetName        string `json:"assetName"`
	Size             int64  `json:"size"`
	InstalledAt      string `json:"installedAt"`
	Active           bool   `json:"active"`
	Supported        bool   `json:"supported"`
	VerifiedBaseline bool   `json:"verifiedBaseline"`
}

type CoreSnapshot struct {
	Supported     bool            `json:"supported"`
	ActiveVersion string          `json:"activeVersion"`
	ActiveValid   bool            `json:"activeValid"`
	Installed     []CoreInstalled `json:"installed"`
	Issue         Issue           `json:"issue"`
}

type CoreRelease struct {
	Tag              string `json:"tag"`
	Version          string `json:"version"`
	Name             string `json:"name"`
	PublishedAt      string `json:"publishedAt"`
	AssetName        string `json:"assetName"`
	Size             int64  `json:"size"`
	Supported        bool   `json:"supported"`
	VerifiedBaseline bool   `json:"verifiedBaseline"`
}

type CoreSelection struct {
	ActiveVersion    string `json:"activeVersion"`
	VerifiedBaseline bool   `json:"verifiedBaseline"`
}

type CoreTransfer struct {
	Active     bool   `json:"active"`
	Tag        string `json:"tag"`
	Version    string `json:"version"`
	Phase      string `json:"phase"`
	DoneBytes  int64  `json:"doneBytes"`
	TotalBytes int64  `json:"totalBytes"`
	Issue      Issue  `json:"issue"`
}

const coreUnsupported = "unsupported_platform"

// LocalHint is corestore's closed code table. Never trust a supplied hint,
// retry flag or a raw code outside that table.
func knownCoreCode(code string) bool {
	return code == coreUnsupported || (corestore.Issue{Code: corestore.Code(code)}).LocalHint() != ""
}

func coreIssue(code corestore.Code) Issue {
	if code == "" {
		return Issue{}
	}
	if code == coreUnsupported {
		return Issue{Code: coreUnsupported, Hint: "仅 Windows x64 支持核心管理。"}
	}
	if !knownCoreCode(string(code)) {
		code = corestore.StorageFailed
	}
	retry := code == corestore.Busy || code == corestore.TimedOut || code == corestore.RateLimited ||
		code == corestore.Unavailable || code == corestore.InUse
	return Issue{Code: string(code), Hint: (corestore.Issue{Code: code}).LocalHint(), Retryable: retry}
}

var (
	coreTag     = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9.+_-]{0,63}$`)
	coreVersion = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(\+[a-zA-Z0-9-]+(\.[a-zA-Z0-9-]+)*)?$`)
	opaqueLabel = regexp.MustCompile(`[[:xdigit:]]{32,}`)
)

// Check the binding input before echoing it in job state. The manager still
// checks support, official tag identity and the package on each install.
func validCoreTag(tag string) bool {
	return coreTag.MatchString(tag) && !strings.HasSuffix(tag, ".") && !strings.Contains(tag, "..")
}

func validCoreVersion(version string) bool {
	return len(version) <= 64 && coreVersion.MatchString(version)
}

func installedView(v corestore.InstalledCore) CoreInstalled {
	return CoreInstalled{Version: v.Version, Tag: v.Tag, AssetName: v.AssetName, Size: v.Size,
		InstalledAt: v.InstalledAt.UTC().Format(time.RFC3339Nano), Active: v.Active,
		Supported: v.Supported, VerifiedBaseline: v.VerifiedBaseline}
}

func releaseView(v corestore.Release) CoreRelease {
	// The title is free text upstream. Prefer the checked tag to a path,
	// link, opaque identifier or unbounded display string.
	name := v.Name
	if len(name) > 256 || strings.ContainsAny(name, "/\\:") || strings.IndexFunc(name, unicode.IsControl) >= 0 || opaqueLabel.MatchString(name) {
		name = v.Tag
	}
	return CoreRelease{Tag: v.Tag, Version: v.Version, Name: name, PublishedAt: v.PublishedAt.UTC().Format(time.RFC3339Nano),
		AssetName: v.AssetName, Size: v.Size, Supported: v.Supported, VerifiedBaseline: v.VerifiedBaseline}
}

// Called under Service.mu. These bindings need no sidecar or business lease.
func coreRequest[T any](s *Service, v sidecar.Snapshot, g string, q uint64) Result[T] {
	out := Result[T]{Generation: s.generation(v), RequestID: q}
	switch {
	case g != out.Generation || s.closed:
		out.Issue = outdated
	case s.closing != "":
		out.Issue = busy
	case s.cores.initIssue.Code != "":
		out.Issue = s.cores.initIssue
	case s.cores.manager == nil:
		out.Issue = coreIssue(coreUnsupported)
	}
	return out
}

// Discard late reads on an epoch or sidecar generation change. No service
// lock is held during disk checks, discovery or the network call.
func readCores[T any](s *Service, g string, q uint64, read func(coreManager) (*T, Issue)) Result[T] {
	s.mu.Lock()
	out := coreRequest[T](s, s.current(), g, q)
	s.mu.Unlock()
	if out.Issue.Code != "" {
		return out
	}
	data, p := read(s.cores.manager)
	s.mu.Lock()
	defer s.mu.Unlock()
	if g != s.generation(s.current()) || s.closed || s.closing != "" {
		out.Issue = outdated
	} else if s.job != nil && s.job.name == switchCore {
		// The store may already have committed the new selection, before
		// the corresponding host epoch is published.
		out.Issue = coreIssue(corestore.Busy)
	} else {
		out.Data, out.Issue = data, p
	}
	return out
}

func (s *Service) CoreList(generation string, requestID uint64) Result[CoreSnapshot] {
	out := readCores(s, generation, requestID, func(m coreManager) (*CoreSnapshot, Issue) {
		version, active := m.Active()
		items, listed := m.Installed()
		view := CoreSnapshot{Supported: true, Installed: mapped(items, installedView), Issue: coreIssue(listed.Code)}
		if active.Code != "" {
			view.Issue = coreIssue(active.Code)
		} else if version != "" {
			view.ActiveVersion = version
			_, p := s.activeDiscovery(version, items, listed.Code)
			view.ActiveValid = p.Code == ""
			if !view.ActiveValid {
				view.Issue = p
			}
		}
		return &view, view.Issue
	})
	if out.Data == nil && (out.Issue.Code == coreUnsupported || out.Issue == s.cores.initIssue) {
		out.Data = &CoreSnapshot{Supported: s.platform.cores != nil, Installed: []CoreInstalled{}, Issue: out.Issue}
	}
	return out
}

func (s *Service) CoreAvailable(ctx context.Context, generation string, requestID uint64) Result[[]CoreRelease] {
	return readCores(s, generation, requestID, func(m coreManager) (*[]CoreRelease, Issue) {
		// This budget spans all pages. Each API request still has its own timeout.
		ctx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		items, p := m.Available(ctx)
		if p.Code != "" {
			return nil, coreIssue(p.Code)
		}
		releases := mapped(items, releaseView)
		return &releases, Issue{}
	})
}
