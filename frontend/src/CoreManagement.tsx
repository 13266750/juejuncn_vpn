import { useEffect, useState } from 'react'
import { Cpu, Download } from 'lucide-react'
import { bytes, core, explain, idle, kinds, timestamp, version, type CoreCapabilities, type InstalledView,
  type ReleaseList, type ReleaseView } from './managed'
import { Confirm, Notice } from './common'
import { useQuery, type Model } from './useManaged'

const phases: Record<string, string> = {
  queued: '已排队', downloading: '下载中', verifying: '校验中', extracting: '解压中',
  installing: '安装中', done: '已安装', canceled: '已取消', failed: '下载失败',
}
function Capabilities({ value: c }: { value: CoreCapabilities }) {
  return <div className="marks">
    <span className={c.verified ? 'tag' : 'stale'}>{c.verified ? '已审批' : '未经审批，不可运行'}</span>
    <span className="small">观测{c.observation ? '支持' : '不可用'} · TUN {c.tun ? '支持' : '不可用'}</span>
  </div>
}

type Choice = { item: InstalledView; revision: number } | { item: ReleaseView; expires: string }
function CoreColumn({ m, kind, pending, manifest }: { m: Model; kind: string; pending: boolean; manifest: string }) {
  const local = useQuery(m, (a, r) => a.CoreList(r, kind), { key: manifest })
  const [offers, setOffers] = useState<ReleaseList>()
  const [choice, choose] = useState<Choice>()
  const [expired, expire] = useState(false)
  const current = local.data
  const name = core(kind)
  const locked = m.disabled || pending
  const canSelect = !locked && idle(m.view) && !m.view.proxyActive && !!current
  useEffect(() => {
    if (!offers) return
    const id = window.setTimeout(() => {
      expire(true)
      choose(c => c && 'expires' in c ? undefined : c)
    }, Math.min(60000, Math.max(0, Date.parse(offers.expiresAt) - Date.now())))
    return () => window.clearTimeout(id)
  }, [offers])
  async function fetchVersions() {
    setOffers(undefined)
    expire(false)
    const result = await m.run('查询' + name, (a, r) => a.CoreAvailable(r, kind), '', { inspect: true })
    if (result && !result.error && result.data?.kind === kind) setOffers(result.data)
  }
  function confirm() {
    if (!choice) return
    choose(undefined)
    if ('expires' in choice) {
      setOffers(undefined)
      if (!(Date.parse(choice.expires) > Date.now())) return m.notify({ error: 'preview_expired' })
      void m.run('下载', (a, r) => a.CoreDownload(r, kind, choice.item.tag), '已提交下载，请查看任务结果。')
    } else if (canSelect && choice.revision === current.revision) {
      void m.run('选版', (a, r) => a.CoreSetActive(r, kind, choice.item.version, choice.revision), '已设置活动版本，启动前请预览计划。')
    }
  }
  return <section className="panel block" aria-label={name}>
    <div className="heading"><h2><Cpu aria-hidden />{name}</h2>
      {current && <span className="tag">{current.selected ? '已选 ' + version(current.selected) : '尚未选择'}</span>}</div>
    <Notice code={local.error} />
    {local.loading && <p>正在读取清单…</p>}
    {current && <>
      <h3>已安装版本</h3>
      {!current.installed?.length ? <p>暂无已安装版本。</p> : <ol>{current.installed.map(item =>
        <li className="stack" key={item.version}>
          <div className="heading"><strong>{version(item.version)}</strong>
            {item.version === current.selected ? <span className="tag">当前已选</span>
              : <button disabled={!canSelect || !item.capabilities.verified} onClick={() => choose({ item, revision: current.revision })}>
                设为活动版本</button>}</div>
          <Capabilities value={item.capabilities} />
          <p>{timestamp(item.installedAt)} · {bytes(item.size)}</p>
        </li>)}</ol>}
    </>}
    <div><button disabled={locked} onClick={fetchVersions}><Download aria-hidden />获取官方版本</button></div>
    {offers && <>
      <div className="heading"><h3>官方版本</h3><span className={expired ? 'stale' : 'small'}>
        {expired ? '已过期，请重新获取' : '有效至 ' + timestamp(offers.expiresAt)}</span></div>
      {offers.truncated && <p>仅显示部分版本。</p>}
      {!offers.items?.length ? <p>未找到官方候选。</p> : <ol>{offers.items.map(item => {
        const installed = current?.installed?.some(i => i.version === item.version)
        const reason = item.blocked.code || (!item.capabilities.verified ? 'version_unverified' : '')
        return <li className="stack" key={item.tag}>
          <div className="heading"><strong>{version(item.version)}</strong>
            <button disabled={locked || expired || !!installed || !!reason || !current || item.tag !== 'v' + item.version}
              onClick={() => choose({ item, expires: offers.expiresAt })}>{installed ? '已安装' : '下载'}</button></div>
          <Capabilities value={item.capabilities} />
          <p>{timestamp(item.publishedAt)} · {bytes(item.size)}</p>
          {reason && <p className="field-error">不可下载 · {explain(reason)}</p>}
        </li>
      })}</ol>}
    </>}
    {choice && <Confirm title={'expires' in choice ? '确认下载核心' : '确认切换活动版本'}
      action={'expires' in choice ? '确认下载' : '确认选用'} cancel={() => choose(undefined)} accept={confirm}
      disabled={'expires' in choice ? locked || expired : !canSelect || current?.revision !== choice.revision}>
      <strong>{name} {version(choice.item.version)} · {bytes(choice.item.size)}</strong>
      <p>{'expires' in choice ? '将从官方来源下载并安装，安装后仍需手动选择。' : '切换本地活动版本。旧版本将保留，当前不会启动内核。'}</p>
    </Confirm>}
  </section>
}

export function CoreManagement({ m }: { m: Model }) {
  const progress = useQuery(m, (a, r) => a.CoreProgress(r), {
    every: data => data?.active || m.view.operation === 'core_download' ? 900 : 0,
    key: m.view.operation === 'core_download' ? 'download' : '',
  })
  const job = progress.data
  const pending = progress.loading || !!job?.active || !!progress.error
  return <>
    <section className="panel block core-summary">
      <h2>托管核心</h2>
      <p>Windows x64 仅批准 sing-box 1.14.13 和 Xray 26.12.31，均不支持启用 TUN。请手动查询官方版本，仅可安装、选用和启动已审批的发行包。</p>
      <p>切换版本前请先停止内核并恢复系统代理。下载完成后不会自动选择或启动。</p>
    </section>
    <Notice code={progress.error} />
    {job?.jobId && <section className="panel block core-transfer" aria-label="下载任务">
      <div className="heading"><h2>{core(job.kind)} {version(job.version)}
        <span role="status">{Object.hasOwn(phases, job.phase) ? phases[job.phase] : '状态待核对'}</span></h2>
        {job.active && <button disabled={m.interrupting || !!m.busy || !!m.view.operationId && job.jobId !== m.view.operationId}
          onClick={() => m.run('取消下载', (a, r) => a.CoreCancel(r, job.jobId), '已核对下载任务，以最终清单为准。', { interrupt: true })}>取消下载</button>}</div>
      <progress aria-label="下载进度" max={Number(job.totalBytes) || 1} value={job.doneBytes ? Number(job.doneBytes) : undefined} />
      <span className="small">{bytes(job.doneBytes)} / {bytes(job.totalBytes)}</span>
      <Notice code={job.issue.code} /><Notice code={job.warning.code} />
    </section>}
    <div className="managed-grid">{kinds.map(kind =>
      <CoreColumn key={kind} kind={kind} m={m} pending={pending}
        manifest={job && !job.active && job.kind === kind ? job.jobId + ':' + job.revision : ''} />)}</div>
  </>
}
