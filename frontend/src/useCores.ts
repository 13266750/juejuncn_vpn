import { useLayoutEffect, useMemo, useRef, useState } from 'react'
import type * as service from '../bindings/github.com/13266750/juejuncn_vpn/internal/host/service'
import {
  createRequests, unavailable, type CoreRelease, type CoreSelection, type CoreSnapshot,
  type CoreTransfer, type Issue, type Result,
} from './business'
import { usePolling, useVisible } from './useBusiness'

type Methods = 'CoreList' | 'CoreAvailable' | 'CoreProgress' | 'CoreDownload' | 'CoreCancel' | 'CoreSetActive'
export type CoreAPI = {
  [K in Methods]: (...args: Parameters<typeof service[K]>) => Promise<Awaited<ReturnType<typeof service[K]>>>
    & (K extends 'CoreAvailable' ? { cancel?(): void | PromiseLike<void> } : unknown)
}
type Intent = 'download' | 'cancel' | 'select'
type Receipt = Result<CoreSelection>

function useReleases(api: CoreAPI, requests: ReturnType<typeof createRequests>, visible: boolean) {
  const [result, setResult] = useState<Result<CoreRelease[] | null>>()
  const [loading, setLoading] = useState(false)
  const flight = useRef<ReturnType<CoreAPI['CoreAvailable']> | undefined>(undefined)

  function discard() {
    requests.invalidate('available')
    const old = flight.current
    flight.current = undefined
    // Only cancel the read. Retiring its sequence also covers a late success.
    if (old?.cancel) void Promise.resolve().then(() => old.cancel?.()).catch(() => {})
  }
  function cancel() {
    discard()
    setLoading(false)
  }
  useLayoutEffect(() => {
    if (!visible) setLoading(false)
    return discard
  }, [visible, requests])

  async function load() {
    if (flight.current || document.hidden) return
    setLoading(true)
    const read = requests.request<CoreRelease[] | null>('available', (g, q) => {
      flight.current = api.CoreAvailable(g, q)
      return flight.current
    })
    const current = flight.current
    const reply = await read
    if (flight.current !== current || document.hidden || !requests.active()) return
    flight.current = undefined
    setLoading(false)
    if (reply) setResult(reply)
  }
  return { load, cancel, loading, result }
}

// One mounted page per desktop generation. Core reads and writes have their own
// request keys and never take a business lease or join the business read queue.
export function useCores(api: CoreAPI, generation: string, refresh: () => void, selected: (r: Receipt) => void,
  markCanceling: (value: boolean) => void) {
  const visible = useVisible()
  const [expired, setExpired] = useState(false)
  const requests = useMemo(() => createRequests(generation, () => {
    setExpired(true)
    refresh()
  }), [generation, refresh])
  useLayoutEffect(requests.mount, [requests])
  const enabled = visible && !expired
  const releases = useReleases(api, requests, enabled)
  const [list, setList] = useState<Result<CoreSnapshot>>()
  const [loading, setLoading] = useState(true)
  const [revision, setRevision] = useState(0)
  const [progress, setProgress] = useState<Result<CoreTransfer> | null>()
  const [issue, setIssue] = useState<Issue>()
  const [pending, setPending] = useState<Intent>()
  const writing = useRef(false)
  const probe = useRef(0)
  const entering = useRef(true)
  const reload = () => setRevision(n => n + 1)

  useLayoutEffect(() => {
    if (!enabled) return
    let live = true
    setLoading(true)
    void requests.request('list', api.CoreList).then(reply => {
      if (!live || document.hidden) return
      setLoading(false)
      setList(reply)
    })
    return () => { live = false; requests.invalidate('list') }
  }, [enabled, revision, requests, api])

  function adopt(reply: Result<CoreTransfer>, initial = false) {
    setProgress(reply)
    const job = reply.data
    if (!job || job.active) return
    markCanceling(false)
    if (progress?.data?.active) setIssue(old => old?.code === 'busy' ? undefined : old)
    // On entry/resume a fresh list is already being requested.
    if (!initial && ['done', 'failed', 'canceled'].includes(job.phase)) reload()
  }

  useLayoutEffect(() => {
    if (!enabled) {
      entering.current = true
      setProgress(undefined)
    }
  }, [enabled])

  // Undefined triggers one initial probe. Only a confirmed active transfer
  // schedules another read, 400 ms after the previous one has settled.
  usePolling(enabled && !pending && (progress === undefined || !!progress?.data?.active), async () => {
    const turn = probe.current
    const reply = await requests.request('progress', api.CoreProgress)
    if (document.hidden || turn !== probe.current) return
    if (reply) adopt(reply, entering.current)
    else if (requests.active()) setProgress(null)
    entering.current = false
  }, () => { probe.current++; requests.invalidate('progress') }, 400, progress === undefined ? 0 : 400)

  async function write(intent: Intent, value = '') {
    if (!enabled || document.hidden || writing.current || !progress?.data) return
    if (intent === 'cancel' ? !progress.data.active : progress.data.active) return
    writing.current = true
    setPending(intent)
    setIssue(undefined)
    try {
      if (intent === 'select') {
        const reply = await requests.request('select', (g, q) => api.CoreSetActive(g, q, value))
        if (!reply) return
        if (reply.data) {
          // Even cleanup_failed can carry the receipt of a committed selection.
          selected(reply)
          setExpired(true)
          refresh()
        } else {
          setIssue(reply.issue.code ? reply.issue : unavailable)
          if (reply.issue.code === 'busy') setProgress(undefined)
          if (['busy', 'conflict', 'transport'].includes(reply.issue.code)) refresh()
        }
        return
      }
      if (intent === 'cancel') markCanceling(true)
      const reply = await requests.request('transfer', (g, q) => intent === 'cancel'
        ? api.CoreCancel(g, q) : api.CoreDownload(g, q, value))
      if (!reply) return
      if (reply.issue.code) setIssue(reply.issue)
      if (intent === 'cancel' && reply.issue.code) markCanceling(false)
      if (reply.data && !document.hidden) adopt(reply)
      else if (!document.hidden) {
        // A lost receipt is never permission to replay the write.
        if (!reply.issue.code) setIssue(unavailable)
        setProgress(undefined)
      }
    } finally {
      writing.current = false
      if (requests.active()) setPending(undefined)
    }
  }
  return { enabled, expired, releases, list, loading, reload, progress, issue, pending, write,
    checkProgress: () => setProgress(undefined) }
}
