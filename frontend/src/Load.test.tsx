import { Profiler } from 'react'
import { act, fireEvent, render, screen, within } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { App } from './App'
import { button, click, fill, fixture, sample, setup, tick, visibility } from './fixtures'

setup()

// jsdom schedules a zero-delay task on focus changes. Finish this turn before
// counting pending work, without advancing the one-second application polls.
async function timersAfterTurn() {
  await tick(0)
  return vi.getTimerCount()
}

// Count commits of the entire shell, including asynchronous binding receipts.
// Compare observations locally. Machine-specific time and commit counts are not CI limits.
async function observe(f: ReturnType<typeof fixture>, name: string) {
  let commits = 0
  const ui = render(<Profiler id={name} onRender={() => commits++}><App api={f.api} /></Profiler>)
  await act(async () => {})
  return async () => {
    await act(async () => ui.unmount())
    expect(await timersAfterTurn()).toBe(0)
    expect(commits).toBeGreaterThan(0)
    console.info('M5', name, '提交渲染次数', commits)
  }
}

function traffic() {
  const items = Array.from({ length: 2000 }, (_, i) => ({
    id: '示例行' + i, network: '网络', protocol: '协议' + i, createdAtMs: 1000,
    closedAtMs: i % 2 ? 2000 : 0, upBytes: i, downBytes: i * 2,
    rates: { upBytesPerSec: 5, downBytesPerSec: 9 },
  }))
  return fixture({ sample: sample({
    connections: { items, running: true, atLimit: true, mayBeStale: false, updatedAtMs: 3000 },
  }) })
}

describe('离线负载基线', () => {
  it('2000 条连接分页、筛选、同代选择、焦点和暂停', async () => {
    const f = traffic()
    const finish = await observe(f, '连接')
    await click('连接与流量')
    const table = screen.getByRole('table', { name: '只读连接' })
    const choices = () => table.querySelectorAll<HTMLInputElement>('input[type=radio]')
    const headers = within(table).getAllByRole('columnheader')
    expect(headers).toHaveLength(5)
    expect(headers.every(th => th.getAttribute('scope') === 'col')).toBe(true)
    expect(choices()).toHaveLength(50)
    expect(screen.getByText('1 / 40 · 2000 条')).toBeTruthy()
    const next = button('下一页')
    for (let page = 1; page < 40; page++) {
      fireEvent.click(next)
      expect(choices()).toHaveLength(50)
    }
    expect(next.disabled).toBe(true)
    expect(choices()[49]?.getAttribute('aria-label')).toContain('协议1999')
    fill('连接筛选', 'closed')
    expect(screen.getByText('1 / 20 · 1000 条')).toBeTruthy()
    expect(choices()[0]?.getAttribute('aria-label')).toContain('协议1')
    fill('连接筛选', 'open')
    await click('下一页')
    const picked = within(table).getByRole<HTMLInputElement>('radio', { name: /第 52 行 .*协议102$/ })
    picked.focus()
    fireEvent.click(picked)
    const items = f.business.sample!.connections!.items!
    const moved = items.splice(102, 1)[0]!
    items.splice(106, 0, moved)
    await tick()
    expect(choices()[3]).toBe(picked)
    expect(picked.checked).toBe(true)
    expect(document.activeElement).toBe(picked)
    const selector = screen.getByLabelText('连接筛选')
    selector.focus()
    fill('连接筛选', 'closed')
    expect(table.querySelector(':checked')).toBeNull()
    fill('连接筛选', 'open')
    await click('下一页')
    expect(choices()[3]?.checked).toBe(true)
    expect(document.activeElement).toBe(selector)
    choices()[3]!.focus()
    items.splice(106, 1)
    await tick()
    expect(document.activeElement).toBe(choices()[3])
    expect(table.querySelector(':checked')).toBeNull()
    expect(screen.getByText(/焦点已移至相邻行/)).toBeTruthy()
    await click('暂停展示')
    items.length = 0
    await tick()
    expect(choices()).toHaveLength(50)
    await click('恢复展示')
    expect(screen.getByText('没有符合条件的连接。')).toBeTruthy()
    expect(document.activeElement).toBe(selector)
    expect(f.api.Connect).not.toHaveBeenCalled()
    expect(f.api.Disconnect).not.toHaveBeenCalled()
    await finish()
  })

  it('400 行日志快照，追加 200 行、暂停追随、筛选和清空', async () => {
    const f = fixture()
    const batch = (first: number, count: number) => Array.from({ length: count }, (_, i) => ({
      seq: i + first, timeSec: 100 + i, level: i % 2 ? 'info' : 'warning', text: '连接记录',
    }))
    f.logs.lines = batch(1, 400)
    const finish = await observe(f, '日志')
    await click('日志')
    const list = screen.getByRole('list', { name: '日志行' })
    expect(list.children).toHaveLength(400)
    const retained = list.children[200]
    // The Go layer owns eviction. Feed the replacement snapshot exposed by GetLogs.
    f.logs.lines = [...f.logs.lines.slice(200), ...batch(401, 200)]
    f.logs.evicted = 200
    await click('暂停追随')
    await tick()
    expect(list.firstElementChild?.firstElementChild?.textContent).toBe('#1')
    expect(screen.getByText(/新增 200 行/)).toBeTruthy()
    await click('继续追随')
    expect(list.children).toHaveLength(400)
    expect(list.firstElementChild).toBe(retained)
    expect(list.lastElementChild?.textContent).toContain('#600')
    expect(screen.getByText('本地淘汰 200')).toBeTruthy()
    fill('日志级别', 'warning')
    expect(list.children).toHaveLength(200)
    await click('清空本地视图')
    expect(f.api.ClearLogs).toHaveBeenCalledTimes(1)
    expect(screen.queryByRole('list', { name: '日志行' })).toBeNull()
    expect(screen.getByText('此级别暂无记录。')).toBeTruthy()
    await finish()
  })

  it('切页十轮，隐藏暂停、重新可见和卸载都不叠加轮询', async () => {
    const f = fixture({ sample: sample() })
    const hidden = vi.spyOn(document, 'hidden', 'get').mockReturnValue(false)
    const finish = await observe(f, '切页')
    const reads = () => [f.api.GetSnapshot, f.api.GetBusinessSnapshot, f.api.GetLogs].map(fn => fn.mock.calls.length)
    expect(await timersAfterTurn()).toBe(2)
    for (let round = 0; round < 10; round++) {
      await click('连接与流量')
      expect(await timersAfterTurn()).toBe(2)
      await click('日志')
      expect(await timersAfterTurn()).toBe(3)
      hidden.mockReturnValue(true)
      await visibility()
      const stopped = reads()
      expect(await timersAfterTurn()).toBe(0)
      await tick(5000)
      expect(reads()).toEqual(stopped)
      hidden.mockReturnValue(false)
      await visibility()
      expect(await timersAfterTurn()).toBe(3)
      await click('配置')
      expect(await timersAfterTurn()).toBe(2)
    }
    await finish()
    const unmounted = reads()
    await tick(5000)
    expect(reads()).toEqual(unmounted)
    for (const [fn, pairs] of [[f.api.SetSamplingVisible, 11], [f.api.SetLogsVisible, 20]] as const) {
      expect(fn.mock.calls.map(call => call[2])).toEqual(Array.from({ length: pairs }, () => [true, false]).flat())
    }
  })
})
