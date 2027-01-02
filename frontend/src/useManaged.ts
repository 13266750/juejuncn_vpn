import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { idle, ready, recovery, request, requiresReadback, type Call, type ManagedAPI,
  type ManagedResult, type Page, type RuntimeView } from './managed'

type Message = { error?: string; status?: number; success?: string }
type Options = { inspect?: boolean; interrupt?: boolean; recover?: boolean }
type Reply<T> = { data: T | null; error: string }
function cancelRead(p?: Promise<unknown>) {
  // Wails cancellable promises also reject their awaiter. That path checks live first.
  const task = p as (Promise<unknown> & { cancel?: () => unknown }) | undefined
  if (task?.cancel) void Promise.resolve(task.cancel()).catch(() => {})
}

export function useManaged(api: ManagedAPI, page: Page) {
  const [snapshot, setSnapshot] = useState<RuntimeView>()
  const [failure, fail] = useState('')
  const [visible, show] = useState(!document.hidden)
  const [message, notify] = useState<Message>({})
  const [busy, setBusy] = useState('')
  const [interrupting, interrupt] = useState(false)
  const [round, setRound] = useState(0)
  const [checking, setChecking] = useState(false)
  const [test, trackTest] = useState<{ generation: string; runningRevision: number; id: string }>()
  const readback = useRef(false)
  const lock = useRef({ writing: false, interrupt: false, reads: Promise.resolve(), sampling: Promise.resolve() }).current
  const refresh = useRef<() => void>(() => {})
  const recheck = useCallback(() => refresh.current(), [])

  useLayoutEffect(() => {
    let disposed = false
    let timer: number | undefined
    let current: Promise<ManagedResult<RuntimeView>> | undefined
    async function read() {
      window.clearTimeout(timer)
      if (disposed || document.hidden) return
      let attempt: typeof current
      try {
        attempt = current = api.GetSnapshot()
        const out = await attempt
        if (disposed || current !== attempt) return
        const v = out.data
        if (out.issue.code) fail(out.issue.code)
        else if (!v?.generation || out.generation !== v.generation || out.requestId !== 0 ||
          !Number.isSafeInteger(v.revision) || v.revision < 0) fail('invalid_response')
        else {
          setSnapshot(v)
          if (v.operation === 'test' && v.operationId) {
            trackTest({ generation: v.generation, runningRevision: v.runningRevision, id: v.operationId })
          }
          fail('')
          if (readback.current) {
            readback.current = false
            setChecking(false)
            setRound(n => n + 1)
          }
        }
      } catch {
        if (!disposed && current === attempt) fail('transport')
      } finally {
        if (!disposed && current === attempt && !document.hidden) {
          current = undefined
          timer = window.setTimeout(read, lock.writing ? 600 : 2000)
        }
      }
    }
    function restart() {
      window.clearTimeout(timer)
      cancelRead(current)
      current = undefined
      void read()
    }
    function visibility() {
      show(!document.hidden)
      if (document.hidden) setSnapshot(undefined)
      restart()
    }
    refresh.current = restart
    document.addEventListener('visibilitychange', visibility)
    void read()
    return () => {
      disposed = true
      refresh.current = () => {}
      document.removeEventListener('visibilitychange', visibility)
      window.clearTimeout(timer)
      cancelRead(current)
    }
  }, [api, lock])

  // A new page or cursor owns a fresh set of queries, forms and preview grants.
  const view = visible && !failure ? snapshot : undefined
  const scope = useMemo(() => ({ active: false, api, lock, recheck }),
    [page, api, lock, recheck, view?.generation, view?.revision])
  useLayoutEffect(() => {
    scope.active = true
    return () => { scope.active = false }
  }, [scope])
  useLayoutEffect(() => { notify({}) }, [page])

  if (!view) return { failure, recheck }
  const blocked = !!(busy || checking || interrupting || view.closed || view.operation || document.hidden)
  const disabled = blocked || recovery(view) || !idle(view) && !ready(view)
  const cursor = view
  function reloadPage() {
    // Never dispatch dependent reads or another write against a pre-commit
    // revision. A fresh snapshot must establish the next cursor first.
    readback.current = true
    setChecking(true)
    recheck()
  }
  function release(id: string) {
    if (id) void api.CancelPreview(request(cursor), id).catch(() => {})
  }
  async function run<T>(action: string, call: Call<T>, success = '', options: Options = {}): Promise<Reply<T> | undefined> {
    const { inspect, interrupt: urgent, recover } = options
    if (!scope.active || document.hidden || cursor.closed || lock.interrupt ||
      !urgent && (lock.writing || (recover ? blocked : disabled))) return
    if (urgent) { lock.interrupt = true; interrupt(true) }
    else { lock.writing = true; setBusy(action) }
    notify({})
    let reload = !inspect
    try {
      // The three platform status methods share the host job slot. Drain
      // already-started checks only. Never retry a user operation.
      if (!urgent) await lock.reads
      if (!scope.active || document.hidden) return
      const r = request(cursor)
      const out = await call(api, r)
      if (out.generation !== r.generation || out.requestId !== r.requestId) {
        reload = true
        if (scope.active) notify({ error: 'invalid_response' })
        return
      }
      const data = out.data
      if (!scope.active || document.hidden) {
        if (inspect && !out.issue.code && data && typeof data === 'object' && 'id' in data && typeof data.id === 'string') release(data.id)
        return
      }
      const error = out.issue.code || (data === null || data === false ? 'invalid_response' : '')
      if (error) {
        notify({ error, status: out.issue.status })
        // Keep import deltas on parse errors. Rereading the whole catalog
        // here would unmount the form and discard that evidence.
        reload = !inspect || requiresReadback(error)
        if (!reload) recheck()
      } else {
        const warning = data && typeof data === 'object' && 'warning' in data ? data.warning : null
        notify(warning && typeof warning === 'object' && 'code' in warning && typeof warning.code === 'string' && warning.code
          ? { error: warning.code } : { success })
      }
      return { data, error }
    } catch {
      reload = true
      if (scope.active) notify({ error: 'transport' })
    } finally {
      if (urgent) { lock.interrupt = false; interrupt(false) }
      else { lock.writing = false; setBusy('') }
      if (reload) reloadPage()
    }
  }
  function refreshPage() {
    if (cursor.phase === 'ready' && !blocked && !recovery(cursor)) {
      void run('刷新', (a, r) => a.Refresh(r), '运行入口已复核。', { recover: true })
    } else {
      notify({})
      reloadPage()
    }
  }
  const testId = test?.generation === view.generation && test.runningRevision === view.runningRevision ? test.id : ''
  const model = { view, scope, round, run, blocked, disabled, busy, interrupting, release, notify, refreshPage, testId, trackTest }
  return { model, message, failure, recheck }
}
export type Model = NonNullable<ReturnType<typeof useManaged>['model']>

// Visibility is a lease on the host sampler, independent of the write slot.
// Serialize across remounts so an old hide cannot stop the next visible page.
export function useSampling({ scope, view }: Model, enabled: boolean) {
  const [state, publish] = useState<Reply<boolean>>()
  const [attempt, retry] = useState(0)
  useLayoutEffect(() => {
    publish(undefined)
    if (!enabled) return
    let live = true
    let started = false
    async function change(on: boolean) {
      const r = request(view)
      try {
        const out = await scope.api.SetSamplingVisible(r, on)
        if (out.generation !== r.generation || out.requestId !== r.requestId) return 'invalid_response'
        return out.issue.code || (out.data === true ? '' : 'invalid_response')
      } catch { return 'transport' }
    }
    scope.lock.sampling = scope.lock.sampling.then(async () => {
      if (!live || !scope.active || document.hidden) return
      started = true
      const error = await change(true)
      if (!live || !scope.active || document.hidden) return
      if (requiresReadback(error) || error === 'invalid_response') scope.recheck()
      publish({ data: !error, error })
    })
    return () => {
      live = false
      scope.lock.sampling = scope.lock.sampling.then(async () => {
        if (!started) return
        const error = await change(false)
        if (error && scope.active && !document.hidden) publish({ data: false, error })
      })
    }
  }, [scope, enabled, view.runningRevision, attempt])
  return { sampling: enabled && state?.data === true, error: state?.error, loading: enabled && !state, retry: () => retry(n => n + 1) }
}

type ReadOptions<T> = { platform?: boolean; every?: (data: T | null) => number; key?: string; enabled?: boolean; paused?: boolean }
export function useQuery<T>(model: Model, call: Call<T>, options: ReadOptions<T> = {}) {
  const { scope, round, view } = model
  const { key = '', platform, enabled = true, paused } = options
  const [result, publish] = useState<Reply<T>>()
  const latest = useRef({ call, every: options.every })
  useLayoutEffect(() => { latest.current = { call, every: options.every } })
  useLayoutEffect(() => {
    if (paused) return
    publish(undefined)
    if (!enabled) return
    let live = true
    let timer: number | undefined
    let pending: Promise<ManagedResult<T>> | undefined
    const valid = () => live && scope.active && !document.hidden
    async function read() {
      if (!valid()) return
      if (platform && (scope.lock.writing || scope.lock.interrupt)) {
        timer = window.setTimeout(start, 800)
        return
      }
      let data: T | null = null
      let error = ''
      try {
        const r = request(view)
        const out = await (pending = latest.current.call(scope.api, r))
        if (!valid()) return
        if (out.generation !== r.generation || out.requestId !== r.requestId) error = 'invalid_response'
        else {
          data = out.data
          error = out.issue.code
        }
      } catch {
        if (!valid()) return
        error = 'transport'
      }
      pending = undefined
      if (requiresReadback(error) || error === 'invalid_response') scope.recheck()
      publish({ data, error })
      const delay = latest.current.every?.(data)
      if (delay) timer = window.setTimeout(start, delay)
    }
    function start() {
      if (platform) scope.lock.reads = scope.lock.reads.then(read)
      else void read()
    }
    // Child layout effects run before the shell activates a new scope.
    void Promise.resolve().then(() => { if (valid()) start() })
    return () => {
      live = false
      window.clearTimeout(timer)
      cancelRead(pending)
    }
  }, [scope, round, key, platform, enabled, paused])
  return { loading: !result, error: result?.error, data: result?.error ? null : result?.data, partial: result?.data }
}

export function usePreview<T extends { id: string; expiresAt: string }>(m: Model) {
  const [plan, set] = useState<T>()
  const token = useRef('')
  const mounted = useRef(false)
  const opener = useRef<Element | null>(null)
  function clear() {
    if (token.current) m.release(token.current)
    token.current = ''
    set(undefined)
  }
  useLayoutEffect(() => {
    mounted.current = true
    return () => {
      mounted.current = false
      if (token.current) m.release(token.current)
    }
  }, [m.scope])
  useEffect(() => {
    if (!plan) return
    const timeout = window.setTimeout(() => {
      clear()
      m.notify({ error: 'preview_expired' })
    }, Math.min(60000, Math.max(0, Date.parse(plan.expiresAt) - Date.now())))
    return () => window.clearTimeout(timeout)
  }, [plan])
  async function preview(call: Call<T>) {
    // The browser may blur the trigger when it becomes disabled during IPC.
    opener.current = document.activeElement
    clear()
    const out = await m.run('预览', call, '', { inspect: true })
    if (!out || !m.scope.active) return
    if (!mounted.current) {
      if (!out.error && out.data?.id) m.release(out.data.id)
      return
    }
    if (out.error) return out.data
    if (!out.data?.id || !(Date.parse(out.data.expiresAt) > Date.now())) {
      if (out.data?.id) m.release(out.data.id)
      m.notify({ error: 'preview_expired' })
      return
    }
    token.current = out.data.id
    set(out.data)
  }
  function accept(commit: (id: string) => void) {
    if (!plan || !token.current || m.disabled) return
    if (!(Date.parse(plan.expiresAt) > Date.now())) {
      clear()
      m.notify({ error: 'preview_expired' })
      return
    }
    token.current = ''
    set(undefined)
    commit(plan.id)
  }
  return { plan, preview, accept, clear, opener: opener.current }
}
