import { useState, type FormEvent } from 'react'
import { Rss } from 'lucide-react'
import { localName, privateInput, protocol, timestamp, type ProfileView, type SourceView } from './managed'
import { useQuery, type Model } from './useManaged'
import { Confirm, Notice } from './common'
import type { GroupProps } from './Nodes'
import { formatName, ImportPanel, LinkText } from './ImportPanel'

export function Subscriptions({ m, profile }: { m: Model; profile?: ProfileView }) {
  const sources = useQuery(m, (a, r) => a.Sources(r))
  const links = useQuery(m, (a, r) => a.CatalogLinks(r, '', ''), { enabled: !!sources.data?.length })
  const [removing, remove] = useState<SourceView>()
  return <>
    <section className="panel block"><h2><Rss aria-hidden />订阅来源</h2>
      <p>在配置页选择「保存订阅」添加来源。地址以明文显示，请勿公开截图。订阅不会自动更新。</p>
      <Notice code={sources.error} />
      <Notice code={links.error} />
      {sources.loading ? <p>正在读取来源…</p> : !sources.error && (!sources.data?.length ? <p>暂无已保存的订阅来源。</p>
        : <ol>{sources.data.map(s => <li className="stack" key={s.id}>
          <div className="heading"><strong>{localName(s.label, '来源')} · {formatName(s.kind)}</strong>
            <button className="danger" disabled={m.disabled || !!s.profileIds?.length} onClick={() => remove(s)}>删除来源</button></div>
          <LinkText value={links.data?.[s.id]} />
          <p>更新于 {timestamp(s.updated)} · {s.profileIds?.length ? s.profileIds.length + ' 个配置引用中，解除引用后可删除' : '未引用'}
            {profile?.sourceIds?.includes(s.id) && ' · 属于上方配置'}</p>
        </li>)}</ol>)}
      {removing && <Confirm title="确认删除来源" action="确认删除" cancel={() => remove(undefined)}
        disabled={m.disabled || !sources.data?.some(s => s.id === removing.id && !s.profileIds?.length)}
        accept={() => { remove(undefined); void m.run('删除来源', (a, r) => a.RemoveSource(r, removing.id), '已删除来源。') }}>
        <p>将删除{localName(removing.label, '来源')}的本地记录和订阅地址，无法撤销。</p>
      </Confirm>}
    </section>
    {!!profile?.sourceIds?.length && !sources.loading && !sources.error &&
      <ImportPanel key={profile.id} m={m} update={{ profile, sources: sources.data ?? [] }} />}
    {profile && !profile.sourceIds?.length && <p>当前配置为一次性导入，更新请在配置页重新粘贴并选择覆盖。</p>}
  </>
}

export function Groups(props: GroupProps) {
  const [index, select] = useState(-1)
  return <section className="panel block">
    <h2>编辑静态分组</h2>
    <p>每组至少一个成员，仅能单选。暂不支持自动测速、动态组或删除分组。</p>
    <label className="field">编辑目标<select value={index} onChange={e => select(Number(e.target.value))}>
      <option value={-1}>新建分组</option>
      {props.groups.map((g, i) => <option key={g.id} value={i}>{localName(g.label, '分组')}</option>)}</select></label>
    <GroupEditor key={index} {...props} index={index} />
  </section>
}

function GroupEditor({ m, profile, nodes, groups, index }: GroupProps & { index: number }) {
  const group = groups[index]
  const [members, setMembers] = useState(new Set(group?.members ?? []))
  const [selected, choose] = useState(group?.selected ?? '')
  const included = nodes.filter(n => members.has(n.id))
  function save(e: FormEvent<HTMLFormElement>) {
    e.preventDefault()
    if (!included.some(n => n.id === selected)) return
    const name = String(new FormData(e.currentTarget).get('name') ?? '').trim()
    e.currentTarget.reset()
    void m.run('保存分组', (a, r) => a.SaveGroup(r, {
      profileId: profile.id, id: group?.id ?? '', name, members: included.map(n => n.id), selected,
    }), '已保存静态分组，请在首页核对候选。')
  }
  return <form className="stack" onSubmit={save} autoComplete="off">
    <label className="field">分组名称（可选）<input name="name" maxLength={128} {...privateInput} /></label>
    <fieldset><legend>选择分组成员</legend>
      <div className="pick-list">{nodes.map(n => <label className="choice" key={n.id}>
        <input type="checkbox" checked={members.has(n.id)} onChange={e => {
          const next = new Set(members)
          if (e.target.checked) next.add(n.id)
          else next.delete(n.id)
          setMembers(next)
          if (!next.has(selected)) choose(nodes.find(item => next.has(item.id))?.id ?? '')
        }} />{localName(n.label, '节点')} · {protocol(n.protocol)}</label>)}</div>
    </fieldset>
    {included.length < members.size && <p className="field-error">保存后将移除已失效的成员引用。</p>}
    <label className="field">默认成员<select value={included.findIndex(n => n.id === selected)}
      onChange={e => choose(included[Number(e.target.value)]?.id ?? '')}>
      <option value={-1} disabled>请选择成员</option>
      {included.map((n, i) => <option key={n.id} value={i}>{localName(n.label, '节点')}</option>)}</select></label>
    <div><button disabled={m.disabled || !included.some(n => n.id === selected)}>保存分组</button></div>
  </form>
}
