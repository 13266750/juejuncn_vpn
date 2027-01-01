import { act, screen, within } from '@testing-library/react'
import { expect, it } from 'vitest'
import { button, click, deferred, fixture, mount, reply, running, setup, tick } from './fixtures'
import type { ManagedLogEvent, ManagedResult } from './managed'

setup()

it('分类日志只读限最近一百条，未知字段、时间、错误与计数不能原样显示', async () => {
  const f = fixture()
  const marker = 'private-marker'
  f.logs.push(...Array.from({ length: 99 }, (_, i) => ({ ...f.logs[0]!, lines: String(100 + i), code: 'check_timeout' })))
  f.logs.push({ kind: marker, at: marker, phase: marker, code: marker, lines: marker })
  await mount(f, '日志')
  const rows = within(screen.getByRole('list', { name: '分类事件' })).getAllByRole('listitem')
  expect(rows).toHaveLength(100)
  expect(rows[0]?.textContent).toContain('状态未知')
  expect(rows[1]?.textContent).toContain('198 行')
  expect(rows[1]?.textContent).toContain('check_timeout')
  expect(screen.getByText(/较早事件已截断/)).toBeTruthy()
  expect(screen.queryByText('12 行')).toBeNull()
  expect(document.body.textContent).not.toContain(marker)
  expect(f.api.ClearLogs).not.toHaveBeenCalled()
})

it('暂停保留当前事件并丢弃慢轮询，继续读空态，离页停止读取', async () => {
  const f = fixture()
  await mount(f, '日志')
  const late = deferred<ManagedResult<ManagedLogEvent[] | null>>()
  f.api.GetLogs.mockReturnValueOnce(late.promise)
  await tick()
  await click('暂停刷新')
  await act(async () => late.resolve(reply(f.api.GetLogs.mock.lastCall![0], [])))
  await tick(6000)
  expect(f.api.GetLogs).toHaveBeenCalledTimes(2)
  expect(screen.getByText('12 行')).toBeTruthy()
  f.logs.length = 0
  await click('继续刷新')
  expect(screen.getByText(/暂无运行事件/)).toBeTruthy()
  await click('首页')
  await tick(6000)
  expect(f.api.GetLogs).toHaveBeenCalledTimes(3)
})

it('日志读取失败时丢弃部分载荷，不展示异常内容', async () => {
  const f = fixture()
  f.api.GetLogs.mockImplementationOnce(async r => reply(r, f.logs, 'unavailable'))
    .mockRejectedValueOnce(new Error('private-marker'))
  await mount(f, '日志')
  expect(screen.getByRole('alert').textContent).toContain('unavailable')
  expect(screen.queryByText('12 行')).toBeNull()
  await tick()
  expect(screen.getByRole('alert').textContent).toContain('transport')
  expect(document.body.textContent).not.toContain('private-marker')
})

it('诊断按实际布尔状态展示，导出仅在确认后执行，恢复转到设置', async () => {
  const f = fixture(running)
  await mount(f, '诊断')
  expect(screen.getByText('配置目录').nextSibling?.textContent).toBe('已打开')
  expect(screen.getByText('核心仓储').nextSibling?.textContent).toBe('未打开')
  expect(screen.getByText('入口验证').nextSibling?.textContent).toBe('已核实')
  await click('导出诊断')
  expect(document.activeElement).toBe(button('取消'))
  await click('取消')
  expect(f.api.ExportDiagnostics).not.toHaveBeenCalled()
  await click('导出诊断')
  await click('选择保存位置')
  expect(f.api.ExportDiagnostics).toHaveBeenCalledOnce()
  expect(screen.getByText(/诊断摘要已导出/)).toBeTruthy()
  await click('刷新')
  expect(f.api.ExportDiagnostics).toHaveBeenCalledOnce()
  await click('核对接入与恢复')
  expect(screen.getByRole('heading', { level: 1, name: '设置' })).toBeTruthy()
  expect(f.api.ProxyTakeover).not.toHaveBeenCalled()
  expect(f.api.SetTun).not.toHaveBeenCalled()
})

it('诊断内层运行快照代次错误时拒绝整份证据', async () => {
  const f = fixture()
  f.api.Diagnostics.mockImplementation(async r => reply(r, {
    runtime: { ...f.view, generation: 'wrong' }, catalogOpen: true, registryOpen: true, logsAvailable: true,
  }))
  await mount(f, '诊断')
  expect(screen.getByRole('alert').textContent).toContain('invalid_response')
  expect(screen.queryByText('配置目录')).toBeNull()
  expect(button('导出诊断').disabled).toBe(true)
})

it('诊断导出失败时不显示路径或原始异常，可进入备份', async () => {
  const f = fixture()
  f.api.ExportDiagnostics.mockRejectedValueOnce(new Error('private-marker'))
  await mount(f, '诊断')
  await click('导出诊断')
  await click('选择保存位置')
  expect(screen.getByRole('alert').textContent).toContain('transport')
  expect(document.body.textContent).not.toContain('private-marker')
  await click('前往备份与恢复')
  expect(f.api.BackupPreview).toHaveBeenCalledOnce()
})
