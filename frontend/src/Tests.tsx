import { useLayoutEffect, useRef, useState } from 'react'
import { Activity, Clock3, Play, Square } from 'lucide-react'
import type { Business, Filter, Issue, Job, Profile } from './business'
import { Latency, Notice, seconds } from './common'
import type { Ready } from './useBusiness'

const states: Record<string, string> = { running: '运行中', done: '已完成', cancelled: '已取消' }
const kinds: Record<string, string> = { latency: '延迟', ip: '出口', speed: '测速' }
const valid = (job?: Job | null): job is Job => !!job && ['running', 'done', 'cancelled'].includes(job.state)
const terminal = (job: Job) => job.state === 'done' || job.state === 'cancelled'
type Wait = ReturnType<Business['WaitJob']>

export function useJobs({ session, view, writable }: Ready, visible: boolean) {
  const [detail, setDetail] = useState<Job>()
  const [issue, setIssue] = useState<Issue>()
  const [readIssue, setReadIssue] = useState<Issue>()
  const [pending, setPending] = useState<'start' | 'cancel'>()
  const [cancelledRequest, setCancelledRequest] = useState<number>()
  const [waiting, setWaiting] = useState(false)
  const [reading, setReading] = useState<number>()
  const inspector = useRef(0)
  const [stopped, setStopped] = useState(false)
  const lock = useRef(false)
  const wait = useRef<Wait | undefined>(undefined)
  const active = useRef(visible)
  const { api } = session
  const running = view.jobs?.find(j => j.state === 'running')
  const current = detail ?? running

  function stopWait(local: boolean) {
    session.invalidate('wait')
    const promise = wait.current
    wait.current = undefined
    if (promise) {
      // The original cancellable promise is required. Cancelling a derived
      // async function or treating a rejection as a job state is incorrect.
      try { void Promise.resolve(promise.cancel()).catch(() => {}) } catch { /* already settled */ }
    }
    setWaiting(false)
    setStopped(local)
  }
  function clearRead() {
    inspector.current++
    session.invalidate('job')
    setReading(undefined)
    setReadIssue(undefined)
  }
  useLayoutEffect(() => {
    active.current = visible
    if (!visible) { clearRead(); stopWait(false) }
    else if (cancelledRequest !== undefined && !lock.current && !stopped) void follow(cancelledRequest)
    return () => {
      active.current = false
      session.invalidate('job')
      stopWait(false)
    }
  }, [visible, session])

  async function follow(id: number) {
    if (!active.current || wait.current) return
    clearRead()
    // Pin a task chosen from the live list before an event removes it from
    // the set of running tasks. Its terminal event still needs a detail read.
    if (current?.id === id) setDetail(old => old?.id === id ? old : current)
    setStopped(false)
    setWaiting(true)
    let original: Wait | undefined
    const reply = await session.request('wait', (g, q) => {
      original = api.WaitJob(g, q, id)
      wait.current = original
      return original
    })
    if (wait.current !== original) return
    wait.current = undefined
    setWaiting(false)
    if (!reply || !active.current) return
    setReadIssue(reply.issue)
    if (valid(reply.data) && reply.data.id === id) {
      setDetail(reply.data)
      if (terminal(reply.data)) {
        setIssue(undefined)
        setCancelledRequest(undefined)
      }
    }
  }

  async function inspect(job: Job) {
    if (lock.current || !active.current) return
    stopWait(false)
    setDetail(job)
    setIssue(undefined)
    setReadIssue(undefined)
    setReading(job.id)
    const ticket = ++inspector.current
    const reply = await session.request('job', (g, q) => api.Job(g, q, job.id))
    if (inspector.current !== ticket || !active.current) return
    setReading(undefined)
    if (!reply) return
    setReadIssue(reply.issue)
    if (valid(reply.data) && reply.data.id === job.id) {
      setDetail(reply.data)
      if (terminal(reply.data)) setCancelledRequest(old => old === job.id ? undefined : old)
    }
  }

  // A test event invalidates outstanding detail reads and sampled progress.
  // A terminal task can never be moved back to running by an old frame.
  useLayoutEffect(() => {
    clearRead()
    if (!view.jobs || !detail) return
    const next = view.jobs.find(j => j.id === detail.id)
    if (!next || terminal(next)) {
      stopWait(false)
      setIssue(undefined)
      setCancelledRequest(old => old === detail.id ? undefined : old)
      if (!next) setDetail(undefined)
      else if (!terminal(detail) || next.state !== detail.state) {
        setDetail(next)
        if (active.current && !lock.current) void inspect(next)
      }
    }
  }, [view.changed.tests])

  async function submit(filter: Filter | number) {
    if (!writable || lock.current) return
    const cancel = typeof filter === 'number'
    if (cancel && cancelledRequest === filter) return
    lock.current = true
    clearRead()
    stopWait(false)
    setPending(cancel ? 'cancel' : 'start')
    setIssue(undefined)
    const reply = await session.mutate('test', (g, q) =>
      cancel ? api.CancelJob(g, q, filter) : api.StartTest(g, q, filter), false)
    setPending(undefined)
    lock.current = false
    if (!reply) return
    setIssue(reply.issue)
    const job = reply.data
    if (cancel && reply.issue.code === 'pending') setCancelledRequest(filter)
    if (valid(job) && (!cancel || job.id === filter)) {
      setDetail(job)
      if (terminal(job)) setCancelledRequest(undefined)
      else void follow(job.id)
    } else if (cancel && reply.issue.code === 'pending') {
      void follow(filter)
    }
  }
  return { current, issue, readIssue, pending, waiting, reading, stopped, cancelledRequest, running,
    submit, inspect, follow, stopWait: () => stopWait(true) }
}

type Jobs = ReturnType<typeof useJobs>
function Results({ profiles }: { profiles: Profile[] }) {
  return profiles.length ? <ol>{profiles.map(p => <li className="heading" key={p.id}>
    <strong>{p.name} · #{p.id}</strong><Latency item={p} />
    <span className="small">{seconds(p.latencyAtSec)}</span>
  </li>)}</ol> : <p>没有可展示的结果。</p>
}

export function Tests({ model, jobs }: { model: Ready; jobs: Jobs }) {
  const { view: { groups, profiles, jobs: list, sample }, writable } = model
  const [mode, setMode] = useState('group')
  const [group, setGroup] = useState('')
  const [name, setName] = useState('')
  const [ids, setIds] = useState<number[]>([])
  const candidates = profiles?.filter(p => p.type !== 'autoselector')
  useLayoutEffect(() => {
    if (profiles) {
      const available = new Set(profiles.filter(p => p.type !== 'autoselector').map(p => p.id))
      setIds(old => old.filter(id => available.has(id)))
    }
  }, [profiles])
  const chosen = ids.filter(id => candidates?.some(p => p.id === id))
  const target = groups?.find(g => String(g.id) === group)
  const filter: Filter | undefined = mode === 'group'
    ? target && { groupId: target.id, ...(name.trim() && { name: name.trim() }) }
    : chosen.length ? { ids: chosen } : undefined
  const { current, issue, pending, waiting, running, reading } = jobs
  const progress = current?.state === 'running' && sample?.job?.id === current.id && sample.job.state === 'running'
  const occupied = running && !(current?.id === running.id && terminal(current)) ? running
    : current?.state === 'running' ? current : undefined
  return <>
    <section className="panel block">
      <div className="heading"><h2><Activity />延迟测试</h2>
        <div className="row segmented">
          <button aria-pressed={mode === 'group'} onClick={() => setMode('group')}>按组</button>
          <button aria-pressed={mode === 'ids'} onClick={() => setMode('ids')}>按节点</button>
        </div></div>
      <p>上游会访问测试目标，并跳过自动选择器。一次只能运行一个测试任务。</p>
      {mode === 'group' ? <div className="fields">
        <label className="field">测试分组<select value={target?.id ?? ''} onChange={e => setGroup(e.target.value)}>
          <option value="">选择分组</option>{groups?.map(g => <option key={g.id} value={g.id}>{g.name} · #{g.id}</option>)}
        </select></label>
        <label className="field">名称条件（可选，上游 PCRE）<input autoComplete="off" value={name}
          onChange={e => setName(e.target.value)} /></label>
      </div> : <div className="pick-list">
        {!candidates ? <p>配置列表待核对。</p> : !candidates.length ? <p>没有可测节点。</p> :
          candidates.map(p => <label className="choice" key={p.id}><input type="checkbox" checked={chosen.includes(p.id)}
            onChange={e => setIds(e.target.checked ? [...chosen, p.id] : chosen.filter(id => id !== p.id))} />
            {p.name} · #{p.id}</label>)}
      </div>}
      <div className="row"><button className="primary" disabled={!writable || !filter || !!pending || !!occupied}
        onClick={() => filter && jobs.submit(filter)}><Play />{pending === 'start' ? '提交中…' : '开始延迟测试'}</button>
        {occupied && <button className="link" disabled={!!pending || waiting || reading === occupied.id}
          onClick={() => jobs.inspect(occupied)}>占用任务 #{occupied.id}</button>}</div>
      <Notice issue={issue} />
    </section>
    {current && <section className="panel block">
      <div className="heading"><h2>任务 #{current.id}</h2><span role="status" className="tag">{states[current.state]}</span></div>
      <div className="meta"><span>开始 · {seconds(current.startedAtSec)}</span>
        {terminal(current) && <span>结束 · {seconds(current.finishedAtSec)}</span>}
        {current.profileIds && <span>{current.profileIds.length} 个目标</span>}</div>
      <Notice issue={jobs.readIssue} />
      {reading !== undefined && <p>正在核对任务 #{reading}…</p>}
      {!terminal(current) ? <>
        <div className="row">
          {waiting ? <button onClick={jobs.stopWait}>取消本地等待</button>
            : <button disabled={!!pending} onClick={() => jobs.follow(current.id)}><Clock3 />等待结果</button>}
          <button className="danger" disabled={!writable || !!pending || jobs.cancelledRequest === current.id}
            onClick={() => jobs.submit(current.id)}><Square />{pending === 'cancel' ? '正在请求取消…' : '取消任务'}</button>
        </div>
        {jobs.stopped && <p role="status">已结束本地等待，上游任务可能仍在运行。</p>}
        {jobs.cancelledRequest === current.id && <p>已请求取消，等待上游确认终态。</p>}
        <Notice issue={sample?.testIssue} />
        {progress && <><div className="heading"><h3>采样进度 · {seconds(sample.atSec)}</h3>
          {model.sampleStale && <span className="stale">采样可能陈旧</span>}</div>
          {sample.profiles?.length ? <Results profiles={sample.profiles} /> : <p>正在等待进度…</p>}</>}
      </> : current.results ? <Results profiles={current.results} />
        : <div className="row"><p>暂无结果明细。</p><button disabled={reading !== undefined}
          onClick={() => jobs.inspect(current)}>读取结果</button></div>}
    </section>}
    <section className="panel block">
      <h2>最近任务 · 最多 32 项</h2>
      {!list ? <p>任务列表待核对。</p> : !list.length ? <p>暂无任务记录。</p> :
        <ol>{list.filter(valid).slice(0, 32).map(job => <li className="heading" key={job.id}>
          <span>#{job.id} · {kinds[job.kind] ?? '测试'} · {states[job.state]}</span>
          <span className="small">{seconds(job.startedAtSec)}</span>
          <button disabled={!!pending || reading === job.id} onClick={() => jobs.inspect(job)}>查看任务 #{job.id}</button>
        </li>)}</ol>}
    </section>
  </>
}
