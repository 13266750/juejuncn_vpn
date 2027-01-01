import { useState, type ReactNode } from 'react'
import type { Business, Node, Page, Snapshot } from './business'
import { Access } from './Access'
import { Backup } from './Backup'
import { Verification, type RestoreNote } from './ArchiveRecovery'
import { useProxy } from './ProxyPanel'
import { RecoveryBanner, useRecovery } from './Recovery'
import { Routes } from './Routes'
import { Settings } from './Settings'
import { Notice } from './common'
import { Groups } from './Groups'
import type { Intent } from './ImportPanel'
import { Logs } from './Logs'
import { Dashboard, initialFilters, Profiles, useConnection } from './Nodes'
import { Tests, useJobs } from './Tests'
import { Traffic } from './Traffic'
import { useBusiness, type Ready } from './useBusiness'
import { useChanges } from './useChanges'

type Navigation = {
  page: Page
  go: (next: Page) => void
  controls: ReactNode
  preferences: ReactNode
  overview: (node?: Node, old?: boolean, access?: ReactNode) => ReactNode
}

function Pages({ model, page, go, controls, overview, access, preferences }: Navigation & { model: Ready; access: ReactNode }) {
  const connection = useConnection(model)
  const actions = useChanges(model)
  const jobs = useJobs(model, page === 'tests' && model.enabled)
  const [filters, setFilters] = useState(initialFilters)
  const [intent, switchTo] = useState<Intent>('subscription')
  const stream = page === 'logs' ? model.logs : model.sampling
  return <>
    {model.view.node.restartNeeded && <div className="alert">上游有修改需要重启节点后才能生效。</div>}
    {model.view.node.killSwitch === 'failed' && <div className="alert" role="alert">断网保护未生效，暂不能连接。请查看诊断。</div>}
    {stream.issue && <div className="stack">
      <Notice issue={stream.issue} title={page === 'logs' ? '日志' : '采样'} />
      {stream.issue.code !== 'preparing' && <div><button onClick={stream.retry}>重新开启{page === 'logs' ? '日志' : '采样'}</button></div>}
    </div>}
    {page === 'home' && <Dashboard model={model} connection={connection} go={go} controls={controls} access={access}
      openImport={single => { switchTo(single ? 'download' : 'subscription'); go('groups') }} />}
    {page === 'profiles' && <Profiles model={model} connection={connection} filters={filters} change={setFilters}
      openGroups={() => go('groups')} />}
    {page === 'groups' && <Groups model={model} actions={actions} intent={intent} switchTo={switchTo}
      openGroup={id => { setFilters({ ...initialFilters, group: String(id) }); go('profiles') }} />}
    {page === 'routes' && <Routes model={model} />}
    {page === 'settings' && <Settings model={model} preferences={preferences} access={access} backup={() => go('backup')} />}
    {page === 'tests' && <Tests model={model} jobs={jobs} />}
    {page === 'traffic' && <Traffic model={model} />}
    {page === 'logs' && <Logs model={model} />}
    {page === 'diagnostics' && overview(model.view.node, model.stale, access)}
  </>
}

export function Workspace(props: Navigation & {
  api: Business; desktop: Snapshot; blocked: boolean; refresh: () => void
  writeBlocked: boolean; note?: RestoreNote; remember: (note?: RestoreNote) => void
}) {
  const { api, desktop, page, blocked, overview, preferences, writeBlocked, note, go } = props
  const model = useBusiness(api, desktop, page, blocked, props.refresh, writeBlocked)
  const recovery = useRecovery(model)
  const proxy = useProxy(model, recovery, page)
  const access = <Access key={page} model={model} recovery={recovery} proxy={proxy} />
  const { online, view, issue, stale } = model
  const verify = !writeBlocked && (desktop.restoreRecovery?.state === 'verify' || desktop.restoreRecovery?.needsVerification ||
    note && note.generation !== desktop.generation)
  return <>
    <RecoveryBanner model={model} recovery={recovery} />
    {!writeBlocked && online && view && stale && <div className="alert" role="status">业务快照已陈旧，保留上次读数，暂停写入。</div>}
    {!writeBlocked && online && view && !stale && !model.allowed && <div className="alert" role="status">正在复核运行状态，暂时只读。</div>}
    {online && <Notice issue={issue} />}
    {verify && <Verification model={model} page={page} go={go} />}
    <Backup model={model} open={page === 'backup'} go={go} remember={props.remember}
      access={access} controls={props.controls} />
    {online && view ? <Pages {...props} model={{ ...model, view }} access={access} /> : <>
      {online && page !== 'cores' && !issue?.code && <section className="panel block" role="status">正在准备业务快照…</section>}
      {page === 'backup' || page === 'cores' ? null : page === 'settings' ? <Settings model={model} preferences={preferences} access={access} backup={() => go('backup')} />
        : page === 'home' || page === 'diagnostics' ? overview(undefined, false, access)
        : <section className="panel block">
          <h2>{page === 'routes' ? '路由方案' : '等待核心就绪'}</h2>
          <p>核心尚未就绪，业务页面暂不可用。</p>
          <div><button onClick={() => props.go('home')}>返回首页检查安装</button></div>
        </section>}
    </>}
  </>
}
