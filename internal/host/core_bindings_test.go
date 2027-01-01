package host

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/corestore"
	"github.com/13266750/juejuncn_vpn/internal/sidecar"
)

func assertCoreFields(t *testing.T, v any, fields ...string) {
	t.Helper()
	raw, err := json.Marshal(v)
	var obj map[string]any
	if err != nil || json.Unmarshal(raw, &obj) != nil || len(obj) != len(fields) || strings.Contains(string(raw), "private-core") || strings.Contains(string(raw), "untrusted") {
		t.Fatal("unexpected or private binding data")
	}
	for _, field := range fields {
		if _, ok := obj[field]; !ok {
			t.Fatal("missing projected field", field)
		}
	}
}

func TestCoreListAndAvailableProjection(t *testing.T) {
	x := coreFixture(t)
	m := x.store
	m.active = "1.5.0"
	m.listCode = corestore.InvalidInstall
	g := x.open(t)
	r := x.CoreList(g, 7)
	if r.Generation != g || r.RequestID != 7 || r.Data == nil || !r.Data.Supported || !r.Data.ActiveValid ||
		r.Data.ActiveVersion != "1.5.0" || r.Issue.Code != "install_invalid" || r.Data.Issue != r.Issue ||
		len(r.Data.Installed) != 2 || !r.Data.Installed[0].Active || !r.Data.Installed[0].VerifiedBaseline ||
		r.Data.Installed[1].Active || r.Data.Installed[0].InstalledAt != "1970-01-01T00:00:42Z" || !x.GetSnapshot().CanStart {
		t.Fatal("partial damage hid a valid selection or diagnostics")
	}
	assertCoreFields(t, *r.Data, "supported", "activeVersion", "activeValid", "installed", "issue")
	assertCoreFields(t, r.Data.Installed[0], "tag", "version", "size", "assetName", "installedAt", "active", "supported", "verifiedBaseline")
	r.Data.Installed[0].Tag = "changed"
	if m.items[0].Tag == "changed" {
		t.Fatal("shared installation")
	}

	calls := 0
	m.available = func(ctx context.Context) ([]corestore.Release, corestore.Issue) {
		calls++
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) > time.Minute {
			t.Error("expected a one-minute budget for all pages")
		}
		v := m.items[0]
		return []corestore.Release{
			{Tag: v.Tag, Version: v.Version, Name: "稳定发行", PublishedAt: v.InstalledAt, AssetName: v.AssetName, Size: v.Size, Supported: true, VerifiedBaseline: true},
			{Tag: "legacy", Name: v.Path},
		}, corestore.Issue{}
	}
	for q := uint64(8); q <= 9; q++ {
		available := x.CoreAvailable(t.Context(), g, q)
		if available.Data == nil || available.Generation != g || available.RequestID != q || available.Issue.Code != "" || len(*available.Data) != 2 {
			t.Fatal("missing releases")
		}
		items := *available.Data
		if items[0].Name != "稳定发行" || !items[0].VerifiedBaseline || items[0].PublishedAt != "1970-01-01T00:00:42Z" ||
			items[1].Supported || items[1].Version != "" || items[1].Name != "legacy" {
			t.Fatal("release projection")
		}
		for _, item := range items {
			assertCoreFields(t, item, "tag", "version", "name", "publishedAt", "assetName", "size", "supported", "verifiedBaseline")
		}
	}
	if calls != 2 {
		t.Fatal("release read cached or retried")
	}
	m.active, m.listCode, m.items = "", "", nil
	empty := x.CoreList(g, 10)
	if empty.Data == nil || empty.Data.Installed == nil || empty.Data.ActiveValid || empty.Data.ActiveVersion != "" || empty.Issue.Code != "" {
		t.Fatal("empty inventory confused with missing evidence")
	}
}

func TestCoreIssueWhitelist(t *testing.T) {
	codes := []corestore.Code{
		corestore.Busy, corestore.Canceled, corestore.TimedOut, corestore.InvalidTag, corestore.Unsupported, corestore.NoAsset,
		corestore.RateLimited, corestore.Unavailable, corestore.InvalidRelease, corestore.UnsafeRedirect, corestore.InvalidSize,
		corestore.InvalidDigest, corestore.TooLarge, corestore.InvalidArchive, corestore.UnsafeArchive, corestore.MissingPair,
		corestore.WrongBinary, corestore.UnsafePath, corestore.AccessDenied, corestore.DiskFull, corestore.InUse,
		corestore.StorageFailed, corestore.CleanupFailed, corestore.InvalidState, corestore.NotInstalled,
		corestore.InvalidInstall, corestore.InvalidActive, corestore.Conflict,
	}
	retry := []corestore.Code{corestore.Busy, corestore.TimedOut, corestore.InUse, corestore.RateLimited, corestore.Unavailable}
	for _, code := range codes {
		got := coreIssue(code)
		if !knownCode(sidecar.Code(code)) || got.Code != string(code) || got.Hint == "" ||
			got.Hint != (corestore.Issue{Code: code}).LocalHint() || got.Retryable != slices.Contains(retry, code) {
			t.Fatal("core error policy mismatch", code)
		}
	}
	if knownCode("untrusted") || !knownCode(coreUnsupported) || coreIssue("untrusted") != coreIssue(corestore.StorageFailed) {
		t.Fatal("host code table")
	}
}

func TestCoreAvailableFailuresAndLateCalls(t *testing.T) {
	x := coreFixture(t)
	g := x.open(t)
	for _, code := range []corestore.Code{corestore.RateLimited, corestore.Unavailable, corestore.TimedOut, "untrusted"} {
		calls := 0
		x.store.available = func(context.Context) ([]corestore.Release, corestore.Issue) {
			calls++
			return nil, corestore.Issue{Code: code, Hint: "untrusted"}
		}
		if r := x.CoreAvailable(t.Context(), g, 1); r.Issue != coreIssue(code) || r.Data != nil || calls != 1 {
			t.Fatal("remote error leaked or retried")
		}
	}
	for _, replace := range []bool{false, true} {
		entered := make(chan struct{})
		x.store.available = func(ctx context.Context) ([]corestore.Release, corestore.Issue) {
			close(entered)
			<-ctx.Done()
			return nil, corestore.Issue{Code: corestore.Canceled}
		}
		ctx, cancel := context.WithCancel(t.Context())
		result := make(chan Result[[]CoreRelease], 1)
		go func() { result <- x.CoreAvailable(ctx, g, 2) }()
		recv(t, entered)
		want := coreIssue(corestore.Canceled)
		if replace {
			if x.Rediscover(g).Code != "" {
				t.Error("network read held host gate")
			}
			want = outdated
		}
		cancel()
		if r := recv(t, result); r.Issue != want || r.Data != nil {
			t.Fatal("late or canceled release response")
		}
	}
}

func TestCoreUnsupportedAndStaleRequests(t *testing.T) {
	for _, platform := range []bool{false, true} {
		x := coreFixture(t)
		if !platform {
			x.store = nil
		}
		g := x.open(t)
		want := coreIssue(coreUnsupported)
		if platform {
			g = "old"
			want = outdated
		}
		r := x.CoreList(g, 1)
		if platform && r.Data != nil || !platform && (r.Data == nil || r.Data.Supported || r.Data.Issue != want ||
			r.Data.Installed == nil || !x.GetSnapshot().CanStart) {
			t.Fatal("unsupported platform or stale list state")
		}
		for _, p := range []Issue{r.Issue, x.CoreAvailable(t.Context(), g, 2).Issue, x.CoreProgress(g, 3).Issue,
			x.CoreDownload(g, 4, "v1.5.0").Issue, x.CoreCancel(g, 5).Issue, x.CoreSetActive(g, 6, "1.5.0").Issue} {
			if p != want || p.Hint == "" {
				t.Fatal("platform or generation guard bypassed")
			}
		}
	}
}

func TestCoreAvailableBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		x := coreFixture(t)
		g := x.open(t)
		x.store.available = func(ctx context.Context) ([]corestore.Release, corestore.Issue) {
			select {
			case <-time.After(40 * time.Second):
				return []corestore.Release{}, corestore.Issue{}
			case <-ctx.Done():
				return nil, corestore.Issue{Code: corestore.TimedOut}
			}
		}
		if r := x.CoreAvailable(t.Context(), g, 1); r.Issue.Code != "" || r.Data == nil {
			t.Fatal("a multi-page request was stopped at the old deadline")
		}
		x.store.available = func(ctx context.Context) ([]corestore.Release, corestore.Issue) {
			<-ctx.Done()
			return nil, corestore.Issue{Code: corestore.TimedOut}
		}
		for j, parent := range []time.Duration{2 * time.Minute, 5 * time.Second} {
			ctx, cancel := context.WithTimeout(t.Context(), parent)
			start := time.Now()
			r := x.CoreAvailable(ctx, g, uint64(j+2))
			cancel()
			if r.Issue != coreIssue(corestore.TimedOut) || r.Data != nil || time.Since(start) != min(parent, time.Minute) {
				t.Fatal("list did not honor the earlier of host and caller deadlines")
			}
		}
	})
}
