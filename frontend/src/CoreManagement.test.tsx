import { act, screen, within } from '@testing-library/react'
import { expect, it } from 'vitest'
import { button, click, expires, fixture, issue, mount, release, reply, running, setup, tick } from './fixtures'

setup()
const column = (name = 'sing-box') => within(screen.getByRole('region', { name }))
async function pick(name: string, which = 'sing-box') {
  await act(async () => column(which).getByRole('button', { name }).click())
}

it('三核分栏独立，未主动查询时仅看本地清单', async () => {
  const f = fixture()
  await mount(f, '核心管理')
  expect(column().getByText('已选 1.2.3')).toBeTruthy()
  expect(column('Xray').getByText(/暂无已安装/)).toBeTruthy()
  expect(column('mihomo').getByText(/暂无已安装/)).toBeTruthy()
  expect(f.api.CoreAvailable).not.toHaveBeenCalled()
  await pick('获取官方版本', 'Xray')
  expect(f.api.CoreAvailable).toHaveBeenCalledWith(expect.anything(), 'xray')
  expect(column('Xray').getByText('1.2.4')).toBeTruthy()
  expect(column().queryByText('1.2.4')).toBeNull()
  expect(f.api.CoreDownload).not.toHaveBeenCalled()
})

it('mihomo 从独立官方列表下载，选用时绑定自身清单修订', async () => {
  const f = fixture()
  await mount(f, '核心管理')
  await pick('获取官方版本', 'mihomo')
  await pick('下载', 'mihomo')
  await click('确认下载')
  expect(f.api.CoreDownload).toHaveBeenCalledWith(expect.anything(), 'mihomo', 'v1.2.4')
  Object.assign(f.transfer, { active: false, phase: 'done', revision: 9 })
  Object.assign(f.mihomo, { installed: [{ ...release, installedAt: '2026-03-09' }], revision: 9 })
  await tick(900)
  await pick('设为活动版本', 'mihomo')
  await click('确认选用')
  expect(f.api.CoreSetActive).toHaveBeenCalledWith(expect.anything(), 'mihomo', '1.2.4', 9)
  expect(f.api.Start).not.toHaveBeenCalled()
})

it.each(['digest_unavailable', 'version_unverified', 'unsupported_version'])('%s 明确阻断下载', async code => {
  const f = fixture()
  f.api.CoreAvailable.mockImplementation(async (r, kind) => reply(r, { kind, expiresAt: expires(), truncated: true,
    items: [{ ...release, blocked: issue(code) }] }))
  await mount(f, '核心管理')
  await pick('获取官方版本')
  expect(button('下载').disabled).toBe(true)
  expect(screen.getByText(new RegExp(code))).toBeTruthy()
  expect(screen.getByText(/仅显示部分版本/)).toBeTruthy()
})

it('候选授权超时，不能继续确认下载', async () => {
  const f = fixture()
  await mount(f, '核心管理')
  await pick('获取官方版本')
  await click('下载')
  await tick(60001)
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(button('下载').disabled).toBe(true)
  expect(f.api.CoreDownload).not.toHaveBeenCalled()
})

it('确认下载、进度节流和取消使用精确任务号，不自动选用', async () => {
  const f = fixture()
  await mount(f, '核心管理')
  await pick('获取官方版本')
  await click('下载')
  await click('取消')
  expect(f.api.CoreDownload).not.toHaveBeenCalled()
  await click('下载')
  await click('确认下载')
  expect(f.api.CoreDownload).toHaveBeenCalledWith(expect.anything(), 'sing-box', 'v1.2.4')
  expect(screen.getByText('已排队')).toBeTruthy()
  Object.assign(f.transfer, { phase: 'downloading', doneBytes: '64' })
  await tick(900)
  expect(screen.getByRole('progressbar').getAttribute('value')).toBe('64')
  expect(screen.getByText('64 B / 128 B')).toBeTruthy()
  await click('取消下载')
  expect(f.api.CoreCancel).toHaveBeenCalledWith(expect.anything(), 'job')
  expect(screen.getByText('已取消')).toBeTruthy()
  const count = f.api.CoreProgress.mock.calls.length
  await tick(4000)
  expect(f.api.CoreProgress).toHaveBeenCalledTimes(count)
  expect(f.api.CoreSetActive).not.toHaveBeenCalled()
})

it('下载任务跨页存活，但离页不轮询，返回后按最终清单展示', async () => {
  const f = fixture()
  Object.assign(f.transfer, { jobId: 'background', phase: 'installing', active: true, kind: 'sing-box' })
  await mount(f, '核心管理')
  await click('设置')
  await tick(5000)
  expect(f.api.CoreProgress).toHaveBeenCalledOnce()
  Object.assign(f.transfer, { active: false, phase: 'done', revision: 13 })
  await click('核心管理')
  expect(screen.getByText('已安装')).toBeTruthy()
  expect(f.api.CoreCancel).not.toHaveBeenCalled()
})

it('切换活动版本要求停核、审批、确认以及所选内核清单修订', async () => {
  const f = fixture()
  f.local.selected = ''
  await mount(f, '核心管理')
  await click('设为活动版本')
  expect(f.api.CoreSetActive).not.toHaveBeenCalled()
  await click('确认选用')
  expect(f.api.CoreSetActive).toHaveBeenCalledWith(expect.objectContaining({ expectedRevision: 3 }), 'sing-box', '1.2.3', 12)
  expect(f.api.Start).not.toHaveBeenCalled()
  Object.assign(f.view, running)
  await tick()
  expect(button('设为活动版本').disabled).toBe(true)
})

it('安装记录不等于验证，生产无审批不能选用', async () => {
  const f = fixture()
  f.local.selected = ''
  f.local.installed![0]!.capabilities = { verified: false, observation: false, tun: false }
  await mount(f, '核心管理')
  expect(button('设为活动版本').disabled).toBe(true)
  expect(screen.getByText('未经审批，不可运行')).toBeTruthy()
})

it('安装完成会回读对应核心清单，不回放下载或设置为活动版本', async () => {
  const f = fixture()
  Object.assign(f.transfer, { jobId: 'install', phase: 'installing', active: true, kind: 'xray', version: '1.2.4' })
  await mount(f, '核心管理')
  f.api.CoreList.mockClear()
  Object.assign(f.transfer, { active: false, phase: 'done', revision: 2 })
  f.xray.installed = [{ ...release, installedAt: '2026-03-09' }]
  await tick(900)
  expect(f.api.CoreList).toHaveBeenCalledWith(expect.anything(), 'xray')
  expect(column('Xray').getByText('1.2.4')).toBeTruthy()
  expect(f.api.CoreDownload).not.toHaveBeenCalled()
  expect(f.api.CoreSetActive).not.toHaveBeenCalled()
})

it('选版冲突只回读，不自动重试', async () => {
  const f = fixture()
  f.local.selected = ''
  f.api.CoreSetActive.mockImplementation(async r => reply(r, null, 'selection_blocked'))
  await mount(f, '核心管理')
  await click('设为活动版本')
  await click('确认选用')
  expect(screen.getByRole('alert').textContent).toContain('selection_blocked')
  expect(f.api.CoreSetActive).toHaveBeenCalledOnce()
})
