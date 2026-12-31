import { useLayoutEffect, useRef, useState } from 'react'
import type { RestoreNote } from './ArchiveRecovery'
import {
  unavailable, type Issue, type RestoreArchive, type RestoreChange,
  type RestoreInspection, type RestoreProgress, type Result,
} from './business'
import { usePolling, type Controller } from './useBusiness'

export const partOrder = ['profiles', 'routes', 'settings', 'otp', 'ip_lists', 'icons']
export const platforms = new Map([['winnt', 'Windows'], ['darwin', 'macOS'], ['linux', 'Linux'], ['unknown', '未知平台']])
export const inspectionBudget = 120_000

export function validParts(ids: string[] | null): ids is string[] {
  return Array.isArray(ids) && ids.length > 0 && new Set(ids).size === ids.length && ids.every(id => partOrder.includes(id))
}
function validArchive(a?: RestoreArchive | null): a is RestoreArchive & { parts: string[] } {
  return !!a && platforms.has(a.platform) && validParts(a.parts) &&
    (a.createdAt === '' || /^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}$/.test(a.createdAt))
}
const invalid = { ...unavailable, code: 'invalid_response', hint: '归档信息无法核实，请复查或重新选择。' }
const terminal = ['failed', 'interrupted', 'discarding', 'rejected']
const submitted = ['applying', 'applied', 'unconfirmed']
const progressKey = 'archive-progress'
const statusKey = 'archive-status'
type Stage = 'idle' | 'probe' | 'transfer' | 'inspect' | 'review' | 'paused' | 'tracking' | 'sealed'
type Flow = {
  stage: Stage
  progress?: RestoreProgress
  issue?: Issue
  readback?: Issue
  archive?: RestoreArchive & { parts: string[] }
  deadline?: number
  manual?: boolean
  expired?: boolean
}
const idle: Flow = { stage: 'idle' }
const statusStage = (stage: Stage) => stage === 'inspect' || stage === 'tracking'
const polls = (stage: Stage) => statusStage(stage) || stage === 'probe' || stage === 'transfer'
const timeout = (flow: Flow): Flow => ({
  ...flow, stage: flow.stage === 'tracking' ? 'sealed' : 'paused', expired: true, manual: false,
})

// Only an independent inspection may publish a review. A late progress read
// must never undo a completed check, a discard, or a consumed confirmation.
function advance(flow: Flow, reply: Result<RestoreInspection | RestoreProgress>, status: boolean, now: number): Flow {
  if (!polls(flow.stage) || status && !statusStage(flow.stage)) return flow
  if (flow.deadline && now >= flow.deadline) return timeout(flow)
  const { data, issue } = reply
  const readback = data && 'readback' in data ? data.readback : undefined
  const pending = issue.code === 'pending'
  const fault = (issue.code && !pending) || readback?.code
  const before = flow.progress
  const mismatch = before?.restoreId && data?.restoreId && before.restoreId !== data.restoreId
  const progress = data?.state && !mismatch ? data : before
  const paused: Flow = { stage: 'paused', progress, issue, readback }
  if (flow.stage === 'tracking') {
    // Status may report pending with no reference after the apply barrier.
    // No response from these two reads can restore permission to apply.
    const next = { ...flow, issue: issue.code ? issue : flow.issue, readback: readback?.code ? readback : flow.readback }
    return fault || flow.manual || data?.state === 'applied' ? { ...next, stage: 'sealed' } : next
  }
  if (submitted.includes(progress?.state ?? '') || issue.code === 'restore_already_applied') {
    return { ...paused, stage: 'sealed' }
  }
  if (fault) return paused
  if (!data?.state && !pending) return data && !data.restoreId && !status ? idle : { ...paused, issue: invalid }
  if (mismatch || before?.sizeBytes && data?.sizeBytes && before.sizeBytes !== data.sizeBytes) {
    return { ...paused, issue: invalid }
  }
  if (!progress) return { ...paused, issue: invalid }
  const { state, restoreId, receivedBytes, sizeBytes } = progress
  if (terminal.includes(state)) return paused
  if (state === 'hashing' || state === 'uploading') return { stage: 'transfer', progress, issue }
  if (!restoreId || !['inspecting', 'pending', 'complete'].includes(state)) return { ...paused, issue: invalid }
  if (status && state === 'complete' && !pending) {
    if (!data || !('archive' in data) || !validArchive(data.archive) ||
        !Number.isSafeInteger(sizeBytes) || sizeBytes <= 0 || sizeBytes > 1024 ** 3 || receivedBytes !== sizeBytes) {
      return { ...paused, issue: invalid }
    }
    return { stage: 'review', progress, archive: data.archive }
  }
  if (status && flow.manual) return { ...paused, expired: true }
  return { ...flow, stage: 'inspect', progress, issue: status || issue.code ? issue : flow.issue,
    deadline: flow.deadline ?? now + inspectionBudget }
}

type Outcome = 'applied' | 'applying' | 'unconfirmed' | 'rejected' | 'recheck'
type Receipt = { outcome: Outcome; reply?: Result<RestoreChange> }
function outcomeOf(reply: Result<RestoreChange> | undefined, id: string, parts: string[]): Outcome {
  if (!reply) return 'unconfirmed'
  const { data, issue } = reply
  if (data && data.restoreId === id && data.dispatched && !issue.code && data.state === 'applied' && data.restarting &&
      validParts(data.restored) && data.restored.length === parts.length && data.restored.every(p => parts.includes(p)) &&
      Number.isSafeInteger(data.skippedRules) && data.skippedRules >= 0) return 'applied'
  if (data?.restoreId === id && data.state === 'applying' && issue.code === 'pending') return 'applying'
  if (data?.needsVerification || data?.restarting || !issue.code ||
      ['pending', 'unconfirmed', 'transport', 'timeout', 'api_unreachable', 'restarting', 'exiting',
        'canceled', 'restore_already_applied'].includes(issue.code)) return 'unconfirmed'
  if (data?.state === 'rejected' && data.restoreId === id) return 'rejected'
  return !data?.dispatched && !data?.state ? 'recheck' : 'unconfirmed'
}

export function useRestore(model: Controller, open: boolean, remember: (note?: RestoreNote) => void) {
  const { session, enabled, allowed, free, writeBlocked } = model
  const { api, generation } = session
  const [flow, setFlow] = useState<Flow>(idle)
  const [cancellation, setCancellation] = useState<'local' | 'discarded' | 'unconfirmed'>()
  const [receipt, setReceipt] = useState<Receipt>()
  const [busy, setBusy] = useState<'choose' | 'cancel' | 'apply'>()
  const lock = useRef(false)
  const mounted = useRef(false)
  const visible = open && enabled && !!model.view
  const { stage, progress, deadline } = flow
  const following = stage === 'tracking'
  const paused = stage === 'paused'
  const available = visible && !busy && !writeBlocked
  const poll = visible && !busy && (!writeBlocked || following)
  const writable = available && allowed && free
  const sealed = following || stage === 'sealed'
  const canChoose = writable && !sealed && !progress?.restoreId && (stage === 'idle' || paused)
  const canCancel = available && !sealed && model.gate.exclusive !== 'backup' && progress?.state !== 'discarding' &&
    !!(progress?.restoreId || stage === 'transfer')
  const canApply = writable && stage === 'review' && !!progress?.restoreId && !!flow.archive
  const canCheck = visible && !busy && (paused || stage === 'sealed' && receipt?.outcome === 'applying')
  const retire = () => { session.invalidate(progressKey); session.invalidate(statusKey) }

  useLayoutEffect(() => {
    mounted.current = true
    return () => { mounted.current = false; retire() }
  }, [session])
  useLayoutEffect(() => {
    if (!visible || writeBlocked) {
      setFlow(old => old.stage === 'review' ? { stage: 'probe' } : old)
    } else if (!lock.current) {
      setFlow(old => old.stage === 'idle' || old.stage === 'review' ? { stage: 'probe' } : old)
    }
  }, [visible, writeBlocked])

  // Each lane has at most one outstanding request. Both bypass the platform
  // queue so that an inspection cannot delay progress or explicit cancellation.
  usePolling(poll && polls(stage) && !flow.manual, async () => {
    if (deadline && Date.now() >= deadline) return
    const reply = await session.request(progressKey, api.RestoreProgress)
    if (reply && !document.hidden) {
      const now = Date.now()
      setFlow(old => advance(old, reply, false, now))
    }
  }, () => session.invalidate(progressKey), 1000, stage === 'probe' ? 0 : 1000)
  usePolling(poll && statusStage(stage), async () => {
    if (deadline && Date.now() >= deadline) return
    const reply = await session.request(statusKey, api.RestoreStatus)
    if (reply && !document.hidden) {
      const now = Date.now()
      setFlow(old => advance(old, reply, true, now))
    } else if (!document.hidden && flow.manual) {
      setFlow(old => old === flow ? timeout(old) : old)
    }
  }, () => session.invalidate(statusKey), 500)
  useLayoutEffect(() => {
    if (!poll || !deadline || !statusStage(stage)) return
    const finish = () => setFlow(old => old.deadline === deadline && statusStage(old.stage) ? timeout(old) : old)
    const left = deadline - Date.now()
    if (left <= 0 || left > inspectionBudget) { finish(); return }
    const timer = window.setTimeout(finish, left)
    return () => window.clearTimeout(timer)
  }, [poll, deadline, stage])

  function start(action: NonNullable<typeof busy>) {
    if (lock.current || document.hidden) return false
    lock.current = true
    retire()
    setBusy(action)
    setCancellation(undefined)
    setReceipt(undefined)
    setFlow(idle)
    return true
  }
  function finish() {
    lock.current = false
    setBusy(undefined)
    return mounted.current
  }
  async function choose() {
    if (!canChoose || !start('choose')) return
    const reply = await session.mutate('choose-restore', api.RestoreChooseFile)
    if (!finish() || reply?.issue.code === 'canceled') return
    if (!reply || reply.issue.code === 'transport' || reply.issue.code === 'busy') {
      setFlow({ stage: 'paused', issue: reply?.issue ?? unavailable })
      return
    }
    setFlow(advance({ stage: 'probe' }, reply, false, Date.now()))
  }
  async function cancel() {
    if (!canCancel || !start('cancel')) return
    const reply = await session.request('archive-cancel', api.RestoreCancel)
    if (!finish()) return
    const data = reply?.data
    const local = reply?.issue.code === 'canceled' && !data?.restoreId && !progress?.restoreId
    const discarded = data?.discarded && !reply?.issue.code && data.readback.code === '' &&
      !!data.restoreId && (!progress?.restoreId || progress.restoreId === data.restoreId)
    if (local || discarded) setCancellation(local ? 'local' : 'discarded')
    else {
      setCancellation('unconfirmed')
      setFlow({ stage: reply?.issue.code === 'restore_already_applied' ? 'sealed' : 'paused',
        progress, issue: reply?.issue ?? unavailable, readback: data?.readback })
    }
  }
  function recheck() {
    if (!canCheck || lock.current) return
    setCancellation(undefined)
    if (stage === 'sealed') {
      setFlow({ stage: 'tracking', progress, manual: true })
      return
    }
    setReceipt(undefined)
    // A 404 or an inconclusive deletion may have retired the host's reference.
    // Ask for local progress first instead of repeatedly checking an absent upload.
    const missing = [flow.issue, flow.readback, receipt?.reply?.issue, receipt?.reply?.data?.readback]
      .some(p => p?.status === 404 || p?.code === 'not_found' || p?.code === 'restore_not_ready')
    const inspect = !missing && !cancellation && progress?.restoreId && ['inspecting', 'complete', 'pending'].includes(progress.state)
    setFlow(inspect ? { stage: 'inspect', progress, manual: true } : { stage: 'probe' })
  }
  async function apply(parts: string[]) {
    if (!canApply || !validParts(parts) || !parts.every(p => flow.archive?.parts.includes(p)) || !start('apply')) return
    remember({ generation, state: 'submitting' })
    const reply = await session.mutate('apply-restore', (g, q) => api.ApplyRestore(g, q, parts, true))
    if (!finish()) return
    const outcome = outcomeOf(reply, progress.restoreId, parts)
    setReceipt({ outcome, reply })
    if (outcome === 'rejected' || outcome === 'recheck') {
      remember(undefined)
      setFlow({ stage: 'paused', progress: { ...progress, state: outcome === 'rejected' ? 'rejected' : progress.state } })
    } else {
      remember({ generation, state: outcome, skippedRules: outcome === 'applied' ? reply?.data?.skippedRules : undefined })
      setFlow(outcome === 'applying' ? { stage: 'tracking', progress, deadline: Date.now() + inspectionBudget }
        : { stage: 'sealed', progress })
    }
    session.refresh()
  }
  return { flow, receipt, cancellation, busy, sealed, canChoose, canCancel, canApply, canCheck, choose, cancel, apply, recheck }
}
export type Restore = ReturnType<typeof useRestore>
