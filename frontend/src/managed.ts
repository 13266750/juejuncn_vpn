import type { ManagedRequest, ManagedResult, RuntimeView } from '../bindings/github.com/13266750/juejuncn_vpn/internal/host/models'
export type * from '../bindings/github.com/13266750/juejuncn_vpn/internal/host/models'

// Only the desktop entry point loads Wails. Tests inject the same signatures.
export const loadManaged = () => import('../bindings/github.com/13266750/juejuncn_vpn/internal/host/managedservice')
type Bindings = Awaited<ReturnType<typeof loadManaged>>
export type ManagedAPI = {
  [K in keyof Bindings]: (...args: Parameters<Bindings[K]>) => Promise<Awaited<ReturnType<Bindings[K]>>>
}
export type Call<T> = (api: ManagedAPI, r: ManagedRequest) => Promise<ManagedResult<T>>
export type Page = 'home' | 'profiles' | 'groups' | 'routes' | 'tests' | 'traffic' | 'logs' | 'diagnostics' | 'settings' | 'cores' | 'backup'
export type TestTarget = { generation: string; runningRevision: number; profileId: string; nodeId: string }
export type Go = (page: Page, target?: TestTarget) => void
export const kinds = ['sing-box', 'xray', 'mihomo'] as const
export const core = (kind: string) => kind === 'sing-box' ? 'sing-box' : kind === 'xray' ? 'Xray' : kind === 'mihomo' ? 'mihomo' : '未确认'
export const version = (v: string) => /^\d{1,9}\.\d{1,9}\.\d{1,9}$/.test(v) ? v : '版本未知'
export const compatible = (mask: number) => !Number.isInteger(mask) || mask < 0 || mask >= (1 << kinds.length)
  ? '兼容性未知' : kinds.filter((_, i) => mask & (1 << i)).map(core).join(' / ') || '无兼容内核'
export const localName = (name: string, kind: '节点' | '配置' | '分组' | '来源') =>
  name?.startsWith(kind + ' ') && /^\d{1,6}$/.test(name.slice(kind.length + 1)) ? name : kind + '（编号未知）'
export const protocol = (name: string) =>
  ['vmess', 'vless', 'trojan', 'shadowsocks', 'hysteria2', 'hysteria', 'anytls', 'tuic', 'wireguard'].includes(name) ? name : '协议未知'
export const supportsTCP = (name: string) => ['vmess', 'vless', 'trojan', 'shadowsocks', 'anytls'].includes(name)
export const decimal = (value: string, unit: string) =>
  typeof value === 'string' && /^\d{1,24}$/.test(value) ? BigInt(value).toLocaleString('zh-CN') + unit : '未知'
export const bytes = (value: string) => decimal(value, ' B')
export const timestamp = (s: string) => Date.parse(s) > 0 ? new Date(s).toLocaleString('zh-CN', { hour12: false }) : '时间未知'
export const port = (n: number) => Number.isInteger(n) && n >= 1024 && n <= 65535
export const ready = (v: RuntimeView) => v.phase === 'ready' && !v.stale && !v.closed && !recovery(v) &&
  v.host === '127.0.0.1' && port(v.http) && port(v.socks)
export const idle = (v: RuntimeView) => v.phase === 'stopped' || v.phase === 'failed'
export const recovery = (v: RuntimeView) => !!(v.recovery.code || v.proxyWarning.code || v.tunWarning.code || v.phase === 'recovery_required')
export const privateInput = { autoComplete: 'off', spellCheck: false, autoCorrect: 'off', autoCapitalize: 'none' } as const

const phases: Record<string, string> = {
  stopped: '已停止', preparing: '准备中', checking: '检查中', starting: '启动中', probing: '核验入口',
  ready: '运行中', stopping: '停止中', failed: '运行失败', recovery_required: '待恢复',
}
export const phaseName = (value: string) => Object.hasOwn(phases, value) ? phases[value] : '状态未知'
export const phase = (v: RuntimeView) => v.closed ? '已关闭' : recovery(v) ? '待恢复'
  : v.phase === 'ready' && !ready(v) ? '入口待核对' : phaseName(v.phase)

// Only fixed, local copy can be presented. Do not render exception strings,
// arbitrary issue codes, host-provided hints or unfiltered detail fields.
const hints: Record<string, string> = {
  transport: '无法读取桌面宿主状态。请重试并核对操作结果。', unavailable: '此功能暂不可用。',
  invalid_response: '回执不完整，请刷新核对。', busy: '其他操作正在进行，请稍后重试。',
  stale_generation: '运行实例已变化，请核对最新状态。', revision_conflict: '修订已变化，请重新核对。',
  preview_expired: '预览已失效，请重新预览。', canceled: '操作已取消，请核对最终状态。',
  backup_invalid: '备份的版本、内容或校验和无效，请重新选择 .jvbackup 文件。',
  backup_passphrase: '请选择“用口令恢复”，核对口令和备份文件。',
  backup_changed: '备份已变化，请重新选择并预览。', backup_protection: '本机保护不可用，请核对 Windows 设备和账户。',
  backup_path: '请选择应用目录外的本地文件，导出时请使用新文件名。',
  restore_blocked: '请先停止内核、恢复系统代理并完成 TUN 清理。', restore_reverted: '恢复校验失败，已回退到原修订。',
  credentials_missing: '脱敏备份未包含连接信息，请重新导入来源或配置。',
  source_timeout: '订阅请求超时，请稍后重试。', source_unavailable: '未能获取订阅正文，请检查地址和网络。',
  source_address: '订阅地址或解析结果不符合公网访问要求。', source_tls: '订阅服务器证书验证失败。',
  source_redirect: '已阻止订阅重定向，请使用最终 HTTPS 地址。',
  source_status: '订阅服务器未返回成功响应，请检查订阅是否有效。',
  source_conflict: '来源仍被引用、重复或无法合并，请核对来源和分组。',
  invalid_reference: '节点、分组或规则引用已失效，请重新选择。', format_required: '请明确选择来源格式。',
  unsupported_field: '含不支持的字段或格式，请检查导入内容。', unsafe_input: '输入未通过安全检查。',
  input_limit: '输入超出限制。', catalog_limit: '配置或节点数量超出限制。', udp_unavailable: '缺少所需的 UDP 能力。',
  invalid_listener: '入口端口冲突或超出范围。', engine_conflict: '格式锁、节点或规则需要不同内核。',
  version_unverified: '版本未获验证，请选择已审批版本。', stats_unavailable: '观测不可用，将按基础能力运行。',
  test_unsupported: '当前节点不支持 TCP 建连，请核对运行计划。', unsafe_address: '目标地址不符合测试条件。',
  resolve_failed: '域名解析失败。', connect_failed: 'TCP 建连失败。', tls_failed: 'TLS 验证失败。',
  proxy_failed: '当前入口请求失败。', response_limit: '响应超出限制。', response_failed: '响应读取失败。',
  unexpected_response: '固定目标返回了非预期响应。',
  external_proxy: '检测到外部代理，请先核对系统设置。', external_change: '检测到外部改动，已停止写入，请手动核对。',
  tun_unavailable: 'TUN 需要正在运行的兼容 sing-box。', tun_unverified: '当前版本未通过 TUN 审批。',
  tun_permission: '启用 TUN 需要管理员权限。', tun_driver_missing: '无法确认 TUN 驱动已就绪。',
  tun_unprotected: '无法确认程序、依赖和运行输入受保护。',
  tun_baseline_unknown: '无法确认默认网卡、路由或 DNS 基线。',
  tun_owner_unknown: '无法确认 TUN 网卡、路由和 DNS 的归属。',
  tun_conflict: '网卡、路由、DNS 或端口冲突。', tun_proxy_active: '请先恢复系统代理。',
  tun_active: '请先关闭 TUN 并核对清理结果。', tun_cleanup_pending: 'TUN 清理未确认，请先停核并核对清理。',
  unsafe_path: '存储位置不安全。', secure_storage_unavailable: '安全存储不可用。', storage_unavailable: '本地存储不可用，请检查权限。',
  commit_unconfirmed: '提交结果未确认，请保留现场并核对恢复记录。', apply_interrupted: '上次应用中断，请重新预览。',
  rollback_failed: '回退失败，旧入口未恢复，请检查版本和端口。', invalid_plan: '计划已失效，请重新预览。',
  integrity_failed: '完整性检查失败。', version_mismatch: '核心版本核验失败。', version_timeout: '版本检查超时。',
  config_invalid: '配置无效，请检查格式和内容。', check_timeout: '配置检查超时。', job_failed: '无法建立受管任务。',
  launch_failed: '启动失败，请检查版本和端口。', port_in_use: '监听端口已被占用。', listener_missing: '未发现预期入口。',
  owner_unknown: '入口归属无法确认。', listener_replaced: '入口已被替换。', unexpected_listener: '检测到计划外监听。',
  protocol_failed: '入口协议核验失败。', probe_timeout: '入口核验超时。', process_exited: '核心意外退出。',
  stop_timeout: '停止超时，请复查运行状态。', proxy_recovery_required: '请先恢复系统代理。', cleanup_pending: '运行资源等待清理。',
  policy_locked: '管理策略禁止修改系统代理，请联系管理员。', pac_configured: '已配置自动代理脚本（PAC），请核对系统设置。',
  auto_detect_or_auth_unsupported: '无法接管自动发现或认证代理。', irreversible_state: '无法完整恢复原设置。',
  no_session: '当前桌面会话不可用。', invalid_target: '请核对入口和所选服务。', read_failed: '读取系统设置失败。',
  write_failed: '写入系统设置失败。', readback_failed: '系统设置回读不一致。', restore_failed: '系统代理恢复失败，请保留记录并重试。',
  record_corrupt: '代理恢复记录异常，请手动核对。', record_failed: '无法安全访问代理恢复记录。', already_owned: '已存在接管目标。',
  recovery_required: '尚有未确认的恢复操作。', unsupported_platform: '此平台暂不支持该操作。',
  digest_unavailable: '缺少可信摘要，禁止安装。', selection_blocked: '请先停止内核并完成恢复。',
  invalid_tag: '版本标签无效，请重新获取。', unsupported_version: '不支持此版本。', asset_unavailable: '缺少匹配的官方安装包。',
  github_rate_limited: '官方查询频率受限，请稍后重试。', github_unavailable: '官方版本服务暂不可用。',
  invalid_release: '发行信息无效。', unsafe_redirect: '已阻止不安全的重定向。', size_mismatch: '下载大小不符。',
  digest_mismatch: '下载校验失败。', archive_too_large: '安装包过大。', archive_invalid: '安装包无效。',
  archive_unsafe: '安装包未通过安全检查。', wrong_binary: '核心程序不匹配。', access_denied: '访问被拒绝。',
  disk_full: '可用空间不足。', file_in_use: '文件正在使用。', storage_failed: '写入本地存储失败。', cleanup_failed: '清理未完成。',
  state_invalid: '清单状态异常。', not_installed: '尚未安装核心。', install_invalid: '安装未通过核验。',
  active_invalid: '已选版本不可用。', conflict: '当前状态冲突，请刷新核对。', timeout: '操作超时，请核对结果。',
}
export function explain(code: string, status = 0) {
  if (!Object.hasOwn(hints, code)) return '操作未完成，请刷新核对。'
  const http = (code === 'source_status' || code === 'source_redirect') && Number.isInteger(status) && status >= 100 && status <= 599
  return hints[code] + ' · ' + code + (http ? ' · HTTP ' + status : '')
}
export const requiresReadback = (code: string) =>
  ['busy', 'stale_generation', 'revision_conflict', 'preview_expired', 'proxy_recovery_required', 'tun_cleanup_pending'].includes(code)

let sequence = 0
export function request(v: RuntimeView): ManagedRequest {
  sequence = sequence === Number.MAX_SAFE_INTEGER ? 1 : sequence + 1
  return { generation: v.generation, expectedRevision: v.revision, requestId: sequence }
}
