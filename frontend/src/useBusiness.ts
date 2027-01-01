import { useEffect, useLayoutEffect, useMemo, useRef, useState, useSyncExternalStore } from 'react'
import {
  createSession, unavailable, type Business, type BusinessSnapshot, type Catalog, type Issue,
  type Page, type Revisions, type Session, type Snapshot, type Stream,
} from './business'

const watchWindow = (notify: () => void) => {
  document.addEventListener('visibilitychange', notify)
  return () => document.removeEventListener('visibilitychange', notify)
}
const isVisible = () => !document.hidden
export const useVisible = () => useSyncExternalStore(watchWindow, isVisible)

// Schedule from completion, never enqueue ticks. A hide/show cycle invalidates
// the old read and waits for it to settle before polling this generation again.
export function usePolling(enabled: boolean, poll: () => Promise<void>, invalidate: () => void, interval = 1000, delay = 0) {
  const work = useRef(poll)
  const cancel = useRef(invalidate)
  const flight = useRef<Promise<void> | undefined>(undefined)
  useLayoutEffect(() => { work.current = poll; cancel.current = invalidate })
  useLayoutEffect(() => {
    if (!enabled) return
    let stopped = false
    let timer: number | undefined
    async function read() {
      if (flight.current) await flight.current
      if (stopped || document.hidden) return
      flight.current = work.current()
      await flight.current
      flight.current = undefined
      if (!stopped) timer = window.setTimeout(read, interval)
    }
    if (delay) timer = window.setTimeout(read, delay)
    else void read()
    return () => {
      stopped = true
      window.clearTimeout(timer)
      cancel.current()
    }
  }, [enabled, interval, delay])
}

function useStream(session: Session, name: Stream, owner: Page | undefined, snapshot?: BusinessSnapshot) {
  const [open, setOpen] = useState(false)
  const [issue, setIssue] = useState<Issue>()
  const [attempt, setAttempt] = useState(0)
  const retry = () => setAttempt(n => n + 1)
  useLayoutEffect(() => {
    setOpen(false)
    setIssue(undefined)
    if (!owner) return
    let stopped = false
    void session.control(name, true).then(result => {
      if (stopped) return
      if (result?.data === true && !result.issue.code) setOpen(true)
      else setIssue(result?.issue.code ? result.issue : unavailable)
    })
    return () => {
      stopped = true
      void session.control(name, false)
    }
  }, [session, name, owner, attempt])
  // Wait for another ready snapshot before retrying a preparation race.
  const last = useRef(snapshot)
  useEffect(() => {
    if (snapshot !== last.current && snapshot?.ready && issue?.code === 'preparing') retry()
    last.current = snapshot
  }, [snapshot, issue])
  return { open: !!owner && open, issue, retry }
}

type Resource = 'groups' | 'profiles' | 'status'
export function useBusiness(api: Business, desktop: Snapshot, page: Page, blocked: boolean, refresh: () => void, writeBlocked: boolean) {
  const session = useMemo(() => createSession(api, desktop.generation, refresh), [api, desktop.generation, refresh])
  useLayoutEffect(session.mount, [session])
  useLayoutEffect(() => { session.blockWrites(writeBlocked) }, [session, writeBlocked])
  const gate = useSyncExternalStore(session.subscribe, session.gate)
  const visible = useVisible()
  const [view, setView] = useState<BusinessSnapshot>()
  const online = (desktop.phase === 'ready' || desktop.phase === 'degraded') &&
    (desktop.canOperate || !!view) && !['stop', 'exit'].includes(desktop.pending)
  const enabled = online && visible
  const [issue, setIssue] = useState<Issue>()
  const [missing, setMissing] = useState(false)
  const evidence = useRef<Partial<Record<Resource, number>>>({})

  usePolling(enabled, async () => {
    const reply = await session.request('snapshot', api.GetBusinessSnapshot)
    if (!reply || document.hidden) return
    setIssue(reply.issue)
    const next = reply.data
    setMissing(!next?.ready)
    if (!next?.ready) return
    setView(prev => {
      if (!prev) return next
      if (next.revision < prev.revision) return prev
      // The host merges events and post-write reads. The sample can change
      // every second even if no resource revision has moved.
      const newer = (kind: keyof Revisions) => next.changed[kind] > prev.changed[kind]
      return {
        ...next,
        node: newer('status') ? next.node : prev.node,
        groups: newer('groups') ? next.groups ?? prev.groups : prev.groups ?? next.groups,
        profiles: newer('profiles') ? next.profiles ?? prev.profiles : prev.profiles ?? next.profiles,
        jobs: newer('tests') ? next.jobs ?? prev.jobs : prev.jobs ?? next.jobs,
      }
    })
  }, () => session.invalidate('snapshot'))

  // A receipt can arrive before the next poll. Never let an earlier snapshot
  // or a missing readback erase it, or overwrite newer event evidence with it.
  function reconcile(current: Partial<Catalog> | null | undefined, id: number) {
    if (!view || !current) return
    session.invalidate('snapshot')
    const order = evidence.current
    const accepted = {
      groups: current.groups != null && (order.groups ?? -1) < id,
      profiles: current.profiles != null && (order.profiles ?? -1) < id,
      status: !!current.node?.state && (order.status ?? -1) < id,
    }
    for (const key of Object.keys(accepted) as Resource[]) if (accepted[key]) order[key] = id
    setView(prev => !prev ? prev : {
      ...prev,
      node: accepted.status && prev.changed.status === view.changed.status ? current.node! : prev.node,
      profiles: accepted.profiles && prev.changed.profiles === view.changed.profiles ? current.profiles! : prev.profiles,
      groups: accepted.groups && prev.changed.groups === view.changed.groups ? current.groups! : prev.groups,
    })
  }

  const ready = enabled && !!view && !missing
  const samplingPage = ready && (page === 'home' || page === 'traffic' || page === 'tests') ? page : undefined
  const sampling = useStream(session, 'sampling', samplingPage, view)
  const logs = useStream(session, 'logs', ready && page === 'logs' ? page : undefined, view)
  const [firstFrame, setFirstFrame] = useState<number>()
  const frame = view?.sample
  useLayoutEffect(() => {
    if (!sampling.open) setFirstFrame(undefined)
    else if (view?.sampling && frame) setFirstFrame(first => first ?? frame.atSec)
  }, [sampling.open, frame, view?.sampling])
  const stale = !ready || !!(view?.stale || issue?.code || desktop.stale)
  const platform = visible && !blocked && !desktop.pending
  const allowed = !writeBlocked && !stale && platform && desktop.canOperate && desktop.phase === 'ready'
  const writable = allowed && !gate.reading && !gate.exclusive
  const free = !gate.reading && !gate.writers
  const sampleStale = stale || !sampling.open || !view?.sampling || !frame ||
    frame.stale || firstFrame === undefined || firstFrame === frame.atSec
  return { session, enabled, visible, online, view, issue, stale, writable, sampling, logs, sampleStale, reconcile,
    desktop, platform, allowed, writeBlocked, gate, free }
}

export type Controller = ReturnType<typeof useBusiness>
export type Ready = Controller & { view: BusinessSnapshot }
