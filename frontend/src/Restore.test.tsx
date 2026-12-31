import { act, fireEvent, screen, within } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { archiveFixture, complete, inspecting, openBackup, review, summary, uploading } from './archiveFixtures'
import type { RestoreCancellation, RestoreInspection, RestoreProgress, Result } from './business'
import { button, click, deferred, ok, problem, reply, setup, tick, visibility } from './fixtures'
import { inspectionBudget } from './useRestore'

setup()
const pending = problem('pending', '示例检查中')
const cannotApply = () => expect(screen.queryByRole('button', { name: '应用恢复' })).toBeNull()

describe('文件选择与后台检查', () => {
  it.each(['canceled', 'archive_too_large', 'archive_invalid', 'picker_failed'])('选择结果不自动重发 %s', async code => {
    const f = archiveFixture()
    f.api.RestoreChooseFile.mockImplementation(async (g, q) =>
      reply<RestoreProgress>(g, q, null, problem(code, '示例选择提示')))
    await openBackup(f)
    expect(screen.getByText(/完整性校验不能证明来源/)).toBeTruthy()
    await click('选择恢复文件')
    await tick(4000)
    if (code === 'canceled') expect(screen.queryByRole('alert')).toBeNull()
    else expect(screen.getByText('示例选择提示')).toBeTruthy()
    expect(f.api.RestoreChooseFile).toHaveBeenCalledTimes(1)
    expect(f.api.RestoreStatus).not.toHaveBeenCalled()
    cannotApply()
  })
  it('校验、已确认字节、检查、待处理与独立摘要，检查成功停止两路读取', async () => {
    const f = archiveFixture()
    await openBackup(f)
    f.api.RestoreProgress.mockImplementationOnce(async (g, q) => reply(g, q, uploading))
    f.api.RestoreProgress.mockImplementation(async (g, q) => reply(g, q, inspecting, pending))
    f.api.RestoreStatus.mockImplementationOnce(async (g, q) => reply(g, q, { ...inspecting, readback: ok }, pending))
    await click('选择恢复文件')
    expect(screen.getByText('本地校验中')).toBeTruthy()
    expect(screen.queryByRole('progressbar')).toBeNull()
    expect(f.api.RestoreChooseFile.mock.calls[0]).toEqual([f.desktop.generation, expect.any(Number)])
    await tick(999)
    expect(f.api.RestoreProgress).toHaveBeenCalledTimes(1)
    await tick(1)
    const bar = screen.getByRole('progressbar') as HTMLProgressElement
    expect([bar.value, bar.max]).toEqual([uploading.receivedBytes, uploading.sizeBytes])
    expect(screen.getByText('服务端已确认 512 KiB / 1.2 MiB')).toBeTruthy()
    expect(f.api.RestoreStatus).not.toHaveBeenCalled()
    await tick()
    expect(screen.getByText('正在检查归档')).toBeTruthy()
    expect(screen.getByText(pending.hint)).toBeTruthy()
    cannotApply()
    await tick(499)
    expect(f.api.RestoreStatus).toHaveBeenCalledTimes(1)
    await tick(1)
    expect(screen.getByText('归档检查完成')).toBeTruthy()
    expect(screen.getByText('Windows')).toBeTruthy()
    expect(screen.getByText(summary.createdAt)).toBeTruthy()
    expect(screen.getByText(/可恢复部件 · 分组与配置、设置、图标/)).toBeTruthy()
    const checks = within(screen.getByRole('group', { name: '恢复部件' })).getAllByRole('checkbox')
    expect(checks).toHaveLength(3)
    expect(checks.every(el => !(el as HTMLInputElement).checked)).toBe(true)
    expect(screen.queryByLabelText('恢复 路由与规则')).toBeNull()
    expect(button('应用恢复').disabled).toBe(true)
    await tick(4000)
    expect(f.api.RestoreProgress).toHaveBeenCalledTimes(3)
    expect(f.api.RestoreStatus).toHaveBeenCalledTimes(2)
    expect(f.api.ApplyRestore).not.toHaveBeenCalled()
    expect(document.body.textContent).not.toContain('示例归档')
  })
  it('进度和状态各自串行，长检查不堵塞进度，随时丢弃且迟到结果不能复活确认', async () => {
    const f = archiveFixture()
    const slow = deferred<Result<RestoreInspection>>()
    f.api.RestoreStatus.mockImplementation(() => slow.promise)
    await review(f)
    const [g, q] = f.api.RestoreStatus.mock.calls[0]!
    await tick(3600)
    expect(f.api.RestoreStatus).toHaveBeenCalledTimes(1)
    expect(f.api.RestoreProgress).toHaveBeenCalledTimes(4)
    await click('丢弃上传')
    expect(f.api.RestoreCancel).toHaveBeenCalledTimes(1)
    expect(screen.getByText('已丢弃上传并核对。')).toBeTruthy()
    await act(async () => slow.resolve(reply(g, q, complete)))
    await tick(3000)
    cannotApply()
    expect(f.api.RestoreStatus).toHaveBeenCalledTimes(1)
    expect(f.api.RestoreCancel).toHaveBeenCalledTimes(1)
  })
  it('上传中有未完成的进度读取，仍立即调用一次取消，编号不作为参数', async () => {
    const f = archiveFixture()
    const slow = deferred<Result<RestoreProgress>>()
    const cancel = deferred<Result<RestoreCancellation>>()
    f.api.RestoreProgress.mockImplementationOnce(async (g, q) => reply(g, q, uploading))
    f.api.RestoreProgress.mockImplementation(() => slow.promise)
    f.api.RestoreCancel.mockImplementation(() => cancel.promise)
    await openBackup(f)
    await tick(4500)
    expect(f.api.RestoreProgress).toHaveBeenCalledTimes(2)
    const [g, q] = f.api.RestoreProgress.mock.calls[1]!
    const discard = button('丢弃上传')
    fireEvent.click(discard)
    fireEvent.click(discard)
    expect(f.api.RestoreCancel.mock.calls).toEqual([[g, expect.any(Number)]])
    const id = f.api.RestoreCancel.mock.calls[0]![1]
    await act(async () => slow.resolve(reply(g, q, inspecting)))
    expect(f.api.RestoreStatus).not.toHaveBeenCalled()
    await act(async () => cancel.resolve(reply(g, id, { discarded: true, readback: ok, restoreId: uploading.restoreId })))
    expect(screen.getByText('已丢弃上传并核对。')).toBeTruthy()
  })
  it('未取得引用时只说明本地等待结束', async () => {
    const f = archiveFixture()
    await openBackup(f)
    f.api.RestoreCancel.mockImplementation(async (g, q) => reply(g, q,
      { discarded: false, readback: ok, restoreId: '' }, problem('canceled')))
    await click('选择恢复文件')
    await click('取消等待')
    expect(screen.getByText(/已结束本地等待/)).toBeTruthy()
    expect(screen.queryByText(/已丢弃/)).toBeNull()
    expect(screen.queryByRole('alert')).toBeNull()
    expect(button('选择恢复文件').disabled).toBe(false)
  })
  it('检查截止后停止自动读取，手动复查只读一次直至完成', async () => {
    const f = archiveFixture()
    f.desktop.canRefresh = false
    f.api.RestoreStatus.mockImplementation(async (g, q) =>
      reply(g, q, { ...inspecting, state: 'pending', readback: ok }, pending))
    await review(f)
    await tick(inspectionBudget + 500)
    expect(screen.getByText(/自动检查已停止/)).toBeTruthy()
    const reads = f.api.RestoreStatus.mock.calls.length
    const progress = f.api.RestoreProgress.mock.calls.length
    expect(reads).toBe(inspectionBudget / 500)
    await tick(3000)
    expect(f.api.RestoreProgress).toHaveBeenCalledTimes(progress)
    expect(f.api.RestoreStatus).toHaveBeenCalledTimes(reads)
    await click('复查')
    await tick(2000)
    expect(f.api.RestoreStatus).toHaveBeenCalledTimes(reads + 1)
    f.api.RestoreStatus.mockImplementationOnce(async (g, q) => reply(g, q, complete))
    await click('复查')
    expect(screen.getByText('归档检查完成')).toBeTruthy()
    expect(f.api.RestoreChooseFile).not.toHaveBeenCalled()
    expect(f.api.ApplyRestore).not.toHaveBeenCalled()
  })
  it('切页及隐藏不轮询、不删除，重新可见刷新，丢弃同代迟到结果', async () => {
    const f = archiveFixture()
    const hidden = vi.spyOn(document, 'hidden', 'get').mockReturnValue(false)
    const slow = deferred<Result<RestoreInspection>>()
    f.api.RestoreStatus.mockImplementationOnce(() => slow.promise)
    await review(f)
    const [g, q] = f.api.RestoreStatus.mock.calls[0]!
    await click('配置')
    await act(async () => slow.resolve(reply(g, q, complete)))
    await tick(4000)
    expect(f.api.RestoreProgress).toHaveBeenCalledTimes(1)
    f.api.RestoreStatus.mockImplementationOnce(async (g, q) => reply(g, q, { ...inspecting, readback: ok }, pending))
    await click('备份与恢复')
    cannotApply()
    hidden.mockReturnValue(true)
    await visibility()
    await tick(4000)
    expect(f.api.RestoreStatus).toHaveBeenCalledTimes(2)
    hidden.mockReturnValue(false)
    await visibility()
    expect(screen.getByText('归档检查完成')).toBeTruthy()
    expect(f.api.RestoreCancel).not.toHaveBeenCalled()
    expect(f.api.RestoreChooseFile).not.toHaveBeenCalled()
  })
})

describe('归档检查与丢弃证据', () => {
  it.each(['inspect', 'discard'])('过期后手动复查本地引用，确认已清空后允许重新选择 %s', async kind => {
    const f = archiveFixture()
    const expired = { ...problem('not_found', '示例过期'), status: 404 }
    if (kind === 'inspect') f.api.RestoreStatus.mockImplementation(async (g, q) =>
      reply(g, q, { ...inspecting, readback: expired }, expired))
    else f.api.RestoreCancel.mockImplementation(async (g, q) =>
      reply(g, q, { restoreId: complete.restoreId, discarded: false, readback: expired }, expired))
    await review(f)
    if (kind === 'discard') await click('丢弃上传')
    expect(screen.getByText(/是否已过期或端点/)).toBeTruthy()
    f.api.RestoreProgress.mockImplementation(async (g, q) =>
      reply(g, q, { state: '', restoreId: '', receivedBytes: 0, sizeBytes: 0 }))
    await click('复查')
    expect(f.api.RestoreStatus).toHaveBeenCalledTimes(1)
    expect(f.api.RestoreCancel).toHaveBeenCalledTimes(kind === 'discard' ? 1 : 0)
    expect(button('选择恢复文件').disabled).toBe(false)
    expect(screen.queryByText(/已丢弃/)).toBeNull()
    cannotApply()
  })
  it.each(['applied', 'applying', 'unconfirmed'])('进度与错误并存也不能撤销或重放 %s', async state => {
    const f = archiveFixture()
    f.api.RestoreProgress.mockImplementation(async (g, q) =>
      reply(g, q, { ...inspecting, state }, problem('unconfirmed', '示例尚待核实')))
    await openBackup(f)
    expect(screen.getByText('示例尚待核实')).toBeTruthy()
    expect(screen.queryByText('丢弃上传')).toBeNull()
    expect(screen.queryByText('选择恢复文件')).toBeNull()
    expect(f.api.RestoreStatus).not.toHaveBeenCalled()
    cannotApply()
  })
  it('检查回报已应用时不接受回复中的旧归档，也不能丢弃', async () => {
    const f = archiveFixture()
    f.api.RestoreStatus.mockImplementation(async (g, q) => reply(g, q, complete, problem('restore_already_applied')))
    await review(f)
    expect(screen.queryByText('丢弃上传')).toBeNull()
    expect(screen.queryByLabelText('归档摘要')).toBeNull()
    cannotApply()
  })
  it('取消调用丢失回包时显示未确认，不能伪造删除成功', async () => {
    const f = archiveFixture()
    f.api.RestoreCancel.mockImplementation(async (g, q) =>
      reply(g, q + 1, { restoreId: complete.restoreId, discarded: true, readback: ok }))
    await review(f)
    await click('丢弃上传')
    expect(screen.getByText(/丢弃结果未确认/)).toBeTruthy()
    expect(screen.queryByText(/已丢弃/)).toBeNull()
    cannotApply()
  })
  it.each(['interrupted', 'failed', 'discarding'])('异步进度失败可见，禁止应用 %s', async state => {
    const f = archiveFixture()
    f.api.RestoreProgress.mockImplementation(async (g, q) => reply(g, q,
      { ...uploading, state }, problem(state === 'discarding' ? 'pending' : 'upload_failed', '示例异步状态')))
    await openBackup(f)
    expect(screen.getByText('示例异步状态')).toBeTruthy()
    cannotApply()
    expect(f.api.RestoreStatus).not.toHaveBeenCalled()
    if (state === 'discarding') expect(screen.queryByText('丢弃上传')).toBeNull()
    else expect(button('丢弃上传')).toBeTruthy()
  })
  it.each(['empty', 'missing', 'unknown', 'duplicate', 'time', 'size', 'no-reference', 'mismatch', 'readback', 'issue'])(
    '进度 complete 不能替代有效检查证据 %s', async kind => {
      const f = archiveFixture()
      const invalid = problem('inspect_failed', '示例检查失败')
      const archive = { ...summary }
      if (kind === 'empty') archive.parts = []
      if (kind === 'unknown') archive.parts = ['示例未投影部件']
      if (kind === 'duplicate') archive.parts = ['icons', 'icons']
      if (kind === 'time') archive.createdAt = '示例未投影时间'
      const data = { ...complete, archive: kind === 'missing' ? null : archive,
        restoreId: kind === 'no-reference' ? '' : kind === 'mismatch' ? '另一示例' : complete.restoreId,
        sizeBytes: kind === 'size' ? 0 : complete.sizeBytes,
        readback: kind === 'readback' ? invalid : ok }
      f.api.RestoreProgress.mockImplementation(async (g, q) => reply(g, q, complete))
      f.api.RestoreStatus.mockImplementation(async (g, q) => reply(g, q, data, kind === 'issue' ? invalid : ok))
      await openBackup(f)
      expect(screen.queryByLabelText('归档摘要')).toBeNull()
      expect(document.body.textContent).not.toContain('示例未投影')
      cannotApply()
      if (kind === 'issue' || kind === 'readback') expect(screen.getByText(invalid.hint)).toBeTruthy()
      expect(f.api.ApplyRestore).not.toHaveBeenCalled()
    })
  it.each([['darwin', 'macOS'], ['linux', 'Linux'], ['unknown', '未知平台']])(
    '来源 %s 时间为空不推断', async (platform, label) => {
      const f = archiveFixture()
      f.api.RestoreStatus.mockImplementation(async (g, q) =>
        reply(g, q, { ...complete, archive: { ...summary, platform, createdAt: '' } }))
      await review(f)
      const area = within(screen.getByLabelText('归档摘要'))
      expect(area.getByText(label)).toBeTruthy()
      expect(area.getByText('未提供')).toBeTruthy()
    })
  it.each(['false', 'issue', 'readback', 'not_found', 'mismatch'])('删除或回读不确定时不宣称已丢弃 %s', async kind => {
    const f = archiveFixture()
    f.api.RestoreCancel.mockImplementation(async (g, q) => reply(g, q, {
      restoreId: kind === 'mismatch' ? '另一示例' : complete.restoreId, discarded: kind !== 'false',
      readback: kind === 'readback' ? problem('timeout', '示例回读超时') : ok,
    }, kind === 'not_found' ? { ...problem('not_found'), status: 404 } : kind === 'issue' ? problem('unconfirmed') : ok))
    await review(f)
    await click('丢弃上传')
    await tick(2000)
    expect(screen.getByText(/丢弃结果未确认/)).toBeTruthy()
    expect(screen.queryByText(/已丢弃/)).toBeNull()
    if (kind === 'readback') expect(screen.getByText('示例回读超时')).toBeTruthy()
    if (kind === 'not_found') expect(screen.getByText(/是否已过期或端点/)).toBeTruthy()
    cannotApply()
    expect(f.api.RestoreCancel).toHaveBeenCalledTimes(1)
  })
})
