import { act, fireEvent, screen } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import type { BusinessSnapshot, ProxyState, Result } from './business'
import { button, click, deferred, fixture, mount, node, ok, problem, proxy, reply, setup, tick, visibility } from './fixtures'

setup()
const warning = { ...problem('restore_failed', '示例代理未恢复'), cause: 'write_failed',
  retry: true, openSettings: true, confirmExit: true }
const running = node({ running: true, state: 'running', hasProfile: true, systemProxy: true })
const safe = proxy({ reversible: true, hasBypass: true, preserveBypass: true, host: 'localhost', port: 1234 })
function platform() {
  const f = fixture({ node: running })
  f.api.ProxyPreview.mockImplementation(async (g, q) => reply(g, q, safe))
  f.api.ProxyTakeover.mockImplementation(async (g, q) => reply(g, q, { ...safe, active: true, completed: 2, phase: 'active' }))
  return f
}

describe('跨页面恢复警告', () => {
  it.each(['not_installed', 'stopped', 'degraded', 'preparing'])('业务不可用仍可重试，保留宿主仍在报告的警告 %s', async phase => {
    const f = fixture()
    if (phase !== 'preparing') Object.assign(f.desktop, { phase, discovery: phase === 'not_installed' ? phase : 'found', canOperate: false })
    else f.api.GetBusinessSnapshot.mockImplementation(async (g, q) => reply<BusinessSnapshot>(g, q, null, problem('preparing')))
    f.desktop.proxyWarning = warning
    f.desktop.notice = warning
    f.api.ProxyRestore.mockImplementationOnce(async (g, q) => reply(g, q, proxy({ pending: true }), problem('read_failed', '示例恢复故障')))
    f.api.ProxyRestore.mockImplementationOnce(async (g, q) => reply(g, q, proxy()))
    f.api.ProxyRestore.mockImplementationOnce(async (g, q) => {
      f.desktop.proxyWarning = null
      f.desktop.notice = ok
      return reply(g, q, proxy())
    })
    await mount(f)
    expect(screen.getByText('示例代理未恢复')).toBeTruthy()
    expect(screen.getByText(/原因 write_failed/)).toBeTruthy()
    expect(screen.getByText(/系统设置.*人工核对/)).toBeTruthy()
    expect(screen.getByLabelText('流量接入方式')).toBeTruthy()
    expect(f.api.ProxyRestore).not.toHaveBeenCalled()
    await click('重试恢复')
    expect(screen.getByText('示例恢复故障')).toBeTruthy()
    await click('路由')
    f.desktop.generation = 'example.recovery.next'
    await tick()
    await click('重试恢复')
    expect(screen.getByLabelText('代理恢复警告')).toBeTruthy()
    expect(f.api.ProxyRestore.mock.calls.at(-1)?.[0]).toBe(f.desktop.generation)
    await click('重试恢复')
    expect(screen.queryByLabelText('代理恢复警告')).toBeNull()
    expect(f.api.ProxyRestore).toHaveBeenCalledTimes(3)
    expect(f.api.TunStatus).not.toHaveBeenCalled()
  })
  it('notice 兜底，只在宿主允许并明确确认后退出，撤销许可收回对话框', async () => {
    const f = fixture()
    f.desktop.notice = { ...warning, confirmExit: false }
    f.api.ProxyConfirmExit.mockImplementation(async (g, q) => reply(g, q, true))
    await mount(f)
    expect(button('重试恢复')).toBeTruthy()
    expect(screen.queryByText('保留记录并退出')).toBeNull()
    f.desktop.notice = warning
    await tick()
    await click('保留记录并退出')
    expect(screen.getByRole('dialog').textContent).toMatch(/保留恢复记录.*下次启动再检查/)
    expect(document.activeElement).toBe(button('取消'))
    f.desktop.notice = { ...warning, confirmExit: false }
    await tick()
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(f.api.ProxyConfirmExit).not.toHaveBeenCalled()
    f.desktop.notice = warning
    await tick()
    await click('保留记录并退出')
    await click('确认保留记录并退出')
    expect(f.api.ProxyConfirmExit).toHaveBeenCalledWith(f.desktop.generation, expect.any(Number))
    expect(f.api.Exit).not.toHaveBeenCalled()
  })
  it('显式恢复失败保留警告、外部改写指引和重试入口', async () => {
    const f = platform()
    f.api.ProxyStatus.mockImplementation(async (g, q) => reply(g, q, { ...safe, active: true }))
    f.api.ProxyRestore.mockImplementation(async (g, q) => {
      f.desktop.proxyWarning = { ...warning, code: 'external_change', hint: '示例外部变更' }
      return reply(g, q, proxy({ pending: true }), f.desktop.proxyWarning)
    })
    await mount(f)
    expect(screen.getByText('系统代理已接管')).toBeTruthy()
    await click('恢复系统代理')
    expect(f.api.ProxyRestore).not.toHaveBeenCalled()
    await click('确认恢复')
    expect(screen.queryByText('系统代理已接管')).toBeNull()
    expect(screen.getByText('示例外部变更')).toBeTruthy()
    expect(button('重试恢复').disabled).toBe(false)
    await click('设置')
    expect(button('重试恢复').disabled).toBe(false)
    expect(f.api.ProxyRestore).toHaveBeenCalledTimes(1)
  })
})

describe('系统代理预览', () => {
  it('取消接管后保留外部代理观察，显式复查才替换证据', async () => {
    const f = platform()
    f.api.ProxyPreview.mockImplementation(async (g, q) => reply(g, q, { ...safe, manual: true }))
    await mount(f)
    await click('预览接管')
    await click('取消')
    expect(screen.getByText('系统代理由外部管理')).toBeTruthy()
    await click('复查系统代理')
    expect(screen.getByText('仅本地入口')).toBeTruthy()
    expect(f.api.ProxyTakeover).not.toHaveBeenCalled()
  })
  it('普通退出恢复失败时不重复展示，重试核实后不保留过时的退出错误', async () => {
    const f = platform()
    f.api.Exit.mockImplementation(async () => {
      f.desktop.proxyWarning = warning
      return warning
    })
    f.api.ProxyRestore.mockImplementation(async (g, q) => {
      f.desktop.proxyWarning = null
      return reply(g, q, proxy())
    })
    await mount(f)
    await click('退出')
    expect(screen.getByText('示例代理未恢复')).toBeTruthy()
    await click('重试恢复')
    expect(screen.queryByText('示例代理未恢复')).toBeNull()
    expect(f.api.Exit).toHaveBeenCalledTimes(1)
    expect(f.api.ProxyConfirmExit).not.toHaveBeenCalled()
  })
  it('同一代次离开首页取消慢预览，不能在设置页复用或重放', async () => {
    const f = platform()
    const slow = deferred<Result<ProxyState>>()
    f.api.ProxyPreview.mockImplementationOnce(() => slow.promise)
    await mount(f)
    await click('预览接管')
    const [g, q] = f.api.ProxyPreview.mock.calls[0]!
    await click('设置')
    await act(async () => slow.resolve(reply(g, q, safe)))
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(f.api.ProxyTakeover).not.toHaveBeenCalled()
    expect(button('预览接管').disabled).toBe(false)
  })
  it.each(['pac_configured', 'policy_locked', 'irreversible_state', 'auto_detect_or_auth_unsupported', ''])(
    '有拒绝原因或不可恢复时不出确认框 %s', async code => {
      const f = platform()
      f.api.ProxyPreview.mockImplementation(async (g, q) => reply(g, q, proxy({ manual: true, reversible: !!code }),
        problem(code, '示例禁止自动接管')))
      await mount(f)
      expect(screen.getByText('仅本地入口')).toBeTruthy()
      expect(screen.queryByText('系统代理已接管')).toBeNull()
      await click('预览接管')
      expect(screen.getByText('系统代理由外部管理')).toBeTruthy()
      expect(screen.getByText(/不能自动接管/)).toBeTruthy()
      expect(screen.queryByRole('dialog')).toBeNull()
      expect(f.api.ProxyTakeover).not.toHaveBeenCalled()
    })

  it('只消费当次预览，展示例外、回环和范围，回读 active 才显示已接管', async () => {
    const f = platform()
    await mount(f)
    expect(f.api.ProxyStatus).toHaveBeenCalledTimes(1)
    expect(f.api.ProxyPreview).not.toHaveBeenCalled()
    expect(f.api.ProxyServices).not.toHaveBeenCalled()
    await click('预览接管')
    expect(f.api.ProxyTakeover).not.toHaveBeenCalled()
    expect(screen.getByRole('dialog').textContent).toMatch(/WinINet.*原有例外是.*保留例外是.*localhost:1234/)
    await click('确认接管')
    expect(f.api.ProxyTakeover.mock.calls[0]).toEqual([f.desktop.generation, expect.any(Number)])
    expect(f.api.ProxyTakeover.mock.calls[0]![1]).toBeGreaterThan(f.api.ProxyPreview.mock.calls[0]![1])
    expect(screen.getByText('系统代理已接管')).toBeTruthy()
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(button('恢复系统代理')).toBeTruthy()
    await tick(4000)
    expect(f.api.ProxyTakeover).toHaveBeenCalledTimes(1)
  })

  it.each(['', 'write_failed', 'confirmation_required'])('缺少成功的活动证据不点亮 %s', async code => {
    const f = platform()
    f.api.ProxyTakeover.mockImplementation(async (g, q) => reply(g, q, proxy({ active: !!code }), problem(code)))
    await mount(f)
    await click('预览接管')
    await click('确认接管')
    expect(screen.getByText(/接管未确认/)).toBeTruthy()
    expect(screen.queryByText('系统代理已接管')).toBeNull()
    expect(f.api.ProxyTakeover).toHaveBeenCalledTimes(1)
  })

  it('过期时间从预览请求起算，隐藏、其他写入、状态变化和换代均撤销确认', async () => {
    const f = platform()
    const hidden = vi.spyOn(document, 'hidden', 'get').mockReturnValue(false)
    const slow = deferred<Result<ProxyState>>()
    f.api.ProxyPreview.mockImplementationOnce(() => slow.promise)
    f.api.Disconnect.mockImplementation(async (g, q) => reply(g, q, running, problem('busy')))
    await mount(f)
    await click('预览接管')
    const [g, q] = f.api.ProxyPreview.mock.calls[0]!
    await tick(7500)
    await act(async () => slow.resolve(reply(g, q, safe)))
    expect(screen.getByRole('dialog')).toBeTruthy()
    await tick(22500)
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(screen.getByText(/预览已失效/)).toBeTruthy()
    await click('预览接管')
    hidden.mockReturnValue(true)
    await visibility()
    expect(screen.queryByRole('dialog')).toBeNull()
    hidden.mockReturnValue(false)
    await visibility()
    await click('预览接管')
    expect(screen.getByRole('dialog')).toBeTruthy()
    await click('断开')
    expect(screen.queryByRole('dialog')).toBeNull()
    await click('预览接管')
    f.business.revision++
    f.business.changed.status++
    await tick()
    expect(screen.queryByRole('dialog')).toBeNull()
    await click('预览接管')
    expect(screen.getByRole('dialog')).toBeTruthy()
    f.desktop.generation = 'example.proxy.next'
    await tick()
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(f.api.ProxyTakeover).not.toHaveBeenCalled()
  })

  it('macOS 只接受已枚举的 1 到 8 个不同服务，改选后重做预览且不持久化', async () => {
    const f = platform()
    const state = proxy({ scope: 'network_service' })
    const storage = vi.spyOn(Storage.prototype, 'setItem')
    const names = Array.from({ length: 9 }, (_, i) => '示例服务' + i)
    f.api.ProxyStatus.mockImplementation(async (g, q) => reply(g, q, state))
    f.api.ProxyServices.mockImplementation(async (g, q) => reply(g, q, [...names, names[0]!, '']))
    f.api.ProxyPreviewServices.mockImplementation(async (g, q, chosen) =>
      reply(g, q, { ...safe, scope: state.scope, serviceCount: chosen!.length }))
    await mount(f)
    expect(button('预览接管').disabled).toBe(true)
    expect(screen.getAllByRole('checkbox')).toHaveLength(9)
    for (const name of names.slice(0, 8)) fireEvent.click(screen.getByLabelText(name))
    expect((screen.getByLabelText('示例服务8') as HTMLInputElement).disabled).toBe(true)
    await click('预览接管')
    expect(f.api.ProxyPreviewServices.mock.calls[0]![2]).toEqual(names.slice(0, 8))
    expect(screen.getByRole('dialog')).toBeTruthy()
    await click('取消')
    fireEvent.click(screen.getByLabelText('示例服务0'))
    expect(screen.queryByRole('dialog')).toBeNull()
    await click('预览接管')
    expect(f.api.ProxyPreviewServices.mock.calls[1]![2]).toEqual(names.slice(1, 8))
    await click('取消')
    expect(f.api.ProxyPreview).not.toHaveBeenCalled()
    expect(f.api.ProxyTakeover).not.toHaveBeenCalled()
    expect(storage).not.toHaveBeenCalled()
  })

  it('迟到的预览不能跨代或在离页后打开确认框', async () => {
    const f = platform()
    const slow = deferred<Result<ProxyState>>()
    f.api.ProxyPreview.mockImplementationOnce(() => slow.promise)
    await mount(f)
    await click('预览接管')
    const [g, q] = f.api.ProxyPreview.mock.calls[0]!
    f.desktop.generation = 'example.newer'
    await tick()
    await act(async () => slow.resolve(reply(g, q, safe)))
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(f.api.ProxyTakeover).not.toHaveBeenCalled()
    expect(button('预览接管').disabled).toBe(false)
  })
})
