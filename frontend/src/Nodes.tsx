import { useEffect, useRef, useState, type ReactNode } from 'react'
import { ArrowRight, Cable, Check, ListFilter, Unplug } from 'lucide-react'
import { Landscape } from './Landscape'
import type { Node, Page, Profile, Result } from './business'
import { groupName, Latency, nodeLabel, Notice, profileName, route, seconds, Speeds } from './common'
import type { Ready } from './useBusiness'

type Intent = { label: string; target: number | null; restart: boolean }
type Receipt = Intent & { reply: Result<Node> }
const protection: Record<string, string> = { off: '未启用', arming: '准备中', armed: '已启用', failed: '未生效' }
export function useConnection(model: Ready) {
  const { session, view, writable, reconcile } = model
  const [selected, select] = useState<number>()
  const [pending, setPending] = useState<Intent>()
  const [receipt, setReceipt] = useState<Receipt>()
  const lock = useRef(false)
  const chosen = view.profiles?.find(p => p.id === selected)
  useEffect(() => {
    if (view.profiles && !chosen) select(undefined)
  }, [view.profiles, chosen])

  async function perform(intent: Intent) {
    if (!writable || lock.current) return
    lock.current = true
    setPending(intent)
    setReceipt(undefined)
    const { target, restart } = intent
    const reply = await session.mutate('node', (g, q) => target === null
      ? session.api.Disconnect(g, q) : session.api.Connect(g, q, target, restart), false)
    if (reply) {
      setReceipt({ ...intent, reply })
      reconcile({ node: reply.data }, reply.requestId)
    }
    lock.current = false
    setPending(undefined)
  }
  return { selected: chosen?.id, select, chosen, pending, perform, receipt }
}
type Connection = ReturnType<typeof useConnection>

function Outcome({ receipt }: { receipt: Receipt }) {
  const { target, label, restart, reply: { data, issue } } = receipt
  const matched = !issue.code && data && (target === null
    ? data.state === 'idle' && !data.running
    : data.state === 'running' && data.running && data.hasProfile && data.profileId === target && (!restart || !data.restartNeeded))
  return <div className="stack">
    <Notice issue={issue} />
    <p role="status" className={matched ? 'ok' : ''}>
      {label}{matched ? '已确认' : '尚未确认'}{target !== null && ' · 目标 #' + target}
      {data?.state ? ' · 操作回读 ' + nodeLabel(data) : ' · 暂无可靠回读'}
    </p>
  </div>
}

type Controls = { model: Ready; connection: Connection }
function NodeActions({ model, connection }: Controls) {
  const { view: { node }, writable } = model
  const { chosen, pending, receipt, perform } = connection
  const moving = node.state === 'connecting' || node.state === 'stopping'
  const locked = !writable || !!pending || moving
  const same = node.running && node.hasProfile && node.profileId === chosen?.id
  const label = same ? '重启当前节点' : node.running ? '切换节点' : '连接'
  return <div className="stack">
    <div className="row">
      <button className="primary" disabled={locked || !chosen || node.killSwitch === 'failed'}
        onClick={() => chosen && perform({ label, target: chosen.id, restart: same })}><Cable aria-hidden />{label}</button>
      <button disabled={locked || !node.running}
        onClick={() => perform({ label: '断开', target: null, restart: false })}><Unplug aria-hidden />断开</button>
      <span className="small">{chosen ? '已选中 ' + chosen.name + ' · #' + chosen.id : '请先选择节点'}</span>
    </div>
    {node.running && <p className="small">切换、重启或断开前会先恢复本应用接管的系统代理，期间可能直连。</p>}
    {pending && <p role="status">正在{pending.label}{pending.target !== null && ' · 目标 #' + pending.target}，等待上游回读…</p>}
    {receipt && <Outcome receipt={receipt} />}
  </div>
}

type HomeProps = Controls & {
  go: (next: Page) => void
  openImport: (single: boolean) => void
  controls: ReactNode
  access: ReactNode
}
export function Dashboard({ model, connection, go, openImport, controls, access }: HomeProps) {
  const { node, profiles, groups } = model.view
  const running = node.running && node.hasProfile && node.state === 'running'
  const name = node.hasProfile ? profileName(profiles, node.profileId) : '暂无当前节点'
  const group = node.hasProfile && groups?.find(g => g.id === node.groupId)
  return <>
    <section className="hero panel">
      <Landscape />
      <div className="hero-body stack">
        <div className="badges"><span className="badge" data-tone={running && !model.stale ? '可操作' : ''}>
          <i />{nodeLabel(node)}</span>{node.hasProfile && <span className="small">{groupName(groups, node.groupId)}</span>}</div>
        <h2>{name}</h2>
        {profiles === null ? <p>配置列表待核对。</p> : !profiles.length ?
          <div className="stack"><p>还没有配置。可保存订阅持续更新，或只导入一次。</p>
            <div className="row"><button className="primary" onClick={() => openImport(false)}>添加订阅</button>
              <button onClick={() => openImport(true)}>一次性导入</button></div></div>
          : <label className="field">目标节点<select value={connection.selected ?? ''}
            onChange={e => connection.select(e.target.value === '' ? undefined : Number(e.target.value))}>
            <option value="">选择配置</option>
            {profiles.map(p => <option key={p.id} value={p.id}>{p.name} · #{p.id}</option>)}
          </select></label>}
        <NodeActions model={model} connection={connection} />
        <div className="row"><button className="link" onClick={() => go('profiles')}>查看配置<ArrowRight /></button>
          <button className="link" onClick={() => go('diagnostics')}>查看诊断<ArrowRight /></button></div>
      </div>
    </section>
    {access}
    <Speeds model={model} />
    <section className="panel block">
      <div className="heading"><h2>上游运行信息</h2><span className="small">运行标记 · {node.running ? '是' : '否'}</span></div>
      <dl className="facts-grid">
        <div><dt>当前路由</dt><dd>{route(node.routeId)}</dd></div>
        <div><dt>组路由绑定</dt><dd>{group ? route(group.routeId) : '待确认'}</dd></div>
        <div><dt>断网保护</dt><dd>{protection[node.killSwitch] ?? '待确认'}</dd></div>
        <div><dt>上游 TUN</dt><dd>{node.tun ? '启用' : '关闭'}</dd></div>
        <div><dt>上游系统代理</dt><dd>{node.systemProxy ? '启用' : '关闭'}</dd></div>
        <div><dt>需要重启节点</dt><dd>{node.restartNeeded ? '是' : '否'}</dd></div>
      </dl>
      <p className="note">模式仅反映上游所见，系统网络设置未在此检查。使用本地入口的应用需单独配置代理。</p>
      <div className="heading"><span className="small">实例控制会影响整个核心进程。</span>{controls}</div>
    </section>
  </>
}

export const initialFilters = { group: '', search: '', kind: '', latency: '', sort: false }
type Filters = typeof initialFilters
type ProfilesProps = Controls & { filters: Filters; change: (next: Filters) => void; openGroups: () => void }

function matches(p: Profile, f: Filters, grouped: Set<number> | null) {
  return (!f.group || (f.group === 'ungrouped' ? p.groupId < 0 || grouped && !grouped.has(p.groupId) : p.groupId === Number(f.group))) &&
    (!f.kind || p.type === f.kind) && (!f.latency || p.latencyState === f.latency) &&
    p.name.toLocaleLowerCase().includes(f.search.trim().toLocaleLowerCase())
}

export function Profiles({ model, connection, filters, change, openGroups }: ProfilesProps) {
  const { profiles, groups, node } = model.view
  const grouped = groups && new Set(groups.map(g => g.id))
  const rows = profiles?.filter(p => matches(p, filters, grouped))
  const kinds = new Set(profiles?.map(p => p.type))
  if (filters.kind) kinds.add(filters.kind)
  const order = (p: Profile) => p.latencyState === 'measured' ? p.latencyMs : Infinity
  if (filters.sort) rows?.sort((a, b) => order(a) - order(b))
  return <>
    <section className="panel block">
      <div className="heading"><h2><ListFilter />筛选配置</h2>
        <button className="link" onClick={() => change(initialFilters)}>清除条件</button></div>
      <div className="fields">
        <label className="field">分组<select value={filters.group} onChange={e => change({ ...filters, group: e.target.value })}>
          <option value="">全部分组</option><option value="ungrouped">未分组</option>
          {filters.group && filters.group !== 'ungrouped' && !grouped?.has(Number(filters.group)) &&
            <option value={filters.group}>组 #{filters.group} · 待核对</option>}
          {groups?.map(g => <option value={g.id} key={g.id}>{g.name} · #{g.id}</option>)}
        </select></label>
        <label className="field">搜索名称<input type="search" autoComplete="off" value={filters.search}
          onChange={e => change({ ...filters, search: e.target.value })} /></label>
        <label className="field">类型<select value={filters.kind} onChange={e => change({ ...filters, kind: e.target.value })}>
          <option value="">全部类型</option>{[...kinds].map(t => <option key={t}>{t}</option>)}
        </select></label>
        <label className="field">延迟<select value={filters.latency} onChange={e => change({ ...filters, latency: e.target.value })}>
          <option value="">全部状态</option><option value="measured">已测</option><option value="untested">未测试</option>
          <option value="failed">测试失败</option><option value="request_failed">请求失败</option><option value="unavailable">不可用</option>
        </select></label>
      </div>
      <div className="heading"><label className="choice"><input type="checkbox" checked={filters.sort}
        onChange={e => change({ ...filters, sort: e.target.checked })} />低延迟优先</label>
        <span className="small">{rows ? rows.length + ' 个节点' : '配置待核对'} · {nodeLabel(node)}</span></div>
      <NodeActions model={model} connection={connection} />
    </section>
    <section className="panel block">
      <div className="heading"><h2>节点列表</h2><button className="link" onClick={openGroups}>管理分组<ArrowRight /></button></div>
      {!rows ? <p>尚未取得配置列表。</p> : !rows.length ? <p>{profiles?.length ? '没有符合条件的配置。' : '还没有配置，请添加订阅或导入。'}</p> :
        <div className="node-list">{rows.map(p => {
          const chosen = connection.selected === p.id
          const running = node.hasProfile && node.running && node.profileId === p.id
          return <button key={p.id} className="node-row" aria-pressed={chosen} onClick={() => connection.select(p.id)}>
            <span><strong>{p.name}</strong><span className="small">#{p.id} · {p.type} · {groupName(groups, p.groupId)}</span></span>
            <span className="marks">{chosen && <span className="tag"><Check />已选中</span>}
              {running && <span className="tag">运行中</span>}</span>
            <span><Latency item={p} /><span className="small">测试时间 · {seconds(p.latencyAtSec)}</span>
              {(p.downloadBitsPerSec > 0 || p.uploadBitsPerSec > 0) &&
                <span className="small">历史测速 ↑ {p.uploadBitsPerSec} ↓ {p.downloadBitsPerSec} bit/s</span>}</span>
          </button>
        })}</div>}
    </section>
  </>
}
