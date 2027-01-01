import { act, screen } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import type { Result, TunChange } from './business'
import { button, click, deferred, fixture, mount, node, ok, problem, proxy, reply, setup, tick, tun } from './fixtures'

setup()
const running = node({ running: true, hasProfile: true, state: 'running' })
const active = tun({ node: { ...running, tun: true }, active: true })
describe('TUN 预检与回读', () => {
  it('上游报告支持时仍提示两项预检警告，412 和独立回读不会点亮隧道', async () => {
    const f = fixture()
    const state = tun({ tunPrivilegeWarning: true, killSwitchPrivilegeWarning: true, killSwitchCapable: true })
    const denied = { ...problem('needs_privileges', '隧道需要系统授权，请检查核心权限和服务安装状态。'), status: 412 }
    f.api.TunStatus.mockImplementation(async (g, q) => reply(g, q, state))
    f.api.SetTun.mockImplementation(async (g, q) => reply(g, q, { current: state, readback: ok }, denied))
    await mount(f)
    expect(screen.getByText(/上游报告可用/)).toBeTruthy()
    expect(screen.getByText(/断网保护 · 关闭 · 上游报告支持/)).toBeTruthy()
    expect(screen.getByRole('note').textContent).toMatch(/启动预检提示权限不足.*TUN.*断网保护.*Windows/)
    expect(screen.queryByText('需要系统授权')).toBeNull()
    await click('启用 TUN')
    expect(screen.getByRole('dialog').textContent).toMatch(/TUN 权限不足.*可能拒绝.*可能直连.*断网保护权限不足/)
    expect(f.api.SetTun).not.toHaveBeenCalled()
    await click('确认启用')
    expect(screen.getByText('needs_privileges · 412')).toBeTruthy()
    expect(screen.getByText(denied.hint)).toBeTruthy()
    expect(screen.getByText(/上游可能拒绝启用 TUN/)).toBeTruthy()
    expect(screen.getByText(/操作未确认.*隧道未运行/)).toBeTruthy()
    expect(screen.queryByText('TUN 已启用')).toBeNull()
    expect(f.api.SetTun).toHaveBeenCalledTimes(1)
    expect(f.api.ProxyTakeover).not.toHaveBeenCalled()
  })

  it.each([true, false])('两项预检警告独立展示，换代同时清除提示和确认框，TUN 警告 %s', async tunOnly => {
    const f = fixture()
    const state = tun({ tunPrivilegeWarning: tunOnly, killSwitchPrivilegeWarning: !tunOnly })
    f.api.TunStatus.mockImplementationOnce(async (g, q) => reply(g, q, state))
    await mount(f)
    const warning = screen.getByRole('note').textContent
    expect(warning).toContain(tunOnly ? '上游可能拒绝启用 TUN' : '不能证明断网保护已生效')
    expect(warning).not.toContain(tunOnly ? '断网保护' : 'TUN')
    await click('启用 TUN')
    expect(screen.getByRole('dialog').textContent).toContain(tunOnly ? 'TUN 权限不足' : '断网保护权限不足')
    f.desktop.generation = 'example.new.generation'
    await tick()
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(screen.queryByText(/启动预检提示/)).toBeNull()
    expect(screen.getByText(/上游报告可用/)).toBeTruthy()
    expect(f.api.SetTun).not.toHaveBeenCalled()
  })

  it('412 后仍在自检时保留状态码和等待指引，不断言永久缺少权限', async () => {
    const f = fixture()
    const pending = problem('tun_capability_unknown', '等待自检完成后重新检查。')
    const rejected = { ...problem('needs_privileges', pending.hint), detail: pending.code, status: 412 }
    f.api.SetTun.mockImplementation(async (g, q) => reply(g, q, {
      current: tun({ capability: 'unknown', enableIssue: pending }), readback: ok,
    }, rejected))
    await mount(f)
    await click('启用 TUN')
    await click('确认启用')
    expect(screen.getByText('needs_privileges · tun_capability_unknown · 412')).toBeTruthy()
    expect(screen.getByText(pending.hint)).toBeTruthy()
    expect(screen.getByText(/请等待核心自检完成/)).toBeTruthy()
    expect(screen.queryByText('需要系统授权')).toBeNull()
    expect(screen.queryByText(/CAP_NET_ADMIN/)).toBeNull()
    expect(button('启用 TUN').disabled).toBe(true)
  })

  it('节点断开完成即重新核对 TUN，单独的配置标记不会继续点亮运行态', async () => {
    const f = fixture({ node: active.node })
    f.api.TunStatus.mockImplementationOnce(async (g, q) => reply(g, q, active))
    f.api.Disconnect.mockImplementation(async (g, q) => {
      f.business.node = node({ tun: true })
      return reply(g, q, f.business.node)
    })
    await mount(f)
    expect(screen.getByText('TUN 已启用')).toBeTruthy()
    await click('断开')
    expect(f.api.TunStatus).toHaveBeenCalledTimes(2)
    expect(screen.getByText('下次连接使用 TUN')).toBeTruthy()
    expect(screen.queryByText('TUN 已启用')).toBeNull()
  })
  it.each(['unknown', 'unavailable', 'conflict', 'needs_privileges', 'core', 'headless'])(
    '能力或资格不足时展示原因并拒绝启用 %s', async kind => {
      const f = fixture({ node: running })
      const capability = ['unknown', 'unavailable'].includes(kind) ? kind : 'available'
      const conflict = kind === 'conflict'
      const enableIssue = conflict ? problem('tun_conflict', '示例占用') : kind === 'needs_privileges'
        ? problem('needs_privileges', '示例授权不足') : ok
      f.api.TunStatus.mockImplementation(async (g, q) => reply(g, q, tun({
        node: running, capability, conflict, enableIssue, headless: kind !== 'headless', core: kind !== 'core',
      })))
      await mount(f)
      if (kind === 'unknown') {
        expect(screen.getByText(/请等待核心自检/)).toBeTruthy()
        expect(screen.queryByText(/CAP_NET_ADMIN/)).toBeNull()
      }
      if (kind === 'unavailable' || kind === 'needs_privileges') {
        expect(screen.getByText(/Windows.*服务.*管理员.*macOS.*root.*Linux.*CAP_NET_ADMIN.*tun/)).toBeTruthy()
      }
      if (conflict) expect(screen.getByText(/不会结束其他软件/)).toBeTruthy()
      if (enableIssue.code) expect(screen.getByText(enableIssue.hint)).toBeTruthy()
      expect(button('启用 TUN').disabled).toBe(true)
      expect(f.api.SetTun).not.toHaveBeenCalled()
    })

  it('已配置未连接提示下次使用，权限不足可明确关闭并确认，保护能力独立', async () => {
    const idle = node({ tun: true })
    const f = fixture({ node: idle })
    f.api.TunStatus.mockImplementation(async (g, q) => reply(g, q, tun({
      node: idle, capability: 'unavailable', enableIssue: problem('needs_privileges'), killSwitchError: '示例保护不可用',
    })))
    f.api.SetTun.mockImplementation(async (g, q) => reply(g, q, { current: tun(), readback: ok }))
    await mount(f)
    expect(screen.getByText('下次连接使用 TUN')).toBeTruthy()
    expect(screen.getByText(/断网保护.*不具备能力.*示例保护不可用/)).toBeTruthy()
    await click('关闭 TUN')
    expect(screen.getByRole('dialog').textContent).toContain('直连')
    expect(f.api.SetTun).not.toHaveBeenCalled()
    await click('确认关闭')
    expect(f.api.SetTun).toHaveBeenCalledWith(f.desktop.generation, expect.any(Number), false)
    expect(screen.getByText(/关闭已确认/)).toBeTruthy()
    expect(screen.queryByText('下次连接使用 TUN')).toBeNull()
    expect(f.api.ProxyTakeover).not.toHaveBeenCalled()
  })

  it('未恢复的意图允许显式清理，监督器撤销写许可后关闭也被禁用', async () => {
    const f = fixture()
    const unavailable = problem('tun_unavailable', '示例降级')
    f.api.TunStatus.mockImplementation(async (g, q) => reply(g, q, tun({
      degraded: 'tun_unavailable', enableIssue: unavailable,
    }), unavailable))
    await mount(f)
    expect(button('关闭 TUN').disabled).toBe(false)
    expect(screen.getByText('示例降级')).toBeTruthy()
    f.desktop.canOperate = false
    await tick()
    expect(button('关闭 TUN').disabled).toBe(true)
    expect(f.api.SetTun).not.toHaveBeenCalled()
  })

  it('启用需明确确认，宿主负责代理恢复，不重复调用，独立回读后才点亮', async () => {
    const f = fixture({ node: running })
    let owned = true
    const slow = deferred<Result<TunChange>>()
    f.api.ProxyStatus.mockImplementation(async (g, q) => reply(g, q, proxy({ active: owned })))
    f.api.SetTun.mockImplementation(() => slow.promise)
    await mount(f)
    expect(screen.getByText('系统代理已接管')).toBeTruthy()
    await click('启用 TUN')
    expect(screen.getByRole('dialog').textContent).toMatch(/短暂中断.*恢复自有系统代理.*可能直连.*恢复失败将中止/)
    expect(document.activeElement).toBe(button('取消'))
    await click('取消')
    expect(f.api.SetTun).not.toHaveBeenCalled()
    await click('启用 TUN')
    await click('确认启用')
    expect(button('启用 TUN').disabled).toBe(true)
    expect(screen.queryByText('TUN 已启用')).toBeNull()
    expect(f.api.SetTun).toHaveBeenCalledTimes(1)
    const [g, q, target] = f.api.SetTun.mock.calls[0]!
    expect(target).toBe(true)
    owned = false
    await act(async () => slow.resolve(reply(g, q, { current: active, readback: ok })))
    expect(screen.getByText('TUN 已启用')).toBeTruthy()
    expect(screen.getByText(/断网保护.*不具备能力/)).toBeTruthy()
    expect(f.api.ProxyRestore).not.toHaveBeenCalled()
    expect(screen.queryByText('系统代理已接管')).toBeNull()
  })

  it.each(['readback', 'restore_failed', 'tun_conflict', 'pending', 'mismatch'])('受阻或缺少回读时不能按目标点亮 %s', async kind => {
    const f = fixture({ node: running })
    const issue = ['readback', 'mismatch'].includes(kind) ? ok : problem(kind, '示例操作未完成')
    const readback = kind === 'readback' ? problem('timeout', '示例隧道回读失败') : ok
    f.api.SetTun.mockImplementation(async (g, q) => {
      if (kind === 'restore_failed') f.desktop.proxyWarning = { ...problem(kind, '示例恢复未完成'), openSettings: true }
      return reply(g, q, { current: kind === 'readback' ? null : tun({ node: running }), readback }, issue)
    })
    await mount(f)
    await click('启用 TUN')
    await click('确认启用')
    await tick(3000)
    expect(screen.queryByText('TUN 已启用')).toBeNull()
    expect(screen.getByText(/操作未确认/)).toBeTruthy()
    if (issue.code) expect(screen.getByText('示例操作未完成')).toBeTruthy()
    if (readback.code) expect(screen.getByText('示例隧道回读失败')).toBeTruthy()
    if (kind === 'restore_failed') expect(button('重试恢复')).toBeTruthy()
    expect(f.api.SetTun).toHaveBeenCalledTimes(1)
    expect(f.api.ProxyRestore).not.toHaveBeenCalled()
  })

  it('状态修订只在可见时刷新，超时代次与新代同 ID 不混用', async () => {
    const f = fixture({ node: running })
    await mount(f)
    const reads = f.api.TunStatus.mock.calls.length
    await tick(2000)
    expect(f.api.TunStatus).toHaveBeenCalledTimes(reads)
    f.business.node = active.node
    f.business.changed.status++
    f.business.revision++
    f.api.TunStatus.mockImplementation(async (g, q) => reply(g, q, active))
    await tick()
    expect(screen.getByText('TUN 已启用')).toBeTruthy()
    await click('关闭 TUN')
    f.desktop.generation = 'example.tun.next'
    await tick()
    expect(screen.queryByRole('dialog')).toBeNull()
    await click('配置')
    const count = f.api.TunStatus.mock.calls.length
    f.business.changed.status++
    f.business.revision++
    await tick(4000)
    expect(f.api.TunStatus).toHaveBeenCalledTimes(count)
    expect(f.api.SetTun).not.toHaveBeenCalled()
  })
})
