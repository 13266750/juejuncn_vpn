package business

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/sidecar"
	throne "github.com/throneproj/Throne-api"
)

func TestRestoreInspectionThenExplicitApply(t *testing.T) {
	s, f := archiveFixture(t)
	ctx := t.Context()
	data := syntheticArchive()
	first := f.checkFn
	f.checkFn = func(ctx context.Context, id int) (*throne.RestoreUpload, error) {
		if f.checks == 1 {
			if _, bounded := ctx.Deadline(); !bounded {
				t.Fatal("unbounded verification")
			}
			up := *f.upload
			up.State, up.Archive = throne.UploadInspecting, nil
			return &up, nil
		}
		return first(ctx, id)
	}
	out, p := s.InspectRestore(ctx, iotest.OneByteReader(bytes.NewReader(data)), int64(len(data)), sha256.Sum256(data))
	check(t, p, Pending)
	id := out.RestoreID
	if id == "" || out.State != "inspecting" || out.Archive != nil || out.ReceivedBytes != 13 ||
		out.SizeBytes != 13 || f.opens != 1 || f.puts != 3 || f.checks != 1 || f.applies != 0 {
		t.Fatal("premature completion or lost progress")
	}
	_, p = s.ApplyRestore(ctx, id, []string{"routes"}, true)
	check(t, p, RestoreNotReady)
	out, p = s.RestoreStatus(ctx, id)
	check(t, p, "")
	if out.State != "complete" || out.Archive == nil || out.Archive.Platform != "winnt" ||
		out.Archive.CreatedAt != "2026-10-16 15:04:05" || !slices.Equal(out.Archive.Parts, []string{"profiles", "routes", "settings"}) {
		t.Fatal("incorrect verified summary")
	}
	private(t, string(data), out, p)
	out.Archive.Parts[0] = "otp"
	_, p = s.ApplyRestore(ctx, id, []string{"otp"}, true)
	check(t, p, PartUnavailable)
	_, p = s.ApplyRestore(ctx, id, []string{"routes"}, false)
	check(t, p, Confirm)
	if p.Hint != p.LocalHint() || !strings.Contains(p.LocalHint(), "替换") {
		t.Fatal("wrong restore confirmation hint")
	}
	for _, parts := range [][]string{nil, {}, {"unrecognized"}, {"routes", "routes"}} {
		_, p = s.ApplyRestore(ctx, id, parts, true)
		check(t, p, throne.CodeBadRequest)
	}
	_, p = s.ApplyRestore(ctx, "unknown", []string{"routes"}, true)
	check(t, p, RestoreNotReady)
	other, backend := archiveFixture(t)
	otherID := inspected(t, other)
	_, p = other.ApplyRestore(ctx, id, []string{"routes"}, true)
	check(t, p, RestoreNotReady)
	_, p = other.CancelRestore(ctx, id)
	check(t, p, RestoreNotReady)
	if id == otherID || f.applies != 0 || backend.applies != 0 || backend.cancels != 0 || f.checks != 2 {
		t.Fatal("cross-session restore or missing selection guard")
	}
	f.statusFn = func(context.Context) (*throne.Status, error) { return nil, reject(throne.CodeRestarting, 503) }
	change, p := s.ApplyRestore(ctx, id, []string{"routes"}, true)
	check(t, p, "")
	if !change.Dispatched || !change.Restarting || !change.NeedsVerification || change.SkippedRules != 2 ||
		change.State != "applied" || !slices.Equal(change.Restored, []string{"routes"}) ||
		change.Readback.Code != sidecar.Restarting || f.statusReads != 1 || f.checks != 3 {
		t.Fatal("lost restart or server evidence")
	}
	private(t, string(data), change, p)
	_, p = s.ApplyRestore(ctx, id, []string{"routes"}, true)
	check(t, p, RestoreAlreadyApplied)
	_, p = s.CancelRestore(ctx, id)
	check(t, p, RestoreAlreadyApplied)
	_, p = s.Connect(ctx, 2, false)
	check(t, p, RestoreAlreadyApplied)
	if f.applies != 1 || f.cancels != 0 {
		t.Fatal("applied data can be replayed or discarded")
	}
}

func TestRestoreSizeAndInputIntegrity(t *testing.T) {
	s, f := archiveFixture(t)
	b := syntheticArchive()
	sum := sha256.Sum256(b)
	for _, size := range []int64{-1, 0, MaxRestoreBytes + 1} {
		_, p := s.InspectRestore(t.Context(), bytes.NewReader(b), size, sum)
		if size <= 0 {
			check(t, p, throne.CodeBadRequest)
		} else {
			check(t, p, ArchiveTooLarge)
		}
	}
	_, p := s.InspectRestore(t.Context(), nil, 1, sum)
	check(t, p, throne.CodeBadRequest)
	if f.opens != 0 {
		t.Fatal("invalid size opened an upload")
	}
	f.openFn = func(_ context.Context, size int64, _ [sha256.Size]byte) (*sidecar.RestoreStart, error) {
		if size != 1<<30 {
			t.Fatal("incorrect maximum")
		}
		return nil, reject(throne.CodeBusy, 409)
	}
	_, p = s.InspectRestore(t.Context(), bytes.NewReader(b), MaxRestoreBytes, sum)
	check(t, p, sidecar.Busy)
	for mode, want := range map[string]sidecar.Code{
		"short": ArchiveInvalid, "long": ArchiveInvalid, "changed": ArchiveInvalid, "source": UploadFailed,
		"stalled": UploadFailed, "lastEOF": "", "serverRejected": ArchiveInvalid,
	} {
		t.Run(mode, func(t *testing.T) {
			s, f := archiveFixture(t)
			var r io.Reader = bytes.NewReader(b)
			switch mode {
			case "short":
				r = bytes.NewReader(b[:12])
			case "long":
				r = bytes.NewReader(append(slices.Clone(b), 0))
			case "changed":
				input := slices.Clone(b)
				input[12]++
				r = bytes.NewReader(input)
			case "source":
				r = io.MultiReader(bytes.NewReader(b[:10]), iotest.ErrReader(errors.New(string(b))))
			case "stalled":
				r = iotest.ErrReader(nil)
			case "lastEOF":
				r = iotest.DataErrReader(r)
			case "serverRejected":
				f.openFn = func(context.Context, int64, [sha256.Size]byte) (*sidecar.RestoreStart, error) {
					return nil, reject(throne.CodeInvalidArchive, 422)
				}
			}
			out, p := s.InspectRestore(t.Context(), r, 13, sum)
			check(t, p, want)
			private(t, string(b), out, p)
			if want != "" && (out.Archive != nil || f.puts > 2 || f.checks > 0) || f.opens != 1 || f.applies != 0 {
				t.Fatal("invalid source triggered final upload or inspection")
			}
		})
	}
}

func TestRestoreCapsOversizedChunkLimitAndRequiresEOF(t *testing.T) {
	s, f := archiveFixture(t)
	const n = 512 << 10
	data := append(bytes.Repeat([]byte{'~'}, n), '!')
	sum := sha256.Sum256(data)
	size := int64(len(data))
	f.openFn = func(context.Context, int64, [sha256.Size]byte) (*sidecar.RestoreStart, error) {
		return &sidecar.RestoreStart{ID: 2, ChunkLimit: 1 << 30}, nil
	}
	f.putFn = func(ctx context.Context, id int, offset int64, chunk []byte, last bool) (*throne.RestoreUpload, error) {
		if id != 2 || f.puts > 2 || last != (f.puts == 2) || !last && (offset != 0 || len(chunk) != n) ||
			last && (offset != n || len(chunk) != 1 || chunk[0] != '!') {
			t.Fatal("unexpected SDK chunk cap or final offset")
		}
		if last {
			return &throne.RestoreUpload{ID: id, State: throne.UploadInspecting}, nil
		}
		return &throne.RestoreUpload{ID: id, Size: size, Received: n}, nil
	}
	f.checkFn = func(ctx context.Context, id int) (*throne.RestoreUpload, error) {
		return &throne.RestoreUpload{ID: id, Size: size, Received: size, State: throne.UploadComplete,
			Archive: &throne.Archive{Platform: "linux", Parts: []string{throne.PartOTP}}}, nil
	}
	out, p := s.InspectRestore(t.Context(), bytes.NewReader(data), size, sum)
	check(t, p, "")
	if out.Archive == nil || f.puts != 2 || out.ReceivedBytes != size {
		t.Fatal("cap did not split the upload correctly")
	}
	s, f = archiveFixture(t)
	b := syntheticArchive()
	src := io.MultiReader(bytes.NewReader(b), iotest.ErrReader(errors.New(string(b))))
	out, p = s.InspectRestore(t.Context(), src, int64(len(b)), sha256.Sum256(b))
	check(t, p, UploadFailed)
	if f.puts != 2 || out.State != "interrupted" {
		t.Fatal("failed EOF check triggered final PUT")
	}
}

func TestRestoreStatusRequiresLiveLocalReference(t *testing.T) {
	s, f := archiveFixture(t)
	_, p := s.CancelRestore(t.Context(), "")
	check(t, p, throne.CodeBadRequest)
	_, p = s.RestoreStatus(t.Context(), "unknown")
	check(t, p, RestoreNotReady)
	id := inspected(t, s)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, p = s.RestoreStatus(ctx, id)
	check(t, p, sidecar.Canceled)
	if f.checks != 1 {
		t.Fatal("made a status request without a live local reference")
	}
	f.checkFn = func(context.Context, int) (*throne.RestoreUpload, error) {
		return &throne.RestoreUpload{ID: 0, State: throne.UploadFailed, Size: 13, Received: 13,
			Error: string(syntheticArchive())}, nil
	}
	for range 2 {
		out, p := s.RestoreStatus(t.Context(), id)
		check(t, p, InspectFailed)
		private(t, string(syntheticArchive()), out, p)
		if out.State != "failed" || out.Archive != nil || f.checks != 2 {
			t.Fatal("failed inspection was polled or exposed")
		}
	}
	s.Close()
	_, p = s.RestoreStatus(t.Context(), id)
	check(t, p, sidecar.StaleGeneration)
	r, p := s.RestoreProgress()
	check(t, p, sidecar.StaleGeneration)
	if r.RestoreID != "" || f.checks != 2 {
		t.Fatal("retired session leaked progress")
	}
}

func TestRestoreChunkFailureDoesNotReplay(t *testing.T) {
	for mode, want := range map[string]sidecar.Code{
		"offset": BadOffset, "range": BadOffset, "shortAck": BadOffset, "wrongID": InvalidResponse,
		"foreignState": InvalidResponse, "failed": InspectFailed, "checksum": ArchiveInvalid, "drop": sidecar.Unreachable,
		"timeout": sidecar.TimedOut, "tooLarge": ArchiveTooLarge, "zeroLimit": InvalidResponse,
		"missingID": InvalidResponse, "nil": InvalidResponse, "denied": sidecar.Forbidden, "expired": throne.CodeNotFound,
	} {
		t.Run(mode, func(t *testing.T) {
			s, f := archiveFixture(t)
			m := string(syntheticArchive())
			open := f.openFn
			f.openFn = func(ctx context.Context, size int64, sum [sha256.Size]byte) (*sidecar.RestoreStart, error) {
				r, err := open(ctx, size, sum)
				switch mode {
				case "zeroLimit":
					r.ChunkLimit = 0
				case "missingID":
					r.ID = -1
				case "tooLarge":
					return nil, reject(throne.CodeTooLarge, 413)
				}
				return r, err
			}
			put := f.putFn
			f.putFn = func(ctx context.Context, id int, offset int64, data []byte, last bool) (*throne.RestoreUpload, error) {
				r, err := put(ctx, id, offset, data, last)
				if f.puts == 1 {
					return r, err
				}
				switch mode {
				case "offset":
					return nil, reject(throne.CodeBadOffset, 409)
				case "range":
					return nil, &throne.APIError{Code: m, Message: m, Status: 416}
				case "denied":
					return nil, reject(throne.CodeInvalidArchive, 403)
				case "expired":
					return nil, reject(throne.CodeNotFound, 404)
				case "shortAck":
					r.Received--
				case "wrongID":
					r.ID++
				case "foreignState":
					r.State = m
				case "checksum":
					return nil, reject(throne.CodeChecksumMismatch, 422)
				case "drop":
					return nil, errors.New(m)
				case "nil":
					return nil, nil
				case "timeout":
					return nil, context.DeadlineExceeded
				case "failed":
					if last {
						r.State, r.Error = throne.UploadFailed, m
					}
				}
				return r, err
			}
			out, p := inspect(t.Context(), s)
			check(t, p, want)
			private(t, m, p, out)
			if p.Retryable || out.Archive != nil || f.opens != 1 || f.puts > 2 && mode != "failed" || f.checks != 0 {
				t.Fatal("unexpected replay or incomplete upload exposed")
			}
			if out.RestoreID != "" {
				_, p = s.ApplyRestore(t.Context(), out.RestoreID, []string{"profiles"}, true)
				check(t, p, RestoreNotReady)
			}
			if f.applies != 0 {
				t.Fatal("failed upload could be applied")
			}
		})
	}
}

func TestRestoreStatusValidationAndPrivacy(t *testing.T) {
	for mode, want := range map[string]sidecar.Code{
		"failed": InspectFailed, "missing": InvalidResponse, "id": InvalidResponse, "unexpected": InvalidResponse,
		"count": InvalidResponse, "nil": InvalidResponse, "unsafe": "", "badPart": InvalidResponse,
		"notFound": throne.CodeNotFound, "forbidden": sidecar.Forbidden, "conflict": InvalidResponse,
		"transient": "", "synchronous": "", "unreadable": sidecar.Unreachable,
	} {
		t.Run(mode, func(t *testing.T) {
			s, f := archiveFixture(t)
			m := string(syntheticArchive())
			if mode == "synchronous" {
				put := f.putFn
				f.putFn = func(ctx context.Context, id int, offset int64, b []byte, last bool) (*throne.RestoreUpload, error) {
					r, err := put(ctx, id, offset, b, last)
					if last {
						up := *f.upload
						up.State = ""
						return &up, nil
					}
					return r, err
				}
			}
			f.checkFn = func(ctx context.Context, id int) (*throne.RestoreUpload, error) {
				r := f.upload
				switch mode {
				case "failed":
					r.State, r.Error, r.Archive = throne.UploadFailed, m, nil
				case "missing":
					r.Archive = nil
				case "id":
					r.ID++
				case "unexpected":
					r.State = m
				case "count":
					r.Received--
				case "nil":
					return nil, nil
				case "unsafe":
					r.Archive.Platform, r.Archive.CreatedAt = m, m
				case "badPart":
					r.Archive.Parts[0] = m
				case "notFound":
					return nil, reject(throne.CodeNotFound, 404)
				case "forbidden":
					return nil, &throne.APIError{Status: 403, Code: m, Message: m}
				case "conflict":
					r.Error = m
				case "transient", "unreadable":
					if f.checks == 1 || mode == "unreadable" {
						return nil, errors.New(m)
					}
				}
				return r, nil
			}
			out, p := inspect(t.Context(), s)
			check(t, p, want)
			private(t, m, out, p)
			if f.opens != 1 || f.puts != 3 || f.checks > 2 || p.Retryable ||
				want != "" && out.Archive != nil || mode == "unsafe" && (out.Archive.CreatedAt != "" || out.Archive.Platform != "unknown") {
				t.Fatal("projection or status retry boundary")
			}
			if want != "" {
				_, p = s.ApplyRestore(t.Context(), out.RestoreID, []string{"profiles"}, true)
				check(t, p, RestoreNotReady)
				if f.applies != 0 {
					t.Fatal("applied without a trustworthy complete status")
				}
			}
		})
	}
}

func TestRestoreApplyFailureAndAmbiguity(t *testing.T) {
	for mode, want := range map[string]sidecar.Code{
		"accepted": Pending, "lost": Unconfirmed, "timeout": Unconfirmed, "canceled": Unconfirmed, "restart": Unconfirmed,
		"unknownState": Unconfirmed, "nil": Unconfirmed, "missingPart": Unconfirmed, "skipped": Unconfirmed,
		"internal": ApplyFailed, "invalid": ArchiveInvalid, "incomplete": RestoreNotReady, "denied": sidecar.Forbidden,
		"expired": throne.CodeNotFound, "busy": sidecar.Busy, "noRestart": Unconfirmed,
	} {
		t.Run(mode, func(t *testing.T) {
			s, f := archiveFixture(t)
			id := inspected(t, s)
			m := string(syntheticArchive())
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			f.applyFn = func(context.Context, int, []string) (*throne.RestoreResult, error) {
				switch mode {
				case "accepted":
					return &throne.RestoreResult{State: throne.StateApplying}, nil
				case "lost":
					return nil, errors.New(m)
				case "timeout":
					return nil, context.DeadlineExceeded
				case "canceled":
					cancel()
					return nil, context.Canceled
				case "restart":
					return nil, reject(throne.CodeRestarting, 503)
				case "unknownState":
					return &throne.RestoreResult{State: m}, nil
				case "nil":
					return nil, nil
				case "missingPart":
					return &throne.RestoreResult{Restored: []string{m}, Restarting: true}, nil
				case "skipped":
					return &throne.RestoreResult{Restored: []string{"routes"}, Restarting: true, SkippedRules: -1}, nil
				case "noRestart":
					return &throne.RestoreResult{Restored: []string{"routes"}}, nil
				case "internal":
					return nil, reject(throne.CodeInternal, 500)
				case "invalid":
					return nil, reject(throne.CodeInvalidArchive, 422)
				case "incomplete":
					return nil, reject(throne.CodeIncomplete, 409)
				case "denied":
					return nil, reject(throne.CodeForbidden, 403)
				case "expired":
					return nil, reject(throne.CodeNotFound, 404)
				default:
					return nil, reject(throne.CodeBusy, 409)
				}
			}
			out, p := s.ApplyRestore(ctx, id, []string{"routes"}, true)
			check(t, p, want)
			private(t, m, out, p)
			uncertain := want == Pending || want == Unconfirmed
			if !out.Dispatched || out.NeedsVerification != uncertain || out.Restored != nil || out.Restarting ||
				p.Retryable || out.State == "applied" || uncertain && f.statusReads != 1 {
				t.Fatal("incorrect acceptance or restart inference")
			}
			_, again := s.ApplyRestore(t.Context(), id, []string{"routes"}, true)
			if again.Code == "" || f.applies != 1 {
				t.Fatal("replayed apply")
			}
			if uncertain {
				_, p = s.CancelRestore(t.Context(), id)
				check(t, p, want)
				if f.cancels != 0 {
					t.Fatal("discarded a possibly applied upload")
				}
			}
		})
	}
}

func TestRestoreExpiredOrChangedBetweenPreviewAndApply(t *testing.T) {
	for _, mode := range []string{"local", "remote", "changed", "denied", "revoked", "regressed"} {
		t.Run(mode, func(t *testing.T) {
			s, f := archiveFixture(t)
			id := inspected(t, s)
			want := sidecar.Code(InvalidResponse)
			switch mode {
			case "local":
				now := s.now().Add(10 * time.Minute)
				s.now = func() time.Time { return now }
				f.view.UpdatedAt = now
				want = RestoreNotReady
			case "remote":
				f.upload = nil
				want = throne.CodeNotFound
			case "changed":
				f.upload.Archive.Parts = []string{"routes"}
			case "regressed":
				f.upload.State, f.upload.Archive = throne.UploadInspecting, nil
			case "denied":
				f.checkFn = func(context.Context, int) (*throne.RestoreUpload, error) {
					return nil, reject(throne.CodeForbidden, 403)
				}
				want = sidecar.Forbidden
			case "revoked":
				f.checkFn = func(context.Context, int) (*throne.RestoreUpload, error) {
					f.allowed = false
					return f.upload, nil
				}
				want = sidecar.StaleGeneration
			}
			out, p := s.ApplyRestore(t.Context(), id, []string{"routes"}, true)
			check(t, p, want)
			if out.Dispatched || f.applies != 0 {
				t.Fatal("unverified apply")
			}
		})
	}
}
