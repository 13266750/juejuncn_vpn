import { useLayoutEffect, useState, type ReactNode } from 'react'
import { Archive, CheckCircle2, LoaderCircle, ShieldAlert } from 'lucide-react'
import { LocalCleanup, type RestoreNote } from './ArchiveRecovery'
import type { BackupPart, BackupResult, Page, Result } from './business'
import { bytes, Confirm, Notice } from './common'
import { RestorePanel } from './RestorePanel'
import type { Controller } from './useBusiness'
import { useRead } from './useRead'
import { partOrder, useRestore, validParts } from './useRestore'
import { PartChoices, partNames } from './PartChoices'

const destination = '请选择受信任的本地目录，使用新的 .thrbackup 文件名。避开项目、缓存、日志和应用数据目录，已有文件不会被覆盖。'

function SaveResult({ result: { data, issue }, parts, warning }: {
  result: Result<BackupResult>; parts: BackupPart[]; warning?: string
}) {
  const saved = !issue.code && data?.saved && data.verified
  return <div className="stack inset" aria-label="备份结果">
    {issue.code !== 'canceled' && <>
      <Notice issue={issue} />
      {saved ? <>
        <strong className="ok row" role="status"><CheckCircle2 />已保存并校验 · {bytes(data.sizeBytes)}</strong>
        <p>实际部件 · {partNames(parts, data.parts)}</p>
      </> : !issue.code && <p role="alert">保存结果未确认，请核对所选目录。</p>}
    </>}
    {data?.cleanup.code && <>
      <Notice issue={data.cleanup} title="服务端副本" />
      <p>服务端临时副本可能仍存在，最多保留至闲置 10 分钟。</p>
    </>}
    {data?.fileCleanup.code && warning !== data.fileCleanup.code && <LocalCleanup issue={data.fileCleanup} />}
  </div>
}

function ExportPanel({ model, parts, locked, result, save }: {
  model: Controller; parts: BackupPart[]; locked: boolean; result?: Result<BackupResult>; save: (ids: string[]) => void
}) {
  const [selected, select] = useState<string[]>([])
  const [confirm, ask] = useState(false)
  const chosen = parts.filter(p => selected.includes(p.id)).map(p => p.id)
  const saving = model.gate.exclusive === 'backup'
  const disabled = locked || !validParts(chosen)
  useLayoutEffect(() => { if (disabled) ask(false) }, [disabled])
  return <section className="panel block archive-panel" aria-label="创建备份">
    <div className="heading"><h2><Archive />创建备份</h2><span className="small">已选 {chosen.length} / {parts.length}</span></div>
    <p>归档可能含明文凭据、订阅信息、OTP 私密资料及本地地址。请逐项勾选，妥善保管所有备份。</p>
    <PartChoices label="备份" parts={parts} selected={chosen} select={select} disabled={locked || confirm} />
    {chosen.includes('icons') && <p className="small">图标文件缺失时可能省略图标，仅选图标可能导致备份失败。</p>}
    <p className="small">{destination}</p>
    <div className="row">
      <button className="primary" disabled={disabled} onClick={() => ask(true)}>保存备份</button>
      {saving && <span role="status"><LoaderCircle className="spin" /> 正在选择位置或校验备份。可在对话框取消，开始生成后请等待。</span>}
    </div>
    {result && <SaveResult result={result} parts={parts} warning={model.desktop.backupWarning?.code} />}
    {confirm && <Confirm title="确认备份范围" action="确认并选择位置" disabled={disabled} cancel={() => ask(false)}
      accept={() => { ask(false); if (!disabled) save(chosen) }}>
      <strong>即将保存 · {partNames(parts, chosen)}</strong>
      <p>这是敏感文件，可能含明文认证资料。请勿放在共享或同步目录。</p>
      <p>{destination}</p>
    </Confirm>}
  </section>
}

export function Backup({ model, open, go, remember, access, controls }: {
  model: Controller; open: boolean; go: (page: Page) => void; remember: (note?: RestoreNote) => void
  access: ReactNode; controls: ReactNode
}) {
  const { session, visible, allowed, free, writeBlocked, online, view } = model
  const catalog = useRead(session, 'backup-parts', open && visible && !writeBlocked, session.api.BackupParts)
  const restore = useRestore(model, open, remember)
  const [result, setResult] = useState<Result<BackupResult>>()
  if (!open) return null

  const ids = catalog.data?.map(p => p.id) ?? []
  const known = (catalog.ready || writeBlocked) && !catalog.issue?.code && ids.length === partOrder.length && validParts(ids)
  const parts = known ? [...catalog.data!].sort((a, b) => partOrder.indexOf(a.id) - partOrder.indexOf(b.id)) : []
  const locked = !known || !free || !allowed || !!restore.busy || restore.sealed ||
    ['transfer', 'inspect', 'probe'].includes(restore.flow.stage)
  async function save(chosen: string[]) {
    if (locked || !validParts(chosen)) return
    setResult(undefined)
    const reply = await session.mutate('backup', (g, q) => session.api.CreateBackup(g, q, chosen))
    if (!reply) return
    if (reply.issue.code !== 'canceled' || reply.data?.cleanup.code || reply.data?.fileCleanup.code) setResult(reply)
    if (reply.data?.fileCleanup.code) session.refresh()
  }
  const diagnostics = <button onClick={() => go('diagnostics')}>查看诊断</button>
  if (writeBlocked) return <>
    <section className="panel block" aria-label="重启与核对">
      <div className="heading"><h2>重启与核对</h2><span className="stale">只读</span></div>
      <RestorePanel restore={restore} parts={parts} model={model} />
      <p>可查看进程诊断、恢复系统代理或安全停止实例。停止前将先核对本应用接管的代理。</p>
      <div className="row">{diagnostics}<button onClick={() => go('profiles')}>核对当前数据</button>{controls}</div>
      <p className="small">重连前的读数仅供参考。等待新实例就绪后，再核对配置、分组、路由和设置。</p>
    </section>
    {access}
  </>
  return <>
    {(!online || !view) && <div className="panel block">
      <div className="heading"><h2>核心尚未就绪</h2>{diagnostics}</div>
      <p>可以查看备份范围。请先在首页检查安装并启动 Throne，取得完整业务快照后再操作。</p>
    </div>}
    {!known && <section className="panel block">
      <Notice issue={catalog.issue} />
      <div className="heading"><span role="status">{catalog.loading ? '正在读取部件目录…' : '备份部件目录待核对。'}</span>
        <button disabled={catalog.loading || !free} onClick={catalog.refresh}>复查目录</button></div>
    </section>}
    <div className="archive-grid">
      <ExportPanel model={model} locked={locked} parts={parts} result={result} save={save} />
      <section className="panel block archive-panel" aria-label="从归档恢复">
        <h2><ShieldAlert />从归档恢复</h2>
        <p>只选择可信的本地 .thrbackup 文件（1 字节至 1 GiB）。完整性校验不能证明来源可信。</p>
        <RestorePanel restore={restore} parts={parts} model={model} />
      </section>
    </div>
  </>
}
