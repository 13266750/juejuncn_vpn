import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { App } from './App'
import type { Desktop, Issue, Snapshot } from './useDesktop'

const ok: Issue = {code: '', detail: '', status: 0, hint: '', retryable: false}

function snapshot(fields: Partial<Snapshot> = {}): Snapshot {
  return {
    generation: '1.0', phase: 'not_installed', discovery: 'not_installed', candidates: [],
    updatedAt: new Date().toISOString(), stale: false, processAlive: false, apiReachable: false,
    coreAlive: false, nodeRunning: false, nodeState: '', profileId: '', version: '', coreVersion: '',
    headless: false, tunKnown: false, tunCapable: false, protectionCapable: false, tun: false,
    tunPrivilegeWarning: false, killSwitchPrivilegeWarning: false,
    systemProxy: false, protection: '', restartNeeded: false, degraded: '', port: 9095,
    problem: ok, notice: ok, diagnostics: [], pending: '', canStart: false, canChoose: true,
    canStop: false, canRefresh: false, canCancel: false, canOperate: false, ...fields,
  }
}

function desktop(read: () => Promise<Snapshot>): Desktop {
  const command = () => vi.fn(async () => ok)
  return {
    GetSnapshot: vi.fn(read), Start: command(), Stop: command(), Exit: command(), Refresh: command(),
    CancelWait: command(), ChooseCandidate: command(), Rediscover: command(), SetInstallation: command(),
  }
}

afterEach(() => {
  cleanup()
  vi.useRealTimers()
  vi.restoreAllMocks()
})

describe('desktop state', () => {
  it('pairs each reported capability with its own preflight warning', async () => {
    const api = desktop(async () => snapshot({
      discovery: 'found', phase: 'ready', nodeState: 'idle', processAlive: true, coreAlive: true, apiReachable: true,
      tunKnown: true, tunCapable: true, protectionCapable: true, killSwitchPrivilegeWarning: true,
    }))
    render(<App api={api} />)
    expect((await screen.findByText('断网保护能力')).parentElement?.textContent).toContain('支持 · 预检提示权限不足')
    expect(screen.getByText('TUN 能力').parentElement?.textContent).toBe('TUN 能力支持')
  })

  it('distinguishes API readiness from a running node and shows upstream-only mode', async () => {
    const api = desktop(async () => snapshot({
      discovery: 'found', phase: 'ready', canOperate: true, processAlive: true,
      apiReachable: true, coreAlive: true, nodeState: 'idle', canRefresh: true,
      canChoose: false, canStop: true, profileId: '0', headless: true, tun: true,
    }))
    render(<App api={api} />)
    expect(await screen.findByText('核心已就绪')).toBeTruthy()
    expect(screen.getByText('空闲')).toBeTruthy()
    expect(screen.getByText('0')).toBeTruthy()
    expect(screen.getByText('TUN')).toBeTruthy()
    expect(screen.getByText(/系统网络设置未在此检查/)).toBeTruthy()
    fireEvent.click(screen.getByRole('button', {name: '刷新'}))
    await act(async () => {})
    expect(api.Refresh).toHaveBeenCalledWith('1.0')
    expect(api.Rediscover).not.toHaveBeenCalled()
  })

  it('explains degradation without enabling another launch', async () => {
    const api = desktop(async () => snapshot({
      discovery: 'found', phase: 'degraded', degraded: 'kill_switch_failed', processAlive: true,
      canChoose: false, canStop: true, apiReachable: true, protection: 'failed', nodeState: 'idle',
    }))
    render(<App api={api} />)
    expect(await screen.findByText('断网保护未生效')).toBeTruthy()
    expect(screen.getByRole('button', {name: '启动'}).hasAttribute('disabled')).toBe(true)
    expect(screen.getByRole('button', {name: '停止'}).hasAttribute('disabled')).toBe(false)
  })
  it('guides installation without launching and sends only a generation to the native picker', async () => {
    const api = desktop(async () => snapshot())
    render(<App api={api} />)
    expect(screen.getByRole('status').textContent).toContain('正在检查')
    fireEvent.click(await screen.findByRole('button', {name: '选择已有安装'}))
    await act(async () => {})
    expect(api.SetInstallation).toHaveBeenCalledWith('1.0')
    expect(api.Start).not.toHaveBeenCalled()
    expect(screen.getByText('未找到 Throne')).toBeTruthy()
    expect(screen.getByText(/「核心管理」下载 Throne 1\.4\.0 及以上稳定版/)).toBeTruthy()
    fireEvent.change(screen.getByLabelText('外观'), {target: {value: 'dark'}})
    expect(document.querySelector('.shell')?.getAttribute('data-theme')).toBe('dark')
  })

  it('selects a single candidate by index and clears generation-bound errors', async () => {
    let view = snapshot({phase: 'error', discovery: 'multiple', candidates: [{index: 0, source: '系统安装'}, {index: 1, source: '用户安装'}]})
    const api = desktop(async () => view)
    api.ChooseCandidate = vi.fn(async () => ({...ok, code: 'busy', hint: '等待当前操作'}))
    render(<App api={api} />)
    fireEvent.click(await screen.findByRole('button', {name: /用户安装/}))
    expect(await screen.findByText('等待当前操作')).toBeTruthy()
    expect(api.ChooseCandidate).toHaveBeenCalledWith(view.generation, 1)
    view = snapshot({generation: '2.0', discovery: 'found', phase: 'stopped', canStart: true})
    fireEvent.click(screen.getByRole('button', {name: '重新发现'}))
    expect(await screen.findByText('Throne 尚未启动')).toBeTruthy()
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('keeps exit failures visible, prevents duplicate writes and marks stale checkpoints', async () => {
    const api = desktop(async () => snapshot({
      phase: 'error', discovery: 'found', stale: true, processAlive: true, nodeRunning: true,
      canChoose: false, canStop: true, canRefresh: false,
    }))
    let resolve!: (result: Issue) => void
    api.Exit = vi.fn(() => new Promise<Issue>(done => { resolve = done }))
    render(<App api={api} />)
    expect(await screen.findByText('快照已陈旧')).toBeTruthy()
    expect(screen.queryByText('运行中')).toBeNull()
    const button = screen.getByRole('button', {name: '退出'})
    fireEvent.click(button)
    fireEvent.click(button)
    expect(api.Exit).toHaveBeenCalledTimes(1)
    await act(async () => resolve({...ok, code: 'shutdown_timeout', hint: '请重试退出'}))
    expect(screen.getByRole('alert').textContent).toContain('shutdown_timeout')
    expect(screen.getByRole('button', {name: '退出'}).hasAttribute('disabled')).toBe(false)
  })

  it('cancels only local startup waiting and renders a diagnostic summary', async () => {
    const api = desktop(async () => snapshot({
      phase: 'starting', discovery: 'found', processAlive: true, canChoose: false, canStop: true,
      pending: 'start', canCancel: true, diagnostics: [{at: new Date().toISOString(), operation: 'readiness',
        elapsedMs: 29, version: '', result: {...ok, code: 'health_starting', hint: '稍后刷新'}}],
    }))
    render(<App api={api} />)
    fireEvent.click(await screen.findByRole('button', {name: '取消本地等待'}))
    await act(async () => {})
    expect(api.CancelWait).toHaveBeenCalledWith('1.0')
    expect(api.Stop).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', {name: '诊断'}))
    expect(screen.getByText('诊断摘要')).toBeTruthy()
    expect(screen.getByText('29 ms')).toBeTruthy()
    expect(screen.getByText('稍后刷新')).toBeTruthy()
  })

  it('does not queue polling and pauses when hidden', async () => {
    vi.useFakeTimers()
    let finish!: (value: Snapshot) => void
    const api = desktop(() => new Promise<Snapshot>(resolve => {finish = resolve}))
    const hidden = vi.spyOn(document, 'hidden', 'get').mockReturnValue(false)
    render(<App api={api} />)
    await act(async () => {await vi.advanceTimersByTimeAsync(5000)})
    expect(api.GetSnapshot).toHaveBeenCalledTimes(1)
    await act(async () => finish(snapshot()))
    hidden.mockReturnValue(true)
    fireEvent(document, new Event('visibilitychange'))
    await act(async () => {await vi.advanceTimersByTimeAsync(5000)})
    expect(api.GetSnapshot).toHaveBeenCalledTimes(1)
    hidden.mockReturnValue(false)
    fireEvent(document, new Event('visibilitychange'))
    expect(api.GetSnapshot).toHaveBeenCalledTimes(2)
    await act(async () => finish(snapshot()))
  })

  it('does not echo transport errors and recovers from first-load failure', async () => {
    let down = true
    const api = desktop(async () => {
      if (down) throw new Error('untrusted transport detail')
      return snapshot({discovery: 'rejected', phase: 'error', problem: {...ok, code: 'missing_core', hint: '检查配套核心'}})
    })
    render(<App api={api} />)
    expect((await screen.findByRole('alert')).textContent).not.toContain('untrusted')
    down = false
    fireEvent.click(screen.getByRole('button', {name: '重试'}))
    expect(await screen.findByText('检查配套核心')).toBeTruthy()
    expect(screen.getByText('安装未通过检查')).toBeTruthy()
  })
})
