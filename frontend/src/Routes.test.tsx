import { act, screen } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import type { Result, Route, RouteDetail, RouteState } from './business'
import { button, click, deferred, fixture, mount, node, ok, problem, reply, setup, tick, visibility } from './fixtures'

setup()
const zero: Route = {
  id: 0, name: '示例路由甲', kind: 'rules', active: false, inUse: false,
  sourceGroupId: -1, subscriptionManaged: false, remote: false, groupIds: [],
}
const one = { ...zero, id: 1, name: '示例路由乙', kind: 'remote', remote: true, active: true, inUse: true,
  subscriptionManaged: true, sourceGroupId: 0, groupIds: [0] }
const two = { ...zero, id: 2, name: '示例路由丙', kind: 'raw', groupIds: null }
const running = node({ running: true, state: 'running', hasProfile: true, routeId: 1 })
function routes() {
  const f = fixture({ node: running })
  f.business.groups![0]!.routeId = 1
  f.api.Routes.mockImplementation(async (g, q) => reply(g, q, [zero, one, two]))
  f.api.RouteDetail.mockImplementation(async (g, q, id) => reply(g, q, {
    route: id === 0 ? zero : one, ruleCount: 8, disabledRules: 2, customRules: 1, simpleRules: 2,
    endpointRules: 3, otherRules: 2, hasRaw: true, preventModifications: false, autoUpdate: true,
    remoteUpdatedAtSec: 120, customDns: true, dns: { hasRemote: true, hasDirect: false, routing: true, final: 'direct', fakeDns: true },
  }))
  return f
}
const observed: RouteState = { routes: [{ ...zero, active: true }, { ...one, active: false }], node: running,
  routeKnown: true, source: 'group', groupRouteId: 1 }

describe('全局路由与组覆盖', () => {
  it('按需读取受限摘要，区分维护来源、未知与空覆盖，确认后只切换一次', async () => {
    const f = routes()
    f.api.SetRoute.mockImplementation(async (g, q) => reply(g, q, { current: observed, readback: ok }))
    await mount(f)
    expect(f.api.Routes).not.toHaveBeenCalled()
    await click('路由')
    expect(f.api.RouteDetail).not.toHaveBeenCalled()
    expect(button('设为全局 #1').disabled).toBe(true)
    for (const text of ['组覆盖 · 未知', '组覆盖 · 无组覆盖', '组覆盖 · 示例普通组 (#0)', '远程 · remote', '原始配置 · raw'])
      expect(screen.getByText(text)).toBeTruthy()
    expect(screen.getByText(/订阅维护.*来源组 #0/)).toBeTruthy()
    await click('查看路由 #0')
    expect(f.api.RouteDetail).toHaveBeenCalledWith(f.desktop.generation, expect.any(Number), 0)
    for (const text of ['共 8 条规则', '已禁用 2', '自定义 1', '简单 2', '端点 3', '其他 2', '含原始配置', '禁止修改',
      '自动更新', '远程更新时间', '自定义 DNS', '远程 DNS', '直连 DNS', 'DNS 路由', 'Fake DNS', '直连'])
      expect(screen.getByText(text)).toBeTruthy()
    await click('设为全局 #0')
    expect(screen.getByRole('dialog').textContent).toMatch(/重启.*恢复.*系统代理/)
    expect(document.activeElement).toBe(button('取消'))
    await click('取消')
    expect(f.api.SetRoute).not.toHaveBeenCalled()
    await click('设为全局 #0')
    await click('确认切换')
    expect(f.api.SetRoute).toHaveBeenCalledWith(f.desktop.generation, expect.any(Number), 0)
    expect(screen.getByText(/切换已确认/)).toBeTruthy()
    expect(screen.getByText(/组覆盖仍生效.*组路由 #1/)).toBeTruthy()
    expect(screen.getByText('全局选择', { selector: 'dt' }).nextSibling?.textContent).toContain('示例路由甲')
    expect(screen.getByText('实际使用', { selector: 'dt' }).nextSibling?.textContent).toContain('示例路由乙')
    await click('设为全局 #0')
    expect(f.api.SetRoute).toHaveBeenCalledTimes(1)
  })

  it.each(['pending', 'unconfirmed', 'readback', 'mismatch', 'unknown'])('不符、未确认及部分回读保留观察值，不重发 %s', async code => {
    const f = routes()
    const current = code === 'unknown' ? { ...observed, routeKnown: false, source: 'unknown', groupRouteId: null }
      : code === 'mismatch' ? { ...observed, source: 'global', groupRouteId: null } : observed
    const issue = ['pending', 'unconfirmed'].includes(code) ? problem(code, '示例切换未完成') : ok
    f.api.SetRoute.mockImplementation(async (g, q) => reply(g, q,
      { current, readback: code === 'readback' ? problem('timeout', '示例路由回读超时') : ok }, issue))
    await mount(f)
    await click('路由')
    await click('设为全局 #0')
    await click('确认切换')
    await tick(3500)
    expect(f.api.SetRoute).toHaveBeenCalledTimes(1)
    expect(screen.getByText(/切换待核对/)).toBeTruthy()
    expect(button('设为全局 #0').disabled).toBe(true)
    if (issue.code) expect(screen.getByText(issue.hint)).toBeTruthy()
    if (code === 'readback') expect(screen.getByText('示例路由回读超时')).toBeTruthy()
    if (code === 'unknown') {
      expect(screen.getByText(/节点路由未知/)).toBeTruthy()
      expect(screen.getByText('路由来源未知')).toBeTruthy()
    }
  })

  it('组、路由与详情修订触发更新，隐藏与离页不读，过期摘要丢弃', async () => {
    const f = routes()
    const slow = deferred<Result<RouteDetail>>()
    f.api.RouteDetail.mockImplementationOnce(() => slow.promise)
    const hidden = vi.spyOn(document, 'hidden', 'get').mockReturnValue(false)
    await mount(f)
    await click('路由')
    await click('查看路由 #0')
    await click('查看路由 #1')
    const [g, q] = f.api.RouteDetail.mock.calls[0]!
    await act(async () => slow.resolve(reply<RouteDetail>(g, q, null, problem('timeout', '过期详情'))))
    expect(screen.queryByText('过期详情')).toBeNull()
    expect(screen.getByText('共 8 条规则')).toBeTruthy()
    for (const key of ['routes', 'routeDetail', 'groups'] as const) {
      f.business.revision++
      f.business.changed[key]++
      await tick()
    }
    expect(f.api.Routes).toHaveBeenCalledTimes(4)
    expect(f.api.RouteDetail).toHaveBeenCalledTimes(5)
    hidden.mockReturnValue(true)
    await visibility()
    await tick(3000)
    expect(f.api.Routes).toHaveBeenCalledTimes(4)
    hidden.mockReturnValue(false)
    await visibility()
    expect(f.api.Routes).toHaveBeenCalledTimes(5)
    await click('配置')
    f.business.revision++
    f.business.changed.routes++
    await tick()
    expect(f.api.Routes).toHaveBeenCalledTimes(5)
  })

  it('更新状态后取消旧确认，stale_generation 立即请求新宿主快照', async () => {
    const f = routes()
    f.api.SetRoute.mockImplementation(async (_g, q) => {
      f.desktop.generation = 'example.routes.next'
      return reply(f.desktop.generation, q, { readback: ok }, problem('stale_generation'))
    })
    await mount(f)
    await click('路由')
    await click('设为全局 #0')
    f.business.changed.status++
    f.business.revision++
    await tick()
    expect(screen.queryByRole('dialog')).toBeNull()
    await click('设为全局 #0')
    await click('确认切换')
    expect(f.api.Routes.mock.calls.at(-1)?.[0]).toBe('example.routes.next')
    expect(f.api.SetRoute).toHaveBeenCalledTimes(1)
  })
})
