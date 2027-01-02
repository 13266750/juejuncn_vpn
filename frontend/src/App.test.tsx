import { act, fireEvent, screen } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { button, click, deferred, fixture, issue, mount, reply, running, setup, tick } from './fixtures'
import type { ManagedResult, PlanPreview, RuntimeView } from './managed'

setup()

describe('托管入口与生命周期', () => {
  it('首读加载、空配置与空核心均有明确引导', async () => {
    const f = fixture({ candidate: { profileId: '', groups: null, final: '' } })
    const read = deferred<ManagedResult<RuntimeView>>()
    f.api.GetSnapshot.mockReturnValueOnce(read.promise)
    f.api.Profiles.mockImplementation(async r => reply(r, null))
    f.local.installed = null
    await mount(f)
    expect(screen.getByText(/正在读取托管状态/)).toBeTruthy()
    expect(button('退出').disabled).toBe(true)
    await act(async () => read.resolve(reply({ generation: 'first', requestId: 0 }, f.view)))
    expect(button('启动').disabled).toBe(true)
    await click('前往核心管理')
    expect(screen.getByText(/仅获批的 sing-box 版本支持 TUN/)).toBeTruthy()
    expect(screen.getAllByText(/暂无已安装版本/)).toHaveLength(3)
    await click('首页')
    await click('导入或选择配置')
    expect(screen.getByText(/暂无配置/)).toBeTruthy()
    expect(f.api.CoreAvailable).not.toHaveBeenCalled()
  })

  it('mihomo 只使用本核已选版本，确认后启动并可停止', async () => {
    const f = fixture()
    await mount(f)
    fireEvent.change(screen.getByLabelText('计划内核'), { target: { value: 'mihomo' } })
    expect(button('启动').disabled).toBe(true)
    Object.assign(f.mihomo, { selected: '1.2.3', installed: f.local.installed })
    await click('核心管理')
    await click('首页')
    fireEvent.change(screen.getByLabelText('计划内核'), { target: { value: 'mihomo' } })
    f.api.PreviewApply.mockImplementationOnce(async (r, kind) => reply(r, {
      id: 'meta', revision: f.view.revision, expiresAt: new Date(Date.now() + 60000).toISOString(), kind,
      profileId: 'p', version: '1.2.3', compatible: 7, nodes: 1, rules: 0, http: 2082, socks: 2082,
      observe: false, observation: issue(''), disconnect: false, impact: '',
    }))
    f.api.Start.mockImplementationOnce(async r => {
      Object.assign(f.view, running, { kind: 'mihomo', generation: 'meta-run', http: 2082, socks: 2082 })
      return reply(r, true)
    })
    await click('启动')
    expect(f.api.PreviewApply).toHaveBeenCalledWith(expect.anything(), 'mihomo')
    expect(screen.getByRole('dialog').textContent).toContain('sing-box / Xray / mihomo')
    await click('确认启动')
    expect(f.api.Start).toHaveBeenCalledWith(expect.anything(), 'meta')
    expect(screen.getAllByText('127.0.0.1:2082')).toHaveLength(2)
    await click('停止')
    expect(f.api.Stop).toHaveBeenCalledWith(expect.objectContaining({ generation: 'meta-run' }))
  })

  it('离线不显示内部异常，重试首读成功', async () => {
    const f = fixture()
    f.api.GetSnapshot.mockRejectedValueOnce(new Error('private-marker'))
    await mount(f)
    expect(screen.getByRole('alert').textContent).toContain('无法读取桌面宿主状态')
    expect(document.body.textContent).not.toContain('private-marker')
    await click('重试')
    expect(button('启动').disabled).toBe(false)
  })

  it('首读拒绝标记错误的回执', async () => {
    const f = fixture()
    f.api.GetSnapshot.mockResolvedValueOnce(reply({ generation: 'wrong', requestId: 0 }, f.view))
    await mount(f)
    expect(screen.getByRole('alert').textContent).toContain('invalid_response')
    expect(f.api.CoreList).not.toHaveBeenCalled()
  })

  it('停核入口过期不妨碍预览，确认后按新代次刷新、停止与退出', async () => {
    const f = fixture()
    await mount(f)
    await click('启动')
    expect(f.api.Start).not.toHaveBeenCalled()
    expect(screen.getByRole('dialog').textContent).toContain('sing-box / Xray')
    await click('确认启动')
    expect(f.api.Start).toHaveBeenCalledWith(expect.objectContaining({ generation: 'first', expectedRevision: 3 }), 'apply')
    expect(screen.getAllByText('127.0.0.1:2080')).toHaveLength(2)
    expect(screen.getAllByText('节点 1')).toHaveLength(2)
    await click('刷新')
    expect(f.api.Refresh).toHaveBeenCalledWith(expect.objectContaining({ generation: 'started' }))
    await click('停止')
    expect(f.api.Stop).toHaveBeenCalledTimes(1)
    expect(screen.queryByText('127.0.0.1:2080')).toBeNull()
    await click('退出')
    expect(f.api.Exit).toHaveBeenCalledWith(expect.objectContaining({ generation: 'stopped' }))
  })

  it('预览切换展示中断风险，失败后回读回退结果', async () => {
    const f = fixture({ ...running, pending: true })
    f.api.ApplyPlan.mockImplementation(async r => { f.view.rolledBack = true; return reply(r, false, 'launch_failed') })
    await mount(f)
    await click('预览切换')
    expect(screen.getByRole('dialog').textContent).toContain('中断连接')
    await click('确认应用计划')
    expect(f.api.Start).not.toHaveBeenCalled()
    expect(f.api.ApplyPlan).toHaveBeenCalledTimes(1)
    expect(screen.getByText(/已回退到上次成功计划/)).toBeTruthy()
    expect(screen.getByText(/launch_failed/)).toBeTruthy()
  })

  it('不宣称过期入口可用，仍可复核与停止', async () => {
    const f = fixture({ ...running, stale: true })
    await mount(f)
    expect(screen.queryByText('127.0.0.1:2080')).toBeNull()
    expect(button('启动').disabled).toBe(true)
    await click('刷新')
    expect(f.api.Refresh).toHaveBeenCalledOnce()
    expect(button('停止').disabled).toBe(false)
  })

  it('在启动请求等待期间可单独取消精确操作', async () => {
    const f = fixture()
    const pending = deferred<ManagedResult<boolean>>()
    f.api.Start.mockImplementation(() => {
      Object.assign(f.view, { operationId: 'operation', operation: 'apply', phase: 'preparing' })
      return pending.promise
    })
    await mount(f)
    await click('启动')
    await click('确认启动')
    await tick()
    await click('取消等待')
    expect(f.api.CancelWait).toHaveBeenCalledWith(expect.anything(), 'operation')
    await act(async () => pending.resolve(reply(f.api.Start.mock.calls[0]![0], false, 'canceled')))
    expect(f.api.Start).toHaveBeenCalledOnce()
  })

  it.each(['busy', 'stale_generation', 'revision_conflict', 'preview_expired'])('%s 先回读，不重放操作', async code => {
    const f = fixture()
    f.api.Start.mockImplementation(async r => reply(r, false, code))
    await mount(f)
    await click('启动')
    await click('确认启动')
    expect(f.api.GetSnapshot).toHaveBeenCalledTimes(2)
    expect(screen.getByRole('alert').textContent).toContain(code)
    expect(f.api.Start).toHaveBeenCalledOnce()
    expect(screen.queryByRole('dialog')).toBeNull()
  })

  it('过期预览被撤销，不能重复消费', async () => {
    const f = fixture()
    await mount(f)
    await click('启动')
    await tick(60001)
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(f.api.CancelPreview).toHaveBeenCalledWith(expect.anything(), 'apply')
    expect(f.api.Start).not.toHaveBeenCalled()
  })

  it('离页后迟到的预览不发布并撤销授权', async () => {
    const f = fixture()
    const late = deferred<ManagedResult<PlanPreview>>()
    const original = await f.api.PreviewApply({ generation: 'first', expectedRevision: 3, requestId: 0 }, 'auto')
    f.api.PreviewApply.mockReturnValueOnce(late.promise)
    await mount(f)
    await click('启动')
    await click('设置')
    await act(async () => late.resolve({ ...original, requestId: f.api.PreviewApply.mock.calls[1]![0].requestId }))
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(f.api.CancelPreview).toHaveBeenCalledWith(expect.anything(), 'apply')
  })

  it('拒绝不匹配的请求号，不暴露回执中的字段', async () => {
    const f = fixture()
    f.api.Profiles.mockImplementation(async r => reply({ ...r, requestId: r.requestId - 1 }, [f.profile]))
    await mount(f)
    expect(screen.getByText(/invalid_response/)).toBeTruthy()
    expect(screen.queryByText('配置 1')).toBeNull()
  })

  it('写入后须等待新的目录游标，再允许读取清单与下一次提交', async () => {
    const f = fixture()
    await mount(f, '配置')
    const read = deferred<ManagedResult<RuntimeView>>()
    f.api.GetSnapshot.mockReturnValueOnce(read.promise)
    f.api.Profiles.mockClear()
    await click('选择节点')
    expect(button('选择节点').disabled).toBe(true)
    expect(f.api.Profiles).not.toHaveBeenCalled()
    await click('选择节点')
    expect(f.api.SelectNode).toHaveBeenCalledOnce()
    f.view.revision++
    await act(async () => read.resolve(reply({ generation: 'first', requestId: 0 }, f.view)))
    expect(f.api.Profiles).toHaveBeenCalledWith(expect.objectContaining({ expectedRevision: 4 }))
    expect(button('选择节点').disabled).toBe(false)
  })

  it('手动回读取代慢轮询，旧快照迟到不回退且取消其 Wails 读取', async () => {
    const f = fixture()
    await mount(f)
    const stale = deferred<ManagedResult<RuntimeView>>()
    const cancel = vi.fn()
    f.api.GetSnapshot.mockReturnValueOnce(Object.assign(stale.promise, { cancel }))
    await tick()
    Object.assign(f.view, running)
    await click('刷新')
    expect(cancel).toHaveBeenCalledOnce()
    await act(async () => stale.resolve(reply({ generation: 'first', requestId: 0 }, { ...f.view, phase: 'stopped' })))
    expect(button('预览切换').disabled).toBe(false)
  })

  it('写入传输中断只核对状态，不泄漏异常也不重试', async () => {
    const f = fixture(running)
    f.api.Stop.mockRejectedValueOnce(new Error('private-marker'))
    await mount(f)
    await click('停止')
    await tick(5000)
    expect(f.api.Stop).toHaveBeenCalledOnce()
    expect(screen.getByText(/请重试并核对操作结果/)).toBeTruthy()
    expect(document.body.textContent).not.toContain('private-marker')
  })

  it('拒绝不安全的修订，未建立游标前不派发业务请求', async () => {
    const f = fixture({ revision: Number.MAX_SAFE_INTEGER + 1 })
    await mount(f)
    expect(screen.getByRole('alert').textContent).toContain('invalid_response')
    expect(f.api.Profiles).not.toHaveBeenCalled()
    expect(f.api.CoreList).not.toHaveBeenCalled()
  })

  it('代次或修订更新后撤销旧预览，后续请求使用新游标', async () => {
    const f = fixture()
    await mount(f)
    await click('启动')
    Object.assign(f.view, { generation: 'next', revision: 4 })
    await tick()
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(f.api.CancelPreview).toHaveBeenCalledWith(expect.objectContaining({ generation: 'first' }), 'apply')
    await click('启动')
    expect(f.api.PreviewApply).toHaveBeenLastCalledWith(expect.objectContaining({ generation: 'next', expectedRevision: 4 }), 'auto')
  })

  it('隐藏时停止定时器并撤销预览，重新可见后首读', async () => {
    const f = fixture()
    const hidden = vi.spyOn(document, 'hidden', 'get').mockReturnValue(false)
    await mount(f)
    await click('启动')
    hidden.mockReturnValue(true)
    fireEvent(document, new Event('visibilitychange'))
    await tick(12000)
    expect(f.api.GetSnapshot).toHaveBeenCalledOnce()
    expect(f.api.CancelPreview).toHaveBeenCalledOnce()
    hidden.mockReturnValue(false)
    await act(async () => { fireEvent(document, new Event('visibilitychange')) })
    expect(f.api.GetSnapshot).toHaveBeenCalledTimes(2)
    expect(screen.queryByRole('dialog')).toBeNull()
  })

  it('恢复警告跨页保留，错误白名单拒绝原始提示、编号和未知分类', async () => {
    const marker = 'private-marker'
    const f = fixture({ recovery: { ...issue('proxy_recovery_required'), hint: marker, detail: marker },
      problem: issue(marker), version: marker, kind: marker })
    f.profile.label = marker
    await mount(f)
    expect(document.body.textContent).not.toContain(marker)
    expect(button('启动').disabled).toBe(true)
    await click('配置')
    expect(button('预览导入').disabled).toBe(true)
    expect(screen.getByText(/恢复未完成/)).toBeTruthy()
    expect(document.body.textContent).not.toContain(marker)
  })
})
