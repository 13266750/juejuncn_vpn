package host

import (
	"errors"

	"github.com/13266750/juejuncn_vpn/internal/catalog"
	"github.com/13266750/juejuncn_vpn/internal/engine"
	"github.com/13266750/juejuncn_vpn/internal/local"
)

type Issue struct {
	Code         string `json:"code"`
	Detail       string `json:"detail"`
	Status       int    `json:"status"`
	Retryable    bool   `json:"retryable"`
	Hint         string `json:"hint"`
	Cause        string `json:"cause,omitempty"`
	OpenSettings bool   `json:"openSettings,omitempty"`
	ConfirmExit  bool   `json:"confirmExit,omitempty"`
}

// Only fixed codes and local text leave the managed boundary. In particular
// never forward a parser field, URL, hook error or backend diagnostic.
func managedIssue(code string) Issue {
	p := Issue{Code: code}
	switch code {
	case "":
	case "busy", "stale_generation", "revision_conflict", "preview_expired":
		p.Hint = "状态已变化或预览已失效，请刷新后重新确认。"
	case "canceled":
		p.Hint = "操作已取消，请回读当前状态。"
	case "backup_invalid":
		p.Hint = "归档格式、版本、内容或校验和无效，请重新选择备份。"
	case "backup_changed":
		p.Hint = "归档已变化，请重新选择并预览。"
	case "backup_protection":
		p.Hint = "本机保护不可用，请核对 Windows 设备和账户。"
	case "backup_passphrase":
		p.Hint = "请使用口令恢复，核对口令和备份文件。"
	case "backup_path":
		p.Hint = "请选择应用目录外的本地文件，导出时请使用新文件名。"
	case "restore_blocked":
		p.Hint = "请先停止内核、恢复系统代理并完成 TUN 清理。"
	case "restore_reverted":
		p.Hint = "恢复校验失败，已回退到原修订。"
	case "credentials_missing":
		p.Hint = "脱敏备份未包含连接信息，请重新导入来源或配置。"
	case "source_address":
		p.Hint = "订阅地址或解析结果不符合公网访问要求。"
	case "source_tls":
		p.Hint = "订阅服务器证书验证失败。"
	case "source_redirect":
		p.Hint = "已阻止订阅重定向，请使用最终 HTTPS 地址。"
	case "source_status":
		p.Hint = "订阅服务器未返回成功响应，请检查订阅是否有效。"
	case "source_timeout", "source_unavailable":
		p.Hint, p.Retryable = "暂时无法获取来源，已保留原修订，请稍后重试。", true
	case "source_conflict":
		p.Hint = "来源重复或分组、规则无法安全合并，请拆分配置或明确只导入节点。"
	case "invalid_reference":
		p.Hint = "所选节点或规则目标已失效，请重新选择后再更新。"
	case "unsupported_field", "format_required", "udp_unavailable", "invalid_listener":
		p.Hint = "字段、格式、网络能力或入口设置不受支持，请调整后重新预览。"
	case "unsafe_input", "input_limit", "catalog_limit":
		p.Hint = "输入未通过安全或容量检查，已保留原修订。"
	case "engine_conflict":
		p.Hint = "来源格式、所选节点与规则需要不同内核，请调整选择。"
	case "version_unverified":
		p.Hint = "请安装并选择已验证所需能力的内核版本。"
	case "stats_unavailable":
		p.Hint = "当前统计不可用，请检查观测授权和版本能力。"
	case "external_proxy":
		p.Hint = "检测到外部代理，已停止接管。请先在系统设置中核对。"
		p.OpenSettings = true
	case "tun_unavailable":
		p.Hint = "当前模式不提供 TUN，请切换到兼容的 sing-box 配置。"
	case "tun_unverified":
		p.Hint = "当前 sing-box 版本未通过 TUN 验证，请保持手动接入。"
	case "tun_permission":
		p.Hint = "开启 TUN 需要管理员权限，请自行以管理员身份运行受保护的程序。"
	case "tun_driver_missing":
		p.Hint = "无法确认 TUN 驱动已就绪。"
	case "tun_unprotected":
		p.Hint = "无法确认程序、依赖和运行输入受保护。"
	case "tun_baseline_unknown":
		p.Hint = "无法确认默认网卡、路由或 DNS 基线。"
	case "tun_owner_unknown":
		p.Hint = "无法确认 TUN 网卡、路由和 DNS 的归属。"
	case "tun_conflict":
		p.Hint = "默认网卡、隧道、路由、DNS 或监听存在冲突，请核对网络设置。"
	case "tun_proxy_active":
		p.Hint = "请先恢复本应用接管的系统代理，再开启 TUN。"
	case "tun_active":
		p.Hint = "请先关闭 TUN 并确认清理完成，再切换配置或接管系统代理。"
	case "tun_cleanup_pending":
		p.Hint = "TUN 清理未确认，请核对网卡、路由和 DNS 后重新检查清理。"
		p.OpenSettings = true
	case "test_unsupported":
		p.Hint = "请从当前运行计划选择支持 TCP 的节点，或验证当前策略路径。"
	case "unsafe_path", "secure_storage_unavailable", "storage_unavailable":
		p.Hint = "私有存储不可用，请检查目录和权限。"
	case "commit_unconfirmed":
		p.Hint = "无法确认提交结果，请保留现场并检查恢复记录。"
	case "apply_interrupted":
		p.Hint = "上次应用未提交，已保留原成功修订，请重新预览。"
	case "rollback_failed":
		p.Hint = "新配置未生效，旧入口未恢复，请检查版本和端口并手动恢复。"
	case "invalid_plan", "integrity_failed", "version_mismatch", "version_timeout",
		"config_invalid", "check_timeout", "job_failed", "launch_failed", "port_in_use",
		"listener_missing", "owner_unknown", "listener_replaced", "unexpected_listener",
		"protocol_failed", "probe_timeout", "process_exited", "stop_timeout",
		"proxy_recovery_required", "cleanup_pending":
		p.Hint = (engine.Problem{Code: engine.Code(code)}).Hint()
		p.Retryable = code == "port_in_use" || code == "probe_timeout" || code == "version_timeout" || code == "check_timeout"
	default:
		return managedIssue("config_invalid")
	}
	return p
}

func managedStorageIssue(err error) Issue {
	switch {
	case err == nil:
		return Issue{}
	case errors.Is(err, catalog.ErrConflict):
		return managedIssue("revision_conflict")
	case errors.Is(err, catalog.ErrUncertain):
		return managedIssue("commit_unconfirmed")
	case errors.Is(err, catalog.ErrProtection):
		return managedIssue("secure_storage_unavailable")
	case errors.Is(err, catalog.ErrLimit):
		return managedIssue("catalog_limit")
	case errors.Is(err, catalog.ErrIntegrity):
		return managedIssue("integrity_failed")
	case errors.Is(err, local.ErrUnsafe):
		return managedIssue("unsafe_path")
	case errors.Is(err, local.ErrLocked):
		return managedIssue("busy")
	default:
		return managedIssue("storage_unavailable")
	}
}
