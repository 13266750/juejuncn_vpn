package business

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"hash"
	"io"
	"slices"
	"strings"

	"github.com/13266750/juejuncn_vpn/internal/sidecar"
	throne "github.com/throneproj/Throne-api"
)

type BackupPart struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Sensitive   bool   `json:"sensitive"`
}

var archiveParts = [...]BackupPart{
	{throne.PartProfiles, "分组与配置", "可能包含明文认证资料和订阅信息。", true},
	{throne.PartRoutes, "路由与规则", "可能包含远程路由来源和私有网络规则，无法读取的规则会跳过。", true},
	{throne.PartSettings, "设置", "可能包含本机偏好。恢复时保留本机管理接口、端口、隧道及系统集成等设备设置。", true},
	{throne.PartOTP, "一次性验证码账户", "含可生成验证码的明文私密资料，请单独确认并妥善保管。", true},
	{throne.PartIPLists, "IP 列表与扫描记录", "包含本地网络地址和扫描记录，请单独确认。", true},
	{throne.PartIcons, "图标", "没有图标文件时，上游会省略这一部分。", false},
}

// BackupParts is a local catalogue, independent of any user's archive.
func BackupParts() []BackupPart { return slices.Clone(archiveParts[:]) }

// Use only known IDs, in catalogue order. An empty selection would silently
// delegate the scope of a destructive operation to the SDK's defaults.
func selectedParts(parts []string) ([]string, bool) {
	if len(parts) == 0 || len(parts) > len(archiveParts) {
		return nil, false
	}
	out := make([]string, 0, len(parts))
	for _, part := range archiveParts {
		if slices.Contains(parts, part.ID) {
			out = append(out, part.ID)
		}
	}
	return out, len(out) == len(parts)
}

type BackupResult struct {
	SizeBytes int64    `json:"sizeBytes"`
	Parts     []string `json:"parts"`
	Verified  bool     `json:"verified"`
	Cleanup   Issue    `json:"cleanup"`
}

// Check the bytes actually accepted by the host. v0.4 checks the downloaded
// bytes, but assumes a Writer always reports an error on a short write.
type backupWriter struct {
	session *Session
	ctx     context.Context
	dst     io.Writer
	sum     hash.Hash
	size    int64
	failure Issue
}

func (w *backupWriter) Write(b []byte) (int, error) {
	if w.failure.Code == "" {
		w.failure = w.session.writable(w.ctx)
	}
	if w.failure.Code != "" {
		return 0, io.ErrClosedPipe
	}
	n, err := w.dst.Write(b)
	if n != len(b) || err != nil {
		w.failure = issue(BackupWriteFailed)
		return max(0, min(n, len(b))), io.ErrShortWrite
	}
	w.sum.Write(b)
	w.size += int64(n)
	return n, nil
}

func (w *backupWriter) verify(info *throne.BackupInfo, requested []string) (BackupResult, Issue) {
	if info.ID < 0 || info.Size <= 0 || info.Size != w.size ||
		!strings.EqualFold(info.SHA256, hex.EncodeToString(w.sum.Sum(nil))) {
		return BackupResult{}, issue(ArchiveInvalid)
	}
	parts, ok := selectedParts(info.Parts)
	if !slices.Contains(parts, throne.PartIcons) && slices.Contains(requested, throne.PartIcons) {
		requested = requested[:len(requested)-1] // Icons is last in catalogue order.
	}
	if !ok || !slices.Equal(parts, requested) {
		return BackupResult{}, issue(InvalidResponse)
	}
	return BackupResult{SizeBytes: w.size, Parts: parts, Verified: true}, Issue{}
}

// CreateBackup never opens or closes a file. The host must discard its
// private temporary output on any top-level issue, including a late cancel.
func (s *Session) CreateBackup(ctx context.Context, dst io.Writer, parts []string) (BackupResult, Issue) {
	wanted, ok := selectedParts(parts)
	if dst == nil || !ok {
		return BackupResult{}, issue(throne.CodeBadRequest)
	}
	result, p := write(s, ctx, intent{op: "backup"}, func(ctx context.Context) (BackupResult, Issue) {
		w := &backupWriter{session: s, ctx: ctx, dst: dst, sum: sha256.New()}
		info, p := submit(s, ctx, func(ctx context.Context) (*throne.BackupInfo, error) {
			return s.api.Backup(ctx, w, slices.Clone(wanted))
		})
		if w.failure.Code != "" {
			return BackupResult{}, w.failure
		}
		// The SDK reports its own digest, length and offset failures as
		// untyped errors. Do not parse their text or claim a network outage.
		if p.Code == sidecar.Unreachable || p.Code == throne.CodeInternal {
			p.Code, p.Hint = BackupFailed, hints[BackupFailed]
		}
		if p.Code != "" {
			return BackupResult{}, p
		}
		if p = s.writable(ctx); p.Code != "" {
			return BackupResult{}, p
		}
		out, p := w.verify(info, wanted)
		if p.Code != "" {
			return BackupResult{}, p
		}
		// The SDK already issued DELETE. Never repeat it. Failure of this
		// independent check must not invalidate an intact local backup.
		check, cancel := s.verification()
		defer cancel()
		_, rb := read(s, check, func(ctx context.Context) (struct{}, error) {
			return struct{}{}, s.api.ProbeBackup(ctx, info.ID)
		})
		if rb.Code != throne.CodeNotFound || rb.Status != 404 {
			out.Cleanup = issue(BackupCleanupUnconfirmed)
			out.Cleanup.Detail, out.Cleanup.Status = rb.Code, rb.Status
		}
		return out, s.writable(ctx)
	})
	if p.Code != sidecar.OK {
		return BackupResult{}, p
	}
	return result, p
}
