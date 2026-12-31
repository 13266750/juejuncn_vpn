import { useLayoutEffect, useState } from 'react'
import { SlidersHorizontal } from 'lucide-react'
import type { Result, Setting, SettingsChange } from './business'
import { Confirm, Notice, yesNo } from './common'
import type { Ready } from './useBusiness'
import { useRead } from './useRead'

const fields = new Map([
  ['test_concurrency', ['测试并发数', 'integer']],
  ['test_timeout_ms', ['测试超时（毫秒）', 'integer']],
  ['sub_auto_update', ['订阅更新间隔（分钟）', 'integer']],
  ['sub_respect_server_interval', ['遵循服务商更新间隔', 'boolean']],
  ['log_level', ['日志级别', 'choice']],
])
const effects: Record<string, string> = {
  immediate: '即时生效', profile: '重启运行节点后生效', tun: '使用 TUN 时需重启节点',
}
type Value = number | boolean | string
const supported = (s: Setting) => s.editable && fields.get(s.key)?.[1] === s.kind
function value(s: Setting) {
  if (!s.valid) return undefined
  return s.kind === 'integer' ? s.number : s.kind === 'boolean' ? s.bool : s.choice
}
function parse(s: Setting, text: string): Value | undefined {
  if (s.kind === 'choice') return s.options?.includes(text) ? text : undefined
  if (s.kind === 'boolean') return text === 'true' ? true : text === 'false' ? false : undefined
  if (!/^\d+$/.test(text)) return
  const n = Number(text)
  if (Number.isSafeInteger(n) && (n === 0 && s.allowZero || n >= s.min && n <= s.max)) return n
}
function Field({ item: s, text, invalid, disabled, edit }: {
  item: Setting; text: string; invalid: boolean; disabled: boolean; edit: (text: string) => void
}) {
  const label = fields.get(s.key)![0]!
  const props = { 'aria-label': label, 'aria-describedby': s.key, 'aria-invalid': invalid, disabled,
    value: text, onChange: (e: React.ChangeEvent<HTMLInputElement | HTMLSelectElement>) => edit(e.target.value) }
  return <div className="setting-field">
    <div>
      <label htmlFor={'field-' + s.key}>{label}</label>
      <p id={s.key} className="small">{effects[s.effect] ?? '生效时机待核对'}
        {s.kind === 'integer' && ' · ' + s.min + ' 至 ' + s.max}
        {s.allowZero && (s.key === 'sub_auto_update' ? '，0 关闭更新' : '，0 使用核心默认值')}
        {!s.valid && <span className="field-error">旧值无效，请填写新值。</span>}
        {invalid && <span className="field-error">请按范围填写有效值。</span>}</p>
    </div>
    {s.kind === 'integer'
      ? <input {...props} id={'field-' + s.key} type="number" step={1} autoComplete="off"
          min={s.allowZero ? 0 : s.min} max={s.max} />
      : <select {...props} id={'field-' + s.key}>
          {!s.valid && <option value="">请选择</option>}
          {s.kind === 'boolean' ? <><option value="true">开启</option><option value="false">关闭</option></>
            : s.options?.map(option => <option key={option}>{option}</option>)}
        </select>}
  </div>
}

type Receipt = { reply: Result<SettingsChange>; matches: boolean }
function Saved({ receipt: { reply: { data, issue }, matches }, restart }: { receipt: Receipt; restart: boolean }) {
  const changed = data?.changed?.filter(key => fields.has(key))
  const verified = !issue.code && !data?.readback.code && matches
  return <div className="stack inset">
    <Notice issue={issue} /><Notice issue={data?.readback} title="设置回读异常" />
    <strong role="status">{verified ? restart ? '已保存，等待重启节点生效' : '设置已回读确认' : '保存结果待核对，请复查设置'}</strong>
    <p>变更项 · {changed ? changed.join('、') || '无变化' : '未知'}</p>
    {data && <p>提交时需重启 · {yesNo(data.restartNeeded)}　节点回读需重启 · {data.node && !data.readback.code ? yesNo(data.node.restartNeeded) : '未知'}</p>}
  </div>
}

function Restart({ model }: { model: Ready }) {
  const { session, view: { node }, allowed, free } = model
  const [confirm, ask] = useState(false)
  const [receipt, setReceipt] = useState<Result<typeof node>>()
  const eligible = node.hasProfile && node.running && node.state === 'running' && node.restartNeeded && node.killSwitch !== 'failed'
  useLayoutEffect(() => { ask(false) }, [node.profileId, eligible, allowed])
  async function restart() {
    ask(false)
    if (!eligible || !allowed || !free) return
    const result = await session.mutate('node', (g, q) => session.api.Connect(g, q, node.profileId, true))
    if (!result) return
    setReceipt(result)
    model.reconcile({ node: result.data }, result.requestId)
  }
  const current = receipt?.data
  return <>
    {eligible && <div><button disabled={!allowed || !free} onClick={() => ask(true)}>重启节点应用设置</button></div>}
    {confirm && <Confirm title="重启当前节点" action="确认重启" cancel={() => ask(false)}
      disabled={!allowed || !free} accept={restart}>
      <p>将先恢复自有系统代理，重启节点 #{node.profileId}。连接可能短暂中断或直连。</p>
    </Confirm>}
    {receipt && <>
      <Notice issue={receipt.issue} />
      <p role="status">{!receipt.issue.code && current?.running && current.hasProfile && current.state === 'running' &&
        current.profileId === node.profileId && !current.restartNeeded ? '重启已回读确认' : '重启结果待核对'}</p>
    </>}
  </>
}

export function CoreSettings({ model }: { model: Ready }) {
  const { session, view: { changed, node }, allowed, free } = model
  const list = useRead(session, 'settings', !model.stale, session.api.Settings, changed.settings)
  const [draft, setDraft] = useState<Record<string, string>>({})
  const [receipt, setReceipt] = useState<Receipt>()
  const editable = list.data?.filter(supported)
  const changes: Record<string, Value> = {}
  const invalid = new Set<string>()
  for (const field of editable ?? []) {
    const text = draft[field.key]
    if (text == null) continue
    const parsed = parse(field, text)
    if (parsed == null) {
      if (text || field.valid) invalid.add(field.key)
    } else if (parsed !== value(field)) changes[field.key] = parsed
  }
  const keys = Object.keys(changes)
  const locked = !allowed || !free || !list.ready || !!list.issue?.code
  const canSave = !locked && keys.length > 0 && !invalid.size
  async function save() {
    if (!canSave) return
    setReceipt(undefined)
    const reply = await session.mutate('settings', (g, q) => session.api.SetSettings(g, q, changes))
    if (!reply) return
    const data = reply.data
    const matches = !!data?.node?.state && !!data.changed && keys.every(key =>
      data.current?.some(s => supported(s) && s.key === key && value(s) === changes[key]))
    setReceipt({ reply, matches })
    if (data?.current) {
      list.adopt(data.current, data.readback, reply.requestId)
      setDraft({})
    }
    // An incomplete read cannot clear a previous restart warning.
    if (data?.node && (!data.readback.code || data.node.restartNeeded)) model.reconcile({ node: data.node }, reply.requestId)
  }
  return <section className="panel block">
    <div className="heading"><h2><SlidersHorizontal />内核设置</h2>
      <button disabled={model.stale || !free || list.loading} onClick={() => { setDraft({}); list.refresh() }}>复查设置</button></div>
    <p>只提交改动项。复查设置会放弃未保存的修改。</p>
    {list.result?.requestId !== receipt?.reply.requestId && <Notice issue={list.issue} />}
    {list.loading && <p>正在读取设置…</p>}
    {editable?.map(item => <Field key={item.key} item={item} disabled={locked}
      text={draft[item.key] ?? String(value(item) ?? '')} invalid={invalid.has(item.key)}
      edit={text => setDraft(old => ({ ...old, [item.key]: text }))} />)}
    {!list.loading && !editable?.length && <p>{editable ? '当前版本没有可编辑的设置。' : '设置待核对。'}</p>}
    <div className="row">
      <button className="primary" disabled={!canSave} onClick={save}>保存设置</button>
      <span className="small">{model.gate.exclusive === 'settings' ? '正在保存…' : '已修改 ' + keys.length + ' 项'}</span>
    </div>
    {receipt && <Saved receipt={receipt} restart={node.restartNeeded} />}
    <Restart model={model} />
  </section>
}
