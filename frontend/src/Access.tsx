import { useLayoutEffect, useState } from 'react'
import { Network } from 'lucide-react'
import type { Result, TunChange } from './business'
import { Confirm, Facts, Notice, yesNo } from './common'
import { ProxyPanel, type useProxy } from './ProxyPanel'
import type { Recovery } from './Recovery'
import type { Controller } from './useBusiness'
import { useRead } from './useRead'

const capabilities: Record<string, string> = { available: '上游报告可用', unavailable: '上游报告不可用', unknown: '未知' }
const protection: Record<string, string> = { off: '关闭', arming: '准备中', armed: '已启用', failed: '未生效' }

function useTun(model: Controller) {
  const { session, view, free, allowed } = model
  const { api } = session
  const revision = [view?.changed.status, view?.changed.settings, model.gate.connection].join('/')
  const status = useRead(session, 'tun-status', !!view && !model.stale, api.TunStatus, revision)
  const [receipt, setReceipt] = useState<{ target: boolean; reply: Result<TunChange> }>()
  const [confirm, ask] = useState<boolean>()
  const s = status.data
  const configured = !!s?.node.tun
  const known = status.ready && !!s?.node.state
  const active = known && !status.issue?.code && configured && s?.active && s.core && s.node.running &&
    s.node.state === 'running' && s.capability === 'available' && !s.conflict
  const closing = configured || !!s?.active || s?.degraded === 'tun_unavailable'
  const stable = s?.node.state === 'idle' || s?.node.state === 'running'
  const eligible = known && allowed && free && stable && (closing || !!s && !status.issue?.code &&
    !s.enableIssue.code && s.headless && s.core && s.capability === 'available' && !s.conflict && !s.degraded &&
    s.node.killSwitch !== 'failed')
  useLayoutEffect(() => { ask(undefined) }, [status.result, revision, allowed, model.gate.epoch])
  async function change(target: boolean) {
    ask(undefined)
    if (!eligible || target === closing) return
    setReceipt(undefined)
    const reply = await session.mutate('tun', (g, q) => api.SetTun(g, q, target))
    if (!reply) { status.refresh(); return }
    setReceipt({ target, reply })
    const current = reply.data?.current
    const fault = reply.data?.readback
    if (current?.node.state) {
      status.adopt(current, fault?.code ? fault : reply.issue, reply.requestId)
      model.reconcile({ node: current.node }, reply.requestId)
    } else {
      // Retain the last diagnostics, but lose the positive runtime indicator.
      status.adopt(s ?? null, fault?.code ? fault : reply.issue.code ? reply.issue :
        { ...reply.issue, code: 'unconfirmed', hint: '未取得独立回读，请重新检查。' }, reply.requestId)
    }
  }
  return { active, known, configured, eligible, closing, status, receipt, confirm, ask, change,
    refresh: () => { setReceipt(undefined); status.refresh() } }
}

function TunPanel({ model, tun }: { model: Controller; tun: ReturnType<typeof useTun> }) {
  const { status, active, receipt, confirm, closing, eligible } = tun
  const s = status.data
  const result = receipt?.reply
  const rb = result?.data?.readback
  const current = result?.data?.current
  const codes = [status.issue?.code, result?.issue.code, rb?.code, s?.enableIssue.code, result?.issue.detail]
  const unknown = s?.capability === 'unknown' || codes.includes('tun_capability_unknown')
  const privileges = s?.capability === 'unavailable' || (!unknown && codes.includes('needs_privileges'))
  const conflict = s?.conflict || codes.includes('tun_conflict')
  const checked = !result?.issue.code && !rb?.code && current && current.node.tun === receipt?.target &&
    (receipt.target ? current.node.state === 'idle' && !current.node.running || current.active && current.node.running
      && current.node.state === 'running' && current.core && !current.conflict && current.capability === 'available' : !current.active)
  return <div className="stack mode">
    <div className="heading"><h3>TUN 隧道</h3>
      <button className="link" disabled={model.stale || !model.view || status.loading || !model.free}
        onClick={tun.refresh}>重新检查 TUN</button></div>
    {!model.online || !model.view ? <p>请等待核心就绪，再核对 TUN 能力。</p> : <>
      <strong>{active ? '隧道运行中' : !tun.known || status.issue?.code ? '运行状态待核对'
        : tun.configured ? '已配置，当前未运行' : '未配置隧道'}</strong>
      {s && <>
        <p>启用能力 · {capabilities[s.capability] ?? '未知'}　冲突 · {yesNo(s.conflict)}</p>
        <details><summary>核心与隧道诊断</summary>
          <Facts rows={[
            ['无界面运行', yesNo(s.headless)], ['核心运行', yesNo(s.core)], ['TUN 配置', yesNo(s.node.tun)],
            ['运行读数', yesNo(s.active)], ['需重启节点', yesNo(s.node.restartNeeded)], ['降级', s.degraded || '无'],
          ]} />
        </details>
        <p>断网保护 · {protection[s.node.killSwitch] ?? '未知'} · {s.killSwitchCapable ? '上游报告支持' : '不具备能力'}
          {s.killSwitchError && ' · ' + s.killSwitchError}</p>
        {(s.tunPrivilegeWarning || s.killSwitchPrivilegeWarning) && <div className="alert" role="note">
          <div>
            <strong>启动预检提示权限不足</strong>
            {s.tunPrivilegeWarning && <p>上游可能拒绝启用 TUN。</p>}
            {s.killSwitchPrivilegeWarning && <p>能力读数不能证明断网保护已生效。</p>}
            <p>请核对 Windows 管理员或服务授权。</p>
          </div>
        </div>}
        {s.enableIssue.code && s.enableIssue.code !== status.issue?.code && s.enableIssue.code !== status.issue?.detail &&
          <Notice issue={s.enableIssue} title="启用受限" />}
      </>}
      {status.issue?.code !== result?.issue.code && status.issue?.code !== rb?.code && <Notice issue={status.issue} />}
      <Notice issue={result?.issue} /><Notice issue={rb} title="TUN 回读异常" />
      {unknown && <p>能力未知，请等待核心自检完成后重新检查。</p>}
      {privileges && <p>请核对核心授权。Windows 使用获授权的服务或管理员实例，macOS 核心需 root 权限，
        Linux 需 CAP_NET_ADMIN 与可访问的 /dev/net/tun 设备。界面不会自动提权。</p>}
      {conflict && <p>请核对其他 VPN、网卡和 DNS 端口占用。本应用不会结束其他软件。</p>}
      <div className="row"><button disabled={!eligible} onClick={() => tun.ask(!closing)}>{closing ? '关闭 TUN' : '启用 TUN'}</button></div>
      {model.gate.exclusive === 'tun' && <p role="status">正在{closing ? '关闭' : '启用'} TUN 并核对状态…</p>}
      {receipt && <p role="status">{checked ? receipt.target ? 'TUN 配置已确认' : '关闭已确认，请核对路由与 DNS 恢复情况'
        : '操作未确认，请重新检查实际状态。'}
        {!current ? ' 暂无新读数，保留上次诊断。' : !checked && ' 本次读数 · 配置' +
          (current.node.tun ? '开启' : '关闭') + '，隧道' + (current.active ? '运行中' : '未运行') + '。'}</p>}
    </>}
    {confirm !== undefined && <Confirm title={confirm ? '启用 TUN 隧道' : '关闭 TUN 隧道'}
      action={confirm ? '确认启用' : '确认关闭'} cancel={() => tun.ask(undefined)}
      disabled={!eligible} accept={() => tun.change(confirm)}>
      <p>系统路由和 DNS 可能改变，连接可能短暂中断。</p>
      {confirm && s?.tunPrivilegeWarning && <p className="alert">启动预检提示 TUN 权限不足。上游可能拒绝启用，届时不会自动重新接管系统代理。</p>}
      <p>{confirm ? '宿主将先核对上游能力和占用，再恢复自有系统代理。恢复后可能直连，恢复失败将中止启用。'
        : '关闭后可能出现直连。请先核对路由和 DNS 恢复，再决定是否接管系统代理。'}</p>
      <p>{s?.killSwitchPrivilegeWarning && '启动预检提示断网保护权限不足。'}断网保护由上游单独控制，切换 TUN 不会自动调整保护。</p>
    </Confirm>}
  </div>
}

export function Access({ model, recovery, proxy }: {
  model: Controller; recovery: Recovery; proxy: ReturnType<typeof useProxy>
}) {
  const tun = useTun(model)
  const next = tun.known && !tun.status.issue?.code && tun.configured && tun.status.data?.node.state === 'idle'
  const local = proxy.status.ready && !!proxy.status.data && !proxy.status.issue?.code && !proxy.status.data.pending &&
    tun.known && !tun.configured && !tun.status.issue?.code && !model.stale
  const mode = recovery.warning ? '代理恢复待处理'
    : proxy.active ? '系统代理已接管' : tun.active ? 'TUN 已启用'
    : proxy.manual ? '系统代理由外部管理' : next ? '下次连接使用 TUN'
    : local ? '仅本地入口' : '接入方式待核对'
  return <section className="panel block access" aria-label="流量接入方式">
    <div className="heading">
      <h2><Network />流量接入方式</h2>
      <span className={proxy.active || tun.active ? 'tag' : 'small'} role="status">{mode}</span>
    </div>
    <p>{local && !proxy.active && !proxy.manual && '使用本地入口的应用需单独设置代理。'}
      {next && proxy.manual && '下次连接使用 TUN。'}上游模式仅供参考。接入方式不能证明所有流量均受保护。</p>
    <div className="mode-grid">
      <ProxyPanel model={model} recovery={recovery} proxy={proxy} />
      <TunPanel model={model} tun={tun} />
    </div>
  </section>
}
