import { useState } from 'react'
import { Cpu, Files, Network, Play, Rss, Square } from 'lucide-react'
import { compatible, core, idle, kinds, localName, phase, ready, recovery, version, type Go, type PlanPreview } from './managed'
import { usePreview, useQuery, type Model } from './useManaged'
import { Confirm, Facts, Notice } from './common'
import { Landscape } from './Landscape'

export function Home({ m, go }: { m: Model; go: Go }) {
  const v = m.view
  const profiles = useQuery(m, (a, r) => a.Profiles(r))
  const nodes = useQuery(m, (a, r) => a.Nodes(r, v.runningProfileId),
    { enabled: !!v.runningProfileId, key: v.runningProfileId })
  const nextId = v.candidate.profileId
  const next = useQuery(m, (a, r) => a.Nodes(r, nextId),
    { enabled: !!nextId && nextId !== v.runningProfileId, key: nextId })
  const sing = useQuery(m, (a, r) => a.CoreList(r, 'sing-box'))
  const xray = useQuery(m, (a, r) => a.CoreList(r, 'xray'))
  const mihomo = useQuery(m, (a, r) => a.CoreList(r, 'mihomo'))
  const cores = [sing, xray, mihomo]
  const [kind, choose] = useState('auto')
  const { plan, preview, accept, clear, opener } = usePreview<PlanPreview>(m)
  const active = ready(v)
  const available = cores.some(list => list.data && (kind === 'auto' || list.data.kind === kind) &&
    list.data.installed?.some(i => i.version === list.data?.selected && i.capabilities.verified))
  const profile = (id: string) => {
    const item = profiles.data?.find(p => p.id === id)
    return !id ? '未选择' : item ? localName(item.label, '配置') : '待核对'
  }
  function describe(ids: string[], list: typeof nodes) {
    if (!ids.length) return '无'
    if (!list.data) return '待核对'
    const labels = new Map(list.data.map(n => [n.id, localName(n.label, '节点')]))
    return ids.slice(0, 8).map(id => labels.get(id) ?? '引用待核对').join('、') + (ids.length > 8 ? ' 等 ' + ids.length + ' 个' : '')
  }
  const candidate = describe((v.candidate.groups ?? []).map(g => g.nodeId), nextId === v.runningProfileId ? nodes : next)
  const waiting = cores.some(q => q.loading) || profiles.loading
  const action = active ? '预览切换' : '启动'
  const locked = m.disabled || !available || !v.candidate.profileId || v.mode === 'tun'
  return <>
    <section className="hero panel" aria-label="运行状态">
      <Landscape />
      <div className="hero-body stack">
        <div className="row"><span className="tag">{phase(v)}</span>
          {v.pending && <span className="stale">保存的修订待应用</span>}</div>
        <h2>{active ? core(v.kind) + ' ' + version(v.version) : recovery(v) ? '请先完成恢复'
          : waiting ? '正在检查本地状态' : !available ? '请选择已审批的核心' : !v.candidate.profileId ? '请先选择配置' : phase(v)}</h2>
        <p>{v.mode === 'tun' ? '切换前请在设置中关闭 TUN。' : '启动或切换前需核对计划。系统代理须在设置中单独确认。'}</p>
        <label className="field">计划内核<select value={kind} onChange={e => choose(e.target.value)}>
          <option value="auto">自动匹配</option>{kinds.map(k => <option key={k} value={k}>{core(k)}</option>)}</select></label>
        <div className="row">
          <button className="primary" disabled={locked} onClick={() => preview((a, r) => a.PreviewApply(r, kind))}>
            <Play aria-hidden />{action}</button>
          <button disabled={m.blocked || idle(v) && !recovery(v) && !v.proxyActive}
            onClick={() => m.run('停止', (a, r) => a.Stop(r), '已停止，请核对系统接入。', { recover: true })}><Square aria-hidden />停止</button>
        </div>
        {!waiting && !available && <div><button className="link" onClick={() => go('cores')}>前往核心管理</button></div>}
        {!v.candidate.profileId && <div className="row"><button className="link" onClick={() => go('profiles')}>导入或选择配置</button>
          <button className="link" onClick={() => go('groups')}><Rss aria-hidden />管理订阅与分组</button></div>}
      </div>
    </section>
    {[...new Set([profiles.error, nodes.error, next.error, ...cores.map(q => q.error)].filter(Boolean))].map(code => <Notice key={code} code={code} />)}
    <div className="columns">
      <section className="panel block"><h2><Files aria-hidden />配置与节点</h2>
        <Facts rows={[
          ['正在运行', v.runningProfileId ? profile(v.runningProfileId) : '无'], ['候选配置', profile(v.candidate.profileId)],
          ['运行节点', describe(v.runningNodes ?? [], nodes)], ['候选组选择', candidate],
          ['保存修订', v.revision], ['运行修订', v.runningRevision || '无'], ['上次成功', v.lastGoodRevision || '无'],
        ]} />
        <div><button className="link" onClick={() => go('profiles')}>查看配置与兼容性</button></div>
      </section>
      <section className="panel block"><h2><Network aria-hidden />本地入口与接入</h2>
        <Facts rows={[
          ['HTTP', active ? '127.0.0.1:' + v.http : '未核实'], ['SOCKS', active ? '127.0.0.1:' + v.socks : '未核实'],
          ['接入模式', active ? v.mode === 'tun' ? 'TUN' : v.proxyActive ? '系统代理' : '手动接入' : '待核对'],
          ['系统代理', v.proxyWarning.code ? '待恢复' : v.proxyActive ? '已接管' : '未接管'],
          ['核心验证', v.verified ? '已验证' : '无验证证据'], ['运行观测', v.observing ? '已开启' : '未开启'],
        ]} />
        <div><button className="link" onClick={() => go('settings')}>管理系统接入</button></div>
      </section>
    </div>
    <section className="panel facts"><h2><Cpu aria-hidden />已选核心</h2>
      {cores.map((q, i) => <span key={i}>{core(kinds[i]!)} <b>{q.data?.selected ? version(q.data.selected)
        : q.loading || q.error ? '待核对' : '未选择'}</b></span>)}
      <button className="link" onClick={() => go('cores')}>管理版本</button></section>
    {plan && <Confirm opener={opener} title="确认运行计划" action={plan.disconnect ? '确认应用计划' : '确认启动'} cancel={clear}
      disabled={locked || plan.disconnect !== active || plan.profileId !== v.candidate.profileId || plan.revision !== v.revision}
      accept={() => accept(id => m.run(plan.disconnect ? '切换' : '启动',
        (a, r) => plan.disconnect ? a.ApplyPlan(r, id) : a.Start(r, id), plan.disconnect ? '已应用计划。' : '已启动。'))}>
      <Facts rows={[['核心', core(plan.kind) + ' ' + version(plan.version)], ['配置', profile(plan.profileId)],
        ['兼容范围', compatible(plan.compatible)], ['候选组选择', candidate], ['节点 / 规则', plan.nodes + ' / ' + plan.rules],
        ['HTTP / SOCKS', plan.http + ' / ' + plan.socks], ['观测', plan.observe ? '开启' : '关闭']]} />
      <Notice code={plan.observation.code} />
      <p>{plan.disconnect ? '切换将中断连接，期间可能直连。原系统代理会恢复，需重新确认接管。' : '仅启动本地入口，不自动接管系统代理。'}</p>
    </Confirm>}
  </>
}
