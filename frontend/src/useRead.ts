import { useLayoutEffect, useRef, useState } from 'react'
import type { Issue, Request, Result, Session } from './business'

// Read once per visible revision, or on an explicit recheck. Cleanup also
// retires queued work before it can reach the platform after a page change.
export function useRead<T>(session: Session, key: string, enabled: boolean, send: Request<T>, version: string | number = 0) {
  const [result, setResult] = useState<Result<T>>()
  const [attempt, setAttempt] = useState(0)
  const [loading, setLoading] = useState(false)
  const action = useRef(send)
  useLayoutEffect(() => { action.current = send })
  useLayoutEffect(() => {
    if (!enabled) { setLoading(false); return }
    let live = true
    setLoading(true)
    void session.read(key, action.current, () => live).then(reply => {
      if (!live || document.hidden) return
      setLoading(false)
      setResult(reply)
    })
    return () => { live = false; session.invalidate(key) }
  }, [session, key, enabled, version, attempt])

  function adopt(data: T | null, issue: Issue, requestId: number) {
    setResult(previous => previous && previous.requestId > requestId ? previous
      : { data, issue, requestId, generation: session.generation })
  }
  return { result, data: result?.data, issue: result?.issue, loading, adopt,
    refresh: () => setAttempt(n => n + 1), ready: enabled && !loading && !!result }
}
