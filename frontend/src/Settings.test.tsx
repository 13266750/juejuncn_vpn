import { act, fireEvent, screen } from '@testing-library/react'
import { expect, it } from 'vitest'
import { button, click, deferred, fill, fixture, issue, mount, reply, running, setup, tick } from './fixtures'
import type { ManagedProxyView, ManagedResult } from './managed'

setup()
it.each([['HTTP / 混合端口', '1023'], ['SOCKS 端口', '65536'], ['Stats 端口', '2080'],
  ['Clash API 端口', '2080'], ['SOCKS 端口', '2080'], ['HTTP / 混合端口', '2080.5']])('%s 拒绝无效端口 %s', async (field, value) => {
  const f = fixture()
  await mount(f, '设置')
  fill(field, value)
  expect(button('保存设置').disabled).toBe(true)
  expect(f.api.SaveSettings).not.toHaveBeenCalled()
})

it('托管设置按内核区分端口冲突，保存全部字段并回读', async () => {
  const f = fixture()
  await mount(f, '设置')
  fill('Clash API 端口', '2081')
  fill('日志级别', 'warning')
  fireEvent.click(screen.getByLabelText('请求运行观测'))
  await click('保存设置')
  expect(f.api.SaveSettings).toHaveBeenCalledWith(expect.anything(), {
    http: 2080, socks: 2081, clashApi: 2081, stats: 2091, dns: 'system', logLevel: 'warning', observe: true,
  })
  expect(f.api.Settings).toHaveBeenCalledTimes(2)
  expect((screen.getByLabelText('请求运行观测') as HTMLInputElement).checked).toBe(true)
  expect(f.api.ApplyPlan).not.toHaveBeenCalled()
})

it('状态查询依次进入平台操作槽，读满八秒才轮询，离页后停止', async () => {
  const f = fixture()
  const task = deferred<ManagedResult<ManagedProxyView>>()
  f.api.ProxyStatus.mockReturnValueOnce(task.promise)
  await mount(f, '设置')
  expect(f.api.InspectTun).not.toHaveBeenCalled()
  expect(f.api.AutostartStatus).not.toHaveBeenCalled()
  await act(async () => task.resolve(reply(f.api.ProxyStatus.mock.calls[0]![0], f.proxy)))
  expect(f.api.InspectTun).toHaveBeenCalledOnce()
  expect(f.api.AutostartStatus).toHaveBeenCalledOnce()
  await tick(7999)
  expect(f.api.ProxyStatus).toHaveBeenCalledOnce()
  await tick(1)
  expect(f.api.ProxyStatus).toHaveBeenCalledTimes(2)
  await click('首页')
  await tick(16000)
  expect(f.api.ProxyStatus).toHaveBeenCalledTimes(2)
  expect(f.api.InspectTun).toHaveBeenCalledTimes(2)
})

it('系统代理仅接收所选服务，确认接管与恢复并回读', async () => {
  const f = fixture(running)
  f.proxy.scope = 'network_service'
  f.proxy.services = ['Wi-Fi', 'Ethernet', 'invalid/name']
  await mount(f, '设置')
  expect(button('预览接管').disabled).toBe(true)
  expect(document.body.textContent).not.toContain('invalid/name')
  await act(async () => { fireEvent.click(screen.getByLabelText('Wi-Fi')) })
  await click('预览接管')
  expect(f.api.ProxyPreview).toHaveBeenCalledWith(expect.anything(), ['Wi-Fi'])
  expect(screen.getByRole('dialog').textContent).toContain('127.0.0.1:2080')
  expect(f.api.ProxyTakeover).not.toHaveBeenCalled()
  await click('确认接管')
  expect(f.api.ProxyTakeover).toHaveBeenCalledWith(expect.anything(), 'proxy')
  expect(screen.getByText('本应用已接管')).toBeTruthy()
  await click('恢复系统代理')
  expect(f.api.ProxyRestore).not.toHaveBeenCalled()
  await click('确认恢复')
  expect(f.api.ProxyRestore).toHaveBeenCalledOnce()
  expect(screen.getByText('未接管')).toBeTruthy()
})

it('代理目标不匹配时禁止确认并隐藏原始地址', async () => {
  const f = fixture(running)
  f.api.ProxyPreview.mockImplementation(async r => reply(r, { id: 'unknown', expiresAt: new Date(Date.now() + 50000).toISOString(),
    scope: 'wininet_default', host: 'private-marker', port: 2080, services: [], hasBypass: false, impact: 'private-marker' }))
  await mount(f, '设置')
  await click('预览接管')
  expect(button('确认接管').disabled).toBe(true)
  expect(document.body.textContent).not.toContain('private-marker')
  await click('取消')
  expect(f.api.CancelPreview).toHaveBeenCalledOnce()
})

it.each([
  ['pac_configured', '已配置自动代理脚本（PAC），请核对系统设置。'],
  ['policy_locked', '管理策略禁止修改系统代理，请联系管理员。'],
])('系统代理显示 %s 的本地原因，拒绝期间没有接管或恢复入口', async (code, reason) => {
  const f = fixture(running)
  f.api.ProxyStatus.mockImplementationOnce(async r => {
    const result = reply(r, { ...f.proxy, external: code === 'pac_configured' }, code)
    result.issue.hint = 'private-marker'
    return result
  })
  await mount(f, '设置')
  expect(screen.getByText('无法接管，已保留原设置')).toBeTruthy()
  expect(screen.getByText(reason + ' · ' + code)).toBeTruthy()
  expect(document.body.textContent).not.toContain('private-marker')
  expect(button('预览接管').disabled).toBe(true)
  expect(button('恢复系统代理').disabled).toBe(true)
  await tick(8000)
  expect(button('预览接管').disabled).toBe(false)
  expect(f.api.ProxyPreview).not.toHaveBeenCalled()
  expect(f.api.ProxyTakeover).not.toHaveBeenCalled()
  expect(f.api.ProxyRestore).not.toHaveBeenCalled()
})

it('外部代理与过期入口均不能接管', async () => {
  const f = fixture(running)
  f.proxy.external = true
  await mount(f, '设置')
  expect(button('预览接管').disabled).toBe(true)
  expect(screen.getByText(/不会覆盖外部设置/)).toBeTruthy()
  f.proxy.external = false
  f.view.stale = true
  await tick(8000)
  expect(button('预览接管').disabled).toBe(true)
})

it('停核时仍可处理代理恢复，失败后继续阻断常规写入', async () => {
  const warning = issue('proxy_recovery_required')
  const f = fixture({ phase: 'recovery_required', recovery: warning, proxyWarning: warning })
  f.proxy.pending = true
  f.api.ProxyRestore.mockImplementation(async r => reply(r, false, 'restore_failed'))
  await mount(f)
  await click('检查系统接入')
  await click('恢复系统代理')
  await click('确认恢复')
  expect(screen.getByText(/restore_failed/)).toBeTruthy()
  expect(button('保存设置').disabled).toBe(true)
  expect(button('恢复系统代理').disabled).toBe(false)
  expect(f.api.ProxyRestore).toHaveBeenCalledOnce()
})

it('未审批版本和 Xray 均不显示可启用 TUN', async () => {
  const f = fixture(running)
  await mount(f, '设置')
  expect(screen.getByText(/当前版本未通过 TUN 审批/)).toBeTruthy()
  expect(button('预览启用 TUN').disabled).toBe(true)
  f.view.kind = 'xray'
  await tick()
  expect(screen.getByText(/Xray 不支持 TUN/)).toBeTruthy()
  expect(button('预览启用 TUN').disabled).toBe(true)
  expect(f.api.SetTun).not.toHaveBeenCalled()
})

it.each([false, true])('已批准的替身按当前状态 %s 预览启闭并一次确认', async enabled => {
  const f = fixture({ ...running, mode: enabled ? 'tun' : 'manual', tun: true })
  Object.assign(f.tun, { enabled, available: true, approved: true, elevated: true, resourcesReady: true, warning: issue() })
  await mount(f, '设置')
  expect(f.api.TunStatus).toHaveBeenCalledOnce()
  await click(enabled ? '预览关闭 TUN' : '预览启用 TUN')
  expect(f.api.PreviewTun).toHaveBeenCalledWith(expect.anything(), !enabled)
  expect(f.api.SetTun).not.toHaveBeenCalled()
  expect(screen.getByRole('dialog').textContent).toContain('中断连接')
  await click(enabled ? '确认关闭' : '确认启用')
  expect(f.api.SetTun).toHaveBeenCalledWith(expect.anything(), 'tun')
})

it('残留清理在恢复屏障内仍然可用', async () => {
  const f = fixture({ phase: 'recovery_required', tunWarning: issue('tun_cleanup_pending') })
  await mount(f, '设置')
  expect(button('保存设置').disabled).toBe(true)
  await click('清理 TUN')
  expect(f.api.CleanupTun).not.toHaveBeenCalled()
  await click('确认清理')
  expect(f.api.CleanupTun).toHaveBeenCalledOnce()
})

it('登录启动只发送布尔意图并显示实际回读', async () => {
  const f = fixture()
  await mount(f, '设置')
  const control = screen.getByRole('switch')
  expect(control.getAttribute('aria-checked')).toBe('false')
  await act(async () => { fireEvent.click(control) })
  expect(f.api.SetAutostart).toHaveBeenCalledWith(expect.anything(), true)
  expect(f.api.AutostartStatus).toHaveBeenCalledTimes(2)
  expect(screen.getByRole('switch').getAttribute('aria-checked')).toBe('true')
})

it('登录项外部改写不允许覆盖', async () => {
  const f = fixture()
  f.login.present = true
  await mount(f, '设置')
  expect((screen.getByRole('switch') as HTMLButtonElement).disabled).toBe(true)
  expect(screen.getByText(/登录项被外部改写/)).toBeTruthy()
  expect(f.api.SetAutostart).not.toHaveBeenCalled()
})
