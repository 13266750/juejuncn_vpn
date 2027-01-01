import { useState } from 'react'
import { FileText, Pause, Play } from 'lucide-react'
import { core, decimal, explain, phaseName, timestamp } from './managed'
import { Notice } from './common'
import { useQuery, type Model } from './useManaged'

const limit = 100

export function Logs({ m }: { m: Model }) {
  const [paused, pause] = useState(false)
  const logs = useQuery(m, (a, r) => a.GetLogs(r), { every: () => 2000, paused })
  const rows = logs.data ?? []
  return <section className="panel block">
    <div className="heading"><h2><FileText aria-hidden />运行事件</h2>
      <button aria-pressed={paused} onClick={() => pause(!paused)} disabled={logs.loading}>
        {paused ? <><Play aria-hidden />继续刷新</> : <><Pause aria-hidden />暂停刷新</>}</button></div>
    <p>只读分类日志，按最新事件优先排列。仅显示内核状态、事件类别和行数，隐藏原始输出。</p>
    <Notice code={logs.error} />
    {logs.loading ? <p role="status">正在读取运行事件…</p> : !logs.error && <>
      <p role="status">{paused ? '已暂停刷新' : '每 2 秒刷新'} · {rows.length > limit ? '仅展示最近 ' + limit + ' 条，较早事件已截断'
        : rows.length ? '共 ' + rows.length + ' 条' : '暂无运行事件'}</p>
      {!!rows.length && <ol className="log-list" aria-label="分类事件" tabIndex={0}>
        {rows.slice(-limit).reverse().map((event, i) => <li key={i}>
          <time>{timestamp(event.at)}</time>
          <b>{core(event.kind)} · {phaseName(event.phase)}</b>
          <span>{decimal(event.lines, ' 行')}</span>
          <span>{event.code ? explain(event.code) : '阶段记录'}</span>
        </li>)}
      </ol>}
    </>}
  </section>
}
