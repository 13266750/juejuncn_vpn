import { useId, useLayoutEffect, useRef, type KeyboardEvent, type ReactNode } from 'react'
import { ArrowDown, ArrowUp, CircleAlert, Radio } from 'lucide-react'
import type { Group, Issue, Node, Profile, Rates } from './business'
import type { Ready } from './useBusiness'

const categories: Record<string, string> = {
  bad_request: '请检查输入', no_profiles: '没有可测节点', not_found: '未找到', group_archived: '已归档',
  not_subscription: '普通组', subscription_group: '请换用普通组', last_group: '最后一组受保护',
  first_update_failed: '首次更新失败', fetch_failed: '下载失败', nothing_imported: '未导入', update_failed: '更新失败',
  partial: '部分失败', busy: '操作占用', pending: '仍在处理', unconfirmed: '结果待核对', stale_generation: '请刷新实例',
  stats_disabled: '统计未开启', forbidden: '权限不足', rejected: '无法建立受信任连接',
  timeout: '等待超时', canceled: '本地等待已结束', api_unreachable: '接口不可达', invalid_response: '响应无效',
  preparing: '准备中', transport: '结果待核对', confirmation_required: '需要确认',
  restart_required: '需要重启节点', restore_failed: '恢复失败', recovery_required: '请先恢复系统代理',
  external_change: '设置已被外部改写', read_failed: '读取失败', readback_failed: '未能核对结果',
  write_failed: '写入未完成', invalid_target: '请核对混合入口与服务', already_owned: '更换入口前请先恢复',
  policy_locked: '系统策略已锁定', pac_configured: '已配置 PAC', irreversible_state: '无法无损恢复现有配置',
  auto_detect_or_auth_unsupported: '不支持自动发现或认证代理', no_session: '桌面会话不可用',
  unsupported_platform: '当前平台不支持此操作', record_failed: '恢复记录不可用', record_corrupt: '恢复记录损坏',
  needs_privileges: '需要系统授权', tun_conflict: '隧道资源已被占用', tun_capability_unknown: '等待核心自检',
  tun_unavailable: '隧道未能恢复', kill_switch_failed: '断网保护失败', mixed_inbound_disabled: '混合入口未开启',
  invalid_executable: '程序位置无效', register_failed: '登记失败', unregister_failed: '取消登记失败',
  backup_failed: '备份构建或校验失败', backup_write_failed: '请核对新文件名、空间、目录权限与占用',
  backup_cleanup_unconfirmed: '清理结果未确认', archive_too_large: '归档超过 1 GiB，请拆分备份或重新选择',
  archive_invalid: '归档不符合要求、损坏或不兼容', upload_failed: '上传未完成，请检查源文件',
  bad_offset: '分块位置不符，请核对原文件', inspect_failed: '归档检查失败，无法应用',
  apply_failed: '应用失败，请核对现有数据', restore_not_ready: '请复查归档或重新选择',
  restore_already_applied: '不能撤销或重复应用，请等待重启', part_unavailable: '归档缺少所选部件，请重新选择',
}
export function Notice({ issue, title }: { issue?: Issue; title?: string }) {
  if (!issue?.code) return null
  const quiet = ['preparing', 'pending', 'confirmation_required'].includes(issue.code)
  const kind = issue.code === 'not_found' && issue.detail === 'object_missing' ? '对象已不存在'
    : issue.code === 'not_found' && issue.detail === 'endpoint_unavailable' ? '接口不可用'
    : issue.code === 'needs_privileges' && issue.detail === 'tun_capability_unknown' ? categories.tun_capability_unknown
    : categories[issue.code] ?? '请核对状态'
  return <div className="alert" role={quiet ? 'status' : 'alert'}><CircleAlert aria-hidden />
    <div><strong>{title && title + ' · '}{kind}</strong>
      {issue.hint && issue.hint !== kind && <div>{issue.hint}</div>}
      <code>{issue.code}{issue.detail && ' · ' + issue.detail}{issue.status > 0 && ' · ' + issue.status}
        {issue.cause && ' · 原因 ' + issue.cause}</code>
      {issue.retry && <div>请核对状态后手动重试。</div>}
    </div>
  </div>
}

// Keep the native cancel path, including any pending-operation guard, on
// hosts where the fallback open attribute does not handle Escape or Tab.
export function dialogFallback(event: KeyboardEvent<HTMLDialogElement>) {
  const dialog = event.currentTarget
  if (typeof dialog.showModal === 'function' || event.nativeEvent.isComposing) return
  if (event.key === 'Escape') {
    event.preventDefault()
    dialog.dispatchEvent(new Event('cancel', { cancelable: true }))
  } else if (event.key === 'Tab') {
    const buttons = dialog.querySelectorAll<HTMLButtonElement>('button:enabled')
    const first = buttons.item(0)
    const last = buttons.item(buttons.length - 1)
    if (document.activeElement === (event.shiftKey ? first : last)) {
      event.preventDefault()
      const target = event.shiftKey ? last : first
      target?.focus()
    }
  }
}

export function Confirm({ title, action, children, cancel, accept, disabled }: {
  title: string; action: string; children: ReactNode; cancel: () => void; accept: () => void; disabled?: boolean
}) {
  const id = useId()
  const dialog = useRef<HTMLDialogElement>(null)
  const back = useRef<HTMLButtonElement>(null)
  useLayoutEffect(() => {
    const previous = document.activeElement
    const el = dialog.current!
    if (el.showModal) el.showModal()
    else el.open = true
    back.current?.focus()
    return () => {
      el.close?.()
      if (previous instanceof HTMLElement && previous.isConnected) previous.focus()
    }
  }, [])
  return <dialog ref={dialog} aria-modal="true" aria-labelledby={id} aria-describedby={id + '-body'} onKeyDown={dialogFallback}
    onCancel={e => { e.preventDefault(); cancel() }}>
    <div className="stack">
      <h2 id={id}>{title}</h2>
      <div className="stack" id={id + '-body'}>{children}</div>
      <div className="row">
        <button ref={back} onClick={cancel}>取消</button>
        <button className="danger" disabled={disabled} onClick={accept}>{action}</button>
      </div>
    </div>
  </dialog>
}

export const yesNo = (value: boolean) => value ? '是' : '否'
export function Facts({ rows }: { rows: [string, ReactNode][] }) {
  return <dl className="facts-grid">{rows.map(([label, value]) =>
    <div key={label}><dt>{label}</dt><dd>{value}</dd></div>)}</dl>
}

export const groupName = (groups: Group[] | null, id: number) =>
  groups?.find(g => g.id === id)?.name || (id < 0 ? '未分组' : '组 #' + id)
export const profileName = (profiles: Profile[] | null, id: number) =>
  profiles?.find(p => p.id === id)?.name || '节点 #' + id
export const route = (id: number) => id === -1 ? '跟随全局' : '路由 #' + id
const states: Record<string, string> = { idle: '空闲', connecting: '连接中', running: '运行中', stopping: '断开中' }
export function nodeLabel(node: Node) {
  return (states[node.state] ?? '待核对') + (node.hasProfile ? ' · 节点 #' + node.profileId : ' · 无当前节点')
}

const latency: Record<string, string> = {
  untested: '未测试', failed: '测试失败', request_failed: '请求失败', unavailable: '不可用',
}
export function Latency({ item }: { item: Profile }) {
  const measured = item.latencyState === 'measured' && item.latencyMs > 0
  return <span className={measured ? 'ok' : 'small'}>{measured ? item.latencyMs + ' ms' : latency[item.latencyState] ?? '不可用'}</span>
}
const clock = new Intl.DateTimeFormat('zh-CN', {
  month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', second: '2-digit', hour12: false,
})
export const milliseconds = (value: number) => value > 0 && Number.isFinite(new Date(value).valueOf()) ? clock.format(value) : '未知'
export const seconds = (value: number) => milliseconds(value * 1000)
const decimals = new Intl.NumberFormat('zh-CN', { maximumFractionDigits: 2 })
export function bytes(value: number) {
  const scale = Math.min(5, Math.floor(Math.log2(Math.max(1, value)) / 10))
  return decimals.format(value / 1024 ** scale) + ' ' + ['B', 'KiB', 'MiB', 'GiB', 'TiB', 'PiB'][scale]
}
export function rate(value: number) {
  return value.toLocaleString('zh-CN') + ' B/s'
}
function Channel({ title, rates }: { title: string; rates: Rates }) {
  return <section className="channel"><h3>{title}</h3>
    <div><span><ArrowUp aria-hidden />上行</span><strong>{rate(rates.upBytesPerSec)}</strong></div>
    <div><span><ArrowDown aria-hidden />下行</span><strong>{rate(rates.downBytesPerSec)}</strong></div>
  </section>
}
export function Speeds({ model }: { model: Ready }) {
  const frame = model.view.sample
  const live = frame?.live
  return <section className="panel block">
    <div className="heading"><h2><Radio aria-hidden />实时速率</h2>
      {frame && <div className="row small">{seconds(live?.sampledAtSec ?? frame.atSec)}
        {model.sampleStale && <span className="stale">采样可能陈旧</span>}</div>}</div>
    <Notice issue={frame?.liveIssue} />
    {live ? <>
      <div className="channels"><Channel title="代理" rates={live.proxy} /><Channel title="直连" rates={live.direct} /></div>
      {!frame?.liveIssue.code && [live.proxy, live.direct].every(r => !r.upBytesPerSec && !r.downBytesPerSec) &&
        <p>本次采样没有流量。</p>}
    </> : !frame?.liveIssue.code && <p>正在等待速率采样…</p>}
  </section>
}
