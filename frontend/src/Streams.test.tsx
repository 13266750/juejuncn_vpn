import { act, screen, within } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import type { Logs, Result, Traffic } from './business'
import { milliseconds, seconds } from './common'
import {
  button, click, deferred, fill, fixture, mount, problem, reply, sample, setup, tick, visibility,
} from './fixtures'

setup()
describe('流量与连接', () => {
  it('统计关闭与零流量分开，非瞬时故障不密集重试，换帧不依赖目录修订', async () => {
    const disabled = problem('stats_disabled', '请在上游开启统计')
    const f = fixture({ sample: sample({ live: null, liveIssue: disabled }) })
    f.api.Traffic.mockImplementationOnce(async (g, q) => reply<Traffic>(g, q, null, disabled))
    await mount(f)
    await click('连接与流量')
    await tick(4000)
    expect(screen.getAllByText('统计未开启')).toHaveLength(2)
    expect(screen.queryByText(/本次采样没有流量/)).toBeNull()
    expect(f.api.Traffic).toHaveBeenCalledTimes(1)
    f.business.sample = sample({ atSec: 106 })
    await tick()
    expect(screen.getByText('本次采样没有流量。')).toBeTruthy()
    expect(screen.getAllByText('0 B/s')).toHaveLength(4)
    await click('刷新用量')
    expect(screen.getByText('此时段无用量记录。')).toBeTruthy()
    expect(screen.queryByText('统计未开启')).toBeNull()
    await click('诊断')
    expect(f.api.SetSamplingVisible.mock.calls.at(-1)?.[2]).toBe(false)
  })

  it('按毫秒显示连接，以秒显示用量窗口，区分直连、方向、暂停和上限', async () => {
    const stamp = 1700000000
    const rows = Array.from({ length: 2000 }, (_, i) => ({
      id: '示例行' + i, network: '示例网络', protocol: '示例协议' + i, createdAtMs: stamp * 1000,
      closedAtMs: i === 0 ? 0 : (stamp + 10) * 1000, upBytes: 2048, downBytes: 1024,
      rates: { upBytesPerSec: 7, downBytesPerSec: 8 },
    }))
    const connections = { running: true, items: rows, updatedAtMs: stamp * 1000, mayBeStale: true, atLimit: true }
    const f = fixture({ sample: sample({ connections, stale: true }) })
    f.api.Traffic.mockImplementation(async (g, q) => reply(g, q, {
      fromSec: stamp, toSec: stamp + 86400, items: [
        { profileId: -101, upBytes: 1024, downBytes: 1048576 }, { profileId: 0, upBytes: 10, downBytes: 20 },
      ],
    }))
    await mount(f)
    await click('连接与流量')
    expect(screen.getByText('采样可能陈旧')).toBeTruthy()
    expect(screen.getByText('连接列表可能陈旧')).toBeTruthy()
    expect(screen.getByText(/已达 2,000 条上限/)).toBeTruthy()
    expect(screen.getByText('上行 1 KiB').parentElement?.textContent).toContain('直连')
    expect(screen.getByText('下行 1 MiB')).toBeTruthy()
    expect(screen.getByText('上行 10 B').parentElement?.textContent).toContain('示例甲')
    expect(screen.getByText(seconds(stamp) + ' — ' + seconds(stamp + 86400))).toBeTruthy()
    const table = within(screen.getByRole('table'))
    expect(table.getAllByRole('row')).toHaveLength(51)
    expect(table.getAllByText(milliseconds(stamp * 1000))).toHaveLength(50)
    expect(table.getByText('仍打开')).toBeTruthy()
    expect(table.getAllByText('7 B/s')).toHaveLength(50)
    expect(screen.queryByRole('button', { name: /关闭连接/ })).toBeNull()
    await click('下一页')
    expect(table.getByText(/示例协议50$/)).toBeTruthy()
    fill('连接筛选', 'open')
    expect(table.getAllByRole('row')).toHaveLength(2)
    await click('暂停展示')
    f.business.sample = sample({ atSec: 102, connections: { ...connections, items: [], mayBeStale: false, atLimit: false } })
    await tick()
    expect(screen.getByText(/已暂停展示/)).toBeTruthy()
    expect(table.getByText('仍打开')).toBeTruthy()
    await click('恢复展示')
    expect(screen.getByText('没有符合条件的连接。')).toBeTruthy()
  })

  it('离开后旧用量迟到不能覆盖重新进入页的结果', async () => {
    const f = fixture()
    const late = deferred<Result<Traffic>>()
    f.api.Traffic.mockImplementationOnce(() => late.promise)
    await mount(f)
    await click('连接与流量')
    await click('配置')
    await click('连接与流量')
    const [g, q] = f.api.Traffic.mock.calls[0]!
    await act(async () => late.resolve(reply(g, q, { fromSec: 1, toSec: 10, items: [
      { profileId: -101, upBytes: 19, downBytes: 3 },
    ] })))
    expect(screen.queryByText('上行 19 B')).toBeNull()
    expect(screen.getByText('此时段无用量记录。')).toBeTruthy()
  })
})

describe('本地日志', () => {
  const line = { seq: 1, timeSec: 100, level: 'info', text: '连接记录' }
  it('上游超时保留视图并继续取本地摘要，清空失败不被下一次轮询吞掉', async () => {
    const f = fixture()
    f.logs.lines = [line]
    f.api.GetLogs.mockImplementationOnce(async (g, q) =>
      reply(g, q, f.logs, problem('timeout', '等待日志超时')))
    f.api.ClearLogs.mockImplementationOnce(async (g, q) => reply(g, q, true, problem('busy', '清空失败')))
    await mount(f)
    await click('日志')
    expect(screen.getByText('等待日志超时')).toBeTruthy()
    await tick()
    expect(screen.queryByText('等待日志超时')).toBeNull()
    await click('清空本地视图')
    await tick()
    expect(screen.getByText('清空失败')).toBeTruthy()
    expect(screen.getByText('连接记录')).toBeTruthy()
    expect(f.api.SetLogsVisible).toHaveBeenCalledTimes(1)
  })
  it('仅可见时读，区分缺失、淘汰和续读，暂停后统计新增并可按级别筛选', async () => {
    const hidden = vi.spyOn(document, 'hidden', 'get').mockReturnValue(false)
    const f = fixture()
    Object.assign(f.logs, { lines: [line], more: true, dropped: 7, evicted: 4 })
    await mount(f)
    expect(f.api.GetLogs).not.toHaveBeenCalled()
    await click('日志')
    expect(f.api.SetLogsVisible).toHaveBeenCalledWith(f.desktop.generation, expect.any(Number), true)
    expect(screen.getByText('上游缺失 7')).toBeTruthy()
    expect(screen.getByText('本地淘汰 4')).toBeTruthy()
    expect(screen.getByText(/还有更多/)).toBeTruthy()
    expect(screen.getByText('连接记录')).toBeTruthy()
    await click('暂停追随')
    f.logs.lines = [{ ...line, seq: 2, level: 'error', text: '导入记录' }, { ...line, seq: 3, text: '示例未投影内容' }]
    f.logs.evicted++
    await tick()
    expect(screen.getByText(/新增 2 行/)).toBeTruthy()
    expect(screen.queryByText('导入记录')).toBeNull()
    await click('继续追随')
    expect(screen.getByText('日志内容已隐藏')).toBeTruthy()
    expect(screen.queryByText('示例未投影内容')).toBeNull()
    fill('日志级别', 'error')
    expect(screen.getByText('导入记录')).toBeTruthy()
    expect(screen.queryByText('日志内容已隐藏')).toBeNull()
    hidden.mockReturnValue(true)
    await visibility()
    const reads = f.api.GetLogs.mock.calls.length
    await tick(4000)
    expect(f.api.GetLogs).toHaveBeenCalledTimes(reads)
    hidden.mockReturnValue(false)
    await visibility()
    expect(f.api.GetLogs).toHaveBeenCalledTimes(reads + 1)
    await click('诊断')
    expect(f.api.SetLogsVisible.mock.calls.map(args => args[2])).toEqual([true, false, true, false])
  })

  it('清空本地视图保留游标，清空前的慢读取不能恢复旧行', async () => {
    const f = fixture()
    f.logs.lines = [line]
    const late = deferred<Result<Logs>>()
    await mount(f)
    await click('日志')
    f.api.GetLogs.mockImplementationOnce(() => late.promise)
    await tick()
    const [g, q] = f.api.GetLogs.mock.calls[1]!
    await click('清空本地视图')
    expect(f.api.ClearLogs).toHaveBeenCalledTimes(1)
    expect(screen.getByText(/保留读取位置/)).toBeTruthy()
    expect(screen.queryByText('连接记录')).toBeNull()
    await act(async () => late.resolve(reply(g, q, { ...f.logs, lines: [line] })))
    expect(screen.queryByText('连接记录')).toBeNull()
    expect(screen.getByText('本地视图暂无日志。')).toBeTruthy()
    expect(f.api.SetLogsVisible).toHaveBeenCalledTimes(1)
  })

  it('日志权限错误保留摘要并停读，显式重开后再读', async () => {
    const f = fixture()
    f.api.GetLogs.mockImplementationOnce(async (g, q) => reply(g, q,
      { ...f.logs, lines: [line], visible: false }, problem('forbidden', '当前实例不允许读取日志')))
    await mount(f)
    await click('日志')
    await tick(5000)
    expect(f.api.GetLogs).toHaveBeenCalledTimes(1)
    expect(screen.getByText('当前实例不允许读取日志')).toBeTruthy()
    expect(screen.getByText('连接记录')).toBeTruthy()
    expect(button('重新开启日志')).toBeTruthy()
    await click('重新开启日志')
    expect(f.api.SetLogsVisible.mock.calls.map(args => args[2])).toEqual([true, false, true])
    expect(f.api.GetLogs).toHaveBeenCalledTimes(2)
    expect(screen.getByText('本地视图暂无日志。')).toBeTruthy()
  })
})
