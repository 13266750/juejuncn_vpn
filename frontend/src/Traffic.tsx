import { useId, useLayoutEffect, useRef, useState } from 'react'
import { Pause, Play, RefreshCw } from 'lucide-react'
import type { Connections, Issue, Traffic as Usage } from './business'
import { bytes, milliseconds, Notice, profileName, rate, seconds, Speeds } from './common'
import type { Ready } from './useBusiness'

function UsagePanel({ model }: { model: Ready }) {
  const { session, enabled, view: { profiles } } = model
  const [data, setData] = useState<Usage>()
  const [issue, setIssue] = useState<Issue>()
  const [loading, setLoading] = useState(false)
  const reading = useRef(false)
  const sequence = useRef(0)
  async function load() {
    if (reading.current || !enabled) return
    reading.current = true
    const request = ++sequence.current
    setLoading(true)
    const result = await session.request('usage', session.api.Traffic)
    if (sequence.current !== request || document.hidden) return
    reading.current = false
    setLoading(false)
    if (!result) return
    setIssue(result.issue)
    if (result.data) setData(result.data)
  }
  useLayoutEffect(() => {
    if (enabled) void load()
    return () => {
      sequence.current++
      reading.current = false
      session.invalidate('usage')
    }
  }, [session, enabled])
  return <section className="panel block">
    <div className="heading"><h2>近 24 小时用量</h2>
      <button disabled={!enabled || loading} onClick={load}><RefreshCw className={loading ? 'spin' : ''} />刷新用量</button></div>
    <Notice issue={issue} />
    {data ? <>
      <div className="row small">{seconds(data.fromSec)} — {seconds(data.toSec)}
        {(loading || issue?.code || !enabled) && <span className="stale">上次读数</span>}</div>
      {!data.items ? <p>用量明细待核对。</p> : !data.items.length ? <p>此时段无用量记录。</p> :
        <ol>{data.items.map(item => <li className="counts" key={item.profileId}>
          <strong>{item.profileId === -101 ? '直连' : profileName(profiles, item.profileId)}</strong>
          <span>上行 {bytes(item.upBytes)}</span><span>下行 {bytes(item.downBytes)}</span>
        </li>)}</ol>}
    </> : !issue?.code && <p>{loading ? '正在读取用量…' : '尚无可靠用量。'}</p>}
  </section>
}

const size = 50
function ReadonlyConnections({ data }: { data: Connections }) {
  const [filter, setFilter] = useState('all')
  const [index, setIndex] = useState(0)
  const [selected, select] = useState<string>()
  const [notice, announce] = useState('')
  const group = useId()
  const selector = useRef<HTMLSelectElement>(null)
  const body = useRef<HTMLTableSectionElement>(null)
  const focused = useRef<{ input: HTMLInputElement; row: number } | null>(null)
  const items = data.items?.filter(c => filter === 'all' || (filter === 'open') === (c.closedAtMs === 0))
  const pages = Math.max(1, Math.ceil((items?.length ?? 0) / size))
  const page = Math.min(index, pages - 1)
  const rows = items?.slice(page * size, (page + 1) * size)
  useLayoutEffect(() => {
    const missing = selected !== undefined && data.items && !data.items.some(item => item.id === selected)
    if (missing) select(undefined)
    const last = focused.current
    if (last && !last.input.isConnected) {
      focused.current = null
      // A fresh sample can remove the focused row. Never move focus away
      // from another control or implicitly select a different connection.
      if (document.activeElement === document.body) {
        const next = body.current?.rows[Math.min(last.row, body.current.rows.length - 1)]?.querySelector('input')
        const target = next ?? selector.current
        target?.focus()
        announce(next ? '原连接已离开本页，焦点已移至相邻行。' : '当前页已无连接，焦点已移至筛选。')
        return
      }
    } else if (last) {
      const row = last.input.closest('tr')
      if (row) last.row = row.sectionRowIndex
    }
    if (missing) announce('已选连接已离开列表，选择已清除。')
  }, [data.items, selected, page, filter])
  return <>
    <div className="heading">
      <label className="row small">连接筛选<select ref={selector} value={filter} onChange={e => { setFilter(e.target.value); setIndex(0); announce('') }}>
        <option value="all">全部</option><option value="open">仍打开</option><option value="closed">已关闭</option>
      </select></label>
      <span className="small">{data.running ? '节点运行中' : '节点未运行'} · 更新于 {milliseconds(data.updatedAtMs)}</span>
    </div>
    {data.mayBeStale && <p className="stale">连接列表可能陈旧</p>}
    {data.atLimit && <p className="stale">已达 2,000 条上限，列表可能不完整。</p>}
    {notice && <p role="status">{notice}</p>}
    {!items ? <p>连接明细待核对。</p> : !items.length ? <p>没有符合条件的连接。</p> : <>
      <div className="table-wrap"><table aria-label="只读连接">
        <thead><tr><th scope="col">网络 / 协议</th><th scope="col">建立时间</th><th scope="col">关闭时间</th><th scope="col">上行 / 速率</th><th scope="col">下行 / 速率</th></tr></thead>
        <tbody ref={body}>{rows?.map((item, row) => <tr key={item.id}>
          <td data-label="网络 / 协议"><label className="choice">
            <input type="radio" name={group} checked={selected === item.id}
              aria-label={`选择连接第 ${page * size + row + 1} 行 · ${item.network} · ${item.protocol}`}
              onFocus={e => { focused.current = { input: e.currentTarget, row } }}
              onBlur={() => { focused.current = null }}
              onChange={() => { select(item.id); announce('') }} />
            {item.network} · {item.protocol}
            {selected === item.id && <strong>已选中</strong>}
          </label></td>
          <td data-label="建立时间">{milliseconds(item.createdAtMs)}</td>
          <td data-label="关闭时间">{item.closedAtMs === 0 ? '仍打开' : milliseconds(item.closedAtMs)}</td>
          <td data-label="上行 / 速率">{bytes(item.upBytes)}<small>{rate(item.rates.upBytesPerSec)}</small></td>
          <td data-label="下行 / 速率">{bytes(item.downBytes)}<small>{rate(item.rates.downBytesPerSec)}</small></td>
        </tr>)}</tbody>
      </table></div>
      {pages > 1 && <div className="row">
        <button disabled={page === 0} onClick={() => setIndex(page - 1)}>上一页</button>
        <span className="small">{page + 1} / {pages} · {items.length} 条</span>
        <button disabled={page === pages - 1} onClick={() => setIndex(page + 1)}>下一页</button>
      </div>}
    </>}
  </>
}

export function Traffic({ model }: { model: Ready }) {
  const [paused, setPaused] = useState<Connections>()
  const frame = model.view.sample
  const data = paused ?? frame?.connections
  return <>
    <Speeds model={model} />
    <section className="panel block">
      <div className="heading"><h2>连接列表 · 只读</h2>
        <button disabled={!data} onClick={() => setPaused(paused ? undefined : data ?? undefined)}>
          {paused ? <><Play />恢复展示</> : <><Pause />暂停展示</>}
        </button></div>
      <Notice issue={frame?.connectionsIssue} />
      {paused ? <p className="stale">已暂停展示，数据已陈旧。速率仍在采样。</p> :
        model.sampleStale && data && <p className="stale">本次连接采样可能陈旧</p>}
      {data ? <ReadonlyConnections data={data} /> : !frame?.connectionsIssue.code && <p>等待连接采样…</p>}
    </section>
    <UsagePanel model={model} />
  </>
}
