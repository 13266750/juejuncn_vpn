import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, vi } from 'vitest'
import { App } from './App'
import type { GroupView, ImportPreview, ManagedAPI, ManagedCoreSnapshot, ManagedIssue, ManagedProxyView, ManagedRequest,
  ManagedResult, ManagedSettings, NodeView, ProfileView, ReleaseView, RuntimeView, SourceView, TransferView, TunView,
  ConnectionPage, ManagedLogEvent, RouteView, TestJobView, TestPlanView, TrafficView } from './managed'

export const issue = (code = ''): ManagedIssue => ({ code, detail: '', status: 0, retryable: false, hint: '' })
const ok = issue()
export const expires = () => new Date(Date.now() + 60000).toISOString()
export function reply<T>(r: Pick<ManagedRequest, 'generation' | 'requestId'>, data: T, code = ''): ManagedResult<NonNullable<T>> {
  return { generation: r.generation, requestId: r.requestId, data: structuredClone(data ?? null), issue: issue(code) }
}
export function deferred<T>() {
  let resolve!: (v: T) => void
  let reject!: (reason: unknown) => void
  const promise = new Promise<T>((done, fail) => { resolve = done; reject = fail })
  return { promise, resolve, reject }
}
export const running: Partial<RuntimeView> = {
  phase: 'ready', kind: 'sing-box', version: '1.2.3', verified: true, host: '127.0.0.1', mode: 'manual',
  http: 2080, socks: 2080, stale: false, runningRevision: 3, runningProfileId: 'p', runningNodes: ['n1'],
}
export const approved = { verified: true, tun: false, observation: false }
export const release: ReleaseView = { version: '1.2.4', tag: 'v1.2.4', size: '128', publishedAt: '2026-03-10',
  capabilities: approved, blocked: ok }
export function fixture(overrides: Partial<RuntimeView> = {}) {
  const view: RuntimeView = {
    generation: 'first', revision: 3, runningRevision: 0, lastGoodRevision: 0, phase: 'stopped', kind: '', version: '',
    runningProfileId: '', runningNodes: null, candidate: { profileId: 'p', final: 'g', groups: [{ groupId: 'g', nodeId: 'n1' }] },
    mode: '', host: '', http: 0, socks: 0, pending: false, verified: false, mixed: false, clashApi: false, stats: false,
    tun: false, stale: true, closed: false, rolledBack: false, observing: false, proxyActive: false, operation: '', operationId: '',
    problem: ok, recovery: ok, proxyWarning: ok, tunWarning: ok, rollback: ok, ...overrides,
  }
  const local: ManagedCoreSnapshot = { kind: 'sing-box', revision: 12, selected: '1.2.3',
    installed: [{ version: '1.2.3', size: '100', installedAt: '2026-03-09', capabilities: approved }] }
  const xray: ManagedCoreSnapshot = { kind: 'xray', revision: 1, selected: '', installed: null }
  const mihomo: ManagedCoreSnapshot = { ...xray, kind: 'mihomo' }
  const transfer: TransferView = { jobId: '', kind: '', version: '', phase: 'idle', active: false, revision: 0,
    doneBytes: '', totalBytes: '', issue: ok, warning: ok }
  const profile: ProfileView = { id: 'p', label: '配置 1', formatLock: 'auto', preference: 'auto',
    revision: 3, sourceIds: ['s'], selected: true, nodes: 2, groups: 1, rules: 0 }
  const nodes: NodeView[] = [
    { id: 'n1', label: '节点 1', protocol: 'vmess', engines: 3 },
    { id: 'n2', label: '节点 2', protocol: 'hysteria2', engines: 1 },
  ]
  const group: GroupView = { id: 'g', label: '分组 1', selected: 'n1', members: ['n1', 'n2'] }
  const sources: SourceView[] = [{ id: 's', label: '来源 1', kind: 'links', updated: '2026-06-09', profileIds: ['p'] }]
  const delta = { added: 2, kept: 0, removed: 1, unsupported: 0, rejected: [], duplicates: 1, invalidReferences: 0 }
  const imported: ImportPreview = { id: 'import', expiresAt: expires(), changes: [delta], profile, nodes, groups: [group] }
  const settings: ManagedSettings = { http: 2080, socks: 2081, clashApi: 2090, stats: 2091, dns: 'system', logLevel: 'error', observe: false }
  const proxy: ManagedProxyView = { scope: 'wininet_default', services: [], selected: [], active: false,
    external: false, pending: false, hasBypass: false, host: '', port: 0, warning: ok }
  const tun: TunView = { enabled: false, available: false, pending: false, approved: false, elevated: false, resourcesReady: false,
    kind: view.kind, version: view.version, warning: issue('tun_unverified') }
  const login = { present: false, enabled: false }
  const routes: RouteView = { profileId: profile.id, revision: 3, compatible: 3, final: group.id, warning: ok,
    rules: [{ index: 1, match: 'domain', target: 'reject' }, { index: 2, match: 'cidr', target: 'direct' }] }
  let plannedRoutes = routes
  const test: TestPlanView = { id: 'test-plan', kind: '', runningRevision: view.runningRevision, expiresAt: expires(),
    nodeIds: null, privacy: 'private-marker' }
  const job: TestJobView = { id: 'test-job', runningRevision: view.runningRevision, kind: '', state: 'running', results: null }
  const status = { source: view.kind, at: '2026-06-09T10:00:00Z', revision: view.runningRevision,
    stale: false, available: true, code: '', reason: '' }
  const traffic: TrafficView = { status, uploadTotal: '9007199254740993', downloadTotal: '456', uploadBps: '0', downloadBps: '' }
  const connections: ConnectionPage = { status: { ...status }, offset: 0, total: 1, truncated: false,
    items: [{ protocol: 'tcp', outbound: '节点 1', upload: '13', download: '0', durationMs: '700' }] }
  const logs: ManagedLogEvent[] = [{ at: status.at, kind: 'sing-box', phase: 'checking', code: '', lines: '12' }]
  const done = async (r: ManagedRequest) => reply(r, true)
  const counts = { profiles: 1, sources: 1, nodes: 2, groups: 1, rules: 2, missingNodes: 0, missingSources: 0 }
  const backup = { counts, localAvailable: true, restored: false }
  const restored = { ...counts, nodes: 3, missingNodes: 3, missingSources: 1 }
  const restorePlan = () => ({ id: 'restore', expiresAt: expires(), mode: 'redacted', before: counts,
    after: restored, settingsChanged: true, singBoxSelected: true, xraySelected: false, mihomoSelected: false })
  const unused = async () => { throw new Error('Unexpected binding') }
  const api: ManagedAPI = {
    GetSnapshot: async () => reply({ generation: view.generation, requestId: 0 }, view),
    Start: async r => { Object.assign(view, running, { generation: 'started' }); return done(r) },
    Stop: async r => { Object.assign(view, { phase: 'stopped', stale: true, generation: 'stopped' }); return done(r) },
    Exit: done, Refresh: async r => reply(r, view), CancelWait: done, CancelPreview: done,
    PreviewApply: async r => reply(r, { id: 'apply', revision: view.revision, expiresAt: expires(), kind: local.kind,
      profileId: 'p', version: local.selected, compatible: 3, nodes: 1, rules: 0, http: 2080, socks: 2080, observe: false,
      observation: ok, disconnect: view.phase === 'ready', impact: '' }),
    ApplyPlan: done, CoreList: async (r, k) => reply(r, k === 'sing-box' ? local : k === 'mihomo' ? mihomo : xray),
    CoreAvailable: async (r, kind) => reply(r, { kind, items: [release], truncated: false, expiresAt: expires() }),
    CoreProgress: async r => reply(r, transfer),
    CoreDownload: async (r, kind) => {
      Object.assign(transfer, { jobId: 'job', kind, version: '1.2.4', active: true, phase: 'queued', totalBytes: '128' })
      return reply(r, transfer)
    },
    CoreCancel: async r => { Object.assign(transfer, { active: false, phase: 'canceled' }); return reply(r, false, 'canceled') },
    CoreSetActive: async (r, kind, version) => reply(r, { kind, version, revision: 13, warning: ok }),
    Profiles: async r => reply(r, [profile]), Profile: async r => reply(r, profile),
    Nodes: async r => reply(r, nodes), Groups: async r => reply(r, [group]), Sources: async r => reply(r, sources),
    CatalogLinks: async r => reply(r, {}),
    PreviewImport: async r => reply(r, imported), PreviewUpdate: async r => reply(r, { ...imported, id: 'update' }),
    CommitImport: done, CommitUpdate: done, SaveGroup: done, SelectNode: done, SaveProfile: done, DeleteProfile: done, RemoveSource: done,
    Settings: async r => reply(r, settings), SaveSettings: async (r, s) => { Object.assign(settings, s); return done(r) },
    ProxyStatus: async r => reply(r, proxy),
    ProxyPreview: async (r, services) => reply(r, { id: 'proxy', expiresAt: expires(), scope: proxy.scope,
      host: view.host, port: view.http, services, hasBypass: false, impact: '' }),
    ProxyTakeover: async r => { proxy.active = view.proxyActive = true; return done(r) },
    ProxyRestore: async r => { proxy.active = view.proxyActive = false; return done(r) },
    TunStatus: async r => reply(r, tun.enabled), InspectTun: async r => reply(r, tun, tun.warning.code),
    PreviewTun: async (r, enable) => reply(r, { id: 'tun', enable, kind: view.kind, version: view.version, impact: '',
      disconnect: true, runningRevision: view.runningRevision, expiresAt: expires() }),
    SetTun: done, CleanupTun: done,
    AutostartStatus: async r => reply(r, login), SetAutostart: async (r, enable) => {
      login.present = login.enabled = enable
      return reply(r, login)
    },
    Routes: async r => reply(r, routes),
    PreviewRoutes: async (r, profileId, rules, final) => {
      plannedRoutes = { ...routes, profileId, final, revision: view.revision + 1,
        rules: rules?.map(({ match, target }, i) => ({ index: i + 1, match, target })) ?? [] }
      return reply(r, { id: 'route-plan', expiresAt: expires(), previousCount: routes.rules?.length ?? 0, routes: plannedRoutes })
    },
    SaveRoutes: async r => { Object.assign(routes, plannedRoutes); view.revision++; return done(r) },
    PreviewTest: async (r, kind, nodeIds) => reply(r, Object.assign(test, { kind, nodeIds, expiresAt: expires() })),
    StartTest: async r => {
      job.kind = test.kind
      job.state = 'running'
      job.results = (job.kind === 'tcp_connect' ? test.nodeIds ?? [] : ['']).map(nodeId =>
        ({ nodeId, scope: 'private-marker', stage: 'queued', code: '', latencyMs: null, viaProxy: false }))
      Object.assign(view, { operation: 'test', operationId: job.id })
      return reply(r, job)
    },
    Job: async r => reply(r, job),
    CancelJob: async r => {
      job.state = 'canceled'
      Object.assign(view, { operation: '', operationId: '' })
      return reply(r, job)
    },
    SetSamplingVisible: done, Traffic: async r => reply(r, traffic), Connections: async r => reply(r, connections),
    GetLogs: async r => reply(r, logs), ClearLogs: unused,
    Diagnostics: async r => reply(r, { runtime: view, catalogOpen: true, registryOpen: false, logsAvailable: true }),
    ExportDiagnostics: done, ExportArchive: done, BackupPreview: async r => reply(r, backup),
    ExportPortable: done, PreviewPortable: async r => reply(r, { ...restorePlan(), mode: 'portable' }),
    PreviewRestore: async r => reply(r, restorePlan()),
    RestoreArchive: async r => {
      Object.assign(backup, { counts: restored, restored: true })
      Object.assign(view, { revision: view.revision + 1, generation: 'restored' })
      return done(r)
    },
  }
  for (const k of Object.keys(api) as (keyof ManagedAPI)[]) vi.spyOn(api, k)
  return { api: vi.mocked(api), view, profile, nodes, group, sources, local, xray, mihomo, transfer, imported, settings, proxy, tun, login,
    routes, test, job, traffic, connections, logs, restorePlan }
}
export function setup() {
  beforeEach(() => { vi.useFakeTimers() })
  afterEach(async () => {
    await act(async () => cleanup())
    vi.restoreAllMocks()
    vi.useRealTimers()
  })
}
export async function mount(f: ReturnType<typeof fixture>, page?: string) {
  const ui = render(<App api={f.api} />)
  await act(async () => {})
  if (page) await click(page)
  return ui
}
export const button = (name: string | RegExp) => screen.getByRole('button', { name }) as HTMLButtonElement
export const fill = (label: string | RegExp, value: string) => fireEvent.change(screen.getByLabelText(label), { target: { value } })
export async function click(name: string | RegExp) {
  await act(async () => { fireEvent.click(button(name)) })
}
export async function tick(ms = 2000) {
  await act(async () => { await vi.advanceTimersByTimeAsync(ms) })
}
