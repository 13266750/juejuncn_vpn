import { useState } from 'react'
import { Activity, Archive, FileOutput, FolderOpen } from 'lucide-react'
import { core, phase, ready, version, type Go } from './managed'
import { Facts, Notice, yesNo } from './common'
import { useQuery, type Model } from './useManaged'

function Availability({ loading, error }: { loading: boolean; error?: string }) {
  if (loading) return <p role="status">正在检查可用性…</p>
  // The current bridge has no archive workflow. Even a truthy reply cannot
  // establish that an artifact was written, verified or restored.
  return error === 'unavailable' ? <p role="status">托管服务尚未开放此功能。</p> :
    <Notice code={error || 'invalid_response'} />
}

export function Diagnostics({ m, go }: { m: Model; go: Go }) {
  const info = useQuery(m, (a, r) => a.Diagnostics(r))
  const [requested, inspect] = useState<number>()
  const check = requested === m.round
  const archive = useQuery(m, (a, r) => a.ExportDiagnostics(r), { enabled: check })
  const data = info.data
  const v = data?.runtime
  const valid = v && v.generation === m.view.generation && v.revision === m.view.revision
  return <>
    <section className="panel block">
      <div className="heading"><h2><Activity aria-hidden />托管状态检查</h2>
        <button className="link" onClick={() => go('settings')}>核对接入与恢复</button></div>
      <p>以下为本次读取的本地检查结果。如运行状态已改变，请刷新核对。</p>
      <Notice code={info.error} />
      {info.loading ? <p role="status">正在读取诊断状态…</p> : !info.error && (data && valid ?
        <Facts rows={[
          ['配置目录', data.catalogOpen ? '已打开' : '未打开'], ['核心仓储', data.registryOpen ? '已打开' : '未打开'],
          ['分类日志', data.logsAvailable ? '可用' : '不可用'], ['运行状态', phase(v)], ['核心', v.kind ? core(v.kind) + ' ' + version(v.version) : '无'],
          ['入口验证', ready(v) ? '已核实' : '未核实'], ['已验证版本', yesNo(v.verified)], ['观测', yesNo(v.observing)],
          ['已回退', yesNo(v.rolledBack)], ['保存修订', v.revision], ['运行修订', v.runningRevision || '无'], ['上次成功', v.lastGoodRevision || '无'],
        ]} /> : <Notice code="invalid_response" />)}
      <div><button className="link" onClick={() => go('logs')}>查看运行事件</button></div>
    </section>
    <section className="panel block">
      <div className="heading"><h2><FileOutput aria-hidden />诊断归档</h2><span className="stale">未启用 · 待 M6</span></div>
      <p>托管诊断尚无归档预览和导出能力。检查只读取可用性，不生成文件。</p>
      <div className="row"><button disabled={check || m.disabled} onClick={() => inspect(m.round)}>检查导出可用性</button>
        <button disabled>导出诊断</button></div>
      {check && <Availability {...archive} />}
    </section>
  </>
}

export function Backup({ m }: { m: Model }) {
  const backup = useQuery(m, (a, r) => a.BackupPreview(r))
  const restore = useQuery(m, (a, r) => a.RestoreStatus(r))
  return <div className="archive-grid">
    <section className="panel block archive-panel">
      <h2><Archive aria-hidden />托管备份</h2><span className="stale">未启用 · 待 M6</span>
      <p>尚不能预览备份范围、生成或校验归档。本页不会写入文件。</p>
      <Availability {...backup} />
      <div><button disabled>创建备份</button></div>
    </section>
    <section className="panel block archive-panel">
      <h2><FolderOpen aria-hidden />从归档恢复</h2><span className="stale">未启用 · 待 M6</span>
      <p>尚不能检查归档内容或确认恢复结果。本页不会打开文件或替换现有配置。</p>
      <Availability {...restore} />
      <div><button disabled>选择恢复文件</button></div>
    </section>
  </div>
}
