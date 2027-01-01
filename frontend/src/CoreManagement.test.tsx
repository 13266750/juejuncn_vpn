import { act, fireEvent, screen, within } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import type {
  BusinessSnapshot, CoreInstalled, CoreRelease, CoreSelection, CoreSnapshot, CoreTransfer, Result, Snapshot,
} from './business'
import { button, click, deferred, fixture, mount, ok, problem, proxy, reply, setup, tick, visibility } from './fixtures'

setup()

function installed(version = '1.5.0', active = false): CoreInstalled {
  return { version, tag: 'v' + version, active, size: 1572864, assetName: '', installedAt: '2026-12-30T12:30:00Z',
    verifiedBaseline: version === '1.5.0', supported: true }
}
function release(version = '1.5.0', name = '示例稳定版'): CoreRelease {
  return { tag: 'v' + version, name, version, publishedAt: '2026-12-30T12:30:00Z', size: 2048,
    verifiedBaseline: version === '1.5.0', supported: true, assetName: '' }
}
function stopped(fields: Partial<Snapshot> = {}) {
  const f = fixture()
  Object.assign(f.desktop, { phase: 'stopped', processAlive: false, coreAlive: false, apiReachable: false,
    canChoose: true, canStart: true, canStop: false, canOperate: false, ...fields })
  f.api.CoreAvailable.mockImplementation(async (g, q) => reply(g, q, [release()]))
  return f
}
async function open(f: ReturnType<typeof fixture>) {
  await mount(f)
  await click('核心管理')
}
const region = (name: string) => within(screen.getByRole('region', { name }))
const versions = () => region('已安装版本')
const official = () => region('官方版本')
const current = () => region('核心状态')

describe('独立核心管理入口和本地状态', () => {
  it('未找到时保留原有安装操作，下载入口直达并聚焦标题，不自动联网', async () => {
    const f = stopped({ discovery: 'not_installed', phase: 'not_installed', canStart: false })
    await mount(f)
    expect(button('选择已有安装').disabled).toBe(false)
    expect(button('重新发现').disabled).toBe(false)
    expect(f.api.CoreList).not.toHaveBeenCalled()
    await click('下载核心')
    expect(button('核心管理').getAttribute('aria-current')).toBe('page')
    expect(document.activeElement).toBe(screen.getByRole('heading', { level: 1, name: '核心管理' }))
    expect(current().getByText(/软件目录/)).toBeTruthy()
    expect(versions().getByText(/尚未安装托管核心/)).toBeTruthy()
    await tick(5000)
    expect(f.api.CoreList).toHaveBeenCalledTimes(1)
    expect(f.api.CoreProgress).toHaveBeenCalledTimes(1)
    expect(f.api.CoreAvailable).not.toHaveBeenCalled()
    expect(f.api.GetBusinessSnapshot).not.toHaveBeenCalled()
    await click('获取官方版本')
    expect(official().getByText('示例稳定版')).toBeTruthy()
  })

  it('没有有效代次时不读核心，首个业务快照挂起时可独立查询', async () => {
    const f = fixture()
    f.desktop.generation = ''
    f.api.GetBusinessSnapshot.mockReturnValue(deferred<Result<BusinessSnapshot>>().promise)
    await open(f)
    expect(f.api.CoreList).not.toHaveBeenCalled()
    expect(f.api.CoreProgress).not.toHaveBeenCalled()
    f.desktop.generation = 'next'
    await tick()
    await click('获取官方版本')
    expect(f.api.CoreList).toHaveBeenCalledWith('next', expect.any(Number))
    expect(f.api.CoreAvailable).toHaveBeenCalledWith('next', expect.any(Number))
    expect(screen.queryByText('正在准备业务快照…')).toBeNull()
  })

  it('分开显示加载、失败、未知清单和已确认空清单', async () => {
    const f = stopped()
    const first = deferred<Result<CoreSnapshot>>()
    f.api.CoreList.mockReturnValueOnce(first.promise)
    await open(f)
    expect(versions().getByText(/正在核对本地清单/)).toBeTruthy()
    const [g, q] = f.api.CoreList.mock.calls[0]!
    await act(async () => first.resolve(reply<CoreSnapshot>(g, q, null, problem('storage_failed', '示例目录不可用'))))
    expect(screen.getByText('示例目录不可用')).toBeTruthy()
    f.cores.installed = null
    await click('刷新清单')
    expect(versions().getByText(/已安装版本未知/)).toBeTruthy()
    expect(versions().queryByText(/尚未安装/)).toBeNull()
    f.cores.installed = []
    await click('刷新清单')
    expect(versions().getByText(/尚未安装/)).toBeTruthy()
  })

  it('平台不支持时保留本地版本并禁用安装、切换', async () => {
    const f = stopped()
    f.cores.installed = [installed('1.6.0')]
    await open(f)
    await click('获取官方版本')
    f.cores.supported = false
    f.cores.issue = problem('unsupported_platform')
    await click('刷新清单')
    expect(current().getByText(/仅支持 Windows x64/)).toBeTruthy()
    expect(button('下载并安装').disabled).toBe(true)
    expect(button('切换到该版本').disabled).toBe(true)
  })

  it('区分已选、安装发现和实际运行版本，清单标注基线、时间、标签、大小与支持状态', async () => {
    const f = fixture()
    f.desktop.version = '1.4.1'
    f.desktop.coreVersion = '2.1'
    Object.assign(f.cores, { activeVersion: '1.5.0', activeValid: true, installed: [installed('1.5.0', true),
      { ...installed('1.3.0'), supported: false, installedAt: '日期待补' }] })
    await open(f)
    expect(current().getByText('1.5.0 · 已核对')).toBeTruthy()
    expect(current().getByText('已发现 Throne')).toBeTruthy()
    expect(current().getByText(/Throne 1.4.1 · 核心 2.1/)).toBeTruthy()
    for (const label of ['1.5.0', 'v1.5.0', '当前已选', '已验证基线 1.5.0', /日期待补/])
      expect(versions().getByText(label)).toBeTruthy()
    expect(versions().getAllByText('1.5 MiB')).toHaveLength(2)
    expect(versions().getByText(/2026/).tagName).toBe('TIME')
    expect(versions().getByText(/不支持/)).toBeTruthy()
    expect(button('已选').disabled).toBe(true)
  })

  it.each(['active_invalid', 'install_invalid', 'cleanup_failed', 'state_invalid', 'storage_failed'])(
    '本地警告 %s 不隐藏完整项，只允许核对后可用的修复操作', async code => {
      const f = stopped({ discovery: 'rejected', phase: 'error' })
      f.cores.installed = [installed('1.6.0')]
      f.cores.activeVersion = '1.4.0'
      f.cores.issue = problem(code, '示例核对警告')
      await open(f)
      expect(screen.getAllByText('示例核对警告')).toHaveLength(1)
      expect(current().getByText('1.4.0 · 无效')).toBeTruthy()
      expect(versions().getByText('1.6.0')).toBeTruthy()
      const blocked = code === 'state_invalid' || code === 'storage_failed'
      expect(button('切换到该版本').disabled).toBe(blocked)
      await click('获取官方版本')
      expect(button('下载并安装').disabled).toBe(blocked)
      if (code === 'state_invalid') expect(versions().getByText(/不要覆盖原状态文件/)).toBeTruthy()
    })
})

describe('按需查询官方版本', () => {
  it('可下载受支持的非基线版本，页面与下载确认均区分启动范围和实测基线', async () => {
    const f = stopped()
    f.api.CoreAvailable.mockImplementationOnce(async (g, q) => reply(g, q, [release('1.5.1')]))
    await open(f)
    await click('获取官方版本')
    expect(official().queryByText('已验证基线 1.5.0')).toBeNull()
    expect(button('下载并安装').disabled).toBe(false)
    await click('下载并安装')
    for (const section of [screen.getByRole('region', { name: '使用说明' }), screen.getByRole('dialog')]) {
      expect(section.textContent).toContain('支持启动 1.4.0 及以上的官方稳定版')
      expect(section.textContent).toContain('1.5.0 是已验证基线，其他版本尚未逐版实测')
    }
    await click('取消')
    expect(f.api.CoreDownload).not.toHaveBeenCalled()
  })

  it.each(['github_rate_limited', 'github_unavailable', 'timeout'])('仅手动重试 %s，区分未知与空结果', async code => {
    const f = stopped()
    f.api.CoreAvailable.mockImplementationOnce(async (g, q) => reply(g, q, null, problem(code, '示例网络提示')))
      .mockImplementationOnce(async (g, q) => reply(g, q, null))
      .mockImplementationOnce(async (g, q) => reply(g, q, []))
    await open(f)
    await click('获取官方版本')
    expect(official().getByText('示例网络提示')).toBeTruthy()
    await tick(61000)
    expect(f.api.CoreAvailable).toHaveBeenCalledTimes(1)
    await click('刷新官方版本')
    expect(official().getByText(/列表未知/)).toBeTruthy()
    await click('刷新官方版本')
    expect(official().getByText(/暂无官方稳定版/)).toBeTruthy()
    await click('刷新官方版本')
    expect(official().getByText('示例稳定版')).toBeTruthy()
  })

  it('本地取消只撤销查询，旧响应不能覆盖新列表', async () => {
    const f = stopped()
    const first = deferred<Result<CoreRelease[] | null>>()
    const cancel = vi.fn()
    f.api.CoreAvailable.mockReturnValueOnce(Object.assign(first.promise, { cancel }))
    await open(f)
    await click('获取官方版本')
    expect(official().getByRole('status').textContent).toMatch(/最多等待 60 秒.*可取消等待.*重试/)
    await click('取消本地等待')
    expect(cancel).toHaveBeenCalledTimes(1)
    await click('获取官方版本')
    const [g, q] = f.api.CoreAvailable.mock.calls[0]!
    await act(async () => first.resolve(reply(g, q, [release('1.4.0', '已丢弃')])))
    expect(official().queryByText('已丢弃')).toBeNull()
    expect(official().getByText('示例稳定版')).toBeTruthy()
    expect(f.api.CoreCancel).not.toHaveBeenCalled()
  })

  it('保留不支持的版本，按版本或原标签匹配本地，名称作为普通文本并过滤可疑标题', async () => {
    const f = stopped()
    f.cores.installed = [installed('1.5.0', true), installed('1.6.0')]
    const unsafe = ['目录/示例', '示例\\文件', 'www.example.invalid', '标'.repeat(100), 'x'.repeat(32)]
    const rows = [
      { ...release('1.5.0', '<b>正式版'), tag: '1.5.0' }, { ...release('1.6.0'), version: '' },
      { ...release('1.3.0', '历史版本'), supported: false, publishedAt: '' },
      ...unsafe.map((name, i) => release('1.7.' + i, name)),
    ]
    f.api.CoreAvailable.mockImplementation(async (g, q) => reply(g, q, rows))
    await open(f)
    await click('获取官方版本')
    expect(official().getByText('<b>正式版').tagName).toBe('H3')
    for (const label of ['已安装', '当前已选', '已验证基线 1.5.0']) expect(official().getByText(label)).toBeTruthy()
    expect(official().getAllByText('2 KiB')).toHaveLength(rows.length)
    expect(official().getByText(/需要 1.4.0/)).toBeTruthy()
    expect(official().getByText(/时间未知/)).toBeTruthy()
    const downloads = official().getAllByRole('button', { name: '下载并安装' }) as HTMLButtonElement[]
    expect(downloads.map(b => b.disabled)).toEqual([true, true, true, ...unsafe.map(() => false)])
    unsafe.forEach((name, i) => {
      expect(official().queryByText(name)).toBeNull()
      expect(official().getByText('v1.7.' + i).tagName).toBe('H3')
    })
    expect(official().queryByRole('link')).toBeNull()
  })

  it('错误请求序号、错误代次、换代前挂起的查询均不能发布', async () => {
    const f = stopped()
    const late = deferred<Result<CoreRelease[] | null>>()
    f.api.CoreAvailable.mockImplementationOnce(async (g, q) => reply(g, q + 1, [release()]))
      .mockImplementationOnce(async (_, q) => reply('other', q, [release()]))
      .mockReturnValueOnce(late.promise)
    await open(f)
    for (let i = 0; i < 2; i++) {
      await click('获取官方版本')
      expect(official().queryByText('示例稳定版')).toBeNull()
    }
    await click('获取官方版本')
    const [g, q] = f.api.CoreAvailable.mock.calls[2]!
    f.desktop.generation = 'next'
    await tick()
    await act(async () => late.resolve(reply(g, q, [release()])))
    expect(official().queryByText('示例稳定版')).toBeNull()
    expect(f.api.CoreList).toHaveBeenLastCalledWith('next', expect.any(Number))
    expect(f.api.CoreProgress).toHaveBeenLastCalledWith('next', expect.any(Number))
    expect(f.api.CoreAvailable).toHaveBeenCalledTimes(3)
  })
})

function downloading() {
  const f = stopped()
  Object.assign(f.transfer, { active: true, phase: 'downloading', tag: 'v1.5.0', doneBytes: 1024 })
  return f
}

describe('后台下载', () => {
  it('确认后按原始标签提交一次，阻止并发任务，显示各阶段和压缩包进度', async () => {
    const f = stopped()
    const tag = 'v1.6.0+Build.1'
    f.api.CoreAvailable.mockImplementation(async (g, q) => reply(g, q, [
      { ...release('1.6.0+Build.1'), tag }, release(),
    ]))
    const start = deferred<Result<CoreTransfer>>()
    f.api.CoreDownload.mockReturnValueOnce(start.promise)
    await open(f)
    await click('获取官方版本')
    const downloads = official().getAllByRole('button', { name: '下载并安装' }) as HTMLButtonElement[]
    fireEvent.click(downloads[0]!)
    expect(document.activeElement).toBe(button('取消'))
    expect(screen.getByRole('dialog').textContent).toContain('不会自动切换或启动')
    await click('取消')
    expect(f.api.CoreDownload).not.toHaveBeenCalled()
    fireEvent.click(downloads[0]!)
    const confirm = button('确认下载')
    await act(async () => { fireEvent.click(confirm); fireEvent.click(confirm) })
    expect(f.api.CoreDownload).toHaveBeenCalledTimes(1)
    expect(f.api.CoreDownload).toHaveBeenCalledWith(f.desktop.generation, expect.any(Number), tag)
    expect(downloads.every(b => b.disabled)).toBe(true)
    const [g, q] = f.api.CoreDownload.mock.calls[0]!
    await act(async () => start.resolve(reply(g, q, { ...f.transfer, tag, active: true, phase: 'preparing' })))
    expect(screen.getByText('准备中')).toBeTruthy()
    expect(downloads.every(b => b.disabled)).toBe(true)
    Object.assign(f.transfer, { active: true, phase: 'downloading', tag, doneBytes: 1024, totalBytes: 4096 })
    await tick(399)
    expect(f.api.CoreProgress).toHaveBeenCalledTimes(1)
    await tick(1)
    expect(screen.getByText('下载中')).toBeTruthy()
    expect(screen.getByText('压缩包已下载 1 KiB / 4 KiB')).toBeTruthy()
    expect(screen.getByRole('progressbar').getAttribute('value')).toBe('1024')
    f.transfer.doneBytes = 4096
    for (const [phase, label] of Object.entries({ verifying: '校验中', extracting: '解压中', installing: '安装中' })) {
      f.transfer.phase = phase
      await tick(400)
      expect(screen.getByText(label)).toBeTruthy()
    }
    const ids = [f.api.CoreList, f.api.CoreAvailable, f.api.CoreProgress, f.api.CoreDownload]
      .flatMap(method => method.mock.calls.map(call => call[1]))
    expect(new Set(ids).size).toBe(ids.length)
    expect(ids.every(q => Number.isSafeInteger(q) && q >= 0)).toBe(true)
  })

  it('慢读不堆积，完成后才计时；总长未知只报已下载量', async () => {
    const f = downloading()
    await open(f)
    expect(screen.getByText('压缩包已下载 1 KiB')).toBeTruthy()
    expect(screen.queryByRole('progressbar')).toBeNull()
    const slow = deferred<Result<CoreTransfer>>()
    f.api.CoreProgress.mockReturnValueOnce(slow.promise)
    await tick(2400)
    expect(f.api.CoreProgress).toHaveBeenCalledTimes(2)
    const [g, q] = f.api.CoreProgress.mock.calls[1]!
    await act(async () => slow.resolve(reply(g, q, { ...f.transfer })))
    await tick(399)
    expect(f.api.CoreProgress).toHaveBeenCalledTimes(2)
    await tick(1)
    expect(f.api.CoreProgress).toHaveBeenCalledTimes(3)
  })

  it.each(['done', 'failed', 'canceled'])('%s 终态停止轮询并复核清单，不切换、不启动', async phase => {
    const f = downloading()
    await open(f)
    if (phase === 'done') f.cores.installed = [installed()]
    Object.assign(f.transfer, { active: false, phase, issue: phase === 'done' ? ok : problem(phase, '示例作业结束提示') })
    await tick(400)
    expect(f.api.CoreList).toHaveBeenCalledTimes(2)
    if (phase === 'done') {
      expect(screen.getByText(/已安装，可在已安装版本/)).toBeTruthy()
      expect(button('切换到该版本').disabled).toBe(false)
    } else expect(screen.getByText('示例作业结束提示')).toBeTruthy()
    await tick(4000)
    expect(f.api.CoreProgress).toHaveBeenCalledTimes(2)
    expect(f.api.CoreSetActive).not.toHaveBeenCalled()
    expect(f.api.Start).not.toHaveBeenCalled()
  })

  it('取消只提交一次，先前的迟到进度不干扰后续终态，提交已完成时仍显示成功', async () => {
    const f = downloading()
    await open(f)
    const late = deferred<Result<CoreTransfer>>()
    f.api.CoreProgress.mockReturnValueOnce(late.promise)
    await tick(400)
    const [g, q] = f.api.CoreProgress.mock.calls[1]!
    await click('取消下载')
    expect(button('正在取消').disabled).toBe(true)
    await click('正在取消')
    expect(f.api.CoreCancel).toHaveBeenCalledTimes(1)
    expect(f.api.CoreCancel).toHaveBeenCalledWith(g, expect.any(Number))
    await act(async () => late.resolve(reply(g, q, { ...f.transfer, phase: 'extracting' })))
    expect(screen.queryByText('解压中')).toBeNull()
    Object.assign(f.transfer, { active: false, phase: 'done' })
    await tick(400)
    expect(region('下载任务').getByText('完成')).toBeTruthy()
    expect(f.api.CoreList).toHaveBeenCalledTimes(2)
  })

  it('busy 附带现有任务，继续读取且不重发写入', async () => {
    const f = stopped()
    f.api.CoreDownload.mockImplementation(async (g, q) => {
      Object.assign(f.transfer, { tag: 'v1.6.0', active: true, phase: 'extracting' })
      return reply(g, q, { ...f.transfer }, problem('busy', '示例已有任务'))
    })
    await open(f)
    await click('获取官方版本')
    await click('下载并安装')
    await click('确认下载')
    expect(screen.getByText('示例已有任务')).toBeTruthy()
    expect(region('下载任务').getByText('解压中')).toBeTruthy()
    expect(button('下载并安装').disabled).toBe(true)
    await tick(800)
    expect(f.api.CoreProgress).toHaveBeenCalledTimes(3)
    expect(f.api.CoreDownload).toHaveBeenCalledTimes(1)
  })

  it('取消后切页、换代不会重复提交，读到 canceled 后才允许下一次取消', async () => {
    const f = downloading()
    await open(f)
    await click('取消下载')
    await click('首页')
    f.desktop.generation = 'new'
    await tick()
    await click('核心管理')
    expect(button('正在取消').disabled).toBe(true)
    Object.assign(f.transfer, { phase: 'canceled', active: false, issue: problem('canceled', '已收到取消结果') })
    await tick(400)
    expect(screen.getByText('已收到取消结果')).toBeTruthy()
    expect(f.api.CoreCancel).toHaveBeenCalledTimes(1)
    expect(f.api.CoreList).toHaveBeenCalledTimes(3)
    await click('获取官方版本')
    await click('下载并安装')
    await click('确认下载')
    expect(button('取消下载').disabled).toBe(false)
  })

  it('重新检查任务发现已完成时也复核清单，迟到的首次清单不能覆盖结果', async () => {
    const f = stopped()
    const late = deferred<Result<CoreSnapshot>>()
    f.api.CoreList.mockReturnValueOnce(late.promise)
    f.api.CoreProgress.mockRejectedValueOnce(new Error('示例异常'))
    await open(f)
    expect(screen.getByText(/未收到宿主回复/)).toBeTruthy()
    Object.assign(f.transfer, { active: false, phase: 'done', tag: 'v1.5.0' })
    f.cores.installed = [installed()]
    await click('重新检查任务')
    expect(f.api.CoreList).toHaveBeenCalledTimes(2)
    const [g, q] = f.api.CoreList.mock.calls[0]!
    await act(async () => late.resolve(reply(g, q, { ...f.cores, installed: [] })))
    expect(versions().getByText('1.5.0')).toBeTruthy()
  })

  it('切页和隐藏仅停止读进度，恢复和换代先查任务与清单', async () => {
    const f = downloading()
    const hidden = vi.spyOn(document, 'hidden', 'get').mockReturnValue(false)
    await open(f)
    hidden.mockReturnValue(true)
    await visibility()
    await tick(3000)
    expect(f.api.CoreProgress).toHaveBeenCalledTimes(1)
    hidden.mockReturnValue(false)
    await visibility()
    expect(f.api.CoreList).toHaveBeenCalledTimes(2)
    expect(f.api.CoreProgress).toHaveBeenCalledTimes(2)
    await tick(400)
    expect(f.api.CoreProgress).toHaveBeenCalledTimes(3)
    await click('首页')
    await tick(2000)
    expect(f.api.CoreProgress).toHaveBeenCalledTimes(3)
    await click('核心管理')
    expect(f.api.CoreProgress).toHaveBeenCalledTimes(4)
    f.desktop.generation = 'next'
    await tick(1000)
    expect(f.api.CoreList).toHaveBeenLastCalledWith('next', expect.any(Number))
    expect(f.api.CoreProgress).toHaveBeenLastCalledWith('next', expect.any(Number))
    await tick(400)
    expect(f.api.CoreProgress.mock.calls.filter(([g]) => g === 'next')).toHaveLength(2)
    expect(f.api.CoreCancel).not.toHaveBeenCalled()
    expect(f.api.CoreAvailable).not.toHaveBeenCalled()
  })

  it('下载回执丢失后仅核对任务，错误不回显传输异常', async () => {
    const f = stopped()
    f.api.CoreDownload.mockRejectedValueOnce(new Error('禁止显示的底层异常'))
    await open(f)
    await click('获取官方版本')
    await click('下载并安装')
    await click('确认下载')
    await tick(2000)
    expect(screen.getByText(/未收到宿主回复/)).toBeTruthy()
    expect(screen.queryByText(/禁止显示/)).toBeNull()
    expect(f.api.CoreProgress).toHaveBeenCalledTimes(2)
    expect(f.api.CoreDownload).toHaveBeenCalledTimes(1)
  })
})

describe('显式选择', () => {
  function choices(fields: Partial<Snapshot> = {}) {
    const f = stopped(fields)
    f.cores.activeVersion = '1.5.0'
    f.cores.activeValid = true
    f.cores.installed = [installed('1.5.0', true), installed('1.6.0')]
    return f
  }
  const gates: [string, Partial<Snapshot>][] = [
    ['进程仍存活', { phase: 'error', processAlive: true }], ['已启动', { phase: 'ready' }],
    ['启动中', { phase: 'starting' }], ['停止中', { phase: 'stopping' }],
    ['代理接管', { proxy: proxy({ active: true }) }], ['待恢复', { proxy: proxy({ pending: true }) }],
    ['代理警告', { proxyWarning: problem('restore_failed') }],
    ['恢复待核对', { restoreRecovery: { state: 'verify', outcome: 'applied', issue: ok,
      writeBlocked: false, needsVerification: true } }],
    ['恢复阻止写入', { restoreRecovery: { state: 'reconnecting', outcome: 'applied', issue: ok,
      writeBlocked: true, needsVerification: false } }],
  ]
  it.each(gates)('%s 时禁用切换并说明处理次序', async (_, fields) => {
    const f = choices(fields)
    await open(f)
    expect(button('切换到该版本').disabled).toBe(true)
    expect(versions().getByText(/请先停止核心并处理系统代理恢复/)).toBeTruthy()
    expect(f.api.CoreSetActive).not.toHaveBeenCalled()
  })

  it.each(['', 'cleanup_failed'])('确认防重，按旧代回执重读新代清单，即使附有清理警告 %s', async code => {
    const f = choices()
    const select = deferred<Result<CoreSelection>>()
    f.api.CoreSetActive.mockReturnValueOnce(select.promise)
    await open(f)
    await click('切换到该版本')
    const dialog = screen.getByRole('dialog')
    expect(document.activeElement).toBe(button('取消'))
    for (const text of ['不会启动核心', '支持启动 1.4.0 及以上的官方稳定版', '1.5.0 是已验证基线',
      '其他版本尚未逐版实测', '各版本共用数据目录', '跨版本前请先备份', '不会回退数据库'])
      expect(dialog.textContent).toContain(text)
    await click('取消')
    expect(f.api.CoreSetActive).not.toHaveBeenCalled()
    await click('切换到该版本')
    const confirm = button('确认切换')
    await act(async () => { fireEvent.click(confirm); fireEvent.click(confirm) })
    expect(button('切换到该版本').disabled).toBe(true)
    expect(f.api.CoreSetActive).toHaveBeenCalledTimes(1)
    expect(f.api.CoreSetActive).toHaveBeenCalledWith(f.desktop.generation, expect.any(Number), '1.6.0')
    const [g, q] = f.api.CoreSetActive.mock.calls[0]!
    f.desktop.generation = 'selected'
    f.cores.activeVersion = '1.6.0'
    f.cores.installed = [installed(), installed('1.6.0', true)]
    await act(async () => select.resolve(reply(g, q, { activeVersion: '1.6.0', verifiedBaseline: false },
      code ? problem(code, '示例清理异常') : ok)))
    expect(f.api.GetSnapshot).toHaveBeenCalledTimes(2)
    expect(f.api.CoreList).toHaveBeenLastCalledWith('selected', expect.any(Number))
    expect(current().getByText('1.6.0 · 已核对')).toBeTruthy()
    expect(current().getByText('未运行')).toBeTruthy()
    if (code) {
      expect(screen.getByText('示例清理异常')).toBeTruthy()
      expect(screen.queryByText(/可前往首页启动/)).toBeNull()
    } else {
      expect(screen.getByText(/已选择 1.6.0，可前往首页启动/)).toBeTruthy()
      await click('前往首页')
      expect(button('启动').disabled).toBe(false)
    }
    expect(f.api.Start).not.toHaveBeenCalled()
  })

  it.each(['busy', 'conflict'])('拒绝切换 %s 保留原状态与提示', async code => {
    const f = choices()
    f.api.CoreSetActive.mockImplementationOnce(async (g, q) =>
      reply<CoreSelection>(g, q, null, problem(code, '示例切换被拒绝')))
    await open(f)
    await click('切换到该版本')
    await click('确认切换')
    await tick(2000)
    expect(current().getByText('1.5.0 · 已核对')).toBeTruthy()
    expect(screen.getByText('示例切换被拒绝')).toBeTruthy()
    expect(f.api.CoreSetActive).toHaveBeenCalledTimes(1)
    expect(f.api.Start).not.toHaveBeenCalled()
  })

  it('收到 stale_generation 立即重取桌面快照，丢弃旧列表与附带的数据', async () => {
    const f = choices()
    f.api.CoreSetActive.mockImplementationOnce(async (_, q) => {
      f.desktop.generation = 'current'
      return reply('current', q, { activeVersion: '1.6.0', verifiedBaseline: false },
        problem('stale_generation', '过时的回复'))
    })
    await open(f)
    await click('获取官方版本')
    await click('切换到该版本')
    await click('确认切换')
    expect(f.api.GetSnapshot).toHaveBeenCalledTimes(2)
    expect(f.api.CoreList).toHaveBeenLastCalledWith('current', expect.any(Number))
    expect(current().getByText('1.5.0 · 已核对')).toBeTruthy()
    expect(screen.queryByText('过时的回复')).toBeNull()
    expect(official().queryByText('示例稳定版')).toBeNull()
    expect(f.api.CoreSetActive).toHaveBeenCalledTimes(1)
  })

  it('切换前已有桌面读取在途时，旧读数返回后立即再查，不等待下个定时周期', async () => {
    const f = choices()
    await open(f)
    const before = { ...f.desktop }
    const stale = deferred<Snapshot>()
    f.api.GetSnapshot.mockReturnValueOnce(stale.promise)
    await tick()
    f.api.CoreSetActive.mockImplementationOnce(async (g, q) => {
      f.desktop.generation = 'selected'
      f.cores.activeVersion = '1.6.0'
      f.cores.installed = [installed('1.6.0', true)]
      return reply(g, q, { activeVersion: '1.6.0', verifiedBaseline: false })
    })
    await click('切换到该版本')
    await click('确认切换')
    expect(screen.getByText(/正在重新核对核心状态/)).toBeTruthy()
    await act(async () => stale.resolve(before))
    expect(f.api.GetSnapshot).toHaveBeenCalledTimes(3)
    expect(f.api.CoreList).toHaveBeenLastCalledWith('selected', expect.any(Number))
    expect(current().getByText('1.6.0 · 已核对')).toBeTruthy()
  })

  it('对话框开启期间发现代理接管时立即禁止确认', async () => {
    const f = choices()
    await open(f)
    await click('切换到该版本')
    f.desktop.proxy = proxy({ active: true })
    await tick()
    expect(button('确认切换').disabled).toBe(true)
    await click('取消')
    expect(f.api.CoreSetActive).not.toHaveBeenCalled()
  })
})
