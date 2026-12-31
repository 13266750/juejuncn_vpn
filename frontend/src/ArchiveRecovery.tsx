import { ClipboardCheck, FileWarning, RefreshCw } from 'lucide-react'
import type { Issue, Page, Snapshot } from './business'
import { Facts, nodeLabel, Notice } from './common'
import type { Controller } from './useBusiness'
import { useRead } from './useRead'

// The only UI evidence carried over a session boundary. No archive reference,
// selections or previous instance data can be reused by the new workspace.
export type RestoreNote = {
  generation: string
  state: 'submitting' | 'applying' | 'unconfirmed' | 'applied'
  skippedRules?: number
}

export function restoreLocked(v: Snapshot, note?: RestoreNote) {
  const recovery = v.restoreRecovery
  if (recovery?.writeBlocked || recovery?.state === 'reconnecting' || recovery?.state === 'verification_pending') return true
  // Cover the interval between an apply receipt and the next desktop snapshot.
  return !!note && note.generation === v.generation && note.state !== 'submitting' && recovery?.state !== 'verify'
}

export function LocalCleanup({ issue }: { issue: Issue }) {
  return <section className="archive-warning stack" aria-label="本地备份清理警告">
    <h2><FileWarning />本地备份临时文件待核对</h2>
    <Notice issue={issue} />
    <p>请在所选目录安全核对隐藏临时文件，确认归属后再清理。</p>
  </section>
}

export function ArchiveAlerts({ desktop, note, page, go, proxyCode }: {
  desktop: Snapshot; note?: RestoreNote; page: Page; go: (page: Page) => void; proxyCode?: string
}) {
  const { backupWarning, restoreRecovery: recovery, generation } = desktop
  const lost = note && note.generation !== generation && note.state === 'submitting'
  const blocked = restoreLocked(desktop, note)
  const verify = recovery?.state === 'verify' || recovery?.needsVerification || lost || note && note.state !== 'submitting'
  const connecting = recovery?.state === 'reconnecting'
  const outcome = recovery?.outcome ?? (lost ? 'unconfirmed' : note?.state)
  return <>
    {backupWarning?.code && <LocalCleanup issue={backupWarning} />}
    {(blocked || verify || recovery?.issue.code) && <section className="archive-warning stack" aria-label="恢复核对">
      <h2 role="status">{connecting ? <RefreshCw className="spin" /> : <ClipboardCheck />}
        {connecting ? '正在重连' : blocked ? '等待核对' : '恢复后请人工核对'}</h2>
      <p>{outcome === 'applying' ? '上游仍在处理，' : outcome === 'applied' ? '上游已报告应用，' : '恢复结果待核对，'}
        {blocked ? '已暂停新业务写入和登录项修改。' : '请核对分组、配置、实际路由、设置和运行状态。'}
        {connecting ? '等待新实例通过健康检查并取得完整快照。'
          : recovery?.state === 'verification_pending' ? '重连等待已超时，请检查诊断和进程状态。' : ''}
        {note?.skippedRules != null && note.generation !== generation && '上次应用报告跳过 ' + note.skippedRules + ' 条规则，请复核。'}
        请勿重复提交。</p>
      {recovery?.issue.code !== proxyCode && <Notice issue={recovery?.issue} />}
      {page !== 'backup' && <div><button onClick={() => go('backup')}>{blocked ? '查看恢复进度' : '核对当前数据'}</button></div>}
    </section>}
  </>
}

// The full snapshot supplies groups, profiles and node state. Route usage and
// settings have their own revisions. The dedicated pages own these reads when open.
export function Verification({ model, page, go }: { model: Controller; page: Page; go: (page: Page) => void }) {
  const { view, session, stale } = model
  const changes = view?.changed
  const routes = useRead(session, 'verify-routes', !stale && page !== 'routes', session.api.Routes,
    [changes?.routes, changes?.routeDetail, changes?.groups, changes?.status].join('/'))
  const settings = useRead(session, 'verify-settings', !stale && page !== 'settings', session.api.Settings, changes?.settings)
  if (page !== 'backup') return null
  const used = routes.data?.filter(r => r.inUse)
  const route = routes.ready && !routes.issue?.code && used?.length === 1 ? used[0] : undefined
  const count = (items?: unknown[] | null) => !stale && items ? items.length + ' 项' : '待核对'
  return <section className="panel block" aria-label="核对当前数据">
    <div className="heading"><h2>核对当前数据</h2>
      <button disabled={stale || routes.loading || settings.loading}
        onClick={() => { session.refresh(); routes.refresh(); settings.refresh() }}>重新核对</button></div>
    <p>以下读数来自当前实例。请与预期逐项比对，特别留意跳过的规则。重新连通不能证明数据已替换。</p>
    <Facts rows={[
      ['分组', count(view?.groups)], ['配置', count(view?.profiles)],
      ['运行状态', !stale && view ? nodeLabel(view.node) : '待核对'],
      ['实际路由', route ? (route.name || '未命名路由') + ' · #' + route.id : '待核对'],
      ['设置', settings.ready && !settings.issue?.code ? count(settings.data) : '待核对'],
    ]} />
    <Notice issue={routes.issue} title="路由复核" /><Notice issue={settings.issue} title="设置复核" />
    <div className="row">
      <button onClick={() => go('groups')}>核对分组</button><button onClick={() => go('profiles')}>核对配置</button>
      <button onClick={() => go('routes')}>核对路由</button><button onClick={() => go('settings')}>核对设置</button>
    </div>
  </section>
}
