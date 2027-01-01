import { act, fireEvent, screen } from '@testing-library/react'
import { expect, it } from 'vitest'
import { button, click, deferred, expires, fixture, mount, reply, running, setup, tick } from './fixtures'
import type { ManagedResult, TestJobView } from './managed'

setup()

it('入口未就绪不能测试，不自动启动或查询任务', async () => {
  const f = fixture({ ...running, stale: true })
  await mount(f, '测试')
  expect(button('预览 TCP 测试').disabled).toBe(true)
  expect(button('预览出口验证').disabled).toBe(true)
  expect(f.api.PreviewTest).not.toHaveBeenCalled()
  expect(f.api.Job).not.toHaveBeenCalled()
  expect(f.api.Start).not.toHaveBeenCalled()
})

it('配置单节点入口只预选，预览可取消并返回焦点，代次变化撤销旧选择', async () => {
  const f = fixture(running)
  await mount(f, '配置')
  expect(button('测试 节点 2').disabled).toBe(true)
  await click('测试 节点 1')
  expect(document.activeElement).toBe(screen.getByRole('heading', { level: 1, name: '测试' }))
  expect((screen.getByRole('checkbox', { name: /节点 1/ }) as HTMLInputElement).checked).toBe(true)
  expect(f.api.PreviewTest).not.toHaveBeenCalled()
  const trigger = button('预览 TCP 测试')
  trigger.focus()
  await click('预览 TCP 测试')
  expect(f.api.PreviewTest).toHaveBeenCalledWith(expect.anything(), 'tcp_connect', ['n1'])
  expect(screen.getByRole('dialog').textContent).toContain('不验证代理可用性')
  expect(document.activeElement).toBe(button('取消'))
  await click('取消')
  expect(document.activeElement).toBe(trigger)
  expect(f.api.CancelPreview).toHaveBeenCalledOnce()
  f.view.generation = 'next'
  await tick()
  expect(button('预览 TCP 测试').disabled).toBe(true)
  expect(screen.getByText(/运行代次已变化/)).toBeTruthy()
  expect(f.api.StartTest).not.toHaveBeenCalled()
})

it('运行计划筛选掉仅 UDP 和计划外节点，最多选择二十个', async () => {
  const f = fixture(running)
  for (let i = 3; i <= 22; i++) f.nodes.push({ ...f.nodes[0]!, id: 'n' + i, label: '节点 ' + i })
  f.view.runningNodes = f.nodes.map(n => n.id)
  f.nodes.push({ ...f.nodes[0]!, id: 'absent', label: '节点 23' })
  await mount(f, '测试')
  const boxes = screen.getAllByRole('checkbox') as HTMLInputElement[]
  expect(boxes).toHaveLength(21)
  for (const box of boxes.slice(0, 20)) fireEvent.click(box)
  expect(boxes[20]?.disabled).toBe(true)
  await click('预览 TCP 测试')
  expect(f.api.PreviewTest.mock.lastCall?.[2]).toHaveLength(20)
  expect(f.api.PreviewTest.mock.lastCall?.[2]).not.toContain('n2')
})

it('TCP 仅在确认后开始，按精确任务轮询并显示有效零毫秒，结束后停止', async () => {
  const f = fixture(running)
  await mount(f, '测试')
  fireEvent.click(screen.getByRole('checkbox', { name: /节点 1/ }))
  await click('预览 TCP 测试')
  expect(f.api.StartTest).not.toHaveBeenCalled()
  await click('确认开始测试')
  expect(f.api.StartTest).toHaveBeenCalledWith(expect.anything(), 'test-plan')
  expect(screen.getByText('测试中')).toBeTruthy()
  expect(f.api.Job).toHaveBeenCalledWith(expect.anything(), 'test-job')
  expect(screen.queryByText('0 ms')).toBeNull()
  f.job.state = 'completed'
  Object.assign(f.job.results![0]!, { stage: 'tcp_connect', latencyMs: 0 })
  await tick(800)
  expect(screen.getByText('0 ms')).toBeTruthy()
  expect(document.body.textContent).not.toContain('private-marker')
  const count = f.api.Job.mock.calls.length
  Object.assign(f.view, { operation: '', operationId: '' })
  await tick(5000)
  expect(f.api.Job).toHaveBeenCalledTimes(count)
})

it('出口验证只提交空列表，固定内置目标和直连影响在确认前可见，失败不显示异常内容', async () => {
  const f = fixture(running)
  await mount(f, '测试')
  await click('预览出口验证')
  expect(f.api.PreviewTest).toHaveBeenCalledWith(expect.anything(), 'proxy_https', [])
  expect(screen.getByRole('dialog').textContent).toContain('Cloudflare')
  expect(screen.getByRole('dialog').textContent).toContain('可能直连')
  await click('确认开始测试')
  f.job.state = 'completed'
  Object.assign(f.job.results![0]!, { code: 'tls_failed', stage: 'proxy_https', viaProxy: true, latencyMs: 999 })
  await tick(800)
  expect(screen.getByText(/tls_failed/)).toBeTruthy()
  expect(screen.getByText('经本机代理入口')).toBeTruthy()
  expect(screen.queryByText('999 ms')).toBeNull()
  expect(document.body.textContent).not.toContain('private-marker')
})

it('跨页暂停查询，返回后可取消精确任务，迟到的进行中回执不会覆盖取消结果', async () => {
  const f = fixture(running)
  await mount(f, '测试')
  await click('预览出口验证')
  await click('确认开始测试')
  await click('日志')
  f.api.Job.mockClear()
  await tick(2400)
  expect(f.api.Job).not.toHaveBeenCalled()
  await click('查看测试任务')
  const late = deferred<ManagedResult<TestJobView>>()
  f.api.Job.mockReturnValueOnce(late.promise)
  await tick(800)
  const req = f.api.Job.mock.lastCall![0]
  await click('取消测试')
  expect(f.api.CancelJob).toHaveBeenCalledWith(expect.anything(), 'test-job')
  expect(f.api.CancelWait).not.toHaveBeenCalled()
  await act(async () => late.resolve(reply(req, { ...f.job, state: 'running' })))
  expect(screen.getByText('已取消')).toBeTruthy()
  expect(screen.queryByText('测试中')).toBeNull()
  expect(f.api.StartTest).toHaveBeenCalledOnce()
})

it('预览范围或运行修订不匹配，不能开始任务', async () => {
  const f = fixture(running)
  f.api.PreviewTest.mockImplementation(async r => reply(r, { ...f.test, kind: 'proxy_https', nodeIds: ['other'],
    runningRevision: 2, expiresAt: expires() }))
  await mount(f, '测试')
  await click('预览出口验证')
  expect(button('确认开始测试').disabled).toBe(true)
  expect(f.api.StartTest).not.toHaveBeenCalled()
  expect(document.body.textContent).not.toContain('private-marker')
})

it('节点不支持时按白名单提示，不启动测试', async () => {
  const f = fixture(running)
  f.api.PreviewTest.mockImplementation(async r => reply(r, null, 'test_unsupported'))
  await mount(f, '测试')
  fireEvent.click(screen.getByRole('checkbox'))
  await click('预览 TCP 测试')
  expect(screen.getByRole('alert').textContent).toContain('test_unsupported')
  expect(f.api.StartTest).not.toHaveBeenCalled()
})

it('异代任务回执不会显示结果，也不能取消错误任务', async () => {
  const f = fixture({ ...running, operation: 'test', operationId: 'active' })
  f.api.Job.mockImplementation(async r => reply({ ...r, generation: 'old' }, { ...f.job, kind: 'proxy_https',
    id: 'old', results: [{ nodeId: '', scope: '', stage: 'proxy_https', code: '', viaProxy: true, latencyMs: 77 }] }))
  await mount(f, '测试')
  expect(screen.getByRole('alert').textContent).toContain('invalid_response')
  expect(screen.queryByText('77 ms')).toBeNull()
  expect(f.api.Job).toHaveBeenCalledWith(expect.anything(), 'active')
  expect(f.api.CancelJob).not.toHaveBeenCalled()
})
