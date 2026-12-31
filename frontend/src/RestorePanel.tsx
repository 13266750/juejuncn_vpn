import { FileCheck2, FolderOpen, LoaderCircle } from 'lucide-react'
import { useLayoutEffect, useState } from 'react'
import type { BackupPart, RestoreProgress } from './business'
import { bytes, Confirm, Facts, Notice } from './common'
import { PartChoices, partNames } from './PartChoices'
import type { Controller } from './useBusiness'
import { platforms, type Restore } from './useRestore'

type Props = { restore: Restore; parts: BackupPart[]; model: Controller }
const stages = new Map([
  ['hashing', '本地校验中'], ['uploading', '上传中'], ['inspecting', '正在检查归档'], ['pending', '等待检查结果'],
  ['failed', '归档检查失败'], ['interrupted', '上传或校验已中断'], ['discarding', '正在丢弃上传'],
  ['complete', '等待核实检查结果'], ['rejected', '本次应用被拒绝'],
])
function Progress({ progress: p }: { progress: RestoreProgress }) {
  const valid = Number.isSafeInteger(p.receivedBytes) && Number.isSafeInteger(p.sizeBytes) &&
    p.receivedBytes >= 0 && p.sizeBytes > 0 && p.receivedBytes <= p.sizeBytes
  return <div className="stack">
    <strong role="status">{stages.get(p.state) ?? '状态待核对'}</strong>
    {p.state === 'uploading' && valid && <>
      <progress aria-label="服务端已确认" value={p.receivedBytes} max={p.sizeBytes} />
      <span className="small">服务端已确认 {bytes(p.receivedBytes)} / {bytes(p.sizeBytes)}</span>
    </>}
  </div>
}

function Risks() {
  return <>
    <p>建议先备份当前数据。连接可能中断，恢复自有系统代理后可能直连。应用后 Throne 将重启，不能通过丢弃上传撤销。</p>
    <p>本机管理接口、端口、隧道和系统集成等设备项保留。部分规则可能跳过，调用外部程序或读取本机文件的配置可能被上游拒绝。</p>
  </>
}

function Review({ restore, parts }: Pick<Props, 'restore' | 'parts'>) {
  const { flow, canApply } = restore
  const { archive, progress } = flow
  const [selected, select] = useState<string[]>([])
  const [confirm, ask] = useState(false)
  const available = parts.filter(p => archive?.parts.includes(p.id))
  const chosen = available.filter(p => selected.includes(p.id)).map(p => p.id)
  const disabled = !canApply || !chosen.length
  useLayoutEffect(() => { if (disabled) ask(false) }, [disabled])
  if (!archive || !progress) return null
  return <div className="stack" aria-label="归档摘要">
    <strong className="ok row"><FileCheck2 />归档检查完成</strong>
    <Facts rows={[
      ['来源平台', platforms.get(archive.platform)], ['创建时间（来源本地）', archive.createdAt || '未提供'],
      ['归档大小', bytes(progress.sizeBytes)],
    ]} />
    <strong>可恢复部件 · {partNames(parts, archive.parts)}</strong>
    <p>敏感部件可能包含明文认证资料及本地隐私。仅勾选要替换的部分。</p>
    <PartChoices label="恢复" parts={available} selected={chosen} select={select} disabled={!canApply || confirm} />
    <div className="stack inset">
      <strong>将替换 · {chosen.length ? partNames(parts, chosen) : '尚未选择'}</strong>
      <Risks />
    </div>
    <div><button className="danger" disabled={disabled} onClick={() => ask(true)}>应用恢复</button></div>
    {confirm && <Confirm title="确认替换现有数据" action="确认替换并重启" disabled={disabled}
      cancel={() => ask(false)} accept={() => { ask(false); if (!disabled) void restore.apply(chosen) }}>
      <strong>将被替换 · {partNames(parts, chosen)}</strong>
      <Risks />
    </Confirm>}
  </div>
}

function Outcome({ restore: { receipt }, parts, model }: Props) {
  if (!receipt) return null
  const { outcome, reply } = receipt
  const data = reply?.data
  const code = reply?.issue.code
  return <div className="stack inset" aria-label="应用结果">
    {outcome === 'applied' && data ? <>
      <strong role="status">上游报告已应用，等待重启后核对</strong>
      <p>报告替换 · {partNames(parts, data.restored)}</p>
      <p>跳过规则 · {data.skippedRules} 条</p>
    </> : <strong role="status">{outcome === 'rejected' ? '上游明确拒绝，可丢弃仍存在的上传。'
      : outcome === 'recheck' ? '提交未通过，请先复查并重新确认。'
      : outcome === 'applying' ? '仍在处理，等待上游重启。'
      : '应用结果待核对，不能撤销或重复提交。'}</strong>}
    {code !== model.desktop.restoreRecovery?.issue.code && code !== model.desktop.proxyWarning?.code &&
      <Notice issue={reply?.issue} />}
    {data?.readback.code !== code && <Notice issue={data?.readback} title="运行状态回读异常" />}
    {outcome === 'rejected' && <p>请核对版本和配置兼容性，必要时使用上游桌面端处理。</p>}
  </div>
}

export function RestorePanel(props: Props) {
  const { restore, model, parts } = props
  const { busy, flow, cancellation, canCancel, canChoose, canCheck, sealed, receipt } = restore
  const { stage, progress, issue, readback, expired } = flow
  const busyLabel = busy === 'apply' ? '正在复查归档、恢复代理并提交，请等待…'
    : busy === 'cancel' ? '正在取消并核对丢弃结果…' : '等待选择文件，可在对话框中取消…'
  const blocked = model.writeBlocked || sealed
  const missing = [issue, readback, receipt?.reply?.issue, receipt?.reply?.data?.readback]
    .some(p => p?.code === 'not_found' || p?.status === 404)
  const duplicate = [receipt?.reply?.issue.code, model.desktop.restoreRecovery?.issue.code].includes(issue?.code)
  return <>
    {!blocked && !busy && !progress?.restoreId && stage !== 'transfer' && <div className="stack archive-source">
      <div><button disabled={!canChoose} onClick={restore.choose}><FolderOpen />选择恢复文件</button></div>
      <p className="small">请选择项目、缓存、日志和应用数据目录之外的普通文件。上传到本机 Throne 并检查后，仍需确认才能替换。</p>
    </div>}
    {busy && <strong className="row" role="status"><LoaderCircle className="spin" />{busyLabel}</strong>}
    {!busy && !blocked && progress && stage !== 'review' && !receipt && <Progress progress={progress} />}
    {!busy && !blocked && stage === 'review' && <Review restore={restore} parts={parts} />}
    {!busy && !blocked && stage === 'inspect' && <p>正在核对可恢复部件。等待期间可取消，上传完成不会替换数据。</p>}
    {cancellation && (cancellation === 'unconfirmed' ? <strong role="alert">丢弃结果未确认，请先复查。</strong>
      : cancellation === 'local' ? <p role="status">已结束本地等待，无法确认远端是否已停止。</p>
      : <p role="status">已丢弃上传并核对。</p>)}
    <Outcome {...props} />
    {!receipt && sealed && <p>恢复结果待核对，不能撤销或重复提交。</p>}
    {!duplicate && <Notice issue={issue} />}
    {readback?.code !== issue?.code && <Notice issue={readback} title="回读未确认" />}
    {missing && <p>请核对上传是否已过期或端点是否可用。未能确认删除。</p>}
    {['inspect_failed', 'archive_invalid'].includes(issue?.code ?? '') &&
      <p>请核对归档来源与版本兼容性，必要时使用上游桌面端处理。</p>}
    {expired && <p role="status">自动检查已停止，请手动复查。上游可能仍在处理。</p>}
    {(canCancel || canCheck) && <div className="row">
      {canCheck && <button onClick={restore.recheck}>复查</button>}
      {canCancel && <button className="danger" onClick={restore.cancel}>
        {progress?.restoreId ? '丢弃上传' : '取消等待'}</button>}
    </div>}
    {canCancel && <p className="small">取消只结束本地等待。若已建立上传，将请求丢弃并核对结果。</p>}
  </>
}
