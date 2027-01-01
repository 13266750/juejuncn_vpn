import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, vi } from 'vitest'
import { App } from './App'
import type {
  Business, BusinessSnapshot, Change, Group, Issue, Job, Logs, Node, Profile, ProxyState, Result, Sample, Snapshot, TunStatus,
} from './business'
import type { Desktop } from './useDesktop'
import type { CoreAPI } from './useCores'
import type { CoreSnapshot, CoreTransfer } from './business'

export const ok = problem('')
export function problem(code: string, hint = '', retryable = false): Issue {
  return { code, hint, status: 0, detail: '', retryable }
}
export function reply<T>(generation: string, requestId: number, data: T | null, issue = ok): Result<T> {
  return { generation, requestId, data, issue }
}
export function deferred<T>() {
  let resolve!: (v: T) => void
  let reject!: () => void
  const promise = new Promise<T>((yes, no) => { resolve = yes; reject = no })
  return { promise, resolve, reject }
}
export function waiting() {
  const next = deferred<Result<Job>>()
  const cancel = vi.fn(() => next.reject())
  return Object.assign(next.promise, { cancel, resolve: next.resolve })
}
export function group(id: number, name: string, fields: Partial<Group> = {}): Group {
  return { id, name, subscription: false, archived: false, profileCount: 1, updatedAtSec: 0,
    routeId: -1, importRoute: false, ...fields }
}
export function node(fields: Partial<Node> = {}): Node {
  return { state: 'idle', running: false, hasProfile: false, profileId: 0, groupId: 0, lastProfileId: 0,
    routeId: -1, tun: false, systemProxy: false, killSwitch: 'off', restartNeeded: false, ...fields }
}
export function profile(id: number, name: string, fields: Partial<Profile> = {}): Profile {
  return { id, name, groupId: 0, type: '示例类型', running: false, latencyMs: 0, latencyAtSec: 0,
    latencyState: 'untested', downloadBitsPerSec: 0, uploadBitsPerSec: 0, ...fields }
}
export function change(fields: Partial<Change> = {}): Change {
  return { created: false, readback: ok, ...fields }
}
export function job(id = 0, fields: Partial<Job> = {}): Job {
  return { id, state: 'running', kind: 'latency', profileIds: [0], startedAtSec: 100, finishedAtSec: 0, ...fields }
}
export function sample(fields: Partial<Sample> = {}): Sample {
  const zero = { upBytesPerSec: 0, downBytesPerSec: 0 }
  return { stale: false, atSec: 100, live: { proxy: zero, direct: zero, sampledAtSec: 100 }, liveIssue: ok,
    connections: null, connectionsIssue: ok, job: null, profiles: [], testIssue: ok, ...fields }
}
export function snapshot(fields: Partial<BusinessSnapshot> = {}): BusinessSnapshot {
  return {
    ready: true, stale: false, revision: 1,
    changed: { status: 1, groups: 1, profiles: 1, tests: 1, routes: 1, routeDetail: 1, warp: 1, settings: 1 },
    node: node(), groups: [group(0, '示例普通组'), group(1, '示例订阅组', { subscription: true })],
    profiles: [profile(0, '示例甲'), profile(1, '示例乙', { groupId: 1 })], jobs: [],
    sampling: false, sample: null, ...fields,
  }
}

export function proxy(fields: Partial<ProxyState> = {}): ProxyState {
  return { scope: 'wininet_default', serviceCount: 0, manual: false, hasBypass: false, preserveBypass: false,
    reversible: false, active: false, pending: false, completed: 0, ...fields }
}
export function tun(fields: Partial<TunStatus> = {}): TunStatus {
  return { node: node(), headless: true, core: true, capability: 'available', conflict: false, enableIssue: ok,
    tunPrivilegeWarning: false, killSwitchPrivilegeWarning: false,
    active: false, degraded: '', killSwitchCapable: false, killSwitchError: '', ...fields }
}

export function fixture(fields: Partial<BusinessSnapshot> = {}) {
  const desktop: Snapshot = {
    generation: 'example.epoch.0', discovery: 'found', phase: 'ready', candidates: [],
    updatedAt: new Date().toISOString(), stale: false, processAlive: true, apiReachable: true,
    coreAlive: true, nodeRunning: false, nodeState: 'idle', profileId: '', version: '', coreVersion: '',
    headless: true, tunKnown: false, tunCapable: false, protectionCapable: false, tun: false,
    tunPrivilegeWarning: false, killSwitchPrivilegeWarning: false,
    systemProxy: false, protection: '', restartNeeded: false, degraded: '', port: 0,
    problem: ok, notice: ok, diagnostics: [], pending: '', canStart: false, canChoose: false,
    canStop: true, canRefresh: true, canCancel: false, canOperate: true,
  }
  const business = snapshot(fields)
  const cores: CoreSnapshot = { supported: true, activeVersion: '', activeValid: false, installed: [], issue: ok }
  const transfer: CoreTransfer = { active: false, phase: 'idle', tag: '', version: '', doneBytes: 0, totalBytes: 0, issue: ok }
  const logs: Logs = { visible: true, lines: [], dropped: 0, evicted: 0, more: false }
  const command = () => vi.fn(async () => ok)
  const api = {
    GetSnapshot: vi.fn(async () => ({ ...desktop })), Start: command(), Stop: command(), Exit: command(),
    Refresh: command(), CancelWait: command(), ChooseCandidate: command(), Rediscover: command(), SetInstallation: command(),
    CoreList: vi.fn<CoreAPI['CoreList']>(async (g, q) => reply(g, q, structuredClone(cores), cores.issue)),
    CoreAvailable: vi.fn<CoreAPI['CoreAvailable']>(async (g, q) => reply(g, q, [])),
    CoreProgress: vi.fn<CoreAPI['CoreProgress']>(async (g, q) => reply(g, q, { ...transfer })),
    CoreDownload: vi.fn<CoreAPI['CoreDownload']>(async (g, q, tag) =>
      reply(g, q, { ...transfer, active: true, phase: 'preparing', tag })),
    CoreCancel: vi.fn<CoreAPI['CoreCancel']>(async (g, q) => reply(g, q, { ...transfer })),
    CoreSetActive: vi.fn<CoreAPI['CoreSetActive']>(),
    GetBusinessSnapshot: vi.fn<Business['GetBusinessSnapshot']>(async (g, q) => reply(g, q, structuredClone(business))),
    SetSamplingVisible: vi.fn<Business['SetSamplingVisible']>(async (g, q, visible) => {
      business.sampling = visible
      return reply(g, q, visible)
    }),
    SetLogsVisible: vi.fn<Business['SetLogsVisible']>(async (g, q, visible) => reply(g, q, visible)),
    ClearLogs: vi.fn<Business['ClearLogs']>(async (g, q) => {
      Object.assign(logs, { lines: [], dropped: 0, evicted: 0, more: false })
      return reply(g, q, true)
    }),
    GetLogs: vi.fn<Business['GetLogs']>(async (g, q) => reply(g, q, structuredClone(logs))),
    AddGroup: vi.fn<Business['AddGroup']>(), ImportProfiles: vi.fn<Business['ImportProfiles']>(),
    UpdateGroup: vi.fn<Business['UpdateGroup']>(), UpdateGroups: vi.fn<Business['UpdateGroups']>(),
    DeleteGroup: vi.fn<Business['DeleteGroup']>(), Connect: vi.fn<Business['Connect']>(), Disconnect: vi.fn<Business['Disconnect']>(),
    Traffic: vi.fn<Business['Traffic']>(async (g, q) => reply(g, q, { fromSec: 1, toSec: 86401, items: [] })),
    StartTest: vi.fn<Business['StartTest']>(), CancelJob: vi.fn<Business['CancelJob']>(),
    WaitJob: vi.fn<Business['WaitJob']>(() => waiting()), Job: vi.fn<Business['Job']>(),
    Routes: vi.fn<Business['Routes']>(async (g, q) => reply(g, q, [])),
    RouteDetail: vi.fn<Business['RouteDetail']>(), SetRoute: vi.fn<Business['SetRoute']>(),
    Settings: vi.fn<Business['Settings']>(async (g, q) => reply(g, q, [])),
    SetSettings: vi.fn<Business['SetSettings']>(),
    GeoAssets: vi.fn<Business['GeoAssets']>(async (g, q) => reply(g, q, [])),
    UpdateGeoAssets: vi.fn<Business['UpdateGeoAssets']>(),
    AutostartStatus: vi.fn<Business['AutostartStatus']>(async (g, q) => reply(g, q, { present: false, enabled: false })),
    SetAutostart: vi.fn<Business['SetAutostart']>(),
    ProxyStatus: vi.fn<Business['ProxyStatus']>(async (g, q) => reply(g, q, proxy())),
    ProxyServices: vi.fn<Business['ProxyServices']>(async (g, q) => reply(g, q, [])),
    ProxyPreview: vi.fn<Business['ProxyPreview']>(), ProxyPreviewServices: vi.fn<Business['ProxyPreviewServices']>(),
    ProxyTakeover: vi.fn<Business['ProxyTakeover']>(), ProxyRestore: vi.fn<Business['ProxyRestore']>(),
    ProxyConfirmExit: vi.fn<Business['ProxyConfirmExit']>(),
    TunStatus: vi.fn<Business['TunStatus']>(async (g, q) => reply(g, q, tun({ node: structuredClone(business.node) }))),
    SetTun: vi.fn<Business['SetTun']>(),
    BackupParts: vi.fn<Business['BackupParts']>(async (g, q) => reply(g, q, [])),
    CreateBackup: vi.fn<Business['CreateBackup']>(),
    RestoreChooseFile: vi.fn<Business['RestoreChooseFile']>(),
    RestoreProgress: vi.fn<Business['RestoreProgress']>(async (g, q) =>
      reply(g, q, { state: '', restoreId: '', sizeBytes: 0, receivedBytes: 0 })),
    RestoreStatus: vi.fn<Business['RestoreStatus']>(),
    RestoreCancel: vi.fn<Business['RestoreCancel']>(),
    ApplyRestore: vi.fn<Business['ApplyRestore']>(),
  } satisfies Desktop & Business & CoreAPI
  return { api, desktop, business, logs, cores, transfer }
}

export function setup() {
  beforeEach(() => { vi.useFakeTimers() })
  afterEach(async () => {
    await act(async () => cleanup())
    vi.restoreAllMocks()
    vi.useRealTimers()
  })
}
export async function mount({ api }: ReturnType<typeof fixture>) {
  const ui = render(<App api={api} />)
  await act(async () => {})
  return ui
}
export const button = (name: string | RegExp) => screen.getByRole('button', { name }) as HTMLButtonElement
export const fill = (label: string, value: string) => fireEvent.change(screen.getByLabelText(label), { target: { value } })
export const click = async (name: string | RegExp) => {
  await act(async () => { fireEvent.click(button(name)) })
}
export const tick = async (ms = 1000) => {
  await act(async () => { await vi.advanceTimersByTimeAsync(ms) })
}
export const visibility = () => act(async () => { fireEvent(document, new Event('visibilitychange')) })
