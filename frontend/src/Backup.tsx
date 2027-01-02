import { useState } from 'react'
import { Archive, FolderOpen } from 'lucide-react'
import { Confirm, Facts, Notice } from './common'
import { idle, type ArchiveCounts, type RestorePreview } from './managed'
import { usePreview, useQuery, type Model } from './useManaged'

function validCounts(c?: ArchiveCounts) {
  return !!c && [c.profiles, c.sources, c.nodes, c.groups, c.rules, c.missingNodes, c.missingSources]
    .every(n => Number.isSafeInteger(n) && n >= 0) && c.missingNodes <= c.nodes && c.missingSources <= c.sources
}

function Summary({ counts, before }: { counts: ArchiveCounts; before?: ArchiveCounts }) {
  const value = (k: keyof ArchiveCounts) => before ? before[k] + ' → ' + counts[k] : counts[k]
  return <Facts rows={[
    ['配置', value('profiles')], ['来源', value('sources')], ['节点', value('nodes')],
    ['分组', value('groups')], ['路由规则', value('rules')], ['缺少连接信息', value('missingNodes')],
  ]} />
}

function Missing({ counts }: { counts: ArchiveCounts }) {
  return counts.missingNodes || counts.missingSources ? <p className="archive-warning">
    {counts.missingNodes} 个节点缺少连接信息，{counts.missingSources} 个来源缺少地址。请重新导入，缺失时无法启动相关配置或更新来源。
  </p> : null
}

export function Backup({ m }: { m: Model }) {
  const { data, loading, error } = useQuery(m, (a, r) => a.BackupPreview(r))
  const [confirm, show] = useState(false)
  const valid = data && validCounts(data.counts) && typeof data.localAvailable === 'boolean' && typeof data.restored === 'boolean'
  function save(mode: 'redacted' | 'windows') {
    show(false)
    void m.run('创建备份', (a, r) => a.ExportArchive(r, mode), '备份已校验并导出。请妥善保管归档文件。')
  }
  return <div className="archive-grid">
    <section className="panel block archive-panel">
      <h2><Archive aria-hidden />托管备份</h2>
      {loading ? <p role="status">正在读取备份范围…</p> : !valid ? <Notice code={error || 'invalid_response'} /> : <>
        {data.restored && <p role="status">已恢复至修订 {m.view.revision}。请核对配置后再手动启动。</p>}
        <Summary counts={data.counts} />
        <Missing counts={data.counts} />
        <p>脱敏备份保留分组选择、路由和设置，移除别名、来源地址及节点连接信息。规则中的域名和网段仍可能敏感。</p>
        <p>请选择新的 .jvbackup 文件。已有文件不会被覆盖。</p>
        <div className="row">
          <button disabled={m.disabled} onClick={() => save('redacted')}>创建脱敏备份</button>
          {data.localAvailable && <button disabled={m.disabled} onClick={() => show(true)}>本机完整备份</button>}
        </div>
        {confirm && <Confirm title="确认备份受保护信息" action="确认本机备份" disabled={m.disabled}
          cancel={() => show(false)} accept={() => save('windows')}>
          <p>包含现有来源地址、别名及连接凭据，使用 Windows 当前账户保护。更换设备或账户后可能无法恢复。</p>
          <p>仅保存已有数据，无法补回缺失的连接信息。请选择新的 .jvbackup 文件。</p>
        </Confirm>}
      </>}
      {m.busy === '创建备份' && <progress aria-label="正在生成并校验备份" />}
    </section>
    <RestorePanel m={m} />
  </div>
}

function RestorePanel({ m }: { m: Model }) {
  const { plan, preview, accept, clear, opener } = usePreview<RestorePreview>(m)
  const stopped = idle(m.view) && !m.view.proxyActive && m.view.mode !== 'tun'
  const valid = plan && validCounts(plan.before) && validCounts(plan.after) &&
    (plan.mode === 'windows' || plan.mode === 'redacted') &&
    [plan.settingsChanged, plan.singBoxSelected, plan.xraySelected, plan.mihomoSelected].every(b => typeof b === 'boolean')
  return <section className="panel block archive-panel">
    <h2><FolderOpen aria-hidden />从归档恢复</h2>
    <p>选择可信的 .jvbackup 备份（最多 32 MiB）。先校验并预览，确认后整份替换当前配置与设置。</p>
    <p>恢复不安装内核，不连接网络，也不会修改系统代理、TUN 或登录启动。</p>
    {!stopped && <p className="archive-warning">确认恢复前请停止内核、恢复系统代理并完成 TUN 清理。</p>}
    <div><button disabled={m.disabled} onClick={() => preview((a, r) => a.PreviewRestore(r))}>选择恢复文件</button></div>
    {m.busy === '预览' && <progress aria-label="正在校验备份" />}
    {m.busy === '恢复归档' && <progress aria-label="正在恢复归档" />}
    {plan && <Confirm title="确认替换当前配置" action="确认恢复" opener={opener}
      disabled={m.disabled || !valid || !stopped} cancel={clear}
      accept={() => accept(id => void m.run('恢复归档', (a, r) => a.RestoreArchive(r, id)))}>
      {!valid ? <Notice code="invalid_response" /> : <>
        <p>{plan.mode === 'windows' ? '本机完整备份' : '脱敏备份'}已通过校验。下方依次为当前数量和恢复后数量。</p>
        <Summary counts={plan.after} before={plan.before} />
        <Missing counts={plan.after} />
        <p>{plan.settingsChanged ? '本地设置将被替换。' : '本地设置无变化。'}
          sing-box {plan.singBoxSelected ? '已选版' : '未核实版本'}，Xray {plan.xraySelected ? '已选版' : '未核实版本'}，mihomo {plan.mihomoSelected ? '已选版' : '未核实版本'}。</p>
        <p>{stopped ? '确认仅本次有效，恢复后保持停止。' : '请取消预览，停止内核并清理系统接入后重新选择。'}</p>
      </>}
    </Confirm>}
  </section>
}
