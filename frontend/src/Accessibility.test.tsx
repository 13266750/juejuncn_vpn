import { fireEvent, screen, within } from '@testing-library/react'
import { expect, it } from 'vitest'
import { button, click, fill, fixture, mount, setup } from './fixtures'
// @ts-expect-error The WebView project intentionally doesn't include Node types.
import { readFileSync } from 'node:fs'

setup()
it('十一项导航切换焦点，输入控件都有可访问名称', async () => {
  const f = fixture()
  await mount(f)
  for (const theme of ['light', 'dark', 'system']) {
    fill('外观', theme)
    expect(document.querySelector('.shell')?.getAttribute('data-theme')).toBe(theme)
  }
  const nav = within(screen.getByRole('navigation', { name: '主导航' })).getAllByRole('button')
  expect(nav).toHaveLength(11)
  for (const item of nav) {
    await click(item.textContent!)
    expect(document.activeElement).toBe(screen.getByRole('heading', { level: 1 }))
    expect(item.getAttribute('aria-current')).toBe('page')
    for (const input of document.querySelectorAll<HTMLInputElement>('input, textarea, select')) {
      expect(input.labels?.length || input.getAttribute('aria-label')).toBeTruthy()
    }
  }
})

it('确认框聚焦取消，支持 Escape、Tab 和返回原按钮', async () => {
  const f = fixture()
  await mount(f, '配置')
  const trigger = button('删除配置')
  trigger.focus()
  await click('删除配置')
  const dialog = screen.getByRole('dialog', { name: '确认删除配置' })
  const [back, confirm] = within(dialog).getAllByRole('button')
  expect(document.activeElement).toBe(back)
  expect(dialog.getAttribute('aria-modal')).toBe('true')
  expect(document.getElementById(dialog.getAttribute('aria-describedby')!)?.textContent).toContain('删除')
  if (!HTMLDialogElement.prototype.showModal) {
    fireEvent.keyDown(back!, { key: 'Tab', shiftKey: true })
    expect(document.activeElement).toBe(confirm)
    fireEvent.keyDown(confirm!, { key: 'Tab' })
    expect(document.activeElement).toBe(back)
    fireEvent.keyDown(back!, { key: 'Escape', isComposing: true })
    expect(dialog.isConnected).toBe(true)
    fireEvent.keyDown(back!, { key: 'Escape' })
  } else fireEvent(dialog, new Event('cancel', { cancelable: true }))
  expect(document.activeElement).toBe(trigger)
  expect(f.api.DeleteProfile).not.toHaveBeenCalled()
})

it('异步导入预览恢复到请求发起时的触发按钮', async () => {
  const f = fixture()
  await mount(f, '配置')
  fill('配置名称', '演示')
  fill('配置正文', 'offline-content')
  const trigger = button('预览导入')
  trigger.focus()
  f.api.PreviewImport.mockImplementation(async r => {
    trigger.blur()
    return { generation: r.generation, requestId: r.requestId, data: f.imported, issue: f.view.problem }
  })
  await click('预览导入')
  expect(document.activeElement).toBe(button('取消'))
  await click('取消')
  expect(document.activeElement).toBe(trigger)
  expect(f.api.CommitImport).not.toHaveBeenCalled()
})

it.each([
  ['路由', '路由策略'], ['测试', '节点 TCP 建连'], ['连接与流量', '当前会话'],
  ['日志', '运行事件'], ['诊断', '托管状态检查'], ['备份与恢复', '托管备份'],
])('%s 有可访问的业务标题，不主动提交操作', async (page, name) => {
  const f = fixture()
  await mount(f, page)
  expect(screen.getByRole('heading', { level: 2, name })).toBeTruthy()
  for (const fn of [f.api.SaveRoutes, f.api.StartTest, f.api.ClearLogs, f.api.ExportDiagnostics, f.api.ExportArchive,
    f.api.PreviewRestore, f.api.RestoreArchive]) expect(fn).not.toHaveBeenCalled()
})

it('430px 单栏规则覆盖核心、接入、表单及确认框，保留窄屏导航横向滚动', () => {
  const css = readFileSync('src/workspace.css', 'utf8')
  expect(css).toMatch(/max-width: 820px[^@]+managed-grid, .columns .+grid-template-columns: minmax\(0, 1fr\)/)
  expect(css).toMatch(/max-width: 480px[^@]+dialog .facts-grid, .pick-list .+minmax\(0, 1fr\)/)
  expect(css).toMatch(/max-width: 480px[^@]+flex-basis: 100%/)
  expect(css).toMatch(/max-width: 940px[^@]+nav .+overflow-x: auto/)
  expect(css).toMatch(/max-width: 730px[^@]+log-list li:last-child .+grid-template-columns: minmax\(0, 1fr\)/)
  expect(css).toMatch(/max-width: 820px[^@]+archive-grid .+grid-template-columns: minmax\(0, 1fr\)/)
})
