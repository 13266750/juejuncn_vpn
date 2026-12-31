import { act, fireEvent, screen, within } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { applied, archiveFixture, complete, inspecting, reconnecting, review, summary } from './archiveFixtures'
import type { RestoreChange, RestoreInspection, Result } from './business'
import { button, click, deferred, ok, problem, reply, setup, tick, visibility } from './fixtures'

setup()
async function confirm() {
  fireEvent.click(screen.getByLabelText('恢复 分组与配置'))
  await click('应用恢复')
}
async function apply() {
  await confirm()
  await click('确认替换并重启')
}
function noReplay() {
  expect(screen.queryByText('丢弃上传')).toBeNull()
  expect(screen.queryByText('应用恢复')).toBeNull()
  expect(screen.queryByText('选择恢复文件')).toBeNull()
}

describe('替换授权与上游回执', () => {
  it('明确列出风险，取消不提交，确认时只提交勾选的可用部件一次', async () => {
    const f = archiveFixture()
    const slow = deferred<Result<RestoreChange>>()
    f.api.ApplyRestore.mockImplementation(() => slow.promise)
    await review(f)
    await confirm()
    expect(document.activeElement).toBe(button('取消'))
    const dialog = screen.getByRole('dialog')
    expect(dialog.textContent).toMatch(/将被替换 · 分组与配置.*建议先备份.*连接可能中断.*直连.*设备项保留.*规则可能跳过.*外部程序.*读取本机文件/)
    await click('取消')
    expect(f.api.ApplyRestore).not.toHaveBeenCalled()
    fireEvent.click(screen.getByLabelText('恢复 设置'))
    await click('应用恢复')
    const accept = button('确认替换并重启')
    fireEvent.click(accept)
    fireEvent.click(accept)
    expect(screen.getByText(/正在复查归档/)).toBeTruthy()
    expect(f.api.ApplyRestore.mock.calls).toEqual([[f.desktop.generation, expect.any(Number), ['profiles', 'settings'], true]])
    const [g, q] = f.api.ApplyRestore.mock.calls[0]!
    await act(async () => slow.resolve(reply(g, q, { ...applied, restored: ['settings', 'profiles'] })))
    expect(screen.getByText(/上游报告已应用/)).toBeTruthy()
    expect(screen.getByText(/报告替换 · 设置、分组与配置/)).toBeTruthy()
    expect(screen.getByText('跳过规则 · 3 条')).toBeTruthy()
    noReplay()
    await tick(3000)
    expect(f.api.ApplyRestore).toHaveBeenCalledTimes(1)
    expect(f.api.ProxyRestore).not.toHaveBeenCalled()
  })
  it.each(['part_unavailable', 'bad_request', 'confirmation_required', 'restore_not_ready', 'restore_failed'])(
    '提交前故障须重新读取和确认 %s', async code => {
      const f = archiveFixture()
      f.api.ApplyRestore.mockImplementation(async (g, q) => reply<RestoreChange>(g, q, null, problem(code, '示例提交前异常')))
      await review(f)
      await apply()
      expect(screen.getByText('示例提交前异常')).toBeTruthy()
      expect(screen.queryByText('应用恢复')).toBeNull()
      await tick(4000)
      expect(f.api.RestoreStatus).toHaveBeenCalledTimes(1)
      await click('复查')
      expect(button('应用恢复').disabled).toBe(true)
      expect(f.api.RestoreStatus).toHaveBeenCalledTimes(2)
      expect(f.api.ApplyRestore).toHaveBeenCalledTimes(1)
    })
  it('明确拒绝时可丢弃原上传，不能直接复用确认', async () => {
    const f = archiveFixture()
    f.api.ApplyRestore.mockImplementation(async (g, q) => reply(g, q,
      { ...applied, state: 'rejected', needsVerification: false, restarting: false }, problem('apply_failed', '示例明确失败')))
    await review(f)
    await apply()
    expect(screen.getByText(/上游明确拒绝/)).toBeTruthy()
    expect(screen.getByText('示例明确失败')).toBeTruthy()
    expect(screen.queryByText(/跳过规则 ·|报告替换 ·/)).toBeNull()
    expect(screen.queryByText('应用恢复')).toBeNull()
    await click('丢弃上传')
    expect(screen.getByText(/已丢弃上传/)).toBeTruthy()
    expect(f.api.ApplyRestore).toHaveBeenCalledTimes(1)
  })
  it('处理中继续读取进度和恢复状态，即便迟到完整摘要也不能再应用', async () => {
    const f = archiveFixture()
    const pending = problem('pending', '示例正在执行')
    f.api.ApplyRestore.mockImplementation(async (g, q) => {
      f.desktop.restoreRecovery = { ...reconnecting, outcome: 'applying', issue: pending }
      f.api.RestoreProgress.mockImplementation(async (g, q) => reply(g, q, { ...inspecting, state: 'applying' }))
      f.api.RestoreStatus.mockImplementation(async (g, q) => reply<RestoreInspection>(g, q, null, pending))
      return reply(g, q, { ...applied, restarting: false, state: 'applying' }, pending)
    })
    await review(f)
    await apply()
    expect(screen.getByText('正在重连')).toBeTruthy()
    expect(screen.getByText('示例正在执行')).toBeTruthy()
    noReplay()
    await tick(2100)
    expect(f.api.RestoreProgress.mock.calls.length).toBeGreaterThan(2)
    expect(f.api.RestoreStatus.mock.calls.length).toBeGreaterThan(3)
    await click('诊断')
    const reads = f.api.RestoreStatus.mock.calls.length
    await tick(2000)
    expect(f.api.RestoreStatus).toHaveBeenCalledTimes(reads)
    f.api.RestoreStatus.mockImplementation(async (g, q) => reply(g, q, complete))
    await click('备份与恢复')
    await tick()
    noReplay()
    expect(screen.queryByText(/跳过规则 ·|报告替换 ·/)).toBeNull()
    expect(f.api.ApplyRestore).toHaveBeenCalledTimes(1)
  })
  it.each(['transport', 'unconfirmed', 'timeout', 'error', 'dispatched', 'not-restarting', 'mismatch', 'superseded'])(
    '不确定结果保留核对入口且不显示成功数字 %s', async kind => {
      const f = archiveFixture()
      f.api.ApplyRestore.mockImplementation(async (g, q) => {
        if (kind === 'transport') throw new Error('示例未投影异常')
        return reply(g, q, { ...applied, state: kind === 'dispatched' ? '' : kind === 'unconfirmed' ? kind : 'applied',
          restoreId: kind === 'mismatch' ? '另一示例' : applied.restoreId,
          restarting: kind !== 'not-restarting', skippedRules: 0 },
        ['unconfirmed', 'timeout', 'superseded'].includes(kind) ? problem(kind) : kind === 'error' ? problem('api_error') : ok)
      })
      await review(f)
      await apply()
      await tick(3500)
      expect(screen.getByText(/应用结果待核对/)).toBeTruthy()
      expect(document.body.textContent).not.toMatch(/未投影异常|上游报告已应用|跳过规则 ·|报告替换 ·/)
      noReplay()
      await click('查看诊断')
      await click('备份与恢复')
      noReplay()
      expect(f.api.ApplyRestore).toHaveBeenCalledTimes(1)
      expect(f.api.RestoreCancel).not.toHaveBeenCalled()
    })
})

describe('确认和会话边界', () => {
  it('隐藏、切页、代次变化收回确认、选区与摘要，换代迟到的检查被丢弃', async () => {
    const f = archiveFixture()
    const hidden = vi.spyOn(document, 'hidden', 'get').mockReturnValue(false)
    await review(f)
    await confirm()
    hidden.mockReturnValue(true)
    await visibility()
    expect(screen.queryByRole('dialog')).toBeNull()
    hidden.mockReturnValue(false)
    await visibility()
    expect(button('应用恢复').disabled).toBe(true)
    await confirm()
    await click('诊断')
    expect(screen.queryByRole('dialog')).toBeNull()
    await click('备份与恢复')
    await confirm()
    const late = deferred<Result<RestoreInspection>>()
    f.api.RestoreStatus.mockImplementationOnce(() => late.promise)
    f.desktop.generation = 'example.check.next'
    await tick()
    expect(screen.queryByRole('dialog')).toBeNull()
    const [g, q] = f.api.RestoreStatus.mock.calls.at(-1)!
    expect(g).toBe(f.desktop.generation)
    f.api.RestoreProgress.mockImplementation(async (g, q) => reply(g, q,
      { state: '', restoreId: '', receivedBytes: 0, sizeBytes: 0 }))
    f.desktop.generation = 'example.check.latest'
    await tick()
    await act(async () => late.resolve(reply(g, q, complete)))
    expect(screen.queryByText(summary.createdAt)).toBeNull()
    expect(f.api.ApplyRestore).not.toHaveBeenCalled()
    expect(button('选择恢复文件').disabled).toBe(false)
  })
  it('提交跨代只保留待核对提醒，旧回执不能发布数字或更改新代选择', async () => {
    const f = archiveFixture()
    const late = deferred<Result<RestoreChange>>()
    f.api.ApplyRestore.mockImplementation(() => late.promise)
    await review(f)
    await apply()
    const [g, q] = f.api.ApplyRestore.mock.calls[0]!
    f.desktop.generation = 'example.apply.replacement'
    f.api.RestoreProgress.mockImplementation(async (g, q) => reply(g, q,
      { state: '', restoreId: '', receivedBytes: 0, sizeBytes: 0 }))
    await tick()
    await act(async () => late.resolve(reply(g, q, applied)))
    expect(within(screen.getByLabelText('恢复核对')).getByText(/待核对/)).toBeTruthy()
    expect(screen.queryByText(/上游报告已应用|跳过规则 ·|报告跳过/)).toBeNull()
    expect(screen.queryByText('应用恢复')).toBeNull()
    expect(f.api.ApplyRestore).toHaveBeenCalledTimes(1)
  })
})
