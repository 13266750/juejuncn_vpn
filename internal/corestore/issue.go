package corestore

import (
	"context"
	"errors"
	"os"
	"syscall"

	"github.com/13266750/juejuncn_vpn/internal/local"
)

type Code string

const (
	Busy             Code = "busy"
	Canceled         Code = "canceled"
	TimedOut         Code = "timeout"
	InvalidTag       Code = "invalid_tag"
	Unsupported      Code = "unsupported_version"
	NoAsset          Code = "asset_unavailable"
	RateLimited      Code = "github_rate_limited"
	Unavailable      Code = "github_unavailable"
	InvalidRelease   Code = "invalid_release"
	UnsafeRedirect   Code = "unsafe_redirect"
	InvalidSize      Code = "size_mismatch"
	InvalidDigest    Code = "digest_mismatch"
	TooLarge         Code = "archive_too_large"
	InvalidArchive   Code = "archive_invalid"
	UnsafeArchive    Code = "archive_unsafe"
	MissingPair      Code = "missing_pair"
	WrongBinary      Code = "wrong_binary"
	UnsafePath       Code = "unsafe_path"
	AccessDenied     Code = "access_denied"
	DiskFull         Code = "disk_full"
	InUse            Code = "file_in_use"
	StorageFailed    Code = "storage_failed"
	CleanupFailed    Code = "cleanup_failed"
	InvalidState     Code = "state_invalid"
	NotInstalled     Code = "not_installed"
	InvalidInstall   Code = "install_invalid"
	InvalidActive    Code = "active_invalid"
	Conflict         Code = "conflict"
	Unverified       Code = "version_unverified"
	NoDigest         Code = "digest_unavailable"
	RevisionConflict Code = "revision_conflict"
	RecoveryRequired Code = "recovery_required"
	SelectionBlocked Code = "selection_blocked"
	InspectionFailed Code = "version_mismatch"
)

// An empty Code indicates success. Never attach remote or system error text.
type Issue struct {
	Code      Code   `json:"code"`
	Hint      string `json:"hint"`
	Retryable bool   `json:"retryable"`
}

var hints = map[Code]string{
	Unverified:       "此版本尚未完成 Windows x64 验收，仅供查看。",
	NoDigest:         "缺少可信的官方 SHA-256 校验记录，此版本无法安装。",
	RevisionConflict: "清单已变化，请刷新后重新确认。",
	RecoveryRequired: "提交结果或目录归属未确认，请保留现场并先修复。",
	SelectionBlocked: "请先停止内核、恢复系统设置并完成其他事务。",
	InspectionFailed: "程序版本核对未通过，请检查安装和版本能力。",
	Busy:             "正在安装或切换核心，请稍后重试。",
	Canceled:         "操作已取消。",
	TimedOut:         "请求超时，请检查网络与代理设置后重试。",
	InvalidTag:       "版本标签无效，请从官方版本列表重新选择。",
	Unsupported:      "请选择支持无界面接口的 1.4.0 或更新稳定版。",
	NoAsset:          "此版本没有可用的官方 Windows x64 整包。",
	RateLimited:      "GitHub 请求次数已达上限，请稍后重试。",
	Unavailable:      "无法获取 GitHub 官方发行包或版本信息，请检查网络与代理设置后重试。",
	InvalidRelease:   "官方发布信息不完整或不匹配，请刷新版本列表。",
	UnsafeRedirect:   "下载地址或重定向不符合官方来源要求，已停止请求。",
	InvalidSize:      "下载大小与官方记录不符，请检查网络后重试。",
	InvalidDigest:    "发行包完整性校验失败，请重新下载。",
	TooLarge:         "发行包大小、解压大小或文件数量超出限制。",
	InvalidArchive:   "发行包损坏或格式无效，请重新下载。",
	UnsafeArchive:    "发行包包含不安全的文件、路径或重名条目，已拒绝解压。",
	MissingPair:      "发行包中未找到唯一且同目录的 Throne 主程序和核心。",
	WrongBinary:      "主程序或核心不是有效的 Windows x64 可执行文件。",
	UnsafePath:       "核心目录或文件不安全，请检查本地路径、链接和访问权限。",
	AccessDenied:     "无法写入软件目录，请检查只读属性和当前用户权限。",
	DiskFull:         "软件所在磁盘空间不足，请释放空间后重试。",
	InUse:            "核心文件被占用，请停止相关进程后重试。",
	StorageFailed:    "核心文件读写失败，请检查磁盘、权限和文件占用。",
	CleanupFailed:    "核心文件回退或清理未完成，请停止使用并检查核心目录。",
	InvalidState:     "核心状态文件损坏或版本不兼容，请保留原文件并检查备份。",
	NotInstalled:     "尚未安装该版本，请先下载官方整包。",
	InvalidInstall:   "已安装的核心不完整或无法通过验证，请检查安装目录。",
	InvalidActive:    "当前核心不存在或损坏，请停止核心并切换到完整版本。",
	Conflict:         "安装记录或目录存在冲突，请先停机核对。修复前须切换到其他版本，备份并移走原安装和下载目录。",
}

func issue(code Code) Issue {
	retry := code == Busy || code == TimedOut || code == RateLimited || code == Unavailable || code == InUse
	return Issue{Code: code, Hint: hints[code], Retryable: retry}
}

// LocalHint derives display text from a known code only.
func (i Issue) LocalHint() string { return hints[i.Code] }

func storage(err error) Issue {
	switch {
	case err == nil:
		return Issue{}
	case errors.Is(err, local.ErrUnsafe):
		return issue(UnsafePath)
	case errors.Is(err, os.ErrExist):
		return issue(Conflict)
	case errors.Is(err, syscall.ENOSPC):
		return issue(DiskFull)
	case errors.Is(err, os.ErrPermission), errors.Is(err, syscall.EROFS):
		return issue(AccessDenied)
	default:
		return issue(platformCode(err))
	}
}

func interrupted(ctx context.Context) Issue {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return issue(TimedOut)
	}
	if ctx.Err() != nil {
		return issue(Canceled)
	}
	return Issue{}
}
