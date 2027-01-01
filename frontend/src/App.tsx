import { useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import {
  Activity, ArrowRight, AudioLines, Check, ChevronDown, CircleAlert, CircleDashed,
  Cpu, FolderOpen, House, ListChecks, LoaderCircle, Monitor, Moon, Play,
  Power, RefreshCw, Server, Square, Sun, Waypoints, X, Archive, ChartNoAxesCombined,
  Files, FileText, Gauge, Route, Rss, Settings, PackageOpen, Download,
} from 'lucide-react'
import type { Business, Node, Page } from './business'
import { Workspace } from './Workspace'
import { CoreManagement } from './CoreManagement'
import type { CoreAPI } from './useCores'
import { ArchiveAlerts, restoreLocked, type RestoreNote } from './ArchiveRecovery'
import { snapshotWarning } from './Recovery'
import { Landscape } from './Landscape'
import { useDesktop, type Action, type Desktop, type Issue, type Snapshot } from './useDesktop'

const phases: Record<string, string> = {
  not_installed: '未安装', starting: '启动中', ready: '可操作',
  degraded: '降级', error: '错误', stopping: '停止中', stopped: '已停止',
}
const degradation: Record<string, string> = {
  core_gave_up: '核心已停止重试', core_unavailable: '核心不可用', kill_switch_failed: '断网保护未生效',
  api_unavailable: '管理接口不可用', tun_unavailable: '虚拟网卡不可用', resume_suppressed: '已阻止自动恢复',
  vpn_auth_failed: '上游认证未通过', vpn_challenge_pending: '上游正在等待额外验证',
}
const operations: Record<string, string> = {
  check: '安装预检', launch: '启动进程', readiness: '就绪检查', exit: '进程退出', shutdown: '停止进程', discover: '安装发现',
}
const protection: Record<string, string> = { off: '未启用', arming: '准备中', armed: '已启用', failed: '未生效' }
const states: Record<string, string> = { idle: '空闲', connecting: '连接中', running: '运行中', stopping: '断开中' }
const time = (value: string) => new Date(value).toLocaleTimeString('zh-CN', { hour12: false })
const unknown = '待确认'

function status(v: Snapshot, stale: boolean) {
  if (v.discovery === 'multiple') return ['待选择', '找到多个安装', '请核对来源并选择本次使用的安装，选定后再启动。']
  if (v.discovery === 'rejected') return ['错误', '安装未通过检查', '请检查主程序与配套核心的版本、架构和目录权限。']
  if (v.discovery === 'not_installed') return ['未安装', '未找到 Throne', '请从官方渠道安装完整的 Throne 1.5.0 发行包，或选择已有安装中的主程序。']
  if (v.pending === 'exit' || v.pending === 'stop' || v.phase === 'stopping')
    return ['停止中', '正在等待进程退出', '确认进程停止前，请保留窗口。']
  if (v.pending === 'start' || v.phase === 'starting')
    return ['启动中', !v.processAlive ? '正在预检安装和目录' : !v.apiReachable ? '正在检查管理接口' : '正在核对核心状态',
      '取消只会结束本地等待，已启动的进程可能继续运行。']
  if (v.phase === 'degraded') return ['降级', degradation[v.degraded] ?? '运行能力受限', '已暂停业务操作，请核对诊断信息并保留当前保护设置。']
  if (v.phase === 'error') return ['错误', v.processAlive ? '进程仍在运行' : '启动未完成', v.processAlive ? '请核对诊断信息。确认停止之前不会启动新进程。' : '请检查诊断信息，处理后再尝试启动。']
  if (v.phase === 'ready') {
    if (stale || !v.canOperate) return ['待确认', '正在核对运行状态', '上次结果仅供参考，等待新的就绪检查。']
    return ['可操作', v.nodeRunning ? '节点正在运行' : '核心已就绪', v.nodeRunning ? '节点运行状态来自上游，应用的实际流量路径需单独确认。' : '管理接口可用，当前没有运行中的节点。']
  }
  if (v.phase === 'stopped') return ['已停止', 'Throne 尚未启动', '请确认安装来源。启动使用独立数据目录，不会自动恢复上次连接。']
  return [phases[v.phase] ?? '未知', '状态待核对', '请刷新或查看诊断摘要。']
}

type Submit = (name: Action, index?: number) => void

function Hero({ v, stale, disabled, submit, cores }: {
  v: Snapshot; stale: boolean; disabled: boolean; submit: Submit; cores?: () => void
}) {
  const [badge, title, hint] = status(v, stale)
  const installed = v.discovery === 'found'
  return <section className="hero panel" aria-label="实例状态">
    <Landscape />
    <div className="hero-body">
      <div className="badges" role="status">
        <span className="badge" data-tone={badge}><i />{badge}</span>
        {stale && <span className="stale">快照已陈旧</span>}
      </div>
      <h2>{title}</h2>
      <p>{hint}</p>
      {v.discovery === 'multiple' && <div className="actions">
        {v.candidates?.map(c => <button key={c.index} disabled={disabled || !v.canChoose}
          onClick={() => submit('ChooseCandidate', c.index)}>{c.index + 1} · {c.source}<ArrowRight /></button>)}
      </div>}
      <div className="actions">
        {installed && <>
          <button className={v.canStop ? '' : 'primary'} disabled={disabled || !v.canStart}
            onClick={() => submit('Start')}><Play />启动</button>
          <button className={v.canStop ? 'primary' : ''} disabled={disabled || !v.canStop}
            onClick={() => submit('Stop')}><Square />停止</button>
        </>}
        {v.canCancel && <button disabled={disabled} onClick={() => submit('CancelWait')}><X />取消本地等待</button>}
        {cores && (!installed || v.phase === 'error') &&
          <button className="primary" onClick={cores}><Download />{v.discovery === 'not_installed' ? '下载核心' : '打开核心管理'}</button>}
        {v.canChoose && <button className={installed ? 'plain' : cores ? '' : 'primary'} disabled={disabled}
          onClick={() => submit('SetInstallation')}><FolderOpen />{installed ? '更换安装' : '选择已有安装'}</button>}
        {(!installed || v.canChoose) && <button disabled={disabled || !v.canChoose} onClick={() => submit('Rediscover')}><RefreshCw />重新发现</button>}
      </div>
    </div>
  </section>
}

function Checkpoints({ v, stale }: { v: Snapshot; stale: boolean }) {
  const rows = [
    { name: '进程存活', Icon: Cpu, ok: v.processAlive, no: v.phase === 'starting' ? '正在启动' : '未运行' },
    { name: 'API 可达', Icon: Server, ok: v.apiReachable, no: !v.processAlive ? '未检查' : v.phase === 'starting' ? '检查中' : '不可达' },
    { name: '节点运行', Icon: Waypoints, ok: v.nodeRunning, no: v.nodeState ? states[v.nodeState] ?? unknown : '未确认' },
  ]
  return <section className="checks panel" aria-label="检查点">
    {rows.map(({name, Icon, ok, no}, i) => <div className="check" key={name}>
      <span className="icon"><Icon /></span>
      <div><h3>{name}</h3>
        <span className={ok && !stale ? 'good' : ''}>
          {ok && !stale ? <Check /> : <CircleDashed />}
          {stale && i > 0 ? '待复核' : ok ? ['存活', '可达', '运行中'][i] : no}
        </span>
      </div>
    </div>)}
  </section>
}

function Details({ v }: { v: Snapshot }) {
  const known = !!v.nodeState
  const supported = (ok: boolean) => !known ? unknown : ok ? '支持' : '不支持'
  const capability = (value: string, warning: boolean) => warning ? value + ' · 预检提示权限不足' : value
  const mode = !known ? unknown : [v.tun && 'TUN', v.systemProxy && '系统代理'].filter(Boolean).join(' + ') || '本地入口'
  const rows = [
    ['安装来源', v.discovery === 'found' ? v.candidates?.[0]?.source ?? unknown : '未选择'],
    ['Throne 版本', v.version || unknown], ['核心版本', v.coreVersion || unknown],
    ['核心状态', !known ? unknown : v.coreAlive ? '运行中' : '未运行'],
    ['当前配置 ID', known ? v.profileId || '无' : unknown],
    ['上游模式', mode], ['无界面运行', supported(v.headless)],
    ['TUN 能力', capability(v.tunKnown ? supported(v.tunCapable) : unknown, v.tunPrivilegeWarning)],
    ['断网保护能力', capability(supported(v.protectionCapable), v.killSwitchPrivilegeWarning)],
    ['断网保护状态', protection[v.protection] ?? unknown],
  ]
  return <section className="panel details">
    <h2>运行信息</h2>
    <dl>{rows.map(([key, value]) => <div key={key}><dt>{key}</dt><dd>{value}</dd></div>)}</dl>
    <p className="note">模式和能力由上游报告，系统网络设置未在此检查。</p>
  </section>
}

function Diagnostics({ v, expand }: { v: Snapshot; expand?: () => void }) {
  const entries = v.diagnostics ?? []
  return <section className="panel history">
    <div className="heading"><h2>{expand ? '最近诊断' : '诊断摘要'}</h2>
      {expand ? <button className="link" onClick={expand}>查看全部<ArrowRight /></button>
        : <span className="small">当前代次 · 最多 24 条</span>}
    </div>
    {!entries.length ? <div className="empty"><ListChecks /><strong>暂无诊断记录</strong><p>运行检查后，摘要将显示在这里。</p></div> :
      <ol>{entries.slice(0, expand ? 3 : 24).map((entry, index) =>
        <li key={entry.at + entry.operation + index}>
          <div className="meta"><strong>{operations[entry.operation] ?? '状态检查'}</strong>
            <time dateTime={entry.at}>{time(entry.at)}</time><span>{entry.elapsedMs} ms</span>
            {entry.version && <span>v{entry.version}</span>}
          </div>
          <code>{entry.result.code || 'ok'}{entry.result.detail && ' · ' + entry.result.detail}
            {entry.result.status > 0 && ' · ' + entry.result.status}</code>
          {entry.result.hint && <p>{entry.result.hint}</p>}
        </li>)}</ol>}
  </section>
}

function Alert({ issue }: { issue: Issue }) {
  return <div role="alert" className="alert"><CircleAlert /><div>
    <strong>{issue.hint}</strong>
    <code>{issue.code}{issue.detail && ' · ' + issue.detail}{issue.status > 0 && ' · ' + issue.status}</code>
  </div></div>
}

const navigation = [
  ['home', '首页', House], ['profiles', '配置', Files], ['groups', '订阅与分组', Rss],
  ['routes', '路由', Route],
  ['tests', '测试', Gauge], ['traffic', '连接与流量', ChartNoAxesCombined], ['logs', '日志', FileText],
  ['diagnostics', '诊断', Activity], ['settings', '设置', Settings], ['cores', '核心管理', PackageOpen],
  ['backup', '备份与恢复', Archive],
] as const

export function App({ api }: { api: Desktop | (Desktop & Business & CoreAPI) }) {
  const [page, go] = useState<Page>('home')
  const [note, remember] = useState<RestoreNote>()
  const diagnostics = page === 'diagnostics'
  const title = useRef<HTMLHeadingElement>(null)
  useLayoutEffect(() => { title.current?.focus() }, [page])
  const [theme, setTheme] = useState('system')
  const { view: v, error, offline, checking, action, submit, retry } = useDesktop(api)
  const writeBlocked = !!v && restoreLocked(v, note)
  const stale = !!(v?.stale || offline || checking || writeBlocked)
  const disabled = !!action || offline || checking
  const loading = !!v?.pending || !!action
  const phase = v?.phase === 'ready' && (!v.canOperate || !!v.pending || disabled || stale)
    ? '待复核' : v && phases[v.phase]
  const warning = v && 'GetBusinessSnapshot' in api ? snapshotWarning(v) : undefined
  const shown = [warning?.code, v?.backupWarning?.code, v?.restoreRecovery?.issue.code]
  const problem = [error, v?.notice, v?.problem].find(p => p?.code && !shown.includes(p.code))
  const ThemeIcon = theme === 'system' ? Monitor : theme === 'dark' ? Moon : Sun

  function overview(node?: Node, old = false, access?: ReactNode) {
    if (!v) return null
    // Diagnostics keep M1 lifecycle evidence but must not contradict the
    // business stream while the supervisor is waiting for its next probe.
    const summary = !node ? v : {
      ...v, nodeState: node.state, nodeRunning: node.running,
      profileId: node.hasProfile ? String(node.profileId) : '',
      tun: node.tun, systemProxy: node.systemProxy, protection: node.killSwitch,
    }
    return <>
    {!node && v.restartNeeded && <div className="alert"><CircleAlert />有修改需要重启节点后才能生效。</div>}
    <Hero v={summary} stale={stale || old} disabled={disabled} submit={submit}
      cores={!diagnostics && 'CoreList' in api ? () => go('cores') : undefined} />
    <Checkpoints v={summary} stale={stale || old} />
    {access}
    {diagnostics && <section className="panel facts" aria-label="运行环境">
      <span>实例代次 <b>{v.generation}</b></span><span>回环管理端口 <b>{v.port}</b></span>
      <span>协议 <b>API v1</b></span><span>客户端 <b>v0.4.0</b></span>
      {'GetBusinessSnapshot' in api && <button className="link" onClick={() => go('backup')}>管理备份</button>}
    </section>}
    <div className={diagnostics ? 'columns expanded' : 'columns'}>
      {!diagnostics && <Details v={summary} />}
      <Diagnostics v={v} expand={diagnostics ? undefined : () => go('diagnostics')} />
      {diagnostics && <Details v={summary} />}
    </div>
    </>
  }

  return <div className="shell" data-theme={theme}>
    <aside>
      <div className="brand"><span><AudioLines /></span>juejuncn VPN</div>
      <nav aria-label="主导航">
        {navigation.map(([key, label, Icon]) => <button key={key} aria-current={page === key ? 'page' : undefined}
          disabled={key === 'cores' && !('CoreList' in api)} onClick={() => go(key)}><Icon aria-hidden />{label}</button>)}
      </nav>
      <div className="settings">
        <label><ThemeIcon /><select aria-label="外观" value={theme} onChange={e => setTheme(e.target.value)}>
          <option value="system">跟随系统</option><option value="light">浅色</option><option value="dark">深色</option>
        </select><ChevronDown /></label>
        <button disabled={!v || !!action || v.pending === 'exit' || v.pending === 'stop' || v.pending === 'discover'}
          onClick={() => submit('Exit')}><Power />{action === 'Exit' || v?.pending === 'exit' ? '退出中' : '退出'}</button>
      </div>
    </aside>
    <main>
      <header><h1 ref={title} tabIndex={-1}>{page === 'home' ? '运行概览' : navigation.find(([key]) => key === page)?.[1]}</h1>
        <div>{v && <><span className="badge" data-tone={phase === '待复核' ? '待确认' : phase}>
          <i />{phase ?? '未知'}</span>
          <span className="small">更新于 {time(v.updatedAt)}</span></>}
          <button disabled={!!action || !offline && (!v || (!v.canRefresh && !v.canChoose))}
            onClick={() => offline ? retry() : submit('Refresh')}>
            <RefreshCw className={loading ? 'spin' : ''} />{offline ? '重试' : '刷新'}
          </button>
        </div>
      </header>
      {offline && <div className="alert" role="alert"><CircleAlert />无法读取桌面宿主状态。请重试，操作结果以重新核对为准。</div>}
      {!v && !offline && <section className="panel loading" role="status"><LoaderCircle className="spin" />正在检查安装和本地状态…</section>}
      {v && <>
        {problem?.code && !['not_installed', 'choose_installation'].includes(problem.code) && <Alert issue={problem} />}
        <ArchiveAlerts desktop={v} note={note} page={page} go={go} proxyCode={warning?.code} />
        {v.phase === 'degraded' && 'GetBusinessSnapshot' in api &&
          <div className="alert">{degradation[v.degraded] ?? '运行能力受限'}。请核对诊断，当前暂停业务操作。</div>}
        {'GetBusinessSnapshot' in api ? <Workspace key={v.generation} api={api} desktop={v}
          writeBlocked={writeBlocked} remember={remember} note={note}
          blocked={disabled} page={page} go={go} overview={overview} refresh={retry}
          preferences={<select aria-label="界面外观" value={theme} onChange={e => setTheme(e.target.value)}>
            <option value="system">跟随系统</option><option value="light">浅色</option><option value="dark">深色</option>
          </select>}
          controls={<button disabled={disabled || !v.canStop} onClick={() => submit('Stop')}><Square />停止实例</button>} />
          : overview()}
        {'CoreList' in api && <CoreManagement open={page === 'cores'} api={api} desktop={v}
          refresh={retry} blocked={disabled || writeBlocked} verifying={!!note} home={() => go('home')} />}
      </>}
    </main>
  </div>
}
