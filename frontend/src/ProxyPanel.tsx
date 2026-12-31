import { useLayoutEffect, useState } from 'react'
import type { Page, ProxyState, Result } from './business'
import { Confirm, Facts, yesNo } from './common'
import { ProxyIssue, type Recovery } from './Recovery'
import type { Controller } from './useBusiness'
import { useRead } from './useRead'

const scopes: Record<string, string> = {
  wininet_default: 'Windows · 当前用户的 WinINet 默认连接',
  network_service: 'macOS · 所选网络服务',
  gnome_session: 'Linux · 当前 GNOME 会话',
}
const phases: Record<string, string> = {
  prepared: '已准备', applying: '接管中', active: '活动记录', restoring: '恢复中', conflict: '配置冲突',
}
function Summary({ state: s, preview = false }: { state: ProxyState; preview?: boolean }) {
  const target = s.host && ['127.0.0.1', 'localhost', '::1'].includes(s.host) && s.port &&
    Number.isInteger(s.port) && s.port > 0 && s.port <= 65535 && s.port !== 9095
    ? (s.host === '::1' ? '[::1]' : s.host) + ':' + s.port : '未提供'
  const known = preview || s.active || s.pending || s.manual || s.reversible
  return <div className="stack">
    <strong>{scopes[s.scope] ?? '作用范围待核对'}</strong>
    <Facts rows={[
      ['服务数', s.serviceCount], ['原有手动代理', known ? yesNo(s.manual) : '需预览'],
      ['原有例外', known ? yesNo(s.hasBypass) : '需预览'], ['保留例外', known ? yesNo(s.preserveBypass) : '需预览'],
      ['可恢复', known ? yesNo(s.reversible) : '需预览'], ['回环入口', target],
      ['待处理', yesNo(s.pending)], ['记录阶段', phases[s.phase ?? ''] ?? '无'], ['已确认步骤', s.completed],
    ]} />
  </div>
}

type Preview = { result: Result<ProxyState>; start: number; basis: string; epoch: number }
export function useProxy(model: Controller, recovery: Recovery, page: Page) {
  const { session, visible, desktop, gate } = model
  const { api } = session
  const open = visible && (['home', 'settings', 'diagnostics'].includes(page) || page === 'backup' && model.writeBlocked)
  const version = [page, gate.entry, desktop.proxy?.active, desktop.proxy?.pending, recovery.warning?.code].join('/')
  const status = useRead(session, 'proxy-status', open, api.ProxyStatus, version)
  const mac = status.data?.scope === 'network_service'
  const services = useRead(session, 'proxy-services', mac && status.ready && !status.issue?.code,
    api.ProxyServices, status.result?.requestId)
  const [selected, select] = useState<string[]>([])
  const names = [...new Set(services.data?.filter(Boolean))]
  const chosen = selected.filter(name => names.includes(name))
  const [preview, show] = useState<Preview>()
  const [manualAt, rememberManual] = useState<string>()
  const [message, note] = useState('')
  const node = model.view?.node
  useLayoutEffect(() => {
    select([])
    show(undefined)
    note('')
    rememberManual(undefined)
    return () => session.invalidate('write:preview')
  }, [session, page, open])
  const basis = JSON.stringify([page, open, model.stale, model.writeBlocked, desktop.canOperate, desktop.phase, desktop.coreAlive,
    !!desktop.pending && desktop.pending !== 'refresh', status.result?.requestId, services.result?.requestId,
    model.view?.changed.status, node, chosen, recovery.warning?.code])
  const change = (name: string) => {
    select(chosen.includes(name) ? chosen.filter(n => n !== name) : [...chosen, name].slice(0, 8))
    show(undefined)
    note('服务选择已变化，请重新预览。')
  }
  const valid = preview && preview.basis === basis && preview.epoch === gate.epoch
  const plan = valid ? preview.result : undefined
  const reversible = !!plan?.data?.reversible && !plan.issue.code && !plan.data.pending
  const active = !!(status.ready && !status.issue?.code && status.data?.active && !status.data.pending && !recovery.warning)
  // Dismissing consent doesn't undo the observed external manual settings.
  const manual = !active && !!(status.data?.manual || manualAt === basis)
  const canPreview = open && model.allowed && model.free && status.ready && !!status.data && !status.issue?.code &&
    !active && !status.data.pending && !recovery.warning && node?.running && node.hasProfile &&
    node.state === 'running' && !node.tun && !node.restartNeeded &&
    (!mac || services.ready && !services.issue?.code && chosen.length > 0 && chosen.length <= 8)

  function expire() {
    show(undefined)
    note('预览已失效，请重新预览。')
  }
  useLayoutEffect(() => {
    if (!preview) return
    if (!valid) { expire(); return }
    if (!reversible) return
    const remaining = 30000 - (Date.now() - preview.start)
    if (remaining <= 0 || remaining > 30000) { expire(); return }
    const timer = window.setTimeout(expire, remaining)
    return () => window.clearTimeout(timer)
  }, [preview, valid, reversible])

  async function prepare() {
    if (!canPreview) return
    note('')
    show(undefined)
    const start = Date.now()
    const epoch = gate.epoch + 1
    const result = await session.mutate('preview', (g, q) =>
      mac ? api.ProxyPreviewServices(g, q, chosen) : api.ProxyPreview(g, q))
    if (result) {
      rememberManual(result.data?.manual ? basis : undefined)
      show({ result, start, basis, epoch })
    } else expire()
  }
  async function takeover() {
    if (!preview || !reversible || !canPreview || session.gate().epoch !== preview.epoch ||
        Date.now() < preview.start || Date.now() - preview.start >= 30000) { expire(); return }
    show(undefined)
    rememberManual(undefined)
    const reply = await session.mutate('takeover', api.ProxyTakeover)
    if (!reply) { expire(); return }
    status.adopt(reply.data, reply.issue, reply.requestId)
    note(!reply.issue.code && reply.data?.active && !reply.data.pending ? '接管已回读确认。'
      : '接管未确认。请核对系统实际状态，重新检查后再预览。')
  }
  function refresh() {
    show(undefined)
    note('')
    select([])
    status.refresh()
  }
  return { status, active, manual, names, chosen, mac, services, canPreview, plan, reversible, change, prepare,
    takeover, refresh, message, cancel: () => { show(undefined); note('已取消，接管前请重新预览。') } }
}

export function ProxyPanel({ model, recovery, proxy }: {
  model: Controller; recovery: Recovery; proxy: ReturnType<typeof useProxy>
}) {
  const { status, active, mac, services, chosen, names, plan, reversible, canPreview } = proxy
  const { platform, gate, free, view } = model
  const [confirm, ask] = useState(false)
  useLayoutEffect(() => { ask(false) }, [platform, status.result, recovery.warning?.code])
  const restore = !recovery.warning && (active || status.data?.pending || status.data?.active || model.desktop.proxy?.active ||
    status.issue?.code === 'restore_failed' || status.issue?.code === 'recovery_required')
  return <div className="stack mode">
    <div className="heading"><h3>系统代理</h3>
      <button className="link" disabled={!platform || !free || status.loading} onClick={proxy.refresh}>复查系统代理</button></div>
    <strong>{recovery.warning ? '需要恢复' : !status.ready || status.issue?.code || !status.data ? '接管状态待核对'
      : active ? '已接管' : proxy.manual ? '检测到手动代理' : '本应用未接管'}</strong>
    {status.issue?.code !== recovery.warning?.code && <ProxyIssue issue={status.issue} />}
    {status.data && <details><summary>作用范围与恢复状态</summary><Summary state={status.data} /></details>}
    <p>仅影响遵循系统代理的应用。预览会检查手动代理和绕过例外，无法安全恢复时请人工核对。</p>
    {mac && <>
      <ProxyIssue issue={services.issue} />
      <fieldset className="stack" disabled={!platform || !free || active}>
        <legend>选择网络服务（1 至 8 项）</legend>
        {names.length ? names.map(name => <label className="choice" key={name}>
          <input type="checkbox" checked={chosen.includes(name)} disabled={!chosen.includes(name) && chosen.length >= 8}
            onChange={() => proxy.change(name)} />{name}</label>) : <p>暂无可选服务。</p>}
      </fieldset>
    </>}
    {!active && !recovery.warning && <p className="small">{!view?.node.running ? '请先连接节点并等待运行确认。'
      : view.node.tun ? '请先关闭 TUN 并核对网络恢复。' : view.node.restartNeeded ? '请先重启节点，再核对入口。'
      : '预览有效期为 30 秒，其他写入会使预览失效。'}</p>}
    <div className="row">
      {!active && <button disabled={!canPreview} onClick={proxy.prepare}>预览接管</button>}
      {restore && <button disabled={!platform || !free} onClick={() => ask(true)}>恢复系统代理</button>}
    </div>
    {['preview', 'takeover'].includes(gate.exclusive) && <p role="status">{gate.exclusive === 'preview' ? '正在预览…' : '正在接管并核对…'}</p>}
    {proxy.message && <p role="status">{proxy.message}</p>}
    {!active && !recovery.warning && recovery.message && <p>{recovery.message}</p>}
    {plan && !reversible && <>
      <ProxyIssue issue={plan.issue} />
      {!plan.issue.code && <p>无法确认可恢复性，不能自动接管。请在系统设置中人工核对。</p>}
      {plan.data?.scope && <Summary state={plan.data} preview />}
    </>}
    {plan?.data && reversible && <Confirm title="确认接管系统代理" action="确认接管"
      cancel={proxy.cancel} accept={proxy.takeover} disabled={!canPreview}>
      <Summary state={plan.data} preview />
      {mac && <p>所选网络服务 · {chosen.join('、')}</p>}
      <p>将更改所选范围内的 HTTP 和 HTTPS 代理。现有手动代理可能被替换。恢复后可能直连，已打开的应用可能需要刷新。</p>
      <p>请在预览后 30 秒内确认。更改服务请先取消，再次预览。</p>
    </Confirm>}
    {confirm && restore && <Confirm title="恢复原代理设置" action="确认恢复" cancel={() => ask(false)}
      disabled={!platform || !free} accept={() => { ask(false); void recovery.restore() }}>
      <p>将撤销本应用接管的代理并核对原设置。恢复后应用可能直连。</p>
    </Confirm>}
  </div>
}
