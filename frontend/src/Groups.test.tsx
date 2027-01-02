import { act, fireEvent, screen } from '@testing-library/react'
import { expect, it } from 'vitest'
import { button, click, deferred, fill, fixture, issue, mount, reply, setup, tick } from './fixtures'
import type { ManagedResult, NodeView } from './managed'

setup()
const paste = () => {
  fill('配置名称', '演示')
  fill('配置正文', 'offline-content')
}

it.each(['links', 'clash', 'sing-box', 'xray'])('%s 明确格式，正文与名称仅传给预览', async format => {
  const f = fixture()
  f.profile.sourceIds = []
  if (['sing-box', 'xray'].includes(format)) f.profile.formatLock = format
  await mount(f, '配置')
  fill('来源格式', format)
  paste()
  await click('预览导入')
  expect(f.api.PreviewImport).toHaveBeenCalledWith(expect.anything(), [{
    format, name: '演示', text: 'offline-content', subscription: '', updateProfile: '', validOnly: false, nodesOnly: false,
  }])
  expect(screen.queryByDisplayValue('offline-content')).toBeNull()
  expect(screen.queryByDisplayValue('演示')).toBeNull()
  expect(screen.getByRole('dialog').textContent).toContain('新增 2')
  expect(screen.getByRole('dialog').textContent).toContain('移除 1')
  if (format === 'xray') expect(screen.getByRole('dialog').textContent).toContain('格式锁定 Xray')
  expect(f.api.CommitImport).not.toHaveBeenCalled()
  await click('确认导入')
  expect(f.api.CommitImport).toHaveBeenCalledWith(expect.anything(), 'import')
  expect(f.api.Start).not.toHaveBeenCalled()
  expect(JSON.stringify(localStorage)).not.toContain('offline-content')
})

it('仅保留有效节点时在确认框中列出逐项拒绝原因', async () => {
  const f = fixture()
  f.imported.changes![0]!.unsupported = 1
  f.imported.changes![0]!.rejected = [
    { index: 3, protocol: 'ssr', transport: 'tcp', field: 'protocol', reason: '内核不支持该协议或类型。' },
  ]
  await mount(f, '配置')
  paste()
  fireEvent.click(screen.getByLabelText('仅保留有效节点'))
  await click('预览导入')
  expect(screen.getByRole('dialog').textContent).toMatch(/不支持 1.*第 3 条.*ssr.*tcp.*protocol.*内核不支持/)
  expect(f.api.CommitImport).not.toHaveBeenCalled()
})

it('原生格式锁限制偏好，覆盖一次性配置必须显式指定', async () => {
  const f = fixture()
  Object.assign(f.profile, { sourceIds: null, formatLock: 'sing-box' })
  await mount(f, '配置')
  expect((screen.getByLabelText('内核偏好') as HTMLSelectElement).options[2]?.disabled).toBe(true)
  fill('保存目标', '0')
  fill('来源格式', 'sing-box')
  fill('配置正文', 'offline-content')
  await click('预览覆盖')
  expect(f.api.PreviewImport.mock.calls[0]?.[1]?.[0]?.updateProfile).toBe('p')
  await click('取消')
  expect(f.api.CommitImport).not.toHaveBeenCalled()
  expect(f.api.CancelPreview).toHaveBeenCalledWith(expect.anything(), 'import')
})

it('只填订阅地址可预览，提交后清空，确认只传预览编号', async () => {
  const f = fixture()
  await mount(f, '配置')
  fill('导入方式', 'subscription')
  expect((screen.getByLabelText('配置名称') as HTMLInputElement).required).toBe(false)
  expect((screen.getByLabelText('配置正文') as HTMLTextAreaElement).required).toBe(false)
  const address = 'https://subscription.invalid/'
  fill('HTTPS 订阅地址', address)
  expect(f.api.PreviewImport).not.toHaveBeenCalled()
  await click('预览导入')
  expect(f.api.PreviewImport.mock.calls[0]?.[1]?.[0]).toMatchObject({ subscription: address, text: '', name: '' })
  expect(screen.queryByDisplayValue(address)).toBeNull()
  expect(f.api.CommitImport).not.toHaveBeenCalled()
  await click('确认导入')
  expect(f.api.CommitImport).toHaveBeenCalledWith(expect.anything(), 'import')
  expect(f.api.Start).not.toHaveBeenCalled()
})

it('链接在输入、预览、保存结果及订阅页完整可见，离页清除', async () => {
  const f = fixture()
  const address = 'https://fixture.invalid/offline?a=1&b=2'
  const link = 'trojan://fixture@offline.invalid:443?security=tls#demo'
  let saved = false
  f.api.CatalogLinks.mockImplementation(async (r, profile, preview) =>
    reply(r, preview || saved ? { s: address, n1: profile ? link : '' } : {}))
  await mount(f, '配置')
  fill('导入方式', 'subscription')
  fill('HTTPS 订阅地址', address)
  fill('配置正文', link)
  for (const value of [address, link]) {
    expect(screen.getByDisplayValue(value).tagName).toBe('TEXTAREA')
    expect(screen.getByDisplayValue(value).classList.contains('private-body')).toBe(false)
  }
  await click('预览导入')
  expect(f.api.CatalogLinks).toHaveBeenCalledWith(expect.anything(), 'p', 'import')
  for (const value of [address, link]) expect(screen.getByRole('dialog').textContent).toContain(value)
  saved = true
  await click('确认导入')
  for (const value of [address, link]) expect(screen.getByText(value).tagName).toBe('CODE')
  await click('订阅与分组')
  for (const value of [address, link]) expect(screen.getByText(value).tagName).toBe('CODE')
  await click('首页')
  for (const value of [address, link]) expect(document.body.textContent).not.toContain(value)
})

it.each([403, 404, 500])('订阅失败短原因显示数字 HTTP %i，忽略远端文本', async status => {
  const f = fixture()
  f.api.PreviewImport.mockImplementation(async r => ({
    ...reply(r, null), issue: { ...issue('source_status'), status, hint: 'unsafe-hint', detail: 'unsafe-detail' },
  }))
  await mount(f, '配置')
  fill('导入方式', 'subscription')
  fill('HTTPS 订阅地址', 'https://fixture.invalid/offline')
  await click('预览导入')
  expect(screen.getByRole('alert').textContent).toContain('source_status · HTTP ' + status)
  expect(document.body.textContent).not.toMatch(/unsafe-|fixture\.invalid/)
  expect(f.api.CommitImport).not.toHaveBeenCalled()
})

it('获取订阅失败只显示固定原因，不回显输入', async () => {
  const f = fixture()
  f.api.PreviewImport.mockImplementation(async r => reply(r, null, 'source_tls'))
  await mount(f, '配置')
  fill('导入方式', 'subscription')
  fill('HTTPS 订阅地址', 'https://subscription.invalid/')
  await click('预览导入')
  expect(document.body.textContent).toContain('证书验证失败。 · source_tls')
  expect(document.body.textContent).not.toContain('subscription.invalid')
  expect(screen.queryByRole('dialog')).toBeNull()
})

it('订阅也可手动粘贴正文，只提交给预览，取消或离页清空', async () => {
  const f = fixture()
  await mount(f, '配置')
  fill('导入方式', 'subscription')
  paste()
  fill('HTTPS 订阅地址', 'http://example.invalid/list')
  await click('预览导入')
  expect(f.api.PreviewImport).not.toHaveBeenCalled()
  fill('HTTPS 订阅地址', 'https://example.invalid/list')
  fill('配置正文', 'https://example.invalid/list')
  await click('预览导入')
  expect(f.api.PreviewImport).not.toHaveBeenCalled()
  fill('配置正文', 'offline-content')
  await click('预览导入')
  expect(f.api.PreviewImport.mock.calls[0]?.[1]?.[0]?.subscription).toBe('https://example.invalid/list')
  expect(screen.queryByDisplayValue('https://example.invalid/list')).toBeNull()
  await click('取消')
  paste()
  await click('首页')
  await click('配置')
  expect(screen.queryByDisplayValue('offline-content')).toBeNull()
  expect(f.api.CommitImport).not.toHaveBeenCalled()
})

it('失败预览仍显示差异和本地错误，不提供提交按钮或展示原始详情', async () => {
  const f = fixture()
  f.imported.changes![0]!.unsupported = 3
  f.imported.changes![0]!.rejected = [
    { index: 1, protocol: 'trojan', transport: 'grpc', field: 'insecure', reason: '禁止跳过证书校验。' },
    { index: 2, protocol: 'shadowsocks-2022', transport: 'tcp', field: 'password', reason: '密钥长度无效。' },
    { index: 4, protocol: 'tuic', transport: 'udp', field: 'uuid', reason: '缺少有效的 UUID。' },
  ]
  f.api.PreviewImport.mockImplementation(async r => ({ ...reply(r, f.imported),
    issue: { ...issue('unsupported_field'), hint: 'offline-content', detail: 'offline-content' } }))
  await mount(f, '配置')
  paste()
  await click('预览导入')
  expect(screen.getByText('不支持 3')).toBeTruthy()
  const errors = screen.getByRole('list', { name: '被拒节点' })
  expect(errors.children).toHaveLength(3)
  expect(errors.children[0]?.textContent).toMatch(/第 1 条.*trojan.*grpc.*insecure.*禁止跳过证书校验/)
  expect(errors.children[1]?.textContent).toMatch(/第 2 条.*shadowsocks-2022.*tcp.*password.*密钥长度/)
  expect(errors.children[2]?.textContent).toMatch(/第 4 条.*tuic.*udp.*uuid.*缺少有效/)
  expect(document.body.textContent).toContain('unsupported_field')
  expect(document.body.textContent).not.toContain('offline-content')
  expect(screen.queryByRole('dialog')).toBeNull()
})

it('按组内节点 ID 保存候选，兼容能力和选择分离', async () => {
  const f = fixture()
  await mount(f, '配置')
  expect(screen.getByText('sing-box / Xray')).toBeTruthy()
  fill(/单选成员/, '1')
  await click('选择节点')
  expect(f.api.SelectNode).toHaveBeenCalledWith(expect.anything(), 'p', 'g', 'n2')
  expect(f.api.ApplyPlan).not.toHaveBeenCalled()
  expect(screen.getByText(/已保存候选/)).toBeTruthy()
  fill('搜索编号或协议', 'vmess')
  expect(screen.queryByText('hysteria2')).toBeNull()
})

it('只选配置、修改偏好与确认删除均使用配置 ID', async () => {
  const f = fixture()
  f.profile.selected = false
  await mount(f, '配置')
  await click('选择配置')
  expect(f.api.SelectNode).toHaveBeenCalledWith(expect.anything(), 'p', '', '')
  fill('内核偏好', 'xray')
  fill(/新名称/, '演示')
  await click('保存配置偏好')
  expect(f.api.SaveProfile).toHaveBeenCalledWith(expect.anything(), 'p', '演示', 'xray')
  await click('删除配置')
  await click('确认删除')
  expect(f.api.DeleteProfile).toHaveBeenCalledWith(expect.anything(), 'p')
})

it('多来源完整更新、撤回保留旧版、确认只消费更新授权', async () => {
  const f = fixture()
  f.sources.push({ ...f.sources[0]!, id: 't', label: '来源 2', kind: 'clash' })
  f.profile.sourceIds = ['s', 't']
  await mount(f, '订阅与分组')
  fill(/来源 1 .*正文/, 'first-body')
  await click('预览更新')
  expect(f.api.PreviewUpdate).not.toHaveBeenCalled()
  fill(/来源 2 .*正文/, 'second-body')
  await click('预览更新')
  expect(f.api.PreviewUpdate).toHaveBeenCalledWith(expect.anything(), 'p', { s: 'first-body', t: 'second-body' })
  await click('取消')
  expect(f.api.CommitUpdate).not.toHaveBeenCalled()
  expect(screen.queryByDisplayValue('first-body')).toBeNull()
  fill(/来源 1 .*正文/, 'new')
  fill(/来源 2 .*正文/, 'newer')
  await click('预览更新')
  await click('确认更新')
  expect(f.api.CommitUpdate).toHaveBeenCalledWith(expect.anything(), 'update')
  expect(f.api.CommitImport).not.toHaveBeenCalled()
})

it('更新解析失败保留旧版本并指出失效引用', async () => {
  const f = fixture()
  f.api.PreviewUpdate.mockImplementation(async r => reply(r, null, 'invalid_reference'))
  await mount(f, '订阅与分组')
  fill(/来源 1 .*正文/, 'new')
  await click('预览更新')
  expect(screen.getByRole('alert').textContent).toContain('引用已失效')
  expect(f.api.CommitUpdate).not.toHaveBeenCalled()
  expect(f.api.RemoveSource).not.toHaveBeenCalled()
})

it('被引用来源不可删除，解除引用后需确认', async () => {
  const f = fixture()
  await mount(f, '订阅与分组')
  expect(button('删除来源').disabled).toBe(true)
  f.sources[0]!.profileIds = null
  f.profile.sourceIds = []
  await click('刷新')
  await click('删除来源')
  await click('取消')
  expect(f.api.RemoveSource).not.toHaveBeenCalled()
  await click('删除来源')
  await click('确认删除')
  expect(f.api.RemoveSource).toHaveBeenCalledWith(expect.anything(), 's')
})

it('新建与编辑静态单选组，默认成员必须属于成员列表', async () => {
  const f = fixture()
  await mount(f, '订阅与分组')
  expect(button('保存分组').disabled).toBe(true)
  fireEvent.click(screen.getByRole('checkbox', { name: /节点 1/ }))
  fireEvent.click(screen.getByRole('checkbox', { name: /节点 2/ }))
  fill('默认成员', '1')
  await click('保存分组')
  expect(f.api.SaveGroup).toHaveBeenCalledWith(expect.anything(),
    { profileId: 'p', id: '', name: '', members: ['n1', 'n2'], selected: 'n2' })
  fill('编辑目标', '0')
  fireEvent.click(screen.getByRole('checkbox', { name: /节点 1/ }))
  await click('保存分组')
  expect(f.api.SaveGroup).toHaveBeenLastCalledWith(expect.anything(), expect.objectContaining({ id: 'g', members: ['n2'], selected: 'n2' }))
})

it('成员引用失效时不发送选择请求', async () => {
  const f = fixture()
  f.group.members = ['lost']
  await mount(f, '订阅与分组')
  expect(button('选择节点').disabled).toBe(true)
  expect(screen.getByRole('alert').textContent).toContain('失效引用')
  expect(f.api.SelectNode).not.toHaveBeenCalled()
})

it('同代次新修订取代慢节点查询，忽略迟到结果', async () => {
  const f = fixture()
  const late = deferred<ManagedResult<NodeView[] | null>>()
  await mount(f)
  f.api.Nodes.mockClear().mockReturnValueOnce(late.promise)
  await click('配置')
  f.view.revision++
  await tick()
  expect(screen.getByText('节点 1')).toBeTruthy()
  await act(async () => late.resolve(reply(f.api.Nodes.mock.calls[0]![0], [])))
  expect(screen.getByText('节点 1')).toBeTruthy()
  expect(f.api.Nodes.mock.calls[1]![0].expectedRevision).toBe(4)
})
