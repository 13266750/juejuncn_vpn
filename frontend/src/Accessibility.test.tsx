import { fireEvent, screen, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { archiveFixture, openBackup } from './archiveFixtures'
import { button, change, click, fill, fixture, mount, problem, reply, sample, setup, tick } from './fixtures'

setup()

function checkDialog(name: string) {
  const dialog = screen.getByRole('dialog', { name })
  expect(dialog.getAttribute('aria-modal')).toBe('true')
  expect(document.getElementById(dialog.getAttribute('aria-describedby')!)?.textContent).toBeTruthy()
  const [back, action] = within(dialog).getAllByRole('button')
  expect(back?.textContent).toBe('取消')
  expect(document.activeElement).toBe(back)
  if (typeof HTMLDialogElement.prototype.showModal !== 'function') {
    fireEvent.keyDown(back!, { key: 'Tab', shiftKey: true })
    expect(document.activeElement).toBe(action)
    fireEvent.keyDown(action!, { key: 'Tab' })
    expect(document.activeElement).toBe(back)
    fireEvent.keyDown(back!, { key: 'Escape', isComposing: true })
    expect(dialog.isConnected).toBe(true)
    fireEvent.keyDown(back!, { key: 'Escape' })
  } else {
    // Native WebViews send cancel on Escape. DOM tests cannot drive the OS.
    fireEvent(dialog, new Event('cancel', { cancelable: true }))
  }
  expect(screen.queryByRole('dialog')).toBeNull()
}

describe('键盘、名称与状态播报', () => {
  it('确认备份时聚焦取消，撤回后返回原按钮，不创建文件', async () => {
    const f = archiveFixture()
    await openBackup(f)
    fireEvent.click(screen.getByLabelText('备份 分组与配置'))
    const trigger = button('保存备份')
    trigger.focus()
    await click('保存备份')
    checkDialog('确认备份范围')
    expect(document.activeElement).toBe(trigger)
    expect(f.api.CreateBackup).not.toHaveBeenCalled()
  })

  it('删除确认复用取消路径，预览后撤回不会提交第二次', async () => {
    const f = fixture()
    f.api.DeleteGroup.mockImplementation(async (g, q) => reply(g, q, change({ impact: {
      generation: g, deleteGroup: true, groupId: 0, profileIds: [0], routeId: -1, importRoute: false,
      runningId: -1, stopsRunning: false, mayAffectRoutes: false,
    } }), problem('confirmation_required')))
    await mount(f)
    await click('订阅与分组')
    const trigger = button('删除 示例普通组')
    trigger.focus()
    await click('删除 示例普通组')
    checkDialog('确认删除组及其配置')
    expect(document.activeElement).toBe(trigger)
    expect(f.api.DeleteGroup).toHaveBeenCalledTimes(1)
  })

  it('原生 cancel 事件撤回保留记录退出，焦点回到触发按钮', async () => {
    const f = fixture()
    f.desktop.proxyWarning = { ...problem('restore_failed'), confirmExit: true }
    await mount(f)
    const trigger = button('保留记录并退出')
    trigger.focus()
    await click('保留记录并退出')
    const dialog = screen.getByRole('dialog', { name: '代理尚未恢复' })
    const cancellation = new Event('cancel', { cancelable: true })
    fireEvent(dialog, cancellation)
    expect(cancellation.defaultPrevented).toBe(true)
    expect(dialog.isConnected).toBe(false)
    expect(document.activeElement).toBe(trigger)
    expect(f.api.ProxyConfirmExit).not.toHaveBeenCalled()
    expect(f.api.Exit).not.toHaveBeenCalled()
  })

  it('切页焦点、控件名称、三种外观、中文搜索和速率所在区域', async () => {
    const f = archiveFixture()
    f.business.sample = sample()
    await mount(f)
    for (const theme of ['dark', 'light', 'system']) {
      fill('外观', theme)
      expect(document.querySelector('.shell')?.getAttribute('data-theme')).toBe(theme)
    }
    const nav = within(screen.getByRole('navigation', { name: '主导航' }))
    const links = nav.getAllByRole('button')
    expect(links).toHaveLength(10)
    for (const link of links) {
      const name = link.textContent!
      await click(name)
      expect(link.getAttribute('aria-current')).toBe('page')
      expect(document.activeElement).toBe(screen.getByRole('heading', { level: 1 }))
      for (const input of document.querySelectorAll<HTMLInputElement>('input, select, textarea')) {
        expect(input.labels?.length || input.getAttribute('aria-label')).toBeTruthy()
      }
      if (name === '配置') {
        fill('搜索名称', '示例甲')
        expect(button(/示例甲/)).toBeTruthy()
        expect(screen.queryByRole('button', { name: /示例乙/ })).toBeNull()
      }
      if (name === '连接与流量') {
        f.business.sample = sample({ atSec: 101 })
        f.business.sample.live!.proxy = { upBytesPerSec: 77, downBytesPerSec: 0 }
        await tick()
        expect(screen.getByText('77 B/s').closest('[aria-live], [role="status"], [role="alert"]')).toBeNull()
      }
    }
  })
})
