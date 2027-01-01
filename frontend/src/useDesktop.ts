import { useCallback, useEffect, useRef, useState } from 'react'
import type * as service from '../bindings/github.com/13266750/juejuncn_vpn/internal/host/service'
import type { Issue, Snapshot } from '../bindings/github.com/13266750/juejuncn_vpn/internal/host/models'

export type { Issue, Snapshot }
type DesktopMethod = 'GetSnapshot' | 'Start' | 'Stop' | 'Exit' | 'Refresh' | 'CancelWait'
  | 'ChooseCandidate' | 'SetInstallation' | 'Rediscover'
export type Desktop = {
  [K in DesktopMethod]: (...args: Parameters<typeof service[K]>) => Promise<Awaited<ReturnType<typeof service[K]>>>
}
export type Action = Exclude<keyof Desktop, 'GetSnapshot'>

export function useDesktop(api: Desktop) {
  const [view, setView] = useState<Snapshot>()
  const [error, setError] = useState<Issue>()
  const [offline, setOffline] = useState(false)
  const [action, setAction] = useState<Action>()
  const [checking, setChecking] = useState(false)
  const current = useRef<Snapshot | undefined>(undefined)
  const writing = useRef(false)
  const reading = useRef(false)
  const recheck = useRef(false)
  const revision = useRef(0)
  const wake = useRef(false)
  const readNow = useRef<() => void>(() => {})

  const submit = useCallback(async (name: Action, index = -1) => {
    const generation = current.current?.generation
    if (writing.current || !generation) return
    writing.current = true
    revision.current++
    setAction(name)
    setError(undefined)
    try {
      const result = name === 'Exit' ? await api.Exit()
        : name === 'ChooseCandidate' ? await api.ChooseCandidate(generation, index)
        : await api[name](generation)
      if (result.code && generation === current.current?.generation) setError(result)
    } catch {
      // A dropped reply never implies completion or permits automatic replay.
      setOffline(true)
    } finally {
      writing.current = false
      setAction(undefined)
      readNow.current()
    }
  }, [api])

  useEffect(() => {
    let disposed = false
    let timer: number | undefined
    let lastRead = Date.now()
    let lastProbe = 0
    const schedule = () => {
      window.clearTimeout(timer)
      if (!disposed && !document.hidden) timer = window.setTimeout(read, 1000)
    }
    async function read() {
      if (disposed || document.hidden) return
      if (reading.current || writing.current) { schedule(); return }
      const start = revision.current
      reading.current = true
      try {
        const next = await api.GetSnapshot()
        if (disposed || start !== revision.current || document.hidden) return
        if (next.generation !== current.current?.generation) setError(undefined)
        if (next.proxyWarning?.code) setError(old => old?.code === next.proxyWarning?.code ? undefined : old)
        current.current = next
        setView(next)
        setOffline(false)
        const now = Date.now()
        const healthy = next.phase === 'ready' || next.phase === 'degraded'
        // A snapshot is a memory read. Only occasionally re-probe a healthy
        // instance, or refresh on resume. Failures require deliberate retry.
        if (healthy && next.canRefresh && !next.pending &&
            (wake.current || now - lastRead > 5000 || now - Date.parse(next.updatedAt) > 15000) &&
            now - lastProbe >= 5000) {
          lastProbe = now
          void submit('Refresh')
        }
        lastRead = now
        wake.current = false
        setChecking(false)
      } catch {
        if (!disposed && start === revision.current) setOffline(true)
      } finally {
        reading.current = false
        if (recheck.current && !disposed) {
          recheck.current = false
          void read()
        } else schedule()
      }
    }
    function visibility() {
      window.clearTimeout(timer)
      if (document.hidden) {
        wake.current = true
        setChecking(true)
      } else {
        void read()
      }
    }
    readNow.current = read
    document.addEventListener('visibilitychange', visibility)
    void read()
    return () => {
      disposed = true
      window.clearTimeout(timer)
      document.removeEventListener('visibilitychange', visibility)
      readNow.current = () => {}
    }
  }, [api, submit])

  const retry = useCallback(() => {
    // An in-flight desktop read may predate a committed core selection.
    if (reading.current) { revision.current++; recheck.current = true }
    else readNow.current()
  }, [])
  return { view, error, offline, action, checking, submit, retry }
}
