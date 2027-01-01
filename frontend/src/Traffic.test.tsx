import { act, fireEvent, screen } from '@testing-library/react'
import { expect, it, vi } from 'vitest'
import { button, click, deferred, fixture, mount, reply, running, setup, tick } from './fixtures'
import type { ConnectionPage, ManagedResult, TrafficView } from './managed'

setup()
const observing = { ...running, observing: true }
const toggle = async () => act(async () => { fireEvent.click(screen.getByRole('switch', { name: '流量采样' })) })

it('可见时才开启采样，区分精确累计、有效零和未知，暂停后清空且不轮询', async () => {
  const f = fixture(observing)
  const start = deferred<ManagedResult<boolean>>()
  f.api.SetSamplingVisible.mockReturnValueOnce(start.promise)
  await mount(f, '连接与流量')
  expect(f.api.Traffic).not.toHaveBeenCalled()
  expect(screen.getByText('开启中…')).toBeTruthy()
  const req = f.api.SetSamplingVisible.mock.lastCall![0]
  await act(async () => start.resolve(reply(req, true)))
  expect(screen.getByRole('switch').getAttribute('aria-checked')).toBe('true')
  expect(screen.getByText('9,007,199,254,740,993 B')).toBeTruthy()
  expect(screen.getByText('0 B/s')).toBeTruthy()
  expect(screen.getByText('未知')).toBeTruthy()
  expect(screen.getByText('700 ms')).toBeTruthy()
  expect(f.api.Connections).toHaveBeenCalledWith(expect.anything(), 0, 50)
  await tick(1000)
  expect(f.api.Traffic).toHaveBeenCalledTimes(2)
  await toggle()
  expect(screen.queryByText('0 B/s')).toBeNull()
  expect(screen.queryByRole('table')).toBeNull()
  expect(f.api.SetSamplingVisible.mock.calls.map(call => call[1])).toEqual([true, false])
  await tick(5000)
  expect(f.api.Traffic).toHaveBeenCalledTimes(2)
  await toggle()
  expect(f.api.Traffic).toHaveBeenCalledTimes(3)
  await click('首页')
  expect(f.api.SetSamplingVisible.mock.calls.map(call => call[1])).toEqual([true, false, true, false])
})

it('快速离页与返回时串行释放旧采样，迟到的开启不触发额外读取', async () => {
  const f = fixture(observing)
  const first = deferred<ManagedResult<boolean>>()
  f.api.SetSamplingVisible.mockReturnValueOnce(first.promise)
  await mount(f, '连接与流量')
  await click('日志')
  await click('连接与流量')
  expect(f.api.SetSamplingVisible).toHaveBeenCalledOnce()
  await act(async () => first.resolve(reply(f.api.SetSamplingVisible.mock.calls[0]![0], true)))
  expect(f.api.SetSamplingVisible.mock.calls.map(call => call[1])).toEqual([true, false, true])
  expect(f.api.Traffic).toHaveBeenCalledOnce()
})

it('隐藏取消在途采样读取，重新可见才恢复且忽略旧响应', async () => {
  const f = fixture(observing)
  const slow = deferred<ManagedResult<TrafficView>>()
  const cancel = vi.fn()
  const hidden = vi.spyOn(document, 'hidden', 'get').mockReturnValue(false)
  f.api.Traffic.mockReturnValueOnce(Object.assign(slow.promise, { cancel }))
  await mount(f, '连接与流量')
  hidden.mockReturnValue(true)
  await act(async () => { fireEvent(document, new Event('visibilitychange')) })
  expect(cancel).toHaveBeenCalledOnce()
  expect(f.api.SetSamplingVisible.mock.lastCall?.[1]).toBe(false)
  await tick(5000)
  expect(f.api.Connections).toHaveBeenCalledOnce()
  hidden.mockReturnValue(false)
  await act(async () => { fireEvent(document, new Event('visibilitychange')) })
  await act(async () => slow.resolve(reply(f.api.Traffic.mock.calls[0]![0], { ...f.traffic, uploadBps: '444' })))
  expect(screen.queryByText('444 B/s')).toBeNull()
  expect(screen.getByText('0 B/s')).toBeTruthy()
})

it('跨代丢弃连接页，旧运行修订和陈旧统计不回灌', async () => {
  const f = fixture(observing)
  const slow = deferred<ManagedResult<ConnectionPage>>()
  f.api.Connections.mockReturnValueOnce(slow.promise)
  await mount(f, '连接与流量')
  f.view.generation = 'next'
  f.view.runningRevision = 4
  Object.assign(f.connections.status, { revision: 4, stale: true })
  await tick()
  await act(async () => slow.resolve(reply(f.api.Connections.mock.calls[0]![0], {
    ...f.connections, status: { ...f.connections.status, stale: false, revision: 3 },
  })))
  expect(screen.getByText(/stale_generation/)).toBeTruthy()
  expect(screen.getByText(/样本已过期/)).toBeTruthy()
  expect(screen.queryByText('0 B/s')).toBeNull()
  expect(screen.queryByRole('table')).toBeNull()
  expect(f.api.SetSamplingVisible.mock.calls.map(([r, on]) => [r.generation, on])).toEqual([
    ['first', true], ['first', false], ['next', true],
  ])
})

it('连接分页、截断提示、脱敏和空连接列表', async () => {
  const f = fixture(observing)
  const marker = 'private-marker'
  Object.assign(f.connections, { total: 51, truncated: true })
  Object.assign(f.connections.items![0]!, { protocol: marker, outbound: marker, upload: marker, durationMs: marker })
  await mount(f, '连接与流量')
  expect(screen.getByText(/已截断/)).toBeTruthy()
  expect(document.body.textContent).not.toContain(marker)
  Object.assign(f.connections, { offset: 50, items: [{ protocol: 'udp', outbound: '', upload: '9', download: '0', durationMs: '' }] })
  await click('下一页')
  expect(f.api.Connections).toHaveBeenLastCalledWith(expect.anything(), 50, 50)
  expect(screen.getByText('UDP')).toBeTruthy()
  expect(button('下一页').disabled).toBe(true)
  Object.assign(f.connections, { total: 0, offset: 0, truncated: false, items: null })
  await click('上一页')
  expect(screen.getByText('当前没有连接。')).toBeTruthy()
})

it('Xray 无观测时说明降级，不请求明细或伪造零值', async () => {
  const f = fixture({ ...running, kind: 'xray' })
  await mount(f, '连接与流量')
  expect(screen.getByText(/统计不可用/)).toBeTruthy()
  expect(screen.getByText(/Xray 暂不提供/)).toBeTruthy()
  expect(f.api.SetSamplingVisible).not.toHaveBeenCalled()
  expect(f.api.Connections).not.toHaveBeenCalled()
  expect(screen.queryByText('0 B/s')).toBeNull()
})

it('开启失败时即使布尔载荷为真也不请求样本', async () => {
  const f = fixture(observing)
  f.api.SetSamplingVisible.mockImplementationOnce(async r => reply(r, true, 'stats_unavailable'))
  await mount(f, '连接与流量')
  expect(screen.getByText(/stats_unavailable/)).toBeTruthy()
  expect(screen.getByRole('switch').getAttribute('aria-checked')).toBe('false')
  expect(f.api.Traffic).not.toHaveBeenCalled()
  expect(f.api.Connections).not.toHaveBeenCalled()
  await toggle()
  expect(f.api.Traffic).toHaveBeenCalledOnce()
  expect(screen.getByRole('switch').getAttribute('aria-checked')).toBe('true')
})

it('缺样与统计失败仅展示白名单原因，独立恢复有效样本', async () => {
  const f = fixture(observing)
  f.api.Traffic.mockImplementationOnce(async r => reply(r, {
    ...f.traffic, status: { ...f.traffic.status, reason: 'no_sample' },
  }, 'stats_unavailable'))
  f.api.Connections.mockImplementationOnce(async r => reply(r, {
    ...f.connections, status: { ...f.connections.status, reason: 'private-marker' },
  }, 'stats_unavailable'))
  await mount(f, '连接与流量')
  expect(screen.getByText(/尚无有效样本/)).toBeTruthy()
  expect(document.body.textContent).not.toContain('private-marker')
  expect(screen.queryByText('0 B/s')).toBeNull()
  expect(screen.queryByRole('table')).toBeNull()
  await tick(1000)
  expect(screen.getByRole('table')).toBeTruthy()
  expect(screen.getByText('0 B/s')).toBeTruthy()
})
