import { act, fireEvent, screen, within } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import type { Change, Impact, Result, Update } from './business'
import { button, change, click, deferred, fill, fixture, group, mount, node, ok, problem, profile, reply, setup, tick } from './fixtures'

setup()
const subscription = group(3, '示例新组', { subscription: true, profileCount: 0 })
const saved = '示例输入占位值'
const confirmation = problem('confirmation_required', '请复核影响范围')
const update = (groupId: number, state: string, fields: Partial<Update> = {}): Update => ({
  groupId, state, added: 0, updated: 0, removed: 0, kept: 0, issue: ok, ...fields,
})
function impact(generation: string): Impact {
  return { generation, deleteGroup: true, groupId: 0, profileIds: [0], routeId: -1, importRoute: true,
    runningId: 0, stopsRunning: true, mayAffectRoutes: true }
}

describe('订阅与分组', () => {
  it('删除局部失败按回读移除节点并保留组，不能用缺失项伪造空列表', async () => {
    const f = fixture()
    f.api.DeleteGroup.mockImplementation(async (g, q, _id, previous) => previous
      ? reply(g, q, change({
        current: { groups: null, profiles: [profile(1, '示例乙')], node: node() },
        removedIds: [0], readback: problem('timeout', '组列表无法确认'),
      }), problem('partial', '已删除部分节点'))
      : reply(g, q, change({ impact: impact(g) }), confirmation))
    await mount(f)
    await click('订阅与分组')
    await click('删除 示例普通组')
    await click('确认删除')
    expect(screen.getByText('已删除部分节点')).toBeTruthy()
    expect(screen.getByText('组列表无法确认')).toBeTruthy()
    expect(screen.getByText(/消失的节点 ID · 0/)).toBeTruthy()
    expect(screen.getByText(/删除结果待核对/)).toBeTruthy()
    expect(button('删除 示例普通组')).toBeTruthy()
    await click('配置')
    expect(screen.queryByRole('button', { name: /示例甲/ })).toBeNull()
    expect(button(/示例乙/)).toBeTruthy()
  })

  it('订阅成功进入新组范围，支持延后拉取，键盘焦点移到标题', async () => {
    const f = fixture()
    f.api.AddGroup.mockImplementation(async (g, q) => reply(g, q, change({
      created: true, group: subscription,
      current: { groups: [subscription], profiles: [], node: node() },
    })))
    await mount(f)
    await click('订阅与分组')
    fill('订阅名称', subscription.name)
    fill('订阅地址', saved)
    fireEvent.click(screen.getByLabelText('立即拉取'))
    await click('保存订阅')
    expect(f.api.AddGroup.mock.calls[0]![2].update).toBe(false)
    expect(document.activeElement).toBe(screen.getByRole('heading', { name: '配置' }))
    expect((screen.getByLabelText('分组') as HTMLSelectElement).value).toBe('3')
    await click('管理分组')
    expect(screen.getByText(/已创建 示例新组/)).toBeTruthy()
  })

  it('仅排队的原组重试不再展示首次失败，也不补造计数', async () => {
    const f = fixture()
    const pending = problem('pending', '等待上游更新')
    f.api.AddGroup.mockImplementation(async (g, q) => reply(g, q,
      change({ created: true, group: subscription }), problem('first_update_failed')))
    f.api.UpdateGroup.mockImplementation(async (g, q, id) => reply(g, q, change({
      group: subscription, updates: [update(id, 'queued', { issue: pending })],
    }), pending))
    await mount(f)
    await click('订阅与分组')
    fill('订阅名称', subscription.name)
    fill('订阅地址', saved)
    await click('保存订阅')
    await click('重试更新')
    expect(screen.getByText('等待更新')).toBeTruthy()
    expect(screen.queryByText('重试更新')).toBeNull()
    expect(screen.queryByText('新增 0')).toBeNull()
    expect(f.api.UpdateGroup).toHaveBeenCalledTimes(1)
  })
  it('首次拉取失败保留创建证据，切页返回后以原 ID 重试，成功后按组看配置', async () => {
    const f = fixture()
    const next = deferred<Result<Change>>()
    f.api.AddGroup.mockImplementation(() => next.promise)
    f.api.UpdateGroup.mockImplementation(async (g, q, id) => reply(g, q, change({
      current: { groups: [subscription], profiles: [profile(7, '示例新节点', { groupId: id })], node: null },
      updates: [update(id, 'updated', { added: 1 })],
    })))
    await mount(f)
    await click('订阅与分组')
    fill('订阅名称', subscription.name)
    fill('订阅地址', saved)
    fireEvent.click(screen.getByLabelText('参加自动更新'))
    fireEvent.click(screen.getByLabelText(/导入路由/))
    await click('保存订阅')
    expect(button('保存订阅').disabled).toBe(true)
    expect((screen.getByLabelText('订阅地址') as HTMLInputElement).value).toBe('')
    const [g, q, input] = f.api.AddGroup.mock.calls[0]!
    expect(input).toEqual({ name: subscription.name, url: saved, autoUpdate: false, update: true, importRoute: true })
    await click('配置')
    await act(async () => next.resolve(reply(g, q, change({ created: true, group: subscription }),
      problem('first_update_failed', '首次下载失败，已保留组'))))
    await click('订阅与分组')
    expect(screen.getByText('首次下载失败，已保留组')).toBeTruthy()
    expect(screen.getByText(/订阅组已保留.*示例新组/)).toBeTruthy()
    expect(screen.queryByLabelText('订阅地址')).toBeNull()
    await click('重试更新')
    expect(f.api.UpdateGroup).toHaveBeenCalledWith(g, expect.any(Number), 3)
    expect(f.api.AddGroup).toHaveBeenCalledTimes(1)
    expect(screen.getByText('新增 1')).toBeTruthy()
    await click('查看配置')
    expect((screen.getByLabelText('分组') as HTMLSelectElement).value).toBe('3')
    expect(button(/示例新节点/)).toBeTruthy()
  })

  it('仅更新未归档订阅，逐组保留成功、无变化、排队及失败证据', async () => {
    const f = fixture({ groups: [group(0, '示例普通组'), group(1, '示例归档', { subscription: true, archived: true }),
      group(2, '示例成功', { subscription: true }), subscription] })
    const failure = problem('fetch_failed', '示例组下载未完成')
    f.api.UpdateGroups.mockImplementation(async (g, q) => reply(g, q, change({
      updates: [update(2, 'updated', { added: 4, updated: 3, removed: 2, kept: 1 }),
        update(3, 'failed', { added: 99, issue: failure }), update(4, 'queued', { removed: 88 }),
        update(5, 'unchanged', { kept: 2 })],
      current: { groups: null, profiles: null, node: node({ restartNeeded: true }) },
      readback: problem('timeout', '分组回读超时'),
    }), problem('partial', '请查看各订阅结果')))
    await mount(f)
    await click('订阅与分组')
    expect(button('更新 示例普通组').disabled).toBe(true)
    expect(button('更新 示例归档').disabled).toBe(true)
    await click('全部更新')
    for (const text of ['新增 4', '更新 3', '移除 2', '使用中保留 1', '无变化', '使用中保留 2', '等待更新',
      '示例组下载未完成', '请查看各订阅结果', '分组回读超时', '组待核对']) expect(screen.getByText(text)).toBeTruthy()
    expect(screen.queryByText(/新增 99|移除 88|全部成功/)).toBeNull()
    expect(button('更新 示例成功')).toBeTruthy()
    expect(screen.getByText(/上游有修改需要重启/)).toBeTruthy()
  })

  it('单组互不锁定，后发回读优先，迟到结果只保留操作证据', async () => {
    const f = fixture({ groups: [group(1, '示例一', { subscription: true }), subscription] })
    const late = deferred<Result<Change>>()
    f.api.UpdateGroup.mockImplementationOnce(() => late.promise)
    f.api.UpdateGroup.mockImplementationOnce(async (g, q) => reply(g, q, change({
      current: { groups: [group(3, '示例较新')], profiles: null, node: null },
    })))
    await mount(f)
    await click('订阅与分组')
    await click('更新 示例一')
    expect(button('更新 示例一').disabled).toBe(true)
    expect(button('全部更新').disabled).toBe(true)
    await click('更新 示例新组')
    const [g, q] = f.api.UpdateGroup.mock.calls[0]!
    await act(async () => late.resolve(reply(g, q, change({
      current: { groups: [group(1, '示例较旧')], profiles: [], node: null },
    }))))
    expect(button('更新 示例较新')).toBeTruthy()
    expect(screen.queryByText(/示例较旧/)).toBeNull()
  })

  it.each([true, false])('一次性导入仅发往普通组 0，输入立即清空，粘贴模式 %s', async paste => {
    const f = fixture({ groups: [group(0, '示例目标'), subscription, group(4, '示例归档', { archived: true })] })
    const pending = deferred<Result<Change>>()
    f.api.ImportProfiles.mockImplementation(() => pending.promise)
    const local = vi.spyOn(Storage.prototype, 'setItem')
    await mount(f)
    await click('订阅与分组')
    await click(paste ? '粘贴文本' : '一次性下载')
    expect(within(screen.getByLabelText('目标普通组')).getAllByRole('option')).toHaveLength(2)
    fill('目标普通组', '0')
    const label = paste ? '粘贴内容' : '一次性下载地址'
    const value = paste ? '示例占位文本' : saved
    fill(label, value)
    await click(paste ? '导入文本' : '下载并导入')
    expect((screen.getByLabelText(label) as HTMLInputElement).value).toBe('')
    expect(local).not.toHaveBeenCalled()
    expect(f.api.AddGroup).not.toHaveBeenCalled()
    const [g, q, input] = f.api.ImportProfiles.mock.calls[0]!
    expect(input).toEqual(paste ? { groupId: 0, text: value } : { groupId: 0, url: value })
    await act(async () => pending.resolve(reply(g, q, change({
      import: { groupId: 0, queued: !paste, imported: 3, failed: 2, warned: 1 },
    }))))
    expect(screen.getByText(/导入到 示例目标 · #0/)).toBeTruthy()
    if (paste) {
      expect(screen.getByText('已导入 3')).toBeTruthy()
      expect(screen.getByText('失败 2')).toBeTruthy()
      expect(screen.getByText('其中含警告 1')).toBeTruthy()
    } else {
      expect(screen.getByText(/等待导入/)).toBeTruthy()
      expect(screen.queryByText('已导入 3')).toBeNull()
    }
    expect(document.body.textContent).not.toContain(value)
  })

  it('无目标时可创建普通组，既不下载也不将订阅组用于导入', async () => {
    const f = fixture({ groups: [subscription] })
    f.api.AddGroup.mockImplementation(async (g, q) => reply(g, q, change({
      group: group(0, '示例新普通组'), created: true,
      current: { groups: [subscription, group(0, '示例新普通组')], profiles: null, node: null },
    })))
    await mount(f)
    await click('订阅与分组')
    await click('粘贴文本')
    expect(screen.queryByLabelText('粘贴内容')).toBeNull()
    await click('新建普通组')
    fill('普通组名称', '示例新普通组')
    await click('创建普通组')
    expect(f.api.AddGroup.mock.calls[0]![2]).toEqual({ name: '示例新普通组' })
    expect(f.api.ImportProfiles).not.toHaveBeenCalled()
    expect(screen.getByLabelText('粘贴内容')).toBeTruthy()
  })

  it('删除的预览可取消，范围变化再次聚焦取消，按原范围和新序号确认，最后一组不可删', async () => {
    const f = fixture()
    const initial = impact(f.desktop.generation)
    const revised = { ...initial, profileIds: [0, 1] }
    f.api.DeleteGroup.mockImplementation(async (g, q, _id, value) => value === revised
      ? reply(g, q, change({ removedIds: [0, 1], current: { groups: [subscription], profiles: [], node: node() } }))
      : reply(g, q, change({ impact: value ? revised : initial }), confirmation))
    await mount(f)
    await click('配置')
    await click(/示例甲/)
    await click('订阅与分组')
    await click('删除 示例普通组')
    expect(f.api.DeleteGroup.mock.calls[0]!.slice(2)).toEqual([0, null])
    expect(document.activeElement).toBe(button('取消'))
    expect(screen.getByText('将停止运行节点 #0')).toBeTruthy()
    expect(screen.getByText(/可能影响路由.*重启节点/)).toBeTruthy()
    await click('取消')
    expect(f.api.DeleteGroup).toHaveBeenCalledTimes(1)
    expect(screen.queryByRole('dialog')).toBeNull()
    await click('删除 示例普通组')
    await click('确认删除')
    expect(f.api.DeleteGroup.mock.calls[2]![3]).toBe(initial)
    expect(screen.getByText(/影响范围已变化/)).toBeTruthy()
    expect(document.activeElement).toBe(button('取消'))
    await click('确认删除')
    expect(f.api.DeleteGroup.mock.calls[3]![3]).toBe(revised)
    expect(new Set(f.api.DeleteGroup.mock.calls.map(c => c[1])).size).toBe(4)
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(screen.getByText(/最后一组受保护/)).toBeTruthy()
    expect(screen.getByText(/示例普通组.*删除已确认/)).toBeTruthy()
    expect(button('删除 示例新组').disabled).toBe(true)
    await click('配置')
    expect(screen.getByText(/还没有配置/)).toBeTruthy()
    expect(button('连接').disabled).toBe(true)
  })

  it('换代移除确认框，不能复用原影响范围', async () => {
    const f = fixture()
    f.api.DeleteGroup.mockImplementation(async (g, q) => reply(g, q, change({ impact: impact(g) }), confirmation))
    await mount(f)
    await click('订阅与分组')
    await click('删除 示例普通组')
    expect(screen.getByRole('dialog')).toBeTruthy()
    f.desktop.generation = 'example.epoch.1'
    await tick()
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(f.api.DeleteGroup).toHaveBeenCalledTimes(1)
  })
})
