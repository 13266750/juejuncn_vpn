import { useRef, useState, type FormEvent } from 'react'
import { Route } from 'lucide-react'
import { compatible, localName, privateInput, type Go, type RoutePreview, type RouteView, type RuleView } from './managed'
import { Confirm, Facts, Notice } from './common'
import { usePreview, useQuery, type Model } from './useManaged'
import { useProfile } from './Nodes'

const matches = [['domain', '完整域名'], ['suffix', '域名后缀'], ['cidr', 'IP 网段（CIDR）']] as const
const matchName = (kind: string) => matches.find(([key]) => kind === key)?.[1]
type Draft = RuleView & { key: number }

export function Routes({ m, go }: { m: Model; go: Go }) {
  const { profile, picker } = useProfile(m)
  return <>
    <section className="panel block">
      <div className="heading"><h2><Route aria-hidden />路由策略</h2>
        <button className="link" onClick={() => go('profiles')}>管理配置与节点</button></div>
      {picker}
      <p>按从上到下的顺序匹配，未命中时使用默认目标。旧条件只显示类别和原序号，替换时需重新输入。</p>
      <div className="row"><span className="small">保存仅更新所选配置。启用前请在首页确认候选和中断影响。</span>
        <button className="link" onClick={() => go('home')}>前往首页预览应用</button></div>
    </section>
    {profile && <Rules key={profile.id} m={m} id={profile.id} />}
  </>
}

function Rules({ m, id }: { m: Model; id: string }) {
  const routes = useQuery(m, (a, r) => a.Routes(r, id))
  const nodes = useQuery(m, (a, r) => a.Nodes(r, id))
  const groups = useQuery(m, (a, r) => a.Groups(r, id))
  const error = routes.error || nodes.error || groups.error
  if (error) return <Notice code={error} />
  if (routes.loading || nodes.loading || groups.loading) return <p role="status">正在读取路由与目标…</p>
  const data = routes.data
  if (!data || data.profileId !== id || data.rules?.some((rule, i) => rule.index !== i + 1 || !matchName(rule.match))) {
    return <Notice code="invalid_response" />
  }
  const targets = new Map([['direct', '直连'], ['reject', '拒绝']])
  for (const group of groups.data ?? []) targets.set(group.id, localName(group.label, '分组'))
  for (const node of nodes.data ?? []) targets.set(node.id, localName(node.label, '节点'))
  return <Editor m={m} saved={data} targets={targets} />
}

function Editor({ m, saved, targets }: { m: Model; saved: RouteView; targets: Map<string, string> }) {
  const original = () => (saved.rules ?? []).map(rule => ({ ...rule, key: rule.index }))
  const [rules, setRules] = useState<Draft[]>(original)
  const [final, setFinal] = useState(saved.final)
  const [editing, edit] = useState<number>()
  const sequence = useRef(0)
  const { plan, preview, accept, clear, opener } = usePreview<RoutePreview>(m)
  const invalid = !targets.has(final) || rules.some(rule => !targets.has(rule.target))
  const ids = [...targets.keys()]
  // Only mount the large catalog of targets for the active row and the default.
  function target(label: string, value: string, update: (id: string) => void) {
    return <label className="field">{label}<select value={ids.indexOf(value)}
      onChange={e => update(ids[Number(e.target.value)]!)}>
      {!targets.has(value) && <option value={-1} disabled>目标已消失，请重选</option>}
      {ids.map((id, i) => <option key={id} value={i}>{targets.get(id)}</option>)}
    </select></label>
  }
  function patch(rule: Draft, change: Partial<RuleView>) {
    setRules(rules.map(row => row === rule ? { ...rule, ...change } : row))
  }
  function move(index: number, by: number) {
    const next = [...rules]
    next.splice(index + by, 0, ...next.splice(index, 1))
    setRules(next)
  }
  function submit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault()
    if (m.disabled || invalid) return
    const fields = new FormData(e.currentTarget)
    const input = rules.map(({ index, match, target, key }) => ({
      index, match, target, value: index ? '' : String(fields.get('condition' + key) ?? '').trim(),
    }))
    for (const field of e.currentTarget.querySelectorAll('input')) field.value = ''
    if (input.some(rule => !rule.index && !rule.value)) return m.notify({ error: 'unsupported_field' })
    void preview((a, r) => a.PreviewRoutes(r, saved.profileId, input, final))
  }
  const next = plan?.routes
  const verified = next && next.profileId === saved.profileId && next.final === final && plan.previousCount === (saved.rules?.length ?? 0) &&
    [1, 2, 3].includes(next.compatible) && !next.warning.code && (next.rules?.length ?? 0) === rules.length &&
    rules.every(({ match, target }, i) => next.rules?.[i]?.match === match && next.rules[i]?.target === target)
  return <section className="panel block">
    <div className="heading"><h2>匹配规则 · {rules.length}</h2><span className="tag">当前兼容 {compatible(saved.compatible)}</span></div>
    <Notice code={saved.warning.code} />
    <form className="stack" autoComplete="off" onSubmit={submit} inert={m.busy === '预览' || m.busy === '保存路由'}>
      {rules.length === 0 && <p>暂无规则，所有流量使用默认目标。</p>}
      <ol className="rule-list">{rules.map((rule, i) => {
        const label = '第 ' + (i + 1) + ' 条'
        return <li className="stack" key={rule.key}>
          <div className="heading">
            <strong>{label} · {rule.index ? '原第 ' + rule.index + ' 条 · ' + matchName(rule.match) : '新条件'}</strong>
            <div className="row">
              <button type="button" disabled={i === 0} aria-label={'上移' + label} onClick={() => move(i, -1)}>上移</button>
              <button type="button" disabled={i === rules.length - 1} aria-label={'下移' + label} onClick={() => move(i, 1)}>下移</button>
              <button type="button" className="danger" aria-label={'删除' + label}
                onClick={() => setRules(rules.filter(row => row !== rule))}>删除</button>
            </div>
          </div>
          <div className="fields">
            {rule.index ? <button type="button" aria-label={'替换' + label + '条件'} onClick={() => patch(rule, { index: 0 })}>替换条件</button>
              : <>
                <label className="field">{label}类别<select value={rule.match} onChange={e => patch(rule, { match: e.target.value })}>
                  {matches.map(([key, name]) => <option key={key} value={key}>{name}</option>)}</select></label>
                <label className="field grow">{label}条件<input required disabled={!!plan || !!m.busy} maxLength={253} name={'condition' + rule.key}
                  placeholder="仅提交一次，预览后清空" {...privateInput} /></label>
              </>}
            {editing === rule.key ? target(label + '目标', rule.target, id => patch(rule, { target: id }))
              : <button type="button" onClick={() => edit(rule.key)} aria-label={'编辑' + label + '目标'}>
                目标 · {targets.get(rule.target) ?? '引用失效'}</button>}
          </div>
        </li>
      })}</ol>
      <div><button type="button" disabled={rules.length >= 2000} onClick={() => {
        const key = --sequence.current
        setRules([...rules, { key, index: 0, match: 'domain', target: 'direct' }])
        edit(key)
      }}>添加规则</button></div>
      {target('默认目标', final, setFinal)}
      {invalid && <Notice code="invalid_reference" />}
      <div className="row">
        <button className="primary" disabled={m.disabled || invalid}>预览路由</button>
        <button type="button" onClick={() => { setRules(original()); setFinal(saved.final); edit(undefined); clear() }}>放弃编辑</button>
      </div>
    </form>
    {plan && <Confirm title="路由变更预览" action="确认保存路由" opener={opener} cancel={clear}
      disabled={m.disabled || !verified}
      accept={() => accept(id => m.run('保存路由', (a, r) => a.SaveRoutes(r, id), '路由已保存，请在首页核对并应用候选。'))}>
      {verified ? <>
        <Facts rows={[['规则数量', plan.previousCount + ' → ' + rules.length], ['默认目标', targets.get(final)],
          ['兼容范围', compatible(next.compatible)]]} />
        <div className="scope" tabIndex={0} role="region" aria-label="规则顺序">{rules.map((rule, i) =>
          <span key={rule.key}>{i + 1}. {matchName(rule.match)} · {rule.index ? '沿用原第 ' + rule.index + ' 条' : '新条件'} → {targets.get(rule.target)}</span>)}</div>
        <p>仅保存本次预览，当前连接保持不变。混用不同内核能力的节点可能导致计划冲突。</p>
      </> : <Notice code={next?.warning.code || (next?.compatible === 0 ? 'engine_conflict' : 'invalid_response')} />}
    </Confirm>}
  </section>
}
