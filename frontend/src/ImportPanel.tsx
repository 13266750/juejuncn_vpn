import { useState, type FormEvent } from 'react'
import { ClipboardPaste } from 'lucide-react'
import { compatible, core, localName, privateInput, protocol, type ImportDelta, type ImportInput,
  type ImportPreview, type ProfileView, type SourceView } from './managed'
import { usePreview, useQuery, type Model } from './useManaged'
import { Confirm, Facts, Notice } from './common'

const formats = [['links', '分享链接'], ['clash', 'Clash YAML'], ['sing-box', 'sing-box JSON'], ['xray', 'Xray JSON']] as const
export const formatName = (k: string) => formats.find(([key]) => key === k)?.[1] ?? '格式待核对'
export const formatLock = (k: string) => k === 'auto' ? '无格式锁' : '格式锁定 ' + core(k)
export const candidateNote = '已保存候选，请在首页预览并应用。'

export function LinkText({ value }: { value?: string }) {
  return value ? <code className="display-link" dir="ltr">{value}</code> : null
}

export function ProfileLinks({ m, profile, nodes, preview = '', showSources = true }: {
  m: Model; profile: ProfileView; nodes: ImportPreview['nodes']; preview?: string; showSources?: boolean
}) {
  const links = useQuery(m, (a, r) => a.CatalogLinks(r, profile.id, preview), { key: profile.id + ':' + preview })
  if (links.error) return <Notice code={links.error} />
  if (links.loading) return <p>正在读取链接…</p>
  const sources = showSources ? profile.sourceIds?.filter(id => links.data?.[id]) : []
  const shared = nodes?.filter(n => links.data?.[n.id])
  if (!sources?.length && !shared?.length) return null
  return <div className="scope stack" aria-label="订阅与分享链接">
    {sources?.map(id => <div key={id}>订阅地址<LinkText value={links.data?.[id]} /></div>)}
    {shared?.map(n => <div key={n.id}>{localName(n.label, '节点')} · 分享链接<LinkText value={links.data?.[n.id]} /></div>)}
  </div>
}

function Changes({ items }: { items: ImportDelta[] }) {
  return <div className="stack">{items.map((d, i) => <div key={i}>
    <div className="counts">
      {items.length > 1 && <strong>第 {i + 1} 份</strong>}
      <span>新增 {d.added}</span><span>保留 {d.kept}</span><span>移除 {d.removed}</span><span>重复 {d.duplicates}</span>
      <span className={d.unsupported ? 'field-error' : ''}>不支持 {d.unsupported}</span>
      <span className={d.invalidReferences ? 'field-error' : ''}>失效引用 {d.invalidReferences}</span>
    </div>
    {!!d.rejected?.length && <ul className="scope import-errors" aria-label="被拒节点" tabIndex={0}>
      {d.rejected.map(row => <li key={row.index}>
        <strong>第 {row.index} 条 · {row.protocol} / {row.transport}</strong> · <code>{row.field}</code>　{row.reason}
      </li>)}
    </ul>}
  </div>)}</div>
}

function validate(text: string) {
  if (!text.trim() || /^https?:\/\/\S+$/i.test(text.trim())) return '请粘贴实际正文，不能仅填写网址。'
  if (new TextEncoder().encode(text).length > 8 * 1024 * 1024) return '每份正文请限制在 8 MiB 以内。'
  return ''
}
function isSubscription(value: string) {
  try {
    const u = new URL(value)
    return u.protocol === 'https:' && !u.username && !u.password && !u.hash
  } catch { return false }
}

type Update = { profile: ProfileView; sources: SourceView[] }
type Props = { m: Model; profiles?: ProfileView[]; update?: Update }
export function ImportPanel({ m, profiles, update }: Props) {
  const [subscription, subscribe] = useState(false)
  const [format, selectFormat] = useState('links')
  const [replace, replaceAt] = useState(-1)
  const [error, invalid] = useState('')
  const [changes, show] = useState<ImportDelta[]>([])
  const { plan, clear, preview, accept, opener } = usePreview<ImportPreview>(m)
  const once = profiles?.filter(p => !p.sourceIds?.length) ?? []
  const target = once[replace]
  const missing = update?.profile.sourceIds?.some(id => !update.sources.some(s => s.id === id))
  const verb = update ? '更新' : target ? '覆盖' : '导入'
  function reset() {
    invalid('')
    show([])
    clear()
  }
  async function submit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault()
    reset()
    if (m.disabled || missing) return
    const form = e.currentTarget
    const fields = new FormData(form)
    const value = (key: string) => String(fields.get(key) ?? '')
    const ids = update?.profile.sourceIds ?? []
    const contents = update ? ids.map((_, i) => value('body' + i)) : [value('body0')]
    const fetchBody = subscription && !contents[0]?.trim()
    const error = fetchBody ? '' : contents.map(validate).find(Boolean)
    if (error) return invalid(error)
    const input: ImportInput = {
      format, name: value('name').trim(), text: fetchBody ? '' : contents[0]!, subscription: value('address').trim(),
      nodesOnly: fields.has('nodesOnly'), validOnly: fields.has('validOnly'), updateProfile: target?.id ?? '',
    }
    if (!update) {
      if (!subscription && !target && !input.name) return invalid('请填写配置名称。')
      if (subscription && !isSubscription(input.subscription)) return invalid('请使用不含用户信息和片段的 HTTPS 订阅地址。')
    }
    // Clear raw input. Only validated links are read back for display.
    form.reset()
    const partial = await preview((a, r) => update
      ? a.PreviewUpdate(r, update.profile.id, Object.fromEntries(ids.map((id, i) => [id, contents[i]!])))
      : a.PreviewImport(r, [input]))
    if (partial?.changes) show(partial.changes)
  }
  return <section className="panel block" aria-label={update ? '订阅更新' : '导入配置'}>
    <h2><ClipboardPaste aria-hidden />{update ? '更新订阅内容' : '导入配置'}</h2>
    <p>{update ? '请逐份粘贴此配置全部来源的最新正文，不会联网拉取。取消或预览失败会保留旧版本。'
      : subscription ? '只需填写可信的 HTTPS 订阅地址，点击「预览导入」获取正文。确认导入后才保存到本机。'
      : '仅粘贴可信内容。名称和正文随预览一次提交，确认时只使用预览编号。'}</p>
    <p>订阅地址和分享链接会以明文显示并保存在本机，可能包含访问凭据。请勿公开截图。</p>
    <form className="stack" autoComplete="off" onSubmit={submit} onReset={reset}>
      {!update && <>
        <div className="fields">
          <label className="field">导入方式<select value={subscription ? 'subscription' : 'once'}
            onChange={e => { subscribe(e.target.value === 'subscription'); replaceAt(-1); e.target.form?.reset() }}>
            <option value="once">一次性导入</option><option value="subscription">保存订阅</option></select></label>
          <label className="field">来源格式<select value={format} onChange={e => selectFormat(e.target.value)}>
            {formats.map(([k, label]) => <option key={k} value={k}>{label}</option>)}</select></label>
          {!subscription && once.length > 0 && <label className="field">保存目标<select value={replace}
            onChange={e => replaceAt(Number(e.target.value))}><option value={-1}>新建配置</option>
            {once.map((p, i) => <option key={p.id} value={i}>覆盖 {localName(p.label, '配置')}</option>)}</select></label>}
          {!target && <label className="field">配置名称<input name="name" required={!subscription} placeholder={subscription ? '选填' : undefined} maxLength={128} {...privateInput} /></label>}
        </div>
        {target && <p>仅可覆盖同格式的一次性配置，沿用已有名称。</p>}
        {subscription && <><label className="field">HTTPS 订阅地址<textarea className="link-input" rows={2} name="address" required {...privateInput} /></label>
          <p>正文选填。留空时将直连订阅服务器，服务器可见当前公网地址。已粘贴正文时不会联网。不会自动更新。</p></>}
        {format === 'links' || format === 'clash' ? <div className="row">
          <label className="choice"><input type="checkbox" name="validOnly" />仅保留有效节点</label>
          {format === 'clash' && !target && <label className="choice"><input type="checkbox" name="nodesOnly" />仅导入节点，忽略原分组和规则</label>}
        </div> : <p>{formatLock(format)}，不支持跨内核转换或任意原生字段。</p>}
      </>}
      {missing && <div role="alert">来源引用已失效，请检查配置。</div>}
      {(update ? update.profile.sourceIds ?? [] : ['']).map((id, i) => {
        const src = update?.sources.find(s => s.id === id)
        return <label className="field" key={i}>{src ? localName(src.label, '来源') + ' · ' + formatName(src.kind) + ' 正文' : '配置正文'}
          <textarea name={'body' + i} className={(src?.kind ?? format) === 'links' ? 'link-input' : 'private-body'} required={!subscription} rows={4} {...privateInput}
            placeholder={subscription ? '选填，留空时按订阅地址获取' : '粘贴后可预览，提交后正文将清空'} /></label>
      })}
      {error && <span role="alert" className="field-error">{error}</span>}
      {changes.length > 0 && <Changes items={changes} />}
      <div className="row"><button className="primary" disabled={m.disabled || missing}>预览{verb}</button>
        <button type="reset">清空输入</button></div>
    </form>
    {plan && <Confirm opener={opener} title={verb + '预览'} action={'确认' + verb} cancel={clear} disabled={m.disabled}
      accept={() => accept(id => m.run(verb, (a, r) => update ? a.CommitUpdate(r, id) : a.CommitImport(r, id),
        plan.profile.selected ? candidateNote : '已保存配置。请在配置页选择候选。'))}>
      <strong>{formatLock(plan.profile.formatLock)} · {plan.profile.sourceIds?.length ? '订阅来源' : '一次性配置'}</strong>
      <Facts rows={[['节点', plan.profile.nodes], ['分组', plan.profile.groups], ['规则', plan.profile.rules]]} />
      <Changes items={plan.changes ?? []} />
      <ProfileLinks m={m} profile={plan.profile} nodes={plan.nodes} preview={plan.id} />
      <div className="scope">{plan.nodes?.map(n => <span key={n.id}>{localName(n.label, '节点')} · {protocol(n.protocol)} · {compatible(n.engines)}</span>)}</div>
      <p>使用系统 DNS，域名可能由本机解析。{update || target ? '确认后将替换旧内容，取消则保留。' : '仅保存，不自动启动。'}</p>
    </Confirm>}
  </section>
}
