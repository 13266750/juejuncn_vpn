import { useLayoutEffect, useRef, useState } from 'react'
import { ArrowRight, Folder, RefreshCw, Rss, Trash2 } from 'lucide-react'
import type { Change, Group, Impact, Issue, Update } from './business'
import { dialogFallback, groupName, nodeLabel, Notice, profileName, route, seconds } from './common'
import { ImportPanel, type Intent } from './ImportPanel'
import type { Ready } from './useBusiness'
import { updateKey, type Changes, type Receipt as Evidence } from './useChanges'

function UpdateRow({ item, groups }: { item: Update; groups: Group[] | null }) {
  const counted = item.state === 'updated' || item.state === 'unchanged'
  const state = item.state === 'queued' ? '等待更新' : item.state === 'updated' ? '已更新'
    : item.state === 'unchanged' ? '无变化' : item.state === 'failed' ? '更新失败' : '结果待核对'
  return <li className="stack">
    <div className="heading"><strong>{groupName(groups, item.groupId)} · #{item.groupId}</strong>
      <span className={counted ? 'ok' : 'stale'}>{state}</span></div>
    {counted && <div className="counts"><span>新增 {item.added}</span><span>更新 {item.updated}</span>
      <span>移除 {item.removed}</span><span>使用中保留 {item.kept}</span></div>}
    <Notice issue={item.issue} />
  </li>
}

function Readback({ data }: { data: Change }) {
  const current = data.current
  return <>
    <Notice issue={data.readback} title="回读异常" />
    {current ? <div className="meta">
      <strong>独立回读</strong>
      <span>{current.groups ? current.groups.length + ' 个组' : '组待核对'}</span>
      <span>{current.profiles ? current.profiles.length + ' 个配置' : '配置待核对'}</span>
      <span>{current.node?.state ? nodeLabel(current.node) : '节点待核对'}</span>
      {current.node?.state && <span>{route(current.node.routeId)}{current.node.restartNeeded && ' · 需要重启节点'}</span>}
    </div> : <p>暂无独立回读，当前列表以最近快照为准。</p>}
    {!!data.removedIds?.length && <p>前后列表中消失的节点 ID · {data.removedIds.join('、')}</p>}
  </>
}

const titles: Record<string, string> = {
  create: '添加订阅', ordinary: '新建普通组', import: '一次性导入', delete: '删除组', all: '全部更新',
}
const title = (key: string) => titles[key] ?? '更新组 #' + key.slice('update:'.length)
type Props = {
  model: Ready; actions: Changes; intent: Intent; switchTo: (next: Intent) => void; openGroup: (id: number) => void
}
function Receipt({ entry, slot, model, actions, openGroup }: Pick<Props, 'model' | 'actions' | 'openGroup'> &
  { entry: Evidence; slot: string }) {
  const { data, issue, deletedGroup } = entry
  const report = data?.import
  const group = data?.created && data.group
  const id = group ? group.id : report?.groupId ?? data?.group?.id
  const groups = model.view.groups
  return <section className="panel block receipt" aria-label={title(slot) + '结果'}>
    <div className="heading"><h2>{title(slot)}结果</h2><button className="link"
      onClick={() => actions.dismiss(slot)}>收起结果</button></div>
    <Notice issue={issue} />
    {deletedGroup && <p role="status">{deletedGroup.name} · #{deletedGroup.id} · {
      !issue.code && !data?.readback.code && data?.current?.groups &&
        !data.current.groups.some(g => g.id === deletedGroup.id) ? '删除已确认' : '删除结果待核对'
    }</p>}
    {group && <strong>已创建 {group.name} · #{group.id}</strong>}
    {data?.updates?.length ? <ol>{data.updates.map(u => <UpdateRow key={u.groupId} item={u} groups={groups} />)}</ol>
      : !issue.code && (slot === 'all' || slot.startsWith('update:')) && <p>没有可展示的逐组结果，请核对配置数和更新时间。</p>}
    {report && <div className="stack"><strong>导入到 {groupName(groups, report.groupId)} · #{report.groupId}</strong>
      {report.queued ? <p>等待导入，请按组查看后续结果。</p> :
        <div className="counts"><span>已导入 {report.imported}</span><span>失败 {report.failed}</span>
          <span>其中含警告 {report.warned}</span></div>}</div>}
    {data && <Readback data={data} />}
    {id !== undefined && <div><button onClick={() => openGroup(id)}>查看该组配置<ArrowRight /></button></div>}
  </section>
}

type Preview = { group: Group; impact: Impact; issue: Issue; changed: boolean }
function Confirm({ preview, model, close, confirm, pending }: {
  preview: Preview; model: Ready; close: () => void; confirm: () => void; pending: boolean
}) {
  const dialog = useRef<HTMLDialogElement>(null)
  const cancel = useRef<HTMLButtonElement>(null)
  const { group, impact, issue, changed } = preview
  useLayoutEffect(() => {
    const element = dialog.current!
    const before = document.activeElement
    if (element.showModal) element.showModal()
    else element.open = true
    cancel.current?.focus()
    return () => {
      element.close?.()
      if (before instanceof HTMLElement && before.isConnected) before.focus()
    }
  }, [])
  useLayoutEffect(() => { cancel.current?.focus() }, [impact])
  return <dialog ref={dialog} aria-modal="true" aria-labelledby="delete-title" aria-describedby="impact" onKeyDown={dialogFallback}
    onCancel={e => { e.preventDefault(); if (!pending) close() }}>
    <div className="stack">
      <h2 id="delete-title">{changed ? '影响范围已变化，请再次确认' : '确认删除组及其配置'}</h2>
      <Notice issue={issue} />
      <div id="impact" className="stack">
        <strong>{group.name} · 组 #{impact.groupId}</strong>
        <p className="scope">{impact.profileIds ? '涉及 ' + impact.profileIds.length + ' 个节点' : '配置范围待核对'}
          {impact.profileIds?.map(id => <span key={id}>{profileName(model.view.profiles, id)} · #{id}</span>)}</p>
        <strong>{impact.stopsRunning ? '将停止运行节点 #' + impact.runningId : '不会直接停止运行节点'}</strong>
        <p>{route(impact.routeId)} · {impact.importRoute ? '订阅维护路由' : '未导入订阅路由'} ·
          {impact.mayAffectRoutes ? '可能影响路由' : '未发现直接路由影响'}。关联配置可能需要重启节点才能生效。</p>
        <p>删除无法撤销，请核对范围。</p>
      </div>
      <div className="row">
        <button ref={cancel} disabled={pending} onClick={close}>取消</button>
        <button className="danger" disabled={!model.writable || pending || model.view.groups?.length === 1}
          onClick={confirm}>{pending ? '正在核对…' : '确认删除'}</button>
      </div>
    </div>
  </dialog>
}

export function Groups(props: Props) {
  const { model, actions, openGroup } = props
  const { view: { groups }, writable, session } = model
  const { pending, run, busy, receipts } = actions
  const [preview, setPreview] = useState<Preview>()
  async function remove(group: Group, previous: Impact | null = null) {
    const response = await run('delete', (g, q) => session.api.DeleteGroup(g, q, group.id, previous), group)
    const impact = response?.data?.impact
    if (response?.issue.code === 'confirmation_required' && impact?.deleteGroup &&
        impact.generation === session.generation && impact.groupId === group.id) {
      setPreview({ group, impact, issue: response.issue, changed: previous !== null })
    } else setPreview(undefined)
  }
  return <>
    <ImportPanel {...props} />
    {pending.length > 0 && <p className="small" role="status">正在处理 · {pending.map(title).join('、')}</p>}
    {Object.entries(receipts).sort((a, b) => b[1].requestId - a[1].requestId).map(([slot, entry]) =>
      <Receipt key={slot} slot={slot} entry={entry} {...props} />)}
    <section className="panel block">
      <div className="heading"><h2>分组{groups && ' · ' + groups.length}</h2>
        <button disabled={!writable || busy('all') || !groups?.some(g => g.subscription && !g.archived)}
          onClick={() => run('all', session.api.UpdateGroups)}><RefreshCw />全部更新</button></div>
      {groups?.length === 1 && <p>最后一组受保护，不能删除。</p>}
      {!groups ? <p>分组列表待核对。</p> : !groups.length ? <p>暂无分组。</p> :
        <ol>{groups.map(group => <li key={group.id} className="stack">
          <div className="heading">
            <h2>{group.subscription ? <Rss /> : <Folder />}{group.name} · #{group.id}</h2>
            <div className="row"><span className="tag">{group.subscription ? '订阅组' : '普通组'}</span>
              <span className="small">{group.archived ? '已归档' : '未归档'}</span></div>
          </div>
          <div className="meta"><span>{group.profileCount} 个配置</span>
            <span>更新于 {seconds(group.updatedAtSec)}</span><span>{route(group.routeId)}</span>
            {group.importRoute && <span>订阅维护路由</span>}</div>
          <div className="row">
            <button onClick={() => openGroup(group.id)}>查看配置</button>
            <button aria-label={'更新 ' + group.name} disabled={!writable || !group.subscription || group.archived || busy(updateKey(group.id))}
              onClick={() => actions.update(group.id)}>更新</button>
            <button className="danger" aria-label={'删除 ' + group.name} disabled={!writable || busy('delete') || groups.length < 2}
              onClick={() => remove(group)}><Trash2 />删除</button>
          </div>
        </li>)}</ol>}
    </section>
    {preview && <Confirm preview={preview} model={model} close={() => setPreview(undefined)}
      pending={pending.includes('delete')} confirm={() => remove(preview.group, preview.impact)} />}
  </>
}
