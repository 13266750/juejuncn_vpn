import { useState } from 'react'
import { Activity, FileOutput } from 'lucide-react'
import { core, phase, ready, version, type Go } from './managed'
import { Confirm, Facts, Notice, yesNo } from './common'
import { useQuery, type Model } from './useManaged'

export function Diagnostics({ m, go }: { m: Model; go: Go }) {
  const info = useQuery(m, (a, r) => a.Diagnostics(r))
  const [confirm, show] = useState(false)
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
    <section className="panel block archive-panel">
      <h2><FileOutput aria-hidden />诊断归档</h2>
      <p>导出当前运行状态、核心类型、修订号与功能可用性。摘要不含日志正文、地址和凭据，不能用于恢复配置。</p>
      <div className="row">
        <button disabled={!valid || m.disabled} onClick={() => show(true)}>导出诊断</button>
        <button className="link" onClick={() => go('backup')}>前往备份与恢复</button>
      </div>
      {m.busy === '导出诊断' && <progress aria-label="正在导出诊断" />}
      {confirm && <Confirm title="导出诊断摘要" action="选择保存位置" cancel={() => show(false)}
        disabled={!valid || m.disabled} accept={() => {
          show(false)
          void m.run('导出诊断', (a, r) => a.ExportDiagnostics(r), '诊断摘要已导出。')
        }}>
        <p>将导出操作时的状态摘要。请选择新的 JSON 文件，分享前请核对内容。</p>
      </Confirm>}
    </section>
  </>
}

export { Backup } from './Backup'
