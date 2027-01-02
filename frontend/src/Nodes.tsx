import { useState, type FormEvent } from 'react'
import { Files, ListTree } from 'lucide-react'
import { compatible, core, kinds, localName, privateInput, protocol, ready, supportsTCP,
  type Go, type GroupView, type NodeView, type ProfileView } from './managed'
import { Confirm, Facts, Notice } from './common'
import { useQuery, type Model } from './useManaged'
import { candidateNote, formatLock, ImportPanel, ProfileLinks } from './ImportPanel'
import { Groups, Subscriptions } from './Groups'

export function useProfile(m: Model) {
  const list = useQuery(m, (a, r) => a.Profiles(r))
  const [selected, select] = useState('')
  const profiles = list.data ?? []
  const profile = profiles.find(p => p.id === selected) ?? profiles.find(p => p.selected) ?? profiles[0]
  const picker = <>
    <Notice code={list.error} />
    {list.loading ? <p role="status">正在读取配置…</p> : !list.error && !profiles.length && <p>暂无配置，请先粘贴正文导入。</p>}
    {profile && <label className="field">查看配置<select value={profiles.indexOf(profile)}
      onChange={e => select(profiles[Number(e.target.value)]!.id)}>
      {profiles.map((p, i) => <option key={p.id} value={i}>{localName(p.label, '配置')} · {p.nodes} 个节点 · {p.sourceIds?.length ? '订阅' : '一次性'}
        {p.selected ? ' · 当前候选' : ''}</option>)}
    </select></label>}
  </>
  return { list, profile, profiles, picker }
}

export function Catalog({ m, groups, go }: { m: Model; groups: boolean; go: Go }) {
  const { list, profile, profiles, picker } = useProfile(m)
  return <>
    <section className="panel block">
      <div className="heading"><h2><Files aria-hidden />本地配置集</h2>
        <button className="link" onClick={() => go(groups ? 'profiles' : 'groups')}>{groups ? '前往配置导入' : '管理订阅与分组'}</button></div>
      {picker}
      <p>配置、节点和分组按本地编号标识。保存候选不会改变当前连接，需在首页预览并确认。</p>
      {m.view.pending && <div><button className="link" onClick={() => go('home')}>前往首页核对候选</button></div>}
    </section>
    {groups ? <Subscriptions m={m} profile={profile} /> : !list.error && !list.loading && <ImportPanel m={m} profiles={profiles} />}
    {profile && <Detail key={profile.id} m={m} profile={profile} editing={groups} go={go} />}
  </>
}

function Detail({ m, profile, editing, go }: { m: Model; profile: ProfileView; editing: boolean; go: Go }) {
  const detail = useQuery(m, (a, r) => a.Profile(r, profile.id))
  const nodes = useQuery(m, (a, r) => a.Nodes(r, profile.id))
  const groups = useQuery(m, (a, r) => a.Groups(r, profile.id))
  const error = detail.error || nodes.error || groups.error
  if (error) return <Notice code={error} />
  if (detail.loading || nodes.loading || groups.loading) return <p role="status">正在读取配置详情…</p>
  if (!detail.data || detail.data.id !== profile.id) return <Notice code="invalid_response" />
  return <>
    {!editing && <ProfileEditor m={m} p={detail.data} />}
    <ProfileLinks m={m} profile={detail.data} nodes={nodes.data ?? []} showSources={!editing} />
    <GroupChoices m={m} profile={detail.data} nodes={nodes.data ?? []} groups={groups.data ?? []} />
    {editing ? <Groups m={m} profile={detail.data} nodes={nodes.data ?? []} groups={groups.data ?? []} />
      : <NodeList m={m} profile={detail.data} nodes={nodes.data ?? []} groups={groups.data ?? []} go={go} />}
  </>
}

function ProfileEditor({ m, p }: { m: Model; p: ProfileView }) {
  const [remove, confirm] = useState(false)
  const name = localName(p.label, '配置')
  function save(e: FormEvent<HTMLFormElement>) {
    e.preventDefault()
    const form = new FormData(e.currentTarget)
    const alias = String(form.get('alias') ?? '').trim()
    const pref = String(form.get('preference'))
    e.currentTarget.reset()
    void m.run('保存配置', (a, r) => a.SaveProfile(r, p.id, alias, pref), '已保存配置偏好。')
  }
  return <section className="panel block">
    <div className="heading"><h2>{name}</h2><span className="tag">{formatLock(p.formatLock)}</span></div>
    <Facts rows={[['节点', p.nodes], ['分组', p.groups], ['规则', p.rules], ['修订', p.revision],
      ['来源', p.sourceIds?.length ? p.sourceIds.length + ' 个订阅' : '一次性'], ['状态', p.selected ? '当前候选' : '未选择']]} />
    <form onSubmit={save} className="stack" autoComplete="off">
      <div className="fields"><label className="field">新名称（留空沿用）<input name="alias" maxLength={128} {...privateInput} /></label>
        <label className="field">内核偏好<select name="preference" defaultValue={p.preference}>
          <option value="auto">自动</option>{kinds.map(k => <option key={k} value={k}
            disabled={p.formatLock !== 'auto' && p.formatLock !== k}>{core(k)}</option>)}</select></label></div>
      <div className="row"><button disabled={m.disabled}>保存配置偏好</button>
        <button type="button" className="primary" disabled={m.disabled || p.selected}
          onClick={() => m.run('选择配置', (a, r) => a.SelectNode(r, p.id, '', ''), candidateNote)}>选择配置</button>
        <button type="button" className="danger" disabled={m.disabled} onClick={() => confirm(true)}>删除配置</button></div>
    </form>
    {remove && <Confirm title="确认删除配置" action="确认删除" disabled={m.disabled} cancel={() => confirm(false)}
      accept={() => { confirm(false); void m.run('删除配置', (a, r) => a.DeleteProfile(r, p.id), '已删除配置，来源需另行管理。') }}>
      <p>将删除{name}及其节点和分组，订阅来源保留。若为当前候选，需重新选择配置。</p>
    </Confirm>}
  </section>
}

export type GroupProps = { m: Model; profile: ProfileView; nodes: NodeView[]; groups: GroupView[] }
function GroupChoices({ m, profile, nodes, groups }: GroupProps) {
  const byId = new Map(nodes.map(n => [n.id, n]))
  return <section className="panel block">
    <h2><ListTree aria-hidden />分组与节点选择</h2>
    {!groups.length && <p>暂无静态分组。可在订阅与分组页创建分组，节点须从组内选择。</p>}
    {groups.map(g => {
      const members = g.members ?? []
      const invalid = members.some(id => !byId.has(id)) || !members.includes(g.selected)
      return <form key={g.id} className="stack inset" onSubmit={e => {
        e.preventDefault()
        const node = members[Number(new FormData(e.currentTarget).get('member'))]
        if (node && byId.has(node)) void m.run('选择节点', (a, r) => a.SelectNode(r, profile.id, g.id, node), candidateNote)
      }}>
        {invalid && <div role="alert">节点已消失或存在失效引用，请在订阅与分组中修正。</div>}
        <label className="field">{localName(g.label, '分组')} · 单选成员<select name="member" defaultValue={members.indexOf(g.selected)}>
          {members.map((id, index) => {
            const n = byId.get(id)
            return <option key={id} value={index} disabled={!n}>{n ? localName(n.label, '节点') + ' · ' + protocol(n.protocol) + ' · ' +
              compatible(n.engines) + (g.selected === id ? ' · 已保存' : '') : '引用失效'}</option>
          })}</select></label>
        <div><button disabled={m.disabled || invalid}>选择节点</button></div>
      </form>
    })}
  </section>
}

function NodeList({ m, profile, nodes, groups, go }: GroupProps & { go: Go }) {
  const v = m.view
  const [filter, search] = useState('')
  const [index, select] = useState(-1)
  const [limit, more] = useState(60)
  const group = groups[index]
  const members = new Set(group?.members)
  const ids = new Set(nodes.map(n => n.id))
  const invalid = group && (!members.has(group.selected) || [...members].some(id => !ids.has(id)))
  const active = ready(v) && v.runningProfileId === profile.id
  const running = new Set(active ? v.runningNodes : [])
  const items = nodes.filter(n => (!group || members.has(n.id)) &&
    (localName(n.label, '节点') + ' ' + protocol(n.protocol)).includes(filter.trim().toLowerCase()))
  return <section className="panel block"><h2>节点与兼容性</h2>
    <p>按分组筛选后可保存组内候选。单节点测试仅限当前运行计划中的 TCP 节点，进入测试页后需确认。</p>
    {[...running].some(id => !ids.has(id)) && <p role="alert">部分运行节点已从配置消失，请核对候选后再应用。</p>}
    <div className="fields">
      <label className="field">按分组筛选<select value={index} onChange={e => { select(Number(e.target.value)); more(60) }}>
        <option value={-1}>全部节点</option>
        {groups.map((g, i) => <option key={g.id} value={i}>{localName(g.label, '分组')}</option>)}
      </select></label>
      <label className="field">搜索编号或协议<input type="search" value={filter} {...privateInput}
        onChange={e => { search(e.target.value); more(60) }} /></label>
    </div>
    {!items.length ? <p>没有匹配的节点。</p> : <ol>{items.slice(0, limit).map(n => <li key={n.id} className="heading">
      <strong>{localName(n.label, '节点')}</strong><span>{protocol(n.protocol)}</span><span className="tag">{compatible(n.engines)}</span>
      <div className="row">
        {group && <button disabled={m.disabled || invalid || profile.selected && group.selected === n.id}
          aria-label={'选择 ' + localName(n.label, '节点')}
          onClick={() => m.run('选择节点', (a, r) => a.SelectNode(r, profile.id, group.id, n.id), candidateNote)}>
          {profile.selected && group.selected === n.id ? '已选中' : '选择为候选'}</button>}
        <button disabled={m.disabled || !running.has(n.id) || !supportsTCP(n.protocol)}
          aria-label={'测试 ' + localName(n.label, '节点')}
          onClick={() => go('tests', { generation: v.generation, runningRevision: v.runningRevision, profileId: profile.id, nodeId: n.id })}>
          单节点测试</button>
      </div>
    </li>)}</ol>}
    {items.length > limit && <button onClick={() => more(limit + 60)}>显示更多节点</button>}
  </section>
}
