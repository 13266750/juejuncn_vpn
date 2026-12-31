import { act, fireEvent, screen } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import type { BusinessSnapshot, Node, Result } from './business'
import {
  button, click, deferred, fill, fixture, mount, node, problem, profile, reply, sample,
  setup, snapshot, tick, visibility,
} from './fixtures'

setup()
describe('业务快照与实例边界', () => {
  it('未就绪不启动页面消费；就绪后诊断页以业务节点替代旧 M1 节点', async () => {
    const f = fixture({ node: node({ hasProfile: true, profileId: 9, state: 'running', running: true }) })
    f.desktop.phase = 'starting'
    f.desktop.canOperate = false
    await mount(f)
    await click('日志')
    expect(f.api.GetBusinessSnapshot).not.toHaveBeenCalled()
    expect(f.api.SetLogsVisible).not.toHaveBeenCalled()
    f.desktop.phase = 'ready'
    f.desktop.canOperate = true
    await tick()
    expect(f.api.SetLogsVisible.mock.calls.at(-1)?.[2]).toBe(true)
    await click('诊断')
    expect(screen.getByText('节点正在运行')).toBeTruthy()
    expect(screen.getByText('9')).toBeTruthy()
    for (const page of ['路由', '设置', '备份与恢复']) expect(button(page).disabled).toBe(false)
  })

  it('旧代首个业务读取挂起时不阻塞新代，即使旧代响应稍后才到', async () => {
    const f = fixture()
    const late = deferred<Result<BusinessSnapshot>>()
    f.api.GetBusinessSnapshot.mockImplementationOnce(() => late.promise)
    await mount(f)
    const [g, q] = f.api.GetBusinessSnapshot.mock.calls[0]!
    f.desktop.generation = 'example.replacement'
    await tick()
    expect(screen.getByLabelText('目标节点')).toBeTruthy()
    await act(async () => late.resolve(reply(g, q, snapshot({ profiles: [] }), problem('timeout', '过时代次'))))
    expect(screen.queryByText('过时代次')).toBeNull()
    expect(screen.queryByText(/还没有配置/)).toBeNull()
  })

  it('首个 Full 前区分准备、列表缺失与确认空列表', async () => {
    const f = fixture({ profiles: null })
    f.api.GetBusinessSnapshot.mockImplementationOnce(async (g, q) =>
      reply<BusinessSnapshot>(g, q, null, problem('preparing', '正在等待业务快照')))
    await mount(f)
    expect(screen.getByText('正在等待业务快照')).toBeTruthy()
    expect(screen.queryByText(/还没有配置/)).toBeNull()
    expect(f.api.SetSamplingVisible).not.toHaveBeenCalled()
    await tick()
    expect(screen.getByText('配置列表待核对。')).toBeTruthy()
    expect(f.api.SetSamplingVisible).toHaveBeenCalledWith(f.desktop.generation, expect.any(Number), true)
    f.business.profiles = []
    f.business.revision++
    f.business.changed.profiles++
    await tick()
    expect(button('添加订阅')).toBeTruthy()
    await click('一次性导入')
    expect(screen.getByLabelText('目标普通组')).toBeTruthy()
  })

  it('轮询不积压，回包序号不匹配时丢弃，流错误保留上次数据且禁写', async () => {
    const f = fixture()
    const next = deferred<Result<BusinessSnapshot>>()
    f.api.GetBusinessSnapshot.mockImplementationOnce(() => next.promise)
    await mount(f)
    await tick(4000)
    expect(f.api.GetBusinessSnapshot).toHaveBeenCalledTimes(1)
    await act(async () => next.resolve(reply(f.desktop.generation, -1, snapshot({ profiles: [] }))))
    expect(screen.queryByText(/还没有配置/)).toBeNull()
    await tick()
    fill('目标节点', '0')
    f.api.GetBusinessSnapshot.mockImplementationOnce(async (g, q) =>
      reply(g, q, snapshot({ stale: true, profiles: null }), problem('timeout', '事件超时')))
    await tick()
    expect(screen.getByText('事件超时')).toBeTruthy()
    expect(screen.getByText(/业务快照已陈旧/)).toBeTruthy()
    expect(screen.getByText(/已选中 示例甲/)).toBeTruthy()
    expect(button('连接').disabled).toBe(true)
    await tick()
    expect(button('连接').disabled).toBe(false)
    f.desktop.canOperate = false
    await tick()
    expect(button('连接').disabled).toBe(true)
  })

  it('换代清除选择、错误和迟到的同 ID 写回，关闭旧代采样', async () => {
    const f = fixture()
    const late = deferred<Result<Node>>()
    f.api.Connect.mockImplementation(() => late.promise)
    await mount(f)
    fill('目标节点', '0')
    await click('连接')
    const [g, q] = f.api.Connect.mock.calls[0]!
    f.desktop.generation = 'new.sample.0'
    f.business.profiles = [profile(0, '新代示例')]
    await tick()
    expect(screen.getByText('新代示例 · #0')).toBeTruthy()
    expect((screen.getByLabelText('目标节点') as HTMLSelectElement).value).toBe('')
    expect(f.api.SetSamplingVisible.mock.calls).toContainEqual([g, expect.any(Number), false])
    await act(async () => late.resolve(reply(g, q, node({ state: 'running', running: true, hasProfile: true }),
      problem('busy', '旧代占用'))))
    expect(screen.queryByText(/旧代占用|已选中 示例甲|连接已确认/)).toBeNull()
    expect(button('连接').disabled).toBe(true)
  })

  it('隐藏时暂停，恢复和切页按顺序启停，卸载后关闭', async () => {
    const f = fixture({ sample: sample() })
    const hidden = vi.spyOn(document, 'hidden', 'get').mockReturnValue(false)
    const first = deferred<Result<boolean>>()
    f.api.SetSamplingVisible.mockImplementationOnce(() => first.promise)
    const ui = await mount(f)
    expect(screen.getByText('采样可能陈旧')).toBeTruthy()
    await click('配置')
    await click('连接与流量')
    expect(f.api.SetSamplingVisible).toHaveBeenCalledTimes(1)
    const [g, q] = f.api.SetSamplingVisible.mock.calls[0]!
    await act(async () => first.resolve(reply(g, q, true)))
    const values = () => f.api.SetSamplingVisible.mock.calls.map(call => call[2])
    expect(values()).toEqual([true, false, true])
    hidden.mockReturnValue(true)
    await visibility()
    const reads = f.api.GetBusinessSnapshot.mock.calls.length
    await tick(4000)
    expect(f.api.GetBusinessSnapshot).toHaveBeenCalledTimes(reads)
    hidden.mockReturnValue(false)
    await visibility()
    expect(screen.getByText('采样可能陈旧')).toBeTruthy()
    await act(async () => ui.unmount())
    expect(values()).toEqual([true, false, true, false, true, false])
  })

  it('开启返回 preparing 时在下一次就绪后重试，不反复重开权限错误', async () => {
    const f = fixture()
    f.api.SetSamplingVisible.mockImplementationOnce(async (g, q) => reply(g, q, false, problem('preparing')))
    f.api.SetSamplingVisible.mockImplementationOnce(async (g, q, visible) => reply(g, q, visible))
    f.api.SetSamplingVisible.mockImplementationOnce(async (g, q) => reply(g, q, false, problem('forbidden')))
    await mount(f)
    await tick(4000)
    expect(f.api.SetSamplingVisible.mock.calls.filter(([, , visible]) => visible)).toHaveLength(2)
    expect(screen.getByText(/权限不足/)).toBeTruthy()
    await click('重新开启采样')
    expect(f.api.SetSamplingVisible.mock.calls.at(-1)?.[2]).toBe(true)
  })
})

describe('选择和节点控制', () => {
  it('断线不回显传输内容，不自动重放；同代晚回读不覆盖新的状态修订', async () => {
    const f = fixture()
    f.api.Connect.mockImplementationOnce(async () => { throw new Error('示例未投影异常') })
    const late = deferred<Result<Node>>()
    f.api.Connect.mockImplementationOnce(() => late.promise)
    await mount(f)
    fill('目标节点', '1')
    await click('连接')
    expect(screen.getByText(/未收到宿主回复/)).toBeTruthy()
    expect(screen.queryByText(/示例未投影异常/)).toBeNull()
    await tick(3000)
    expect(f.api.Connect).toHaveBeenCalledTimes(1)
    await click('连接')
    const [g, q] = f.api.Connect.mock.calls[1]!
    f.business.revision++
    f.business.changed.status++
    f.business.node = node({ state: 'running', running: true, hasProfile: true, profileId: 0 })
    await tick()
    await act(async () => late.resolve(reply(g, q,
      node({ state: 'running', running: true, hasProfile: true, profileId: 1 }))))
    expect(screen.getByRole('heading', { name: '示例甲' })).toBeTruthy()
    expect(screen.getByText(/操作回读.*节点 #1/)).toBeTruthy()
  })

  it('ID 0 可连接，切换必须匹配回读，断开不重复提交，所有请求编号唯一', async () => {
    const f = fixture()
    const running = (profileId: number) => node({ hasProfile: true, running: true, state: 'running', profileId })
    f.api.Connect.mockImplementation(async (g, q, id) => reply(g, q, running(id)))
    const stop = deferred<Result<Node>>()
    f.api.Disconnect.mockImplementation(() => stop.promise)
    await mount(f)
    expect(screen.getByText('暂无当前节点')).toBeTruthy()
    await click('配置')
    await click(/示例甲/)
    expect(f.api.Connect).not.toHaveBeenCalled()
    await click('连接')
    expect(f.api.Connect).toHaveBeenCalledWith(f.desktop.generation, expect.any(Number), 0, false)
    expect(screen.getByText(/连接已确认/)).toBeTruthy()
    await click(/示例乙/)
    expect(button(/示例乙/).textContent).toContain('已选中')
    expect(button(/示例甲/).textContent).toContain('运行中')
    f.api.Connect.mockImplementationOnce(async (g, q) => reply(g, q, running(0)))
    await click('切换节点')
    expect(screen.getByText(/切换节点尚未确认.*节点 #0/)).toBeTruthy()
    await click('首页')
    await click('切换节点')
    expect(screen.getByText(/切换节点已确认.*节点 #1/)).toBeTruthy()
    await click('重启当前节点')
    expect(f.api.Connect.mock.calls.at(-1)?.slice(2)).toEqual([1, true])
    const buttonStop = button('断开')
    fireEvent.click(buttonStop)
    fireEvent.click(buttonStop)
    expect(f.api.Disconnect).toHaveBeenCalledTimes(1)
    const [g, q] = f.api.Disconnect.mock.calls[0]!
    await act(async () => stop.resolve(reply(g, q, node())))
    expect(screen.getByText(/断开已确认/)).toBeTruthy()
    const ids = [f.api.Connect, f.api.Disconnect, f.api.GetBusinessSnapshot, f.api.SetSamplingVisible]
      .flatMap(fn => fn.mock.calls.map(args => args[1]))
    expect(ids.every(n => Number.isSafeInteger(n) && n >= 0)).toBe(true)
    expect(new Set(ids).size).toBe(ids.length)
  })

  it('切换中与错误回读都不宣称成功，不冒用 M1 的旧运行节点', async () => {
    const f = fixture()
    f.desktop.nodeRunning = true
    f.api.Connect.mockImplementationOnce(async (g, q) => reply(g, q, node({ state: 'connecting' }), problem('busy', '已有切换')))
    await mount(f)
    fill('目标节点', '0')
    await click('连接')
    expect(screen.getByText('已有切换')).toBeTruthy()
    expect(screen.getByText(/连接尚未确认.*连接中/)).toBeTruthy()
    expect(button('连接').disabled).toBe(true)
    f.business.revision++
    f.business.changed.status++
    await tick()
    f.api.Connect.mockImplementationOnce(async (g, q) => reply(g, q,
      node({ state: 'running', running: true, hasProfile: true }), problem('timeout', '等待已超时')))
    await click('连接')
    expect(screen.getByText(/连接尚未确认.*运行中/)).toBeTruthy()
    await tick(3000)
    expect(f.api.Connect).toHaveBeenCalledTimes(2)
  })

  it('按类型、未分组及名称过滤，区分五种延迟状态，修订删除后清掉选择', async () => {
    const f = fixture({ profiles: [
      profile(0, '示例甲', { latencyState: 'measured', latencyMs: 12, downloadBitsPerSec: 456 }),
      profile(1, '示例乙'), profile(2, '示例丙', { latencyState: 'failed' }),
      profile(3, '示例丁', { latencyState: 'request_failed' }),
      profile(4, '示例戊', { groupId: -1, type: '其他', latencyState: 'unavailable' }),
    ] })
    await mount(f)
    await click('配置')
    expect(button(/示例甲/).textContent).toContain('12 ms')
    expect(button(/示例甲/).textContent).toContain('456 bit/s')
    for (const [name, state] of [['乙', '未测试'], ['丙', '测试失败'], ['丁', '请求失败'], ['戊', '不可用']] as const) {
      expect(button(new RegExp('示例' + name)).textContent).toContain(state)
    }
    fill('分组', 'ungrouped')
    fill('类型', '其他')
    fill('搜索名称', '不存在')
    expect(screen.getByText('没有符合条件的配置。')).toBeTruthy()
    await click('清除条件')
    await click(/示例甲/)
    f.business.profiles = []
    f.business.revision++
    f.business.changed.profiles++
    await tick()
    expect(button('连接').disabled).toBe(true)
    expect(screen.queryByText(/已选中 示例甲/)).toBeNull()
  })
})
