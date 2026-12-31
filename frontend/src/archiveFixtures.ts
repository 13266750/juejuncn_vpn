import type {
  BackupPart, BackupResult, RestoreChange, RestoreInspection, RestoreProgress, RestoreRecovery,
} from './business'
import { click, fixture, mount, ok, reply } from './fixtures'

export const catalog: BackupPart[] = [
  { id: 'profiles', name: '分组与配置', description: '示例认证资料与订阅信息', sensitive: true },
  { id: 'routes', name: '路由与规则', description: '示例私有规则', sensitive: true },
  { id: 'settings', name: '设置', description: '示例设备设置', sensitive: true },
  { id: 'otp', name: '一次性验证码账户', description: '示例 OTP 私密资料', sensitive: true },
  { id: 'ip_lists', name: 'IP 列表与扫描记录', description: '示例本地网络地址', sensitive: true },
  { id: 'icons', name: '图标', description: '图标可能省略', sensitive: false },
]
export const saved: BackupResult = {
  saved: true, verified: true, sizeBytes: 1258291, parts: ['profiles'], cleanup: ok, fileCleanup: ok,
}
export const hashing: RestoreProgress = { restoreId: '', state: 'hashing', sizeBytes: saved.sizeBytes, receivedBytes: 0 }
export const uploading = { ...hashing, restoreId: '示例归档', state: 'uploading', receivedBytes: 524288 }
export const inspecting = { ...uploading, receivedBytes: saved.sizeBytes, state: 'inspecting' }
export const summary = { createdAt: '2026-01-02 03:04:05', platform: 'winnt', parts: ['profiles', 'settings', 'icons'] }
export const complete: RestoreInspection = { ...inspecting, state: 'complete', archive: summary, readback: ok }
export const applied: RestoreChange = {
  restoreId: uploading.restoreId, state: 'applied', dispatched: true, restored: ['profiles'], skippedRules: 3,
  restarting: true, needsVerification: true, readback: ok,
}
export const reconnecting: RestoreRecovery = {
  state: 'reconnecting', outcome: 'unconfirmed', writeBlocked: true, needsVerification: true, issue: ok,
}

export function archiveFixture() {
  const f = fixture()
  const { api } = f
  api.BackupParts.mockImplementation(async (g, q) => reply(g, q, catalog))
  api.CreateBackup.mockImplementation(async (g, q) => reply(g, q, saved))
  api.RestoreChooseFile.mockImplementation(async (g, q) => reply(g, q, hashing))
  api.RestoreStatus.mockImplementation(async (g, q) => reply(g, q, complete))
  api.RestoreCancel.mockImplementation(async (g, q) => reply(g, q,
    { restoreId: uploading.restoreId, discarded: true, readback: ok }))
  api.ApplyRestore.mockImplementation(async (g, q) => reply(g, q, applied))
  return f
}
export async function openBackup(f: ReturnType<typeof archiveFixture>) {
  await mount(f)
  await click('备份与恢复')
}
export async function review(f: ReturnType<typeof archiveFixture>) {
  f.api.RestoreProgress.mockImplementation(async (g, q) => reply(g, q, inspecting))
  await openBackup(f)
}
