import { useLayoutEffect, useState } from 'react'
import { Route as RouteIcon } from 'lucide-react'
import type { Node, Result, Route, RouteChange, RouteDetail, RouteState } from './business'
import { Confirm, Facts, groupName, nodeLabel, Notice, seconds, yesNo } from './common'
import type { Ready } from './useBusiness'
import { useRead } from './useRead'

const kinds: Record<string, string> = { rules: '规则', raw: '原始配置', remote: '远程', unknown: '未知类型' }
const name = (item: Route) => (item.name || '未命名路由') + ' · #' + item.id

function Detail({ detail: d }: { detail: RouteDetail }) {
  const dns = d.dns
  return <div className="stack inset">
    <h3>规则与 DNS 摘要</h3>
    <div className="counts">
      <strong>共 {d.ruleCount} 条规则</strong><span>已禁用 {d.disabledRules}</span>
      <span>自定义 {d.customRules}</span><span>简单 {d.simpleRules}</span>
      <span>端点 {d.endpointRules}</span><span>其他 {d.otherRules}</span>
    </div>
    <Facts rows={[
      ['含原始配置', yesNo(d.hasRaw)], ['禁止修改', yesNo(d.preventModifications)], ['自动更新', yesNo(d.autoUpdate)],
      ['远程更新时间', seconds(d.remoteUpdatedAtSec)], ['自定义 DNS', yesNo(d.customDns)],
    ]} />
    {dns ? <Facts rows={[
      ['远程 DNS', yesNo(dns.hasRemote)], ['直连 DNS', yesNo(dns.hasDirect)],
      ['最终 DNS', dns.final === 'direct' ? '直连' : dns.final === 'remote' ? '远程' : '未知'],
      ['DNS 路由', yesNo(dns.routing)], ['Fake DNS', yesNo(dns.fakeDns)],
    ]} /> : <p>没有可用的 DNS 摘要。</p>}
  </div>
}

type Observation = { target: number; before: Node; reply: Result<RouteChange> }
function matches(current: RouteState | null | undefined, target: number, before: Node) {
  const node = current?.node
  if (!node || !current.routeKnown || !current.routes || node.running !== before.running ||
      (node.running ? node.state !== 'running' || !node.hasProfile || node.profileId !== before.profileId ||
        node.groupId !== before.groupId : node.state !== 'idle')) return false
  const selected = current.routes.filter(r => r.active)
  const used = current.routes.filter(r => r.inUse)
  if (selected.length !== 1 || selected[0]?.id !== target || used.length !== 1 || used[0]?.id !== node.routeId) return false
  return current.source === 'group' ? node.running && node.routeId === current.groupRouteId
    : current.source === 'global' && current.groupRouteId == null && node.routeId === target
}
function Outcome({ value: { target, before, reply: { data, issue } } }: { value: Observation }) {
  const c = data?.current
  const confirmed = !issue.code && !data?.readback.code && matches(c, target, before)
  return <div className="stack inset">
    <strong role="status" className={confirmed ? 'ok' : ''}>全局路由 #{target} · {confirmed ? '切换已确认' : '切换待核对'}</strong>
    <Notice issue={issue} /><Notice issue={data?.readback} title="路由回读异常" />
    {c ? <>
      <p>操作读数 · {c.node?.state ? nodeLabel(c.node) : '节点待核对'} ·
        {c.routeKnown && c.node ? ' 节点路由 #' + c.node.routeId : ' 节点路由未知'}</p>
      <p>{c.source === 'group' ? '来源为组，组覆盖仍生效' : c.source === 'global' ? '来源为全局选择' : '路由来源未知'}
        {c.groupRouteId != null && ' · 组路由 #' + c.groupRouteId}</p>
      {!c.routes && <p>未取得新的路由列表，请复查。</p>}
    </> : <p>没有可靠回读，请复查路由。</p>}
  </div>
}

export function Routes({ model }: { model: Ready }) {
  const { session, view: { changed, groups, node }, allowed, free, gate } = model
  const { api } = session
  const [selected, select] = useState<number>()
  const [confirm, ask] = useState<Route>()
  const [receipt, setReceipt] = useState<Observation>()
  const [refresh, retry] = useState(0)
  const revision = [changed.groups, changed.routes, changed.routeDetail, changed.status, refresh].join('/')
  const list = useRead(session, 'routes', !model.stale, api.Routes, revision)
  const items = list.data
  const row = items?.find(item => item.id === selected)
  const detail = useRead(session, 'route-detail', list.ready && !!row, (g, q) =>
    api.RouteDetail(g, q, row!.id), revision + '/' + selected)
  const writable = allowed && free && list.ready && !list.issue?.code
  useLayoutEffect(() => {
    if (items && !row) select(undefined)
  }, [items, row])
  useLayoutEffect(() => { ask(undefined) }, [revision, allowed, list.result])
  async function change(item: Route) {
    ask(undefined)
    if (!writable || item.active || !items?.includes(item)) return
    setReceipt(undefined)
    const reply = await session.mutate('route', (g, q) => api.SetRoute(g, q, item.id))
    if (!reply) return
    setReceipt({ target: item.id, before: node, reply })
    const current = reply.data?.current
    if (current?.routes) list.adopt(current.routes, reply.data!.readback, reply.requestId)
    if (current?.routeKnown) model.reconcile({ node: current.node }, reply.requestId)
  }
  const active = items?.find(item => item.active)
  const used = items?.find(item => item.inUse)
  const group = node.running && groups?.find(item => item.id === node.groupId)
  const source = node.running && (!group || used?.groupIds == null) || !used || !active ? '待核对'
    : group && group.routeId >= 0 ? group.routeId === used.id ? '组覆盖 · #' + group.id : '待核对'
    : active.id === used.id ? '全局选择' : '待核对'
  return <section className="panel block">
    <div className="heading"><h2><RouteIcon />路由方案</h2>
      <button disabled={model.stale || list.loading || !free} onClick={() => retry(n => n + 1)}>复查路由</button></div>
    <p>组独立路由优先于全局选择。切换全局路由不会修改组的绑定。</p>
    <Facts rows={[['全局选择', active ? name(active) : '待核对'], ['实际使用', used ? name(used) : '待核对'], ['使用来源', source]]} />
    {list.result?.requestId !== receipt?.reply.requestId && <Notice issue={list.issue} />}
    {gate.exclusive === 'route' && <p role="status">正在切换全局路由并核对节点…</p>}
    {receipt && <Outcome value={receipt} />}
    {list.loading && <p role="status">正在核对路由…</p>}
    {!items ? !list.loading && <p>尚未取得路由列表。</p> : !items.length ? <p>暂无路由方案。</p> :
      <ol>{items.map(item => <li className="stack" key={item.id}>
        <div className="heading">
          <div className="row">
            <strong>{name(item)}</strong>
            <span className="small">{kinds[item.kind] ?? '未知类型'} · {item.kind}</span>
            {item.active && <span className="tag">全局选择</span>}
            {item.inUse && <span className="tag">实际使用</span>}
          </div>
          <div className="row">
            <button aria-label={'查看路由 #' + item.id} aria-expanded={row === item}
              onClick={() => select(row === item ? undefined : item.id)}>{row === item ? '收起' : '查看摘要'}</button>
            <button aria-label={'设为全局 #' + item.id} disabled={!writable || item.active}
              onClick={() => ask(item)}>{item.active ? '已选为全局' : '设为全局'}</button>
          </div>
        </div>
        <p>{item.remote ? '远程来源' : '非远程来源'} · {item.subscriptionManaged ? '订阅维护，下次更新可能替换规则' : '非订阅维护'}
          {item.sourceGroupId >= 0 && ' · 来源组 #' + item.sourceGroupId}</p>
        <p>组覆盖 · {item.groupIds === null ? '未知' : !item.groupIds.length ? '无组覆盖'
          : item.groupIds.map(id => groupName(groups, id) + ' (#' + id + ')').join('、')}</p>
        {row === item && <>
          <Notice issue={detail.issue} />
          {detail.loading ? <p>读取摘要…</p> : detail.data?.route.id === item.id && !detail.issue?.code
            ? <Detail detail={detail.data} /> : <p>暂无可靠的路由摘要。</p>}
        </>}
      </li>)}</ol>}
    {confirm && <Confirm title="切换全局路由" action="确认切换" cancel={() => ask(undefined)}
      disabled={!writable || !items?.includes(confirm)} accept={() => change(confirm)}>
      <strong>{name(confirm)}</strong>
      <p>可能重启当前节点，并先恢复本应用接管的系统代理。流量可能短暂中断或直连。组独立路由继续优先。</p>
    </Confirm>}
  </section>
}
