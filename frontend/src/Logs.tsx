import { useLayoutEffect, useRef, useState } from 'react'
import { Eraser, Pause, Play } from 'lucide-react'
import type { Issue, Logs as Buffer } from './business'
import { Notice, seconds } from './common'
import { usePolling, type Ready } from './useBusiness'

const levels: Record<string, string> = { info: '信息', warning: '警告', error: '错误', debug: '调试' }
const summaries = new Set(['操作超时', '订阅记录', '导入记录', '连接记录', '域名解析记录', '路由记录', '核心记录'])
const total = (data?: Buffer) => (data?.lines?.length ?? 0) + (data?.evicted ?? 0)

export function Logs({ model }: { model: Ready }) {
  const { session, logs } = model
  const [data, setData] = useState<Buffer>()
  const [paused, setPaused] = useState<Buffer>()
  const [level, setLevel] = useState('')
  const [issue, setIssue] = useState<Issue>()
  const [clearIssue, setClearIssue] = useState<Issue>()
  const [halted, setHalted] = useState(false)
  const [clearing, setClearing] = useState(false)
  const lock = useRef(false)
  const viewport = useRef<HTMLOListElement>(null)

  useLayoutEffect(() => {
    if (logs.open) { setHalted(false); setIssue(undefined) }
  }, [logs.open])
  usePolling(logs.open && !halted && !clearing, async () => {
    const reply = await session.request('logs', session.api.GetLogs)
    if (!reply || document.hidden) return
    const { data: next, issue: problem } = reply
    setIssue(problem)
    if (next) setData(next)
    if (next?.visible === false || ['forbidden', 'rejected', 'stale_generation'].includes(problem.code) ||
        problem.code && !problem.retryable && !['preparing', 'transport', 'timeout'].includes(problem.code)) setHalted(true)
  }, () => session.invalidate('logs'))

  async function clear() {
    if (lock.current || !logs.open) return
    lock.current = true
    session.invalidate('logs')
    setClearIssue(undefined)
    setClearing(true)
    const reply = await session.control('logs', 'clear')
    lock.current = false
    setClearing(false)
    if (!reply) return
    setClearIssue(reply.issue)
    if (!reply.issue.code && reply.data !== null) {
      setPaused(undefined)
      setData({ visible: reply.data, lines: [], more: false, dropped: 0, evicted: 0 })
      setHalted(!reply.data)
    }
  }
  const shown = paused ?? data
  const lines = shown?.lines?.filter(line => !level || line.level === level)
  useLayoutEffect(() => {
    const list = viewport.current
    if (list && !paused) list.scrollTop = list.scrollHeight
  }, [paused, level, shown?.lines?.at(-1)?.seq])
  return <section className="panel block">
    <div className="heading">
      <h2>本地日志摘要</h2>
      <div className="row">
        <button disabled={!data || clearing} onClick={() => setPaused(paused ? undefined : data)}>
          {paused ? <><Play />继续追随</> : <><Pause />暂停追随</>}</button>
        <button disabled={clearing || !logs.open} onClick={clear}><Eraser />清空本地视图</button>
      </div>
    </div>
    <p>只展示本地生成的摘要，最多保留 400 行。清空会保留读取位置，不删除上游日志。</p>
    <Notice issue={issue} />
    <Notice issue={clearIssue} title="清空本地视图未确认" />
    {halted && <div className="row"><span className="stale">日志读取已停止</span>
      <button disabled={clearing} onClick={logs.retry}>重新开启日志</button></div>}
    {!halted && issue?.code && <p>等待日志恢复，保留上次读取的摘要。</p>}
    <div className="heading">
      <label className="row small">日志级别<select value={level} onChange={e => setLevel(e.target.value)}>
        <option value="">全部</option>{Object.entries(levels).map(([key, label]) => <option value={key} key={key}>{label}</option>)}
      </select></label>
      {data && <div className="row small"><span>上游缺失 {data.dropped}</span><span>本地淘汰 {data.evicted}</span>
        {data.more && <span className="stale">还有更多，正在续读</span>}</div>}
    </div>
    {paused && <div className="stale">已暂停追随 · 新增 {Math.max(0, total(data) - total(paused))} 行</div>}
    {lines ? lines.length ? <ol className="log-list" ref={viewport} tabIndex={0} aria-label="日志行">
      {lines.map(line => <li key={line.seq}><span>#{line.seq}</span><time>{seconds(line.timeSec)}</time>
        <b data-level={Object.hasOwn(levels, line.level) ? line.level : 'info'}>
          {Object.hasOwn(levels, line.level) ? levels[line.level] : '信息'}</b>
        <span>{summaries.has(line.text) ? line.text : '日志内容已隐藏'}</span></li>)}
    </ol> : <p>{level ? '此级别暂无记录。' : '本地视图暂无日志。'}</p>
      : !halted && !logs.issue && !issue?.code && <p>正在读取本地日志…</p>}
  </section>
}
