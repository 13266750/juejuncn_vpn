import { useLayoutEffect, useRef, useState } from 'react'
import { ArrowRight, Check, Cpu, Download, HardDrive, Info, LoaderCircle, PackageOpen, RefreshCw } from 'lucide-react'
import type {
  CoreInstalled, CoreRelease, CoreSelection, CoreSnapshot, CoreTransfer, Issue, Result, Snapshot,
} from './business'
import { bytes, Confirm, Facts, Notice } from './common'
import { snapshotWarning } from './Recovery'
import { useCores, type CoreAPI } from './useCores'

type Props = {
  api: CoreAPI; desktop: Snapshot; refresh: () => void; home: () => void; blocked: boolean; verifying: boolean
}
type Receipt = Result<CoreSelection>
type Choice = { kind: 'download'; item: CoreRelease } | { kind: 'select'; item: CoreInstalled }
const phases: Record<string, string> = {
  preparing: '准备中', downloading: '下载中', verifying: '校验中', extracting: '解压中',
  installing: '安装中', done: '完成', failed: '失败', canceled: '已取消',
}
const compatibility = '监督器仅验证了 1.5.0，其他版本可能在启动时被拒绝（unsupported_version）。'
const backup = '各版本共用数据目录。跨版本前请先备份，回切程序不会回退数据库。'
const date = new Intl.DateTimeFormat('zh-CN', { dateStyle: 'medium', timeStyle: 'short', hour12: false })
const unsafe = /[\\/:]|\p{C}|[a-z0-9_-]{24,}|\b[a-z0-9-]+\.[a-z]{2,}\b/iu
const display = (value: string, fallback = '待核对') => value && !unsafe.test(value) ? value : fallback

function timestamp(value: string) {
  const time = Date.parse(value)
  if (Number.isFinite(time)) return <time dateTime={value}>{date.format(time)}</time>
  return display(value, '时间未知')
}

function title(item: CoreRelease) {
  const text = item.name.trim()
  return text && text.length <= 80 && !unsafe.test(text) ? text : display(item.tag)
}

function CoreNotice({ issue }: { issue?: Issue }) {
  if (!issue?.code) return null
  // Only stable codes and local hints belong here, never extra error details.
  return <Notice issue={{ code: /^[a-z_]{1,40}$/.test(issue.code) ? issue.code : 'invalid_response', hint: display(issue.hint, ''),
    detail: '', status: 0, retryable: false }} />
}

function runtime(v: Snapshot) {
  if (v.phase === 'starting') return '启动中'
  if (v.phase === 'stopping') return '停止中'
  if (v.stale) return '待复核'
  if (!v.processAlive) return '未运行'
  return 'Throne ' + display(v.version, '版本待核对') + (v.coreAlive && v.coreVersion ? ' · 核心 ' + display(v.coreVersion) : '')
}

function Current({ desktop: v, local }: { desktop: Snapshot; local?: CoreSnapshot | null }) {
  const found = v.discovery === 'found' ? display(v.candidates?.[0]?.source ?? '', '已发现 Throne') : v.discovery === 'rejected'
    ? '安装未通过检查' : v.discovery === 'multiple' ? '多个安装待选择' : '未发现'
  const selection = !local || !local.activeVersion && local.issue.code ? '待核对'
    : local.activeVersion ? display(local.activeVersion) + (local.activeValid ? ' · 已核对' : ' · 无效') : '尚未选择'
  return <section className="panel block core-summary" aria-label="核心状态">
    <div className="heading">
      <h2><Cpu aria-hidden />核心状态</h2>
      {local && <span className={local.supported ? 'tag' : 'stale'}>{local.supported ? 'Windows x64' : '仅可查看'}</span>}
    </div>
    {local?.supported === false && <div className="alert" role="status">核心管理仅支持 Windows x64，当前平台无法安装或切换。</div>}
    <Facts rows={[
      ['已选版本', selection], ['安装发现', found], ['当前运行', runtime(v)],
    ]} />
    <p className="note">下载、暂存、解压和保留的 zip 整包均在软件目录的 <code>cores</code> 内。安装后需手动选择，启动请前往首页。</p>
  </section>
}

function Version({ item, match, id }: { item: CoreInstalled | CoreRelease; match?: CoreInstalled; id: string }) {
  const installed = 'installedAt' in item
  const name = installed ? display(item.version) : title(item)
  return <div className="stack">
    <div className="row">
      <h3 id={id}>{name}</h3>
      {name !== display(item.tag) && <span className="small">{display(item.tag)}</span>}
      {match && <span className="tag"><Check aria-hidden />{match.active ? '当前已选' : '已安装'}</span>}
      {item.verifiedBaseline && <span className="tag">已验证基线 1.5.0</span>}
    </div>
    <div className="row small">
      <span>{item.size > 0 ? bytes(item.size) : '大小未知'}</span>
      <span>{installed ? '安装于 ' : '发布于 '}{timestamp(installed ? item.installedAt : item.publishedAt)}</span>
      <span>{item.supported ? '支持' : '不支持 · 需要 1.4.0 及以上稳定版及可用的 Windows x64 整包'}</span>
    </div>
  </div>
}

function Transfer({ job, cancel, disabled, canceling }: {
  job: CoreTransfer; cancel: () => void; disabled: boolean; canceling: boolean
}) {
  const known = job.totalBytes > 0
  return <section className="panel block core-transfer" aria-label="下载任务">
    <div className="heading">
      <h2><Download aria-hidden />{display(job.tag || job.version, '官方整包')}<span role="status">{phases[job.phase] ?? '待核对'}</span></h2>
      {job.active && <button disabled={disabled || canceling} onClick={cancel}>{canceling ? '正在取消' : '取消下载'}</button>}
    </div>
    <CoreNotice issue={job.issue} />
    {job.active && <>
      {job.phase === 'downloading' && known &&
        <progress aria-label="压缩包下载进度" max={job.totalBytes} value={job.doneBytes} />}
      <div className="small">压缩包已下载 {bytes(job.doneBytes)}{known && ' / ' + bytes(job.totalBytes)}</div>
      <p>有下载任务进行中。离开页面后任务会继续。取消请求无法撤销已提交的安装。</p>
    </>}
    {job.phase === 'done' && !job.issue.code && <p className="ok">已安装，可在已安装版本中选择或切换。不会自动切换或启动。</p>}
  </section>
}

// The host owns one job across page and generation changes. Remember a cancel
// intent until a terminal probe, but retire all page reads and dialogs.
export function CoreManagement({ open, ...props }: Props & { open: boolean }) {
  const [canceling, markCanceling] = useState(false)
  const committed = useRef<Receipt | undefined>(undefined)
  const [receipt, setReceipt] = useState<Receipt>()
  useLayoutEffect(() => {
    setReceipt(committed.current)
    committed.current = undefined
  }, [props.desktop.generation])
  if (!open) return null
  if (!props.desktop.generation) return <section className="panel block" role="status">正在核对桌面实例…</section>
  return <CorePage key={props.desktop.generation} {...props} receipt={receipt} selected={r => { committed.current = r }}
    canceling={canceling} markCanceling={markCanceling} />
}

function CorePage({ api, desktop: v, refresh, home, blocked, verifying, receipt, selected, canceling, markCanceling }: Props & {
  receipt?: Receipt; selected: (r: Receipt) => void; canceling: boolean; markCanceling: (value: boolean) => void
}) {
  const model = useCores(api, v.generation, refresh, selected, markCanceling)
  const { releases, progress, pending, list, loading, write } = model
  const [choice, ask] = useState<Choice>()
  const local = list?.data
  const items = local?.installed
  const job = progress?.data
  const issue = list?.issue.code ? list.issue : local?.issue
  const partial = ['active_invalid', 'install_invalid', 'cleanup_failed'].includes(issue?.code ?? '')
  const locked = !model.enabled || blocked || !!v.pending || !!pending || loading || !local?.supported ||
    !items || !!issue?.code && !partial || local.issue.code === 'state_invalid' || !job || job.active
  const needStop = v.processAlive || v.coreAlive || v.nodeRunning || v.stale || v.restartNeeded ||
    !['stopped', 'not_installed', 'error'].includes(v.phase) || !!v.pending || !!v.proxy?.active ||
    !!v.proxy?.pending || !!snapshotWarning(v) || !!v.restoreRecovery || verifying
  const match = (r: CoreRelease) => items?.find(i => i.tag === r.tag || !!r.version && i.version === r.version)
  const canDownload = (r: CoreRelease) => !locked && !releases.loading && !releases.result?.issue.code &&
    r.supported && !match(r) && releases.result?.data?.includes(r)
  const canSelect = (i: CoreInstalled) => !locked && !needStop && i.supported && !i.active && items?.includes(i)
  const confirmed = receipt?.data && receipt.data.activeVersion === local?.activeVersion && local.activeValid
    && !receipt.issue.code && !issue?.code ? receipt.data : undefined
  useLayoutEffect(() => { if (!model.enabled) ask(undefined) }, [model.enabled])

  if (model.expired) return <section className="panel block" role="status">实例已变化，正在重新核对核心状态…</section>
  return <>
    <CoreNotice issue={issue} />
    {local?.issue.code !== issue?.code && <CoreNotice issue={local?.issue} />}
    <CoreNotice issue={receipt?.issue} />
    <CoreNotice issue={model.issue} />
    <Current desktop={v} local={local} />
    {confirmed && <div role="status" className="row ok">
      已选择 {display(confirmed.activeVersion)}，可前往首页启动。{!confirmed.verifiedBaseline && '请先核对版本兼容性。'}
      <button onClick={home}>前往首页<ArrowRight aria-hidden /></button>
    </div>}
    {progress === undefined && <div role="status" className="small">正在检查下载任务…</div>}
    {progress !== undefined && !job && local?.supported !== false && <section className="panel block">
      <CoreNotice issue={progress?.issue} />
      <div className="row">下载状态未知<button onClick={model.checkProgress}>重新检查任务</button></div>
    </section>}
    {job && job.phase !== 'idle' && <Transfer job={job} disabled={!!pending || !model.enabled || !local?.supported}
      canceling={canceling} cancel={() => void write('cancel')} />}

    <section className="panel block" aria-label="已安装版本">
      <div className="heading">
        <h2><HardDrive aria-hidden />已安装版本{items && <span className="badge">{items.length}</span>}</h2>
        <button className="link" disabled={loading || !!pending} onClick={model.reload}>
          <RefreshCw aria-hidden className={loading ? 'spin' : ''} />刷新清单</button>
      </div>
      {loading && <p role="status">正在核对本地清单…</p>}
      {pending === 'select' && <p role="status">正在切换核心…</p>}
      {issue?.code === 'state_invalid' ? <p>请保留现场，检查备份。不要覆盖原状态文件。</p>
        : (partial || local?.activeVersion && !local.activeValid) &&
          <p>请保留现场并核对备份及原文件，勿覆盖状态文件。可改选完整版本，或下载另一受支持的版本后切换。</p>}
      {needStop && <p className="stale">请先停止核心并处理系统代理恢复和待核对状态，再切换版本。</p>}
      {!loading && !items && <p>已安装版本未知，请重新核对清单。</p>}
      {items?.length === 0 && local?.supported && !issue?.code && <p>尚未安装托管核心。请在下方获取官方版本，选择需要的整包。</p>}
      {!!items?.length && <ol>{items.map((i, index) => <li className="core-version" key={i.version}>
        <Version item={i} match={i.active ? i : undefined} id={'installed-' + index} />
        <button aria-describedby={'installed-' + index} disabled={!canSelect(i)} onClick={() => ask({ kind: 'select', item: i })}>
          {i.active ? '已选' : '切换到该版本'}</button>
      </li>)}</ol>}
    </section>

    <section className="panel block" aria-label="官方版本">
      <div className="heading">
        <h2><PackageOpen aria-hidden />官方版本</h2>
        {releases.loading ? <button onClick={releases.cancel}>取消本地等待</button>
          : <button className="primary" disabled={!model.enabled || local?.supported === false} onClick={releases.load}>
            <RefreshCw aria-hidden />{releases.result ? '刷新官方版本' : '获取官方版本'}</button>}
      </div>
      {releases.loading && <div role="status" className="row"><LoaderCircle aria-hidden className="spin" />正在分页获取官方版本，慢速网络下最多等待 60 秒。可取消等待，稍后重试。</div>}
      <CoreNotice issue={releases.result?.issue} />
      {!releases.result && !releases.loading && <p>点击后才会连接 GitHub 查询 Throne 官方稳定版。下载前会再次确认。</p>}
      {releases.result && !releases.result.issue.code && !releases.result.data && <p>官方版本列表未知，请手动刷新。</p>}
      {releases.result?.data?.length === 0 && !releases.result.issue.code && <p>暂无官方稳定版。</p>}
      {pending === 'download' && <p role="status">正在提交下载任务…</p>}
      {!!releases.result?.data?.length && <ol>{releases.result.data.map((r, index) => <li className="core-version" key={r.tag}>
        <Version item={r} match={match(r)} id={'release-' + index} />
        <button aria-describedby={'release-' + index} disabled={!canDownload(r)} onClick={() => ask({ kind: 'download', item: r })}>
          <Download aria-hidden />下载并安装</button>
      </li>)}</ol>}
    </section>

    <section className="panel block" aria-label="使用说明">
      <h2><Info aria-hidden />切换与兼容性</h2>
      <p>{compatibility}{backup}</p>
      <p>仅 Windows x64 支持管理。软件目录的 <code>cores</code> 会保留多版本和下载的 zip，不会自动更新、清理或删除旧版。</p>
    </section>
    {choice && (choice.kind === 'download'
      ? <Confirm title={'下载并安装 ' + display(choice.item.tag) + '？'} action="确认下载" cancel={() => ask(undefined)}
          disabled={!canDownload(choice.item)} accept={() => { ask(undefined); void write('download', choice.item.tag) }}>
          <p>需要网络访问 GitHub，下载 Throne 官方 Windows x64 整包。压缩包和解压文件将保留在软件目录。</p>
          <p>不会自动切换或启动。{compatibility}</p>
        </Confirm>
      : <Confirm title={'切换到 ' + display(choice.item.version) + '？'} action="确认切换" cancel={() => ask(undefined)}
          disabled={!canSelect(choice.item)} accept={() => { ask(undefined); void write('select', choice.item.version) }}>
          <p>切换不会启动核心。{compatibility}</p><p>{backup}</p>
        </Confirm>)}
  </>
}
