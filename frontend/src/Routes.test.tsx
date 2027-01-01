import { act, fireEvent, screen } from '@testing-library/react'
import { expect, it } from 'vitest'
import { button, click, deferred, expires, fill, fixture, issue, mount, reply, running, setup, tick } from './fixtures'
import type { ManagedResult, RoutePreview, RouteView } from './managed'

setup()

it('配置节点按组过滤并保存精确成员，冲突时只回读', async () => {
  const f = fixture()
  f.nodes.push({ id: 'other', label: '节点 3', engines: 3, protocol: 'trojan' })
  f.api.SelectNode.mockImplementationOnce(async r => reply(r, false, 'stale_generation'))
  await mount(f, '配置')
  expect(screen.getByText('节点 3')).toBeTruthy()
  fill('按分组筛选', '0')
  expect(screen.queryByText('节点 3')).toBeNull()
  expect(button('选择 节点 1').disabled).toBe(true)
  await click('选择 节点 2')
  expect(f.api.SelectNode).toHaveBeenCalledWith(expect.objectContaining({ generation: 'first', expectedRevision: 3 }), 'p', 'g', 'n2')
  expect(screen.getByText(/stale_generation/)).toBeTruthy()
  expect(f.api.SelectNode).toHaveBeenCalledOnce()
  expect(f.api.ApplyPlan).not.toHaveBeenCalled()
})

it('已消失的运行成员提示失效，无法测试或保存', async () => {
  const f = fixture(running)
  f.nodes.shift()
  await mount(f, '配置')
  fill('按分组筛选', '0')
  expect(screen.getByText(/运行节点已从配置消失/)).toBeTruthy()
  expect(button('选择 节点 2').disabled).toBe(true)
  expect(button('测试 节点 2').disabled).toBe(true)
  expect(f.api.SelectNode).not.toHaveBeenCalled()
})

it('路由待读取时不允许编辑，旧代次迟到不会覆盖现行规则', async () => {
  const f = fixture()
  const slow = deferred<ManagedResult<RouteView>>()
  f.api.Routes.mockReturnValueOnce(slow.promise)
  await mount(f, '路由')
  expect(screen.getByText(/正在读取路由/)).toBeTruthy()
  f.view.generation = 'new'
  await tick()
  await act(async () => slow.resolve(reply(f.api.Routes.mock.calls[0]![0], { ...f.routes, rules: [] })))
  expect(screen.getByText(/匹配规则 · 2/)).toBeTruthy()
  expect(f.api.Routes.mock.lastCall?.[0].generation).toBe('new')
})

it('规则排序沿用原序号，限定本配置目标，新增条件一次提交后清空，保存后另行应用', async () => {
  const f = fixture(running)
  await mount(f, '路由')
  await click('上移第 2 条')
  await click('编辑第 1 条目标')
  fill('第 1 条目标', '3')
  await click('添加规则')
  fill('第 3 条类别', 'suffix')
  fill('第 3 条条件', 'route.invalid')
  fill('第 3 条目标', '2')
  fill('默认目标', '1')
  await click('预览路由')
  expect(f.api.PreviewRoutes).toHaveBeenCalledWith(expect.objectContaining({ generation: 'first', expectedRevision: 3 }), 'p', [
    { index: 2, match: 'cidr', value: '', target: 'n1' }, { index: 1, match: 'domain', value: '', target: 'reject' },
    { index: 0, match: 'suffix', value: 'route.invalid', target: 'g' },
  ], 'reject')
  expect(screen.queryByDisplayValue('route.invalid')).toBeNull()
  expect(screen.getByRole('dialog').textContent).toContain('2 → 3')
  expect(document.body.textContent).not.toContain('route.invalid')
  expect(f.api.SaveRoutes).not.toHaveBeenCalled()
  await click('确认保存路由')
  expect(f.api.SaveRoutes).toHaveBeenCalledWith(expect.anything(), 'route-plan')
  expect(f.api.Routes.mock.lastCall?.[0].expectedRevision).toBe(4)
  expect(f.api.ApplyPlan).not.toHaveBeenCalled()
  expect(f.api.Start).not.toHaveBeenCalled()
  await click('前往首页预览应用')
  expect(button('预览切换')).toBeTruthy()
})

it('替换原条件并删除规则，Escape 取消预览且焦点回到触发处', async () => {
  const f = fixture()
  await mount(f, '路由')
  await click('删除第 1 条')
  await click('替换第 1 条条件')
  fill('第 1 条条件', '192.0.2.0/24')
  const trigger = button('预览路由')
  trigger.focus()
  await click('预览路由')
  expect(f.api.PreviewRoutes.mock.calls[0]?.[2]).toEqual([{ index: 0, match: 'cidr', value: '192.0.2.0/24', target: 'direct' }])
  expect(document.activeElement).toBe(button('取消'))
  const dialog = screen.getByRole('dialog')
  if (typeof HTMLDialogElement.prototype.showModal === 'function') fireEvent(dialog, new Event('cancel', { cancelable: true }))
  else fireEvent.keyDown(button('取消'), { key: 'Escape' })
  expect(document.activeElement).toBe(trigger)
  expect(f.api.CancelPreview).toHaveBeenCalledWith(expect.anything(), 'route-plan')
  expect(f.api.SaveRoutes).not.toHaveBeenCalled()
  await click('放弃编辑')
  expect(screen.queryByLabelText('第 1 条条件')).toBeNull()
  expect(screen.getByText(/匹配规则 · 2/)).toBeTruthy()
})

it.each(['engine_conflict', 'invalid_reference', 'unsupported_field', 'private-marker'])('预览失败 %s 丢弃载荷及原始提示', async code => {
  const f = fixture()
  f.api.PreviewRoutes.mockImplementation(async r => ({
    ...reply(r, { id: 'other', expiresAt: expires(), previousCount: 2, routes: f.routes }),
    issue: { ...issue(code), hint: 'private-marker', detail: 'private-marker' },
  }))
  await mount(f, '路由')
  await click('预览路由')
  expect(screen.getByRole('alert').textContent).toContain(code === 'private-marker' ? '操作未完成' : code)
  expect(document.body.textContent).not.toContain('private-marker')
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(f.api.SaveRoutes).not.toHaveBeenCalled()
})

it('失效目标可修正，混合内核无交集时预览不可确认', async () => {
  const f = fixture()
  f.routes.final = 'private-marker'
  f.routes.compatible = 0
  f.routes.warning = issue('engine_conflict')
  await mount(f, '路由')
  expect(button('预览路由').disabled).toBe(true)
  expect(document.body.textContent).not.toContain('private-marker')
  fill('默认目标', '0')
  await click('预览路由')
  expect(button('确认保存路由').disabled).toBe(true)
  expect(screen.getByRole('dialog').textContent).toContain('engine_conflict')
  await tick(60001)
  expect(f.api.SaveRoutes).not.toHaveBeenCalled()
  expect(f.api.CancelPreview).toHaveBeenCalledOnce()
})

it('切换同一代次的配置也撤销迟到授权', async () => {
  const f = fixture()
  f.api.Profiles.mockImplementation(async r => reply(r, [f.profile, { ...f.profile, id: 'q', label: '配置 2' }]))
  const late = deferred<ManagedResult<RoutePreview>>()
  f.api.PreviewRoutes.mockReturnValueOnce(late.promise)
  await mount(f, '路由')
  await click('添加规则')
  fill('第 3 条条件', 'local.invalid')
  await click('预览路由')
  expect((screen.getByLabelText('第 3 条条件') as HTMLInputElement).disabled).toBe(true)
  expect(screen.queryByDisplayValue('local.invalid')).toBeNull()
  await act(async () => { fill('查看配置', '1') })
  await act(async () => late.resolve(reply(f.api.PreviewRoutes.mock.calls[0]![0],
    { id: 'old-route', expiresAt: expires(), previousCount: 2, routes: f.routes })))
  expect(f.api.CancelPreview).toHaveBeenCalledWith(expect.anything(), 'old-route')
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(f.api.SaveRoutes).not.toHaveBeenCalled()
})
