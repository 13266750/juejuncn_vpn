import { act, fireEvent, screen, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { applied, archiveFixture, openBackup, reconnecting, review } from './archiveFixtures'
import type { BackupResult, Result } from './business'
import { button, click, deferred, fill, group, mount, node, ok, problem, profile, proxy, reply, setup, tick } from './fixtures'

setup()
const cleanup = problem('backup_cleanup_unconfirmed', '示例未清理文件')
const warning = { ...problem('restore_failed', '示例代理仍需核对'), confirmExit: true }
const verification = { ...reconnecting, state: 'verification_pending', issue: problem('timeout', '示例重连超时') }
const verified = { ...reconnecting, state: 'verify', writeBlocked: false, outcome: 'applied' }

describe('全局告警与写入许可', () => {
  it.each(['not_installed', 'stopped', 'starting', 'preparing'])('核心未就绪也显示三种独立警告，跨页、换代不清除 %s', async phase => {
    const f = archiveFixture()
    if (phase === 'preparing') f.business.ready = false
    else Object.assign(f.desktop, { phase, discovery: phase === 'not_installed' ? phase : 'found', canOperate: false })
    Object.assign(f.desktop, { backupWarning: cleanup, notice: cleanup, proxyWarning: warning, restoreRecovery: verification })
    f.api.ProxyRestore.mockImplementation(async (g, q) => reply(g, q, proxy()))
    await mount(f)
    const check = () => {
      for (const hint of [cleanup.hint, warning.hint, verification.issue.hint]) expect(screen.getAllByText(hint)).toHaveLength(1)
      expect(screen.getByText('等待核对')).toBeTruthy()
      expect(screen.getByText(/检查诊断和进程状态/)).toBeTruthy()
      expect(button('退出').disabled).toBe(false)
      expect(button('重试恢复').disabled).toBe(false)
    }
    check()
    await click('设置')
    check()
    expect(screen.getByRole('switch').hasAttribute('disabled')).toBe(true)
    f.desktop.generation = 'example.backup.next'
    f.desktop.notice = verification.issue
    await tick()
    await click('备份与恢复')
    check()
    await click('重试恢复')
    expect(f.api.ProxyRestore.mock.calls[0]![0]).toBe(f.desktop.generation)
    check()
    expect(f.api.RestoreChooseFile).not.toHaveBeenCalled()
    expect(f.api.ApplyRestore).not.toHaveBeenCalled()
    expect(f.api.SetAutostart).not.toHaveBeenCalled()
  })
  it.each([
    { ...reconnecting, state: 'other' }, { ...reconnecting, writeBlocked: false }, { ...verification, writeBlocked: false },
  ])('单独标记或状态即可阻止业务和登录写入，保留诊断、代理恢复与停止 %#', async restoreRecovery => {
    const f = archiveFixture()
    f.business.node = node({ state: 'running', running: true, hasProfile: true })
    f.desktop.restoreRecovery = restoreRecovery
    f.api.Routes.mockImplementation(async (g, q) => reply(g, q, [{
      id: 0, name: '示例路由', kind: 'rules', active: false, inUse: false,
      sourceGroupId: -1, subscriptionManaged: false, remote: false, groupIds: [],
    }]))
    f.api.Settings.mockImplementation(async (g, q) => reply(g, q, [{
      key: 'test_concurrency', kind: 'integer', valid: true, number: 3, min: 1, max: 499, allowZero: false,
      effect: 'immediate', editable: true,
    }]))
    await mount(f)
    fill('目标节点', '1')
    for (const label of ['切换节点', '断开', '预览接管', '启用 TUN']) expect(button(label).disabled).toBe(true)
    expect(button('停止实例').disabled).toBe(false)
    await click('订阅与分组')
    for (const label of ['保存订阅', '全部更新', '更新 示例订阅组', '删除 示例普通组']) expect(button(label).disabled).toBe(true)
    await click('路由')
    expect(button('设为全局 #0').disabled).toBe(true)
    await click('测试')
    fill('测试分组', '0')
    expect(button('开始延迟测试').disabled).toBe(true)
    await click('设置')
    expect(screen.getByRole('switch').hasAttribute('disabled')).toBe(true)
    expect(screen.getByLabelText('测试并发数').hasAttribute('disabled')).toBe(true)
    expect(button('全部更新').disabled).toBe(true)
    f.api.ProxyStatus.mockImplementation(async (g, q) => reply(g, q, proxy({ active: true })))
    f.api.ProxyRestore.mockImplementation(async (g, q) => reply(g, q, proxy()))
    await click('查看恢复进度')
    expect(screen.getByLabelText('重启与核对')).toBeTruthy()
    expect(screen.queryByText('选择恢复文件')).toBeNull()
    expect(button('停止实例').disabled).toBe(false)
    await click('恢复系统代理')
    await click('确认恢复')
    expect(f.api.ProxyRestore).toHaveBeenCalledTimes(1)
    await click('查看诊断')
    expect(screen.getByText('诊断摘要')).toBeTruthy()
    await click('停止')
    expect(f.api.Stop).toHaveBeenCalledWith(f.desktop.generation)
    expect(button('退出').disabled).toBe(false)
    for (const write of [f.api.Connect, f.api.SetTun, f.api.SetAutostart, f.api.UpdateGroup, f.api.SetRoute, f.api.StartTest,
      f.api.SetSettings, f.api.ProxyTakeover, f.api.ApplyRestore, f.api.CreateBackup]) expect(write).not.toHaveBeenCalled()
  })
  it('换代清空备份勾选、确认和旧保存回执，保留宿主本地清理警告', async () => {
    const f = archiveFixture()
    f.desktop.backupWarning = cleanup
    const slow = deferred<Result<BackupResult>>()
    f.api.CreateBackup.mockImplementation(() => slow.promise)
    await openBackup(f)
    const select = () => fireEvent.click(screen.getByLabelText('备份 图标'))
    select()
    await click('保存备份')
    f.desktop.generation = 'example.confirm.next'
    await tick()
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(button('保存备份').disabled).toBe(true)
    select()
    await click('保存备份')
    await click('确认并选择位置')
    const [g, q] = f.api.CreateBackup.mock.calls[0]!
    f.desktop.generation = 'example.save.next'
    await tick()
    await act(async () => slow.resolve(reply<BackupResult>(g, q, null, problem('backup_failed', '示例过期保存结果'))))
    expect(screen.queryByText(/示例过期保存结果/)).toBeNull()
    expect(screen.getByText(cleanup.hint)).toBeTruthy()
    expect((screen.getByLabelText('备份 图标') as HTMLInputElement).checked).toBe(false)
  })
})

describe('恢复后重新取证', () => {
  it('重连、超时、完整新快照后核对实际路由和设置，保留跳过数，不能推断数据已替换', async () => {
    const f = archiveFixture()
    f.api.ApplyRestore.mockImplementation(async (g, q) => {
      f.desktop.restoreRecovery = { ...reconnecting, outcome: 'applied' }
      f.desktop.stale = true
      f.desktop.canOperate = false
      return reply(g, q, applied)
    })
    await review(f)
    fireEvent.click(screen.getByLabelText('恢复 分组与配置'))
    await click('应用恢复')
    await click('确认替换并重启')
    expect(screen.getByText('正在重连')).toBeTruthy()
    expect(screen.getByText('跳过规则 · 3 条')).toBeTruthy()
    f.desktop.restoreRecovery = verification
    await tick()
    expect(screen.getByText('等待核对')).toBeTruthy()
    expect(button('停止实例').disabled).toBe(false)
    const next = 'example.full.next'
    f.desktop.generation = next
    await tick()
    expect(screen.queryByText('跳过规则 · 3 条')).toBeNull()
    expect(f.api.Routes).not.toHaveBeenCalled()
    expect(f.api.Settings).not.toHaveBeenCalled()
    expect(screen.getByText(/上次应用报告跳过 3 条规则/)).toBeTruthy()
    f.api.RestoreProgress.mockImplementation(async (g, q) =>
      reply(g, q, { state: '', restoreId: '', sizeBytes: 0, receivedBytes: 0 }))
    f.api.Routes.mockImplementation(async (g, q) => reply(g, q, [{
      id: 4, name: '示例实际路由', kind: 'rules', inUse: true, active: false, sourceGroupId: -1,
      subscriptionManaged: false, remote: false, groupIds: [],
    }]))
    f.business.groups = [group(0, '示例新组')]
    f.business.profiles = [profile(0, '示例新配置')]
    f.business.node = node({ routeId: 4 })
    Object.assign(f.desktop, { restoreRecovery: verified, canOperate: true, stale: false })
    await tick()
    for (const fn of [f.api.GetBusinessSnapshot, f.api.Routes, f.api.Settings]) expect(fn.mock.calls.at(-1)?.[0]).toBe(next)
    expect(screen.getByText('恢复后请人工核对')).toBeTruthy()
    const current = within(screen.getByLabelText('核对当前数据'))
    expect(current.getByText('示例实际路由 · #4')).toBeTruthy()
    expect(current.getByText(/重新连通不能证明数据已替换/)).toBeTruthy()
    expect(current.getAllByText('1 项')).toHaveLength(2)
    expect(current.getByText(/空闲 · 无当前节点/)).toBeTruthy()
    expect(button('选择恢复文件').disabled).toBe(false)
    f.business.revision++
    f.business.changed.routes++
    f.business.changed.settings++
    await tick()
    expect(f.api.Routes).toHaveBeenCalledTimes(2)
    expect(f.api.Settings).toHaveBeenCalledTimes(2)
    await click('核对配置')
    expect(button(/示例新配置/).textContent).not.toContain('已选中')
    expect(screen.getByText('恢复后请人工核对')).toBeTruthy()
    await click('设置')
    expect(screen.getByRole('switch').hasAttribute('disabled')).toBe(false)
    expect(f.api.ApplyRestore).toHaveBeenCalledTimes(1)
  })
  it('解除后单独的人工核对标记仍保留，缺失跳过数不补零', async () => {
    const f = archiveFixture()
    f.desktop.restoreRecovery = { ...verified, state: '', issue: ok, outcome: 'unconfirmed' }
    await mount(f)
    await click('核对当前数据')
    expect(screen.getByText('恢复后请人工核对')).toBeTruthy()
    expect(screen.queryByText(/跳过 0|跳过规则 ·/)).toBeNull()
    expect(button('选择恢复文件').disabled).toBe(false)
  })
})
