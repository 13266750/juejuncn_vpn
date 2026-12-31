import { act, fireEvent, screen } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { type Job, type Result } from './business'
import {
  button, click, deferred, fill, fixture, job, mount, problem, profile, reply, sample, setup, tick, visibility, waiting,
} from './fixtures'

setup()
describe('异步延迟测试', () => {
  it('取消待确认时切页暂停等待，返回只恢复读取且不重发取消', async () => {
    const f = fixture({ jobs: [job()] })
    const paused = waiting()
    const resumed = waiting()
    f.api.CancelJob.mockImplementation(async (g, q) => reply(g, q, job(), problem('pending')))
    f.api.WaitJob.mockImplementationOnce(() => paused).mockImplementationOnce(() => resumed)
    await mount(f)
    await click('测试')
    await click('取消任务')
    await click('配置')
    expect(paused.cancel).toHaveBeenCalledTimes(1)
    await click('测试')
    expect(f.api.WaitJob).toHaveBeenCalledTimes(2)
    const [g, q] = f.api.WaitJob.mock.calls[1]!
    await act(async () => resumed.resolve(reply(g, q, job(0, { state: 'cancelled' }))))
    expect(screen.getByText('已取消')).toBeTruthy()
    expect(f.api.CancelJob).toHaveBeenCalledTimes(1)
  })

  it('组 0 发起任务 0，取消本地等待不取消上游，pending 后继续跟踪至终态', async () => {
    const f = fixture()
    const first = waiting()
    const last = waiting()
    f.api.StartTest.mockImplementation(async (g, q) => reply(g, q, job()))
    f.api.WaitJob.mockImplementationOnce(() => first).mockImplementationOnce(() => last)
    f.api.CancelJob.mockImplementation(async (g, q) => reply(g, q, job(), problem('pending', '任务可能还在运行')))
    await mount(f)
    await click('测试')
    expect(button('开始延迟测试').disabled).toBe(true)
    fill('测试分组', '0')
    fill('名称条件（可选，上游 PCRE）', '示例')
    await click('开始延迟测试')
    expect(f.api.StartTest.mock.calls[0]![2]).toEqual({ groupId: 0, name: '示例' })
    expect(f.api.WaitJob.mock.calls[0]![2]).toBe(0)
    expect(button('开始延迟测试').disabled).toBe(true)
    expect(screen.getByText('任务 #0')).toBeTruthy()
    await click('取消本地等待')
    expect(first.cancel).toHaveBeenCalledTimes(1)
    expect(f.api.CancelJob).not.toHaveBeenCalled()
    expect(screen.getByText(/上游任务可能仍在运行/)).toBeTruthy()
    expect(screen.queryByText('已取消')).toBeNull()
    await click('取消任务')
    expect(f.api.CancelJob).toHaveBeenCalledWith(f.desktop.generation, expect.any(Number), 0)
    expect(button('取消任务').disabled).toBe(true)
    expect(screen.getByText('任务可能还在运行')).toBeTruthy()
    expect(f.api.WaitJob).toHaveBeenCalledTimes(2)
    const [g, q] = f.api.WaitJob.mock.calls[1]!
    await act(async () => last.resolve(reply(g, q, job(0, { state: 'done',
      results: [profile(0, '示例甲', { latencyState: 'measured', latencyMs: 36 })] }))))
    expect(screen.getByText('已完成')).toBeTruthy()
    expect(screen.getByText('36 ms')).toBeTruthy()
    expect(screen.queryByText('任务可能还在运行')).toBeNull()
    expect(f.api.CancelJob).toHaveBeenCalledTimes(1)
  })

  it('选择非空节点 ID，跳过自动选择器，busy 指向占用中的任务', async () => {
    const f = fixture({ profiles: [profile(0, '示例甲'), profile(1, '示例自动', { type: 'autoselector' })] })
    f.api.StartTest.mockImplementation(async (g, q) => reply(g, q, job(17), problem('busy', '示例任务占用')))
    f.api.CancelJob.mockImplementation(async (g, q) => reply(g, q, job(17, { state: 'cancelled' })))
    await mount(f)
    await click('测试')
    await click('按节点')
    expect(button('开始延迟测试').disabled).toBe(true)
    expect(screen.queryByText(/示例自动/)).toBeNull()
    fireEvent.click(screen.getByLabelText('示例甲 · #0'))
    await click('开始延迟测试')
    expect(f.api.StartTest.mock.calls[0]![2]).toEqual({ ids: [0] })
    expect(screen.getByText('示例任务占用')).toBeTruthy()
    expect(button('占用任务 #17')).toBeTruthy()
    expect(f.api.WaitJob.mock.calls[0]![2]).toBe(17)
    await click('取消任务')
    expect(screen.getByText('已取消')).toBeTruthy()
    expect(f.api.CancelJob.mock.calls[0]![2]).toBe(17)
  })

  it('详情只接纳最近选中的任务及对应请求，最多展示 32 条', async () => {
    const list = Array.from({ length: 34 }, (_, id) => job(id, { state: 'done' }))
    const f = fixture({ jobs: list })
    const late = deferred<Result<Job>>()
    f.api.Job.mockImplementationOnce(() => late.promise)
    f.api.Job.mockImplementationOnce(async (g, q) => reply(g, q, job(1, { state: 'done', results: [profile(0, '示例新结果')] })))
    await mount(f)
    await click('测试')
    expect(screen.getAllByRole('button', { name: /查看任务/ })).toHaveLength(32)
    await click('查看任务 #0')
    await click('查看任务 #1')
    const [g, q] = f.api.Job.mock.calls[0]!
    await act(async () => late.resolve(reply(g, q, job(0, { state: 'done', results: [profile(0, '示例旧结果')] }))))
    expect(screen.getByText(/示例新结果/)).toBeTruthy()
    expect(screen.queryByText(/示例旧结果/)).toBeNull()
  })

  it('测试事件到达清理旧进度并读取终态，代次变化清除任务引用', async () => {
    const f = fixture({ jobs: [job()], sample: sample({ job: job(), profiles: [profile(0, '示例采样')] }) })
    const wait = waiting()
    f.api.WaitJob.mockImplementation(() => wait)
    f.api.Job.mockImplementation(async (g, q) => reply(g, q, job(0, { state: 'cancelled', results: [profile(0, '示例终态')] })))
    await mount(f)
    await click('测试')
    expect(screen.getByText(/示例采样/)).toBeTruthy()
    await click('等待结果')
    f.business.jobs = [job(0, { state: 'cancelled' })]
    f.business.revision++
    f.business.changed.tests++
    f.business.sample = sample()
    await tick()
    expect(screen.queryByText(/示例采样/)).toBeNull()
    expect(screen.getByText(/示例终态/)).toBeTruthy()
    expect(wait.cancel).toHaveBeenCalledTimes(1)
    f.desktop.generation = 'example.epoch.2'
    f.business.jobs = []
    await tick()
    expect(screen.queryByText(/示例终态/)).toBeNull()
    expect(screen.getByText('暂无任务记录。')).toBeTruthy()
  })

  it('切页和隐藏只中止本地等待，不启动或取消远程任务', async () => {
    const f = fixture({ jobs: [job(4)] })
    const wait = waiting()
    const hidden = vi.spyOn(document, 'hidden', 'get').mockReturnValue(false)
    f.api.WaitJob.mockImplementationOnce(() => wait)
    await mount(f)
    await click('测试')
    await click('等待结果')
    hidden.mockReturnValue(true)
    await visibility()
    expect(wait.cancel).toHaveBeenCalledTimes(1)
    hidden.mockReturnValue(false)
    await visibility()
    await click('等待结果')
    await click('日志')
    expect(f.api.WaitJob.mock.results[1]?.value.cancel).toHaveBeenCalledTimes(1)
    expect(f.api.CancelJob).not.toHaveBeenCalled()
    expect(f.api.StartTest).not.toHaveBeenCalled()
    expect(f.api.SetSamplingVisible.mock.calls.at(-1)?.[2]).toBe(false)
  })

  it('没有有效 state 的零值错误响应不能伪造任务 0', async () => {
    const f = fixture()
    f.api.StartTest.mockImplementation(async (g, q) =>
      reply(g, q, job(0, { state: '' }), problem('no_profiles', '没有可测试的配置')))
    await mount(f)
    await click('测试')
    fill('测试分组', '0')
    await click('开始延迟测试')
    expect(screen.queryByText('任务 #0')).toBeNull()
    expect(f.api.WaitJob).not.toHaveBeenCalled()
    expect(screen.getByText('没有可测试的配置')).toBeTruthy()
  })
})
