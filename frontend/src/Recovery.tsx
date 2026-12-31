import { useLayoutEffect, useState } from 'react'
import { ShieldAlert } from 'lucide-react'
import type { Issue, Snapshot } from './business'
import { Confirm, Notice } from './common'
import type { Controller } from './useBusiness'

export function snapshotWarning(v: Snapshot) {
  if (v.proxyWarning?.code) return v.proxyWarning
  const notice = v.notice
  if (notice.code === v.backupWarning?.code || notice.code === v.restoreRecovery?.issue.code) return
  if (notice.code && (notice.confirmExit || v.proxy?.pending ||
      ['restore_failed', 'recovery_required', 'record_failed', 'record_corrupt', 'external_change'].includes(notice.code))) return notice
}

export function ProxyIssue({ issue }: { issue?: Issue }) {
  if (!issue?.code) return null
  const manual = ['policy_locked', 'pac_configured', 'auto_detect_or_auth_unsupported',
    'irreversible_state', 'no_session', 'unsupported_platform'].includes(issue.code)
  return <>
    <Notice issue={issue} />
    {manual && <p>不能自动接管，请手动设置或联系管理员。</p>}
    {(manual || issue.openSettings) && <p>请打开系统设置，在网络的代理选项中人工核对当前用户、连接和代理配置，保留外部修改。</p>}
    {['read_failed', 'write_failed', 'readback_failed'].includes(issue.code) &&
      <p>请检查权限和系统实际设置，核对是否已回滚。</p>}
    {['record_failed', 'record_corrupt'].includes(issue.code) &&
      <p>请保留记录，核对目录权限、占用和磁盘空间，切勿直接覆盖。</p>}
  </>
}

export function useRecovery(model: Controller) {
  const { desktop, session, platform, free } = model
  const [failure, setFailure] = useState<Issue>()
  const host = snapshotWarning(desktop)
  const warning = host ?? failure
  const [message, setMessage] = useState('')
  const [exitIssue, setExitIssue] = useState<Issue>()
  async function restore() {
    if (!platform || !free) return
    setMessage('')
    setExitIssue(undefined)
    const reply = await session.mutate('restore', session.api.ProxyRestore)
    if (!reply) return
    const { data, issue } = reply
    if (issue.code || !data || data.active || data.pending) {
      setFailure(issue.code ? issue : { ...issue, code: 'recovery_required', hint: '恢复结果尚未核实。' })
      return
    }
    setFailure(undefined)
    setMessage('已核对恢复结果。请重新预览以检查外部设置。')
  }
  async function exit() {
    if (!host?.confirmExit || !platform || !free) return
    const reply = await session.mutate('confirm-exit', session.api.ProxyConfirmExit)
    if (reply?.issue.code) setExitIssue(reply.issue)
    else if (reply?.data !== true) setExitIssue({ ...host, code: 'unconfirmed', hint: '未能确认退出。' })
  }
  return { host, warning, failure, restore, message, exit, exitIssue }
}
export type Recovery = ReturnType<typeof useRecovery>

export function RecoveryBanner({ model, recovery }: { model: Controller; recovery: Recovery }) {
  const { host, warning, failure, restore, exit, exitIssue } = recovery
  const [confirm, ask] = useState(false)
  const { platform, free, gate } = model
  useLayoutEffect(() => { ask(false) }, [host?.code, host?.confirmExit, platform])
  if (!warning) return null
  return <section className="recovery stack" aria-label="代理恢复警告">
    <h2><ShieldAlert />系统代理恢复未完成</h2>
    <ProxyIssue issue={warning} />
    {failure && failure.code !== warning.code && <ProxyIssue issue={failure} />}
    <Notice issue={exitIssue} />
    <p>请保持原入口可用，人工核对后重试恢复。恢复后应用可能直连。</p>
    <div className="row">
      <button disabled={!platform || !free} onClick={restore}>{gate.exclusive === 'restore' ? '正在恢复…' : '重试恢复'}</button>
      {host?.confirmExit && <button className="danger" disabled={!platform || !free} onClick={() => ask(true)}>保留记录并退出</button>}
    </div>
    {confirm && host?.confirmExit && <Confirm title="代理尚未恢复" action="确认保留记录并退出"
      cancel={() => ask(false)} disabled={!platform || !free} accept={() => { ask(false); void exit() }}>
      <p>退出后应用可能仍指向已停止的入口，网络可能不可用。将保留恢复记录，下次启动再检查。仍要退出吗？</p>
    </Confirm>}
  </section>
}
