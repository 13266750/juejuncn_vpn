import type * as service from '../bindings/github.com/13266750/juejuncn_vpn/internal/host/service'
import type { Issue, Result } from '../bindings/github.com/13266750/juejuncn_vpn/internal/host/models'
export type * from '../bindings/github.com/13266750/juejuncn_vpn/internal/host/models'

export type Page = 'home' | 'profiles' | 'groups' | 'routes' | 'tests' | 'traffic' | 'logs' | 'diagnostics' | 'settings' | 'cores' | 'backup'
type Methods = 'GetBusinessSnapshot' | 'SetSamplingVisible' | 'SetLogsVisible' | 'ClearLogs' | 'GetLogs'
  | 'Connect' | 'Disconnect' | 'AddGroup' | 'UpdateGroup' | 'UpdateGroups' | 'DeleteGroup' | 'ImportProfiles'
  | 'Traffic' | 'StartTest' | 'Job' | 'CancelJob' | 'WaitJob'
  | 'Routes' | 'RouteDetail' | 'SetRoute' | 'Settings' | 'SetSettings' | 'GeoAssets' | 'UpdateGeoAssets'
  | 'TunStatus' | 'SetTun' | 'ProxyStatus' | 'ProxyServices' | 'ProxyPreview' | 'ProxyPreviewServices'
  | 'ProxyTakeover' | 'ProxyRestore' | 'ProxyConfirmExit' | 'AutostartStatus' | 'SetAutostart'
  | 'BackupParts' | 'CreateBackup' | 'RestoreChooseFile' | 'RestoreProgress' | 'RestoreStatus' | 'RestoreCancel' | 'ApplyRestore'

// Keep the binding signatures, allowing ordinary promises for offline test doubles.
export type Business = {
  [K in Methods]: (...args: Parameters<typeof service[K]>) => Promise<Awaited<ReturnType<typeof service[K]>>>
    & (K extends 'WaitJob' ? { cancel(): void | PromiseLike<void> } : unknown)
}
export type Request<T> = (generation: string, requestId: number) => Promise<Result<T>>
export type Stream = 'logs' | 'sampling'
export const unavailable: Issue = {
  code: 'transport', detail: '', status: 0, retryable: false,
  hint: '未收到宿主回复。请先核对当前状态，操作可能仍在进行。',
}

let sequence = 0
function nextId() {
  sequence = sequence === Number.MAX_SAFE_INTEGER ? 0 : sequence + 1
  return sequence
}

// One instance per opaque generation. Old calls, including failed transports,
// cannot publish after disposal. Writes have separate keys for their receipts.
export function createRequests(generation: string, refresh: () => void) {
  const latest = new Map<string, number>()
  let active = true

  async function request<T>(key: string, send: Request<T>): Promise<Result<T> | undefined> {
    const requestId = nextId()
    latest.set(key, requestId)
    let reply: Result<T>
    try {
      reply = await send(generation, requestId)
    } catch {
      // Never echo transport errors or input back into the view.
      reply = { generation, requestId, issue: unavailable, data: null }
    }
    if (!active || latest.get(key) !== requestId || reply?.requestId !== requestId) return
    if (reply.issue.code === 'stale_generation') { refresh(); return }
    if (reply.generation === generation && reply.issue.code !== 'superseded') return reply
  }

  return {
    request, active: () => active,
    invalidate(key: string) { latest.delete(key) },
    mount() {
      active = true
      return () => { active = false; latest.clear() }
    },
  }
}

export function createSession(api: Business, generation: string, refresh: () => void) {
  const requests = createRequests(generation, refresh)
  const { request } = requests
  const tails: Record<Stream, Promise<unknown>> = { logs: Promise.resolve(), sampling: Promise.resolve() }
  let writeBlocked = false

  // Reads wait their turn. User intents never queue behind a read or another
  // exclusive intent. Independent group updates keep their original concurrency.
  const listeners = new Set<() => void>()
  let gate = { reading: false, writers: 0, exclusive: '', epoch: 0, entry: 0, connection: 0 }
  function publish(update: Partial<typeof gate>) {
    gate = { ...gate, ...update }
    listeners.forEach(notify => notify())
  }
  let reads = Promise.resolve()
  const writes = new Set<Promise<unknown>>()
  function read<T>(key: string, send: Request<T>, live: () => boolean) {
    const next = reads.then(async () => {
      while (writes.size) await Promise.allSettled(writes)
      if (!requests.active() || !live() || document.hidden) return
      publish({ reading: true })
      try { return await request(key, send) }
      finally { publish({ reading: false }) }
    })
    reads = next.then(() => {})
    return next
  }
  async function mutate<T>(key: string, send: Request<T>, exclusive = true) {
    if (writeBlocked && key !== 'restore' && key !== 'confirm-exit') return
    if (!requests.active() || document.hidden || gate.reading || gate.exclusive || exclusive && gate.writers) return
    publish({ writers: gate.writers + 1, exclusive: exclusive ? key : '', epoch: gate.epoch + 1 })
    const call = request('write:' + key, send)
    writes.add(call)
    try { return await call }
    finally {
      writes.delete(call)
      const connection = ['node', 'route', 'change:delete'].includes(key)
      const entry = connection || key === 'tun' || key === 'restore'
      publish({ writers: gate.writers - 1, exclusive: '', entry: gate.entry + Number(entry),
        connection: gate.connection + Number(connection) })
      if (requests.active() && (entry || key === 'takeover' || key === 'preview')) refresh()
    }
  }

  // A slow "show" must finish before "hide", even when the component has
  // already unmounted. Clearing logs participates in the same ordered queue.
  function control(stream: Stream, action: boolean | 'clear') {
    const next = tails[stream].then(() => request('control:' + stream, (g, q) =>
      action === 'clear' ? api.ClearLogs(g, q) : stream === 'logs'
        ? api.SetLogsVisible(g, q, action) : api.SetSamplingVisible(g, q, action)))
    tails[stream] = next
    return next
  }

  return {
    generation, api, ...requests, control, read, mutate, refresh,
    blockWrites(value: boolean) { writeBlocked = value },
    gate: () => gate,
    subscribe(notify: () => void) {
      listeners.add(notify)
      return () => { listeners.delete(notify) }
    },
  }
}
export type Session = ReturnType<typeof createSession>
