import { act, fireEvent, screen } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import type { AutostartState, Result, Setting } from './business'
import { button, click, deferred, fill, fixture, mount, node, ok, problem, reply, setup, tick, visibility } from './fixtures'

setup()
const field: Setting = { key: 'test_concurrency', kind: 'integer', valid: true, number: 3,
  min: 1, max: 499, allowZero: false, effect: 'immediate', editable: true }
const settings: Setting[] = [
  field,
  { ...field, key: 'test_timeout_ms', min: 0, max: 60000, allowZero: true, number: 0 },
  { ...field, key: 'sub_auto_update', min: 30, max: 525600, allowZero: true, valid: false, number: 13 },
  { ...field, key: 'sub_respect_server_interval', kind: 'boolean', bool: true },
  { ...field, key: 'log_level', kind: 'choice', options: ['info', 'warn'], choice: 'info', effect: 'profile' },
  { ...field, key: '示例未支持键' }, { ...field, key: 'inbound_port', editable: false },
]
const running = node({ running: true, hasProfile: true, state: 'running' })
const files = [
  { name: 'geosite.dat', present: false, sizeBytes: 0, updatedAtSec: 0 },
  { name: 'geoip.dat', present: true, sizeBytes: 4096, updatedAtSec: 10 },
]
const value = (label: string) => (screen.getByLabelText(label) as HTMLInputElement).value
const toggle = () => fireEvent.click(screen.getByRole('switch'))
function configured() {
  const f = fixture({ node: running })
  f.api.Settings.mockImplementation(async (g, q) => reply(g, q, settings))
  f.api.GeoAssets.mockImplementation(async (g, q) => reply(g, q, files))
  return f
}

describe('元数据设置', () => {
  it('只提交差异原始值，隐藏未知键并排除非法旧值，核对有序变更与重启', async () => {
    const f = configured()
    const current = settings.map(s => s.kind === 'choice' ? { ...s, choice: 'warn' }
      : s.kind === 'boolean' ? { ...s, bool: false } : s.valid ? s : { ...s, valid: true, number: 0 })
    f.api.SetSettings.mockImplementation(async (g, q) => reply(g, q, {
      changed: ['log_level', 'sub_auto_update', 'sub_respect_server_interval'], current, restartNeeded: true,
      node: { ...running, restartNeeded: true }, readback: ok,
    }))
    f.api.Connect.mockImplementation(async (g, q) => reply(g, q, running))
    await mount(f)
    expect(f.api.Settings).not.toHaveBeenCalled()
    await click('设置')
    expect(screen.queryByText(/示例未支持键|inbound_port/)).toBeNull()
    expect(screen.getAllByRole('spinbutton')).toHaveLength(3)
    expect(value('订阅更新间隔（分钟）')).toBe('')
    expect(value('测试超时（毫秒）')).toBe('0')
    expect(screen.getByText(/旧值无效/)).toBeTruthy()
    expect(button('保存设置').disabled).toBe(true)
    fill('遵循服务商更新间隔', 'false')
    for (const invalid of ['1', '29', '525601', '30.1']) {
      fill('订阅更新间隔（分钟）', invalid)
      expect(button('保存设置').disabled).toBe(true)
    }
    fill('订阅更新间隔（分钟）', '0')
    fill('测试并发数', '4')
    fill('测试并发数', '3')
    fill('日志级别', 'warn')
    await click('保存设置')
    expect(f.api.SetSettings.mock.calls[0]![2]).toEqual({ sub_auto_update: 0, sub_respect_server_interval: false, log_level: 'warn' })
    expect(screen.getByText(/log_level、sub_auto_update、sub_respect_server_interval/)).toBeTruthy()
    expect(screen.getByText('已保存，等待重启节点生效')).toBeTruthy()
    expect(value('遵循服务商更新间隔')).toBe('false')
    expect(button('保存设置').disabled).toBe(true)
    await click('重启节点应用设置')
    expect(f.api.Connect).not.toHaveBeenCalled()
    await click('确认重启')
    expect(f.api.Connect).toHaveBeenCalledWith(f.desktop.generation, expect.any(Number), 0, true)
    expect(screen.getByText('重启已回读确认')).toBeTruthy()
    expect(screen.queryByText('已保存，等待重启节点生效')).toBeNull()
  })

  it('回读故障不清除重启警示，修订变化才读取新字段，不重发或补交缺失键', async () => {
    const f = configured()
    f.business.node = { ...running, restartNeeded: true }
    f.api.SetSettings.mockImplementation(async (g, q) => reply(g, q, { current: null, changed: null, node: running,
      readback: problem('timeout', '示例设置回读超时'), restartNeeded: false }, problem('unconfirmed')))
    await mount(f)
    await click('设置')
    fill('测试并发数', '5')
    await click('保存设置')
    await tick(3000)
    expect(screen.getByText(/上游有修改需要重启/)).toBeTruthy()
    expect(screen.getByText('示例设置回读超时')).toBeTruthy()
    expect(f.api.SetSettings).toHaveBeenCalledTimes(1)
    expect(f.api.Settings).toHaveBeenCalledTimes(1)
    f.api.Settings.mockImplementation(async (g, q) => reply(g, q, [{ ...settings[3]!, valid: false, bool: false }]))
    f.business.changed.settings++
    f.business.revision++
    await tick()
    expect(screen.queryByLabelText('测试并发数')).toBeNull()
    expect(value('遵循服务商更新间隔')).toBe('')
    fill('遵循服务商更新间隔', 'false')
    await click('保存设置')
    expect(f.api.SetSettings.mock.calls[1]![2]).toEqual({ sub_respect_server_interval: false })
  })

  it('回读内容不符时不显示成功，用户看到实际数字', async () => {
    const f = configured()
    f.api.SetSettings.mockImplementation(async (g, q) => reply(g, q,
      { current: settings, changed: ['test_concurrency'], readback: ok, node: running, restartNeeded: false }))
    await mount(f)
    await click('设置')
    fill('测试并发数', '12')
    await click('保存设置')
    expect(screen.getByText(/保存结果待核对/)).toBeTruthy()
    expect(value('测试并发数')).toBe('3')
  })
})

describe('地理清单', () => {
  it.each([true, false])('确认范围后只发一次，下载中不把清单当作结果，补缺 %s', async onlyMissing => {
    const f = configured()
    f.api.UpdateGeoAssets.mockImplementation(async (g, q) => reply(g, q, {
      downloading: onlyMissing, files: null, current: files.map(x => ({ ...x, present: true })), readback: ok,
    }, onlyMissing ? ok : problem('pending')))
    await mount(f)
    await click('设置')
    expect(screen.getByText(/已存在 · 4 KiB/)).toBeTruthy()
    expect(screen.getByText('缺失')).toBeTruthy()
    const label = onlyMissing ? '仅补缺失' : '全部更新'
    await click(label)
    expect(document.activeElement).toBe(button('取消'))
    await click('取消')
    await click(label)
    expect(f.api.UpdateGeoAssets).not.toHaveBeenCalled()
    await click('确认下载')
    expect(f.api.UpdateGeoAssets.mock.calls[0]![2]).toBe(onlyMissing)
    await tick(6000)
    expect(screen.getByText(/仍在下载/)).toBeTruthy()
    expect(screen.queryByText(/已下载|已跳过|下载失败/)).toBeNull()
    expect(f.api.GeoAssets).toHaveBeenCalledTimes(1)
    await click('复查清单')
    expect(f.api.GeoAssets).toHaveBeenCalledTimes(2)
    expect(f.api.UpdateGeoAssets).toHaveBeenCalledTimes(1)
  })

  it.each(['skipped', 'downloaded'])('部分失败保留每项与回读异常 %s', async state => {
    const f = configured()
    f.api.UpdateGeoAssets.mockImplementation(async (g, q) => reply(g, q, {
      downloading: false, current: null, readback: problem('timeout', '清单读取超时'),
      files: [{ name: 'geoip.dat', state, issue: ok }, { name: 'geosite.dat', state: 'failed', issue: problem('fetch_failed', '示例单项失败') }],
    }, problem('partial')))
    await mount(f)
    await click('设置')
    await click('全部更新')
    await click('确认下载')
    for (const text of ['部分失败', '清单读取超时', '示例单项失败', 'geosite.dat · 下载失败',
      'geoip.dat · ' + (state === 'skipped' ? '已跳过' : '已下载')]) expect(screen.getByText(text)).toBeTruthy()
  })
})

describe('登录项与可见性', () => {
  it('不依赖核心，默认未登记，用户显式切换后才写，外观保持本地同步', async () => {
    const f = fixture()
    Object.assign(f.desktop, { phase: 'not_installed', discovery: 'not_installed', canOperate: false })
    f.api.SetAutostart.mockImplementation(async (g, q, enabled) => reply(g, q, { present: enabled, enabled }))
    await mount(f)
    await click('设置')
    await tick(3000)
    expect(f.api.SetAutostart).not.toHaveBeenCalled()
    expect(screen.getByText('未登记')).toBeTruthy()
    expect(f.api.Settings).not.toHaveBeenCalled()
    fill('界面外观', 'dark')
    expect(value('外观')).toBe('dark')
    await act(async () => { toggle() })
    expect(screen.getByRole('switch').getAttribute('aria-checked')).toBe('true')
    await act(async () => { toggle() })
    expect(f.api.SetAutostart.mock.calls.map(c => c[2])).toEqual([true, false])
    expect(screen.getByText('未登记')).toBeTruthy()
    expect(screen.getByText(/不保证登录后实际运行/)).toBeTruthy()
  })

  it.each(['read_failed', 'external_change'])('读取失败或外部改写不回退为关闭 %s', async code => {
    const f = configured()
    f.api.AutostartStatus.mockImplementation(async (g, q) => reply(g, q,
      { present: code === 'external_change', enabled: false }, problem(code, '示例登录异常')))
    await mount(f)
    await click('设置')
    expect(screen.getByText(code === 'read_failed' ? /登录启动状态未知/ : /登录项被外部改写/)).toBeTruthy()
    expect(screen.queryByRole('switch')).toBeNull()
    expect(screen.queryByText('未登记')).toBeNull()
    expect(f.api.SetAutostart).not.toHaveBeenCalled()
  })

  it('串行读取，离页取消尚未执行的读，恢复后只重读可见页，不自动写', async () => {
    const f = configured()
    const slow = deferred<Result<AutostartState>>()
    f.api.AutostartStatus.mockImplementationOnce(() => slow.promise)
    const hidden = vi.spyOn(document, 'hidden', 'get').mockReturnValue(false)
    await mount(f)
    f.api.ProxyStatus.mockClear()
    await click('设置')
    expect(f.api.Settings).not.toHaveBeenCalled()
    expect(f.api.ProxyStatus).not.toHaveBeenCalled()
    await click('配置')
    const [g, q] = f.api.AutostartStatus.mock.calls[0]!
    await act(async () => slow.resolve(reply(g, q, { enabled: true, present: true })))
    expect(f.api.ProxyStatus).not.toHaveBeenCalled()
    expect(f.api.Settings).not.toHaveBeenCalled()
    await click('设置')
    await click('全部更新')
    hidden.mockReturnValue(true)
    await visibility()
    expect(screen.queryByRole('dialog')).toBeNull()
    await tick(4000)
    hidden.mockReturnValue(false)
    await visibility()
    expect(f.api.Settings).toHaveBeenCalledTimes(2)
    expect(f.api.AutostartStatus).toHaveBeenCalledTimes(3)
    expect(f.api.GeoAssets).toHaveBeenCalledTimes(2)
    for (const call of [f.api.SetSettings, f.api.SetAutostart, f.api.UpdateGeoAssets, f.api.SetTun,
      f.api.ProxyTakeover, f.api.ProxyPreview, f.api.ProxyRestore]) expect(call).not.toHaveBeenCalled()
  })
})
