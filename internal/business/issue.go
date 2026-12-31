package business

import (
	"context"
	"errors"

	"github.com/13266750/juejuncn_vpn/internal/sidecar"
	throne "github.com/throneproj/Throne-api"
)

// Issue is safe to bind. An empty code means the call succeeded. Job.State
// still determines whether the remote test has finished.
type Issue struct {
	Code      sidecar.Code `json:"code"`
	Detail    sidecar.Code `json:"detail,omitempty"`
	Status    int          `json:"status,omitempty"`
	Retryable bool         `json:"retryable"`
	Hint      string       `json:"hint"`
}

const (
	Pending                  sidecar.Code = "pending"
	Partial                  sidecar.Code = "partial"
	Confirm                  sidecar.Code = "confirmation_required"
	InvalidResponse          sidecar.Code = "invalid_response"
	FirstUpdateFailed        sidecar.Code = "first_update_failed"
	UpdateFailed             sidecar.Code = "update_failed"
	Unconfirmed              sidecar.Code = "unconfirmed"
	TunUnknown               sidecar.Code = "tun_capability_unknown"
	TunUnavailable           sidecar.Code = throne.DegradedTunUnavailable
	KillSwitchFailed         sidecar.Code = throne.DegradedKillSwitchFailed
	BackupFailed             sidecar.Code = "backup_failed"
	BackupWriteFailed        sidecar.Code = "backup_write_failed"
	BackupCleanupUnconfirmed sidecar.Code = "backup_cleanup_unconfirmed"
	ArchiveTooLarge          sidecar.Code = "archive_too_large"
	ArchiveInvalid           sidecar.Code = "archive_invalid"
	UploadFailed             sidecar.Code = "upload_failed"
	InspectFailed            sidecar.Code = "inspect_failed"
	ApplyFailed              sidecar.Code = "apply_failed"
	RestoreNotReady          sidecar.Code = "restore_not_ready"
	RestoreAlreadyApplied    sidecar.Code = "restore_already_applied"
	PartUnavailable          sidecar.Code = "part_unavailable"
	BadOffset                sidecar.Code = throne.CodeBadOffset
)

const restoreConfirmation = "请先备份现有数据。确认替换所选部分后，当前连接可能断开，Throne 将重启。"

var hints = map[sidecar.Code]string{
	BackupFailed:                      "备份构建、下载或校验未完成，请删除临时文件并检查连接和备份范围。",
	BackupWriteFailed:                 "备份写入未完成，请删除临时文件并检查磁盘空间和写入权限。",
	BackupCleanupUnconfirmed:          "备份已校验，未能确认服务端临时副本已清理。临时副本闲置十分钟后过期。",
	ArchiveTooLarge:                   "恢复归档不能超过 1 GiB，请重新选择文件或分开备份。",
	ArchiveInvalid:                    "归档损坏、不兼容或包含受限配置，请核对可信来源，必要时使用上游桌面端处理。",
	UploadFailed:                      "无法完整读取归档，请检查所选文件并丢弃未完成的上传。",
	InspectFailed:                     "归档检查未通过，无法应用。请丢弃上传并核对归档版本和来源。",
	ApplyFailed:                       "上游报告恢复失败，请先核对现有数据和运行状态，勿重复提交。",
	RestoreNotReady:                   "没有本次会话已检查的可用归档，请核对上传状态或重新选择文件。",
	RestoreAlreadyApplied:             "上游已替换数据，无法通过取消上传撤销。请等待重启并核对新数据。",
	PartUnavailable:                   "归档不含所选部分，请根据最新检查结果重新选择。",
	BadOffset:                         "归档分块位置不一致，请丢弃本次上传并重新核对文件。",
	Pending:                           "操作仍在进行，请等待事件或刷新核对，不要重复提交。",
	Partial:                           "部分操作未完成，请核对逐项结果和最新列表，勿整批重试。",
	Confirm:                           "请核对将删除的配置。可能停止运行节点、影响关联路由或需要重启节点。",
	FirstUpdateFailed:                 "分组已创建，首次更新失败。请对现有组重试更新。",
	UpdateFailed:                      "该订阅更新失败，请检查订阅来源后重试更新。",
	Unconfirmed:                       "无法确认最终结果，请先刷新核对，勿重复提交。",
	InvalidResponse:                   "返回数据不完整，请核对版本并刷新。",
	sidecar.Canceled:                  "已取消本地等待，远端操作可能继续。请刷新核对。",
	sidecar.TimedOut:                  "本地等待已超时，远端操作可能继续。请刷新核对。",
	sidecar.Unreachable:               "管理连接中断，请先核对状态，勿重复提交。",
	sidecar.Busy:                      "另一项操作正在进行，请查看当前状态并等待。",
	sidecar.Refused:                   "无法建立受信任连接，请检查身份、权限与版本。",
	sidecar.Forbidden:                 "当前实例不允许此操作，请检查权限。",
	throne.CodeBadRequest:             "请检查输入和所选范围。",
	throne.CodeNotFound:               "对象已不存在或当前版本缺少该接口，请刷新列表并核对版本。",
	throne.CodeNoProfiles:             "所选范围没有可用配置，请重新选择。",
	throne.CodeGroupArchived:          "分组已归档，请选择其他分组。",
	throne.CodeSubscriptionGroup:      "一次性导入仅支持普通组。",
	throne.CodeNotSubscription:        "普通组没有可更新的订阅。",
	throne.CodeLastGroup:              "必须至少保留一个分组。",
	throne.CodeNothingImported:        "没有导入可用配置，请核对内容和格式。",
	throne.CodeFetchFailed:            "下载失败，请检查来源与网络。",
	throne.CodeStatsDisabled:          "统计未开启，请检查统计设置。",
	throne.CodeSuperseded:             "已有更新的操作或状态，请以最新回读为准。",
	throne.CodeEditing:                "该对象正在编辑，请关闭编辑后再试。",
	throne.CodeGeoAssetsMissing:       "缺少地理数据文件，请核对清单后确认是否补齐。",
	sidecar.Conflict:                  "操作与当前状态冲突，请刷新后核对占用情况。",
	sidecar.NeedsPrivileges:           "隧道需要系统授权，请检查核心权限和服务安装状态。",
	TunUnknown:                        "核心尚未确认隧道能力，请等待自检完成后重新检查。",
	TunUnavailable:                    "隧道未能恢复，请检查权限与占用，或明确关闭隧道后再连接。",
	KillSwitchFailed:                  "断网保护未生效，请保持阻断并检查保护权限和配置。",
	throne.CodeStrictRouteUnavailable: "无法启用严格路由，请检查系统支持和权限。",
	throne.CodeSystemProxyUnsupported: "当前实例不支持设置系统代理，请检查桌面接管状态。",
	throne.CodeMixedInboundDisabled:   "本地混合入口未开启，请检查入口设置。",
	throne.CodeInvalidRoute:           "路由配置无效，请检查规则和上游版本。",
	throne.CodeKillSwitchInactive:     "保护未生效，已阻止连接，请检查保护设置。",
	throne.CodeKillSwitchBlocked:      "保护策略阻止了连接，请检查保护设置。",
	throne.CodeTunConflict:            "隧道资源已被占用，请检查其他隧道、网卡和域名解析端口。",
	throne.CodeTunFailed:              "无法配置隧道，请检查权限与运行环境。",
	throne.CodeBuildFailed:            "无法构建节点配置，请检查配置。",
	throne.CodeStartFailed:            "核心未能启动该配置，请检查配置。",
	throne.CodeInternal:               "上游处理失败，请核对最新状态，勿整批重试。",
}

func problem(p sidecar.Problem) Issue {
	hint, ok := hints[p.Code]
	if !ok {
		hint = p.Hint()
	}
	return Issue{Code: p.Code, Detail: p.Detail, Status: p.Status, Retryable: p.Retryable, Hint: hint}
}
func issue(code sidecar.Code) Issue { return problem(sidecar.Problem{Code: code}) }

// LocalHint derives a presentation hint from known codes. Preserve the
// more specific setting and object checks without echoing arbitrary text.
func (p Issue) LocalHint() string {
	switch {
	case p.Code == Confirm && p.Hint == restoreConfirmation:
		return restoreConfirmation
	case p.Code == sidecar.NeedsPrivileges && p.Detail == TunUnknown:
		return hints[TunUnknown]
	case p.Code == throne.CodeBadRequest && p.Hint == badSettings().Hint:
		return badSettings().Hint
	case p.Code == throne.CodeNotFound && (p.Detail == "object_missing" || p.Detail == "endpoint_unavailable"):
		return notFound(p, p.Detail == "endpoint_unavailable", Issue{}).Hint
	}
	return issue(p.Code).Hint
}

// A 404 alone cannot distinguish a missing object from an unavailable
// endpoint. Keep the SDK code and add only the evidence from a list read.
func notFound(p Issue, listed bool, readback Issue) Issue {
	if readback.Code == sidecar.StaleGeneration || readback.Code == throne.CodeSuperseded {
		return readback
	}
	if readback.Code != "" {
		return p
	}
	if listed {
		p.Detail = "endpoint_unavailable"
		p.Hint = "列表仍有此项，但该接口不可用。请核对版本后刷新。"
	} else {
		p.Detail = "object_missing"
		p.Hint = "最新列表已没有此项，请重新选择。"
	}
	return p
}

func normalize(err error) Issue {
	if err == nil {
		return Issue{}
	}
	p := sidecar.Normalize(err)
	var api *throne.APIError
	if errors.As(err, &api) && p.Code != sidecar.Refused && p.Code != sidecar.Forbidden {
		switch code := throne.ErrorCode(err); code {
		case throne.CodeTooLarge:
			p.Code = ArchiveTooLarge
		case throne.CodeChecksumMismatch, throne.CodeInvalidArchive:
			p.Code = ArchiveInvalid
		case throne.CodeIncomplete:
			p.Code = RestoreNotReady
		case throne.CodeBadOffset:
			p.Code = BadOffset
		case throne.CodeBadRequest, throne.CodeNotFound, throne.CodeNoProfiles, throne.CodeGroupArchived,
			throne.CodeSubscriptionGroup, throne.CodeNotSubscription, throne.CodeLastGroup, throne.CodeNothingImported,
			throne.CodeFetchFailed, throne.CodeStatsDisabled, throne.CodeSuperseded, throne.CodeEditing,
			throne.CodeGeoAssetsMissing, throne.CodeKillSwitchInactive, throne.CodeKillSwitchBlocked,
			throne.CodeTunConflict, throne.CodeTunFailed, throne.CodeBuildFailed, throne.CodeStartFailed, throne.CodeInternal,
			throne.CodeStrictRouteUnavailable, throne.CodeSystemProxyUnsupported, throne.CodeMixedInboundDisabled,
			throne.CodeInvalidRoute, throne.DegradedKillSwitchFailed, throne.DegradedTunUnavailable:
			p.Code = sidecar.Code(code)
		default:
			// Some servers only return a status for an invalid range.
			if p.Status == 416 {
				p.Code = BadOffset
			}
		}
	}
	return problem(p)
}

func localIssue(ctx context.Context) Issue { return normalize(ctx.Err()) }
