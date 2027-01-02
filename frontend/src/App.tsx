import { useLayoutEffect, useRef, useState } from 'react'
import { Activity, Archive, AudioLines, ChartNoAxesCombined, ChevronDown, CircleAlert, Files, FileText, Gauge,
  House, LoaderCircle, Monitor, Moon, PackageOpen, Power, RefreshCw, Route, Rss, Settings as Gear, Sun } from 'lucide-react'
import { core, phase, ready, recovery, version, type ManagedAPI, type Page, type Go, type TestTarget } from './managed'
import { useManaged, type Model } from './useManaged'
import { Notice } from './common'
import { Home } from './Home'
import { CoreManagement } from './CoreManagement'
import { Catalog } from './Nodes'
import { Settings } from './Settings'
import { Routes } from './Routes'
import { Tests } from './Tests'
import { Traffic } from './Traffic'
import { Logs } from './Logs'
import { Diagnostics, Backup } from './Diagnostics'

const navigation = [
  ['home', '首页', House], ['profiles', '配置', Files], ['groups', '订阅与分组', Rss],
  ['routes', '路由', Route], ['tests', '测试', Gauge], ['traffic', '连接与流量', ChartNoAxesCombined],
  ['logs', '日志', FileText], ['diagnostics', '诊断', Activity], ['settings', '设置', Gear],
  ['cores', '核心管理', PackageOpen], ['backup', '备份与恢复', Archive],
] as const

function Workspace({ m, page, go, target }: { m: Model; page: Page; go: Go; target?: TestTarget }) {
  switch (page) {
    case 'home': return <Home m={m} go={go} />
    case 'cores': return <CoreManagement m={m} />
    case 'profiles': case 'groups': return <Catalog m={m} groups={page === 'groups'} go={go} />
    case 'settings': return <Settings m={m} />
    case 'routes': return <Routes m={m} go={go} />
    case 'tests': return <Tests m={m} target={target} />
    case 'traffic': return <Traffic m={m} />
    case 'logs': return <Logs m={m} />
    case 'diagnostics': return <Diagnostics m={m} go={go} />
    case 'backup': return <Backup m={m} />
  }
}

export function App({ api }: { api: ManagedAPI }) {
  const [{ page, target }, navigate] = useState<{ page: Page; target?: TestTarget }>({ page: 'home' })
  const go: Go = (page, target) => navigate({ page, target })
  const [theme, setTheme] = useState('system')
  const title = useRef<HTMLHeadingElement>(null)
  useLayoutEffect(() => { title.current?.focus() }, [page])
  const { model: m, message, failure, recheck } = useManaged(api, page)
  const v = m?.view
  const ThemeIcon = theme === 'system' ? Monitor : theme === 'dark' ? Moon : Sun
  const warnings = v ? [v.recovery.code, v.proxyWarning.code, v.tunWarning.code] : []
  const problems = [...new Set([...warnings, v?.problem.code, v?.rollback.code, message?.error].filter(Boolean))]
  return <div className="shell" data-theme={theme}>
    <aside>
      <div className="brand"><span><AudioLines aria-hidden /></span>juejuncn VPN</div>
      <nav aria-label="主导航">
        {navigation.map(([key, label, Icon]) => <button key={key} aria-current={page === key ? 'page' : undefined}
          onClick={() => go(key)}><Icon aria-hidden />{label}</button>)}
      </nav>
      <div className="settings">
        <label><ThemeIcon aria-hidden /><select aria-label="外观" value={theme} onChange={e => setTheme(e.target.value)}>
          <option value="system">跟随系统</option><option value="light">浅色</option><option value="dark">深色</option>
        </select><ChevronDown aria-hidden /></label>
        <button disabled={!m || m.blocked} onClick={() => m?.run('退出', (a, r) => a.Exit(r), '', { recover: true })}>
          <Power aria-hidden />{m?.busy === '退出' ? '退出中' : '退出'}</button>
      </div>
    </aside>
    <main>
      <header><h1 ref={title} tabIndex={-1}>{page === 'home' ? '运行概览' : navigation.find(([key]) => key === page)?.[1]}</h1>
        <div>{v && <><span className="badge" data-tone={ready(v) ? '可操作' : recovery(v) || v.stale && v.phase === 'ready' ? '待确认' : phase(v)}>
          <i />{phase(v)}</span>
          {v.kind && <span className="small">{core(v.kind)} {version(v.version)}</span>}
          {ready(v) && <span className="small">HTTP {v.http} · SOCKS {v.socks}</span>}</>}
          <button disabled={!failure && (!m || !!m.busy || m.interrupting)} onClick={m ? m.refreshPage : recheck}>
            <RefreshCw aria-hidden className={m?.busy === '刷新' ? 'spin' : ''} />{failure ? '重试' : '刷新'}
          </button>
        </div>
      </header>
      <Notice code={failure} />
      {!m && !failure && <section className="panel loading" role="status"><LoaderCircle className="spin" />正在读取托管状态…</section>}
      {m && v && <>
        {recovery(v) && <section className="recovery stack" role="alert">
          <h2><CircleAlert aria-hidden />恢复未完成，已暂停常规写入</h2>
          <p>请先核对恢复记录和系统接入。恢复失败时保留窗口与记录，不能跳过恢复退出。</p>
          {page !== 'settings' && <div><button onClick={() => go('settings')}>检查系统接入</button></div>}
        </section>}
        {problems.map(code => <Notice key={code} code={code} status={code === message.error ? message.status : undefined} />)}
        {v.rolledBack && <div role="status" className="alert">切换失败，已回退到上次成功计划。请核对入口和接入状态。</div>}
        {(m.busy || v.operationId) && <div className="row inset" role="status">
          <LoaderCircle className="spin" aria-hidden />{m.busy ? m.busy + '处理中…' : '托管操作进行中…'}
          {v.operation === 'test' && page !== 'tests' && <button onClick={() => go('tests')}>查看测试任务</button>}
          {v.operationId && v.operation !== 'test' && !v.operation.endsWith('_status') && <button disabled={m.interrupting}
            onClick={() => m.run('取消等待', (a, r) => a.CancelWait(r, v.operationId), '等待结束，请核对最终状态。', { interrupt: true })}>取消等待</button>}
          {v.operationId && <span className="small">已提交的变更不会撤销。</span>}
        </div>}
        {message?.success && <div className="panel block receipt" role="status">{message.success}</div>}
        <Workspace key={JSON.stringify([page, v.generation, v.revision])} m={m} page={page} go={go} target={target} />
      </>}
    </main>
  </div>
}
