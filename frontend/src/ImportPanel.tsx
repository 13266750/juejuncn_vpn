import { useLayoutEffect, useRef, useState, type FormEvent } from 'react'
import { ArrowDownToLine, ClipboardPaste, FolderPlus, Rss } from 'lucide-react'
import type { Ready } from './useBusiness'
import { updateKey, type Changes } from './useChanges'

const intents = [
  ['subscription', '持续订阅', Rss], ['download', '一次性下载', ArrowDownToLine], ['paste', '粘贴文本', ClipboardPaste],
] as const
export type Intent = typeof intents[number][0]
type Props = {
  model: Ready; actions: Changes; intent: Intent; switchTo: (intent: Intent) => void; openGroup: (id: number) => void
}
const privateField = { autoComplete: 'off', spellCheck: false, autoCorrect: 'off', autoCapitalize: 'none' } as const

function TargetGroup({ model, actions }: Pick<Props, 'model' | 'actions'>) {
  const [adding, setAdding] = useState(false)
  const name = useRef<HTMLInputElement>(null)
  function create(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const value = name.current?.value.trim()
    if (!value || !model.writable || actions.busy('ordinary')) return
    event.currentTarget.reset()
    void actions.run('ordinary', (g, q) => model.session.api.AddGroup(g, q, { name: value }))
      .then(result => { if (result?.data?.created) setAdding(false) })
  }
  return adding ? <form className="row" onSubmit={create} autoComplete="off">
    <label className="field">普通组名称<input required ref={name} {...privateField} /></label>
    <button disabled={!model.writable || actions.busy('ordinary')}>创建普通组</button>
    <button type="button" onClick={() => setAdding(false)}>取消</button>
  </form> : <div><button className="link" onClick={() => setAdding(true)}><FolderPlus />新建普通组</button></div>
}

function Subscription({ model, actions, openGroup }: Pick<Props, 'model' | 'actions' | 'openGroup'>) {
  const active = useRef(false)
  useLayoutEffect(() => {
    active.current = true
    return () => { active.current = false }
  }, [])
  const name = useRef<HTMLInputElement>(null)
  const url = useRef<HTMLInputElement>(null)
  const auto = useRef<HTMLInputElement>(null)
  const now = useRef<HTMLInputElement>(null)
  const routes = useRef<HTMLInputElement>(null)
  const [invalid, setInvalid] = useState(false)
  const { retryGroup, busy } = actions
  const retained = retryGroup && model.view.groups?.find(g => g.id === retryGroup.id)
  if (retryGroup) return <div className="stack">
    <strong>订阅组已保留 · {retryGroup.name} #{retryGroup.id}</strong>
    <p>首次拉取未完成。重试只更新原组，无需重新填写地址。</p>
    <div className="row">
      <button className="primary" disabled={!model.writable || busy(updateKey(retryGroup.id)) ||
        !!retained && (retained.archived || !retained.subscription)} onClick={() => actions.update(retryGroup.id)}>重试更新</button>
      <button disabled={busy(updateKey(retryGroup.id))} onClick={actions.startAnother}>添加其他订阅</button>
    </div>
  </div>
  function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!model.writable || busy('create')) return
    const input = { name: name.current!.value.trim(), url: url.current!.value.trim(),
      autoUpdate: auto.current!.checked, update: now.current!.checked, importRoute: routes.current!.checked }
    event.currentTarget.reset()
    setInvalid(!input.name || !input.url)
    if (!input.name || !input.url) return
    void actions.run('create', (g, q) => model.session.api.AddGroup(g, q, input))
      .then(result => {
        const data = result?.data
        if (!active.current || result?.issue.code || !data?.created || !data.group || data.readback.code) return
        if (data.updates?.some(u => u.issue.code || u.state === 'queued' || u.state === 'failed')) return
        openGroup(data.group.id)
      })
  }
  return <form className="stack" autoComplete="off" onSubmit={save}>
    <p>上游会保存订阅地址。立即拉取会向服务商发起请求，自动更新的实际周期由上游全局设置决定。</p>
    <div className="fields">
      <label className="field">订阅名称<input ref={name} required {...privateField} /></label>
      <label className="field grow">订阅地址<input ref={url} type="text" inputMode="url" required {...privateField} /></label>
    </div>
    <div className="row">
      <label className="choice"><input type="checkbox" ref={now} defaultChecked />立即拉取</label>
      <label className="choice"><input type="checkbox" ref={auto} defaultChecked />参加自动更新</label>
      <label className="choice"><input type="checkbox" ref={routes} />导入路由（更新时可能替换规则）</label>
    </div>
    {invalid && <p role="alert">请填写名称和地址，不能仅含空格。</p>}
    <div><button className="primary" disabled={!model.writable || busy('create')}>保存订阅</button></div>
  </form>
}

function ImportOnce({ model, actions, intent }: Pick<Props, 'model' | 'actions' | 'intent'>) {
  const { groups } = model.view
  const targets = groups?.filter(g => !g.subscription && !g.archived)
  const [selected, select] = useState('')
  const [invalid, setInvalid] = useState(false)
  const url = useRef<HTMLInputElement>(null)
  const text = useRef<HTMLTextAreaElement>(null)
  const paste = intent === 'paste'
  const target = targets?.find(g => String(g.id) === selected)
  function send(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!model.writable || actions.busy('import') || !target) return
    // No React state, form names, history, or storage for either payload.
    const field = paste ? text.current! : url.current!
    const source = field.value
    field.value = ''
    setInvalid(!source.trim())
    if (!source.trim()) return
    const input = paste ? { groupId: target.id, text: source } : { groupId: target.id, url: source.trim() }
    void actions.run('import', (g, q) => model.session.api.ImportProfiles(g, q, input))
  }
  return <>
    <p>{paste ? '仅导入这一次，由上游解析粘贴内容。' : '由上游向服务商下载一次，不保存为订阅。'}输入不进历史，提交后立即清空。</p>
    {targets?.length ? <form className="stack" autoComplete="off" onSubmit={send}>
      <label className="field">目标普通组<select required value={target?.id ?? ''} onChange={e => select(e.target.value)}>
        <option value="">请选择未归档的普通组</option>
        {targets.map(g => <option key={g.id} value={g.id}>{g.name} · #{g.id}</option>)}
      </select></label>
      {paste ? <label className="field">粘贴内容<textarea required ref={text} rows={4} {...privateField} /></label>
        : <label className="field">一次性下载地址<input required type="text" ref={url} inputMode="url" {...privateField} /></label>}
      {invalid && <p role="alert">请输入有效内容。</p>}
      <div><button className="primary" disabled={!target || !model.writable || actions.busy('import')}>
        {paste ? '导入文本' : '下载并导入'}</button></div>
    </form> : <p>{groups ? '没有可用的普通组，请先新建。' : '正在核对普通组列表。'}</p>}
    <TargetGroup model={model} actions={actions} />
  </>
}

export function ImportPanel({ model, actions, intent, switchTo, openGroup }: Props) {
  return <section className="panel block">
    <div className="heading"><h2>添加与导入</h2><div className="row segmented">
      {intents.map(([value, label, Icon]) => <button key={value} aria-pressed={intent === value}
        onClick={() => switchTo(value)}><Icon aria-hidden />{label}</button>)}
    </div></div>
    {intent === 'subscription' ? <Subscription model={model} actions={actions} openGroup={openGroup} />
      : <ImportOnce key={intent} intent={intent} model={model} actions={actions} />}
  </section>
}
