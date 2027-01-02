import { useState, type FormEvent } from 'react'
import { Network, Power, Settings2, ShieldCheck } from 'lucide-react'
import { core, port, ready, version, type ManagedSettings, type ProxyPlanView, type TunPlanView } from './managed'
import { usePreview, useQuery, type Model } from './useManaged'
import { Confirm, Facts, Notice, yesNo } from './common'

const fields = [['http', 'HTTP / 混合端口'], ['socks', 'SOCKS 端口'], ['clashApi', 'Clash API 端口'], ['stats', 'Stats 端口']] as const
function Preferences({ m, saved }: { m: Model; saved: ManagedSettings }) {
  const [edit, set] = useState(saved)
  const invalid = fields.some(([key]) => !port(edit[key]))
  const conflict = edit.http === edit.clashApi || new Set([edit.http, edit.socks, edit.stats]).size !== 3
  const error = invalid ? '端口须为 1024 至 65535 的整数。' : conflict ? '同一内核的监听端口不能重复。' : ''
  function save(e: FormEvent) {
    e.preventDefault()
    if (!error) void m.run('保存设置', (a, r) => a.SaveSettings(r, { ...edit, dns: 'system' }), '设置已保存，需在首页确认应用。')
  }
  return <form className="stack" onSubmit={save} noValidate>
    <div className="fields">
      {fields.map(([key, text]) => <label key={key} className="field">{text}
        <input type="number" min="1024" max="65535" required value={edit[key] || ''}
          aria-invalid={!port(edit[key])} onChange={e => set({ ...edit, [key]: Number(e.target.value) })} /></label>)}
    </div>
    {error && <span role="alert" className="field-error">{error}</span>}
    <p>sing-box 使用混合入口和 Clash API，Xray 使用 HTTP、SOCKS 和 Stats。mihomo 使用独立混合端口 2082，请勿与上方端口重复。DNS 仅支持系统解析。</p>
    <div className="fields">
      <label className="field">日志级别<select value={edit.logLevel} onChange={e => set({ ...edit, logLevel: e.target.value })}>
        <option value="error">错误</option><option value="warning">警告</option></select></label>
      <label className="choice"><input type="checkbox" checked={edit.observe} onChange={e => set({ ...edit, observe: e.target.checked })} />请求运行观测</label>
    </div>
    <p>观测仅保存偏好，实际启用取决于版本能力和隔离授权。</p>
    <div><button className="primary" disabled={m.disabled || !!error}>保存设置</button></div>
  </form>
}

const scopes: Record<string, string> = {
  wininet_default: 'Windows 当前用户', network_service: '所选网络服务', gnome_session: 'GNOME 当前会话',
}
const scopeName = (key: string) => Object.hasOwn(scopes, key) ? scopes[key] : '范围待核对'
const safeService = (s: string) => /^[\p{L}\p{N} _().+-]{1,255}$/u.test(s) && s.trim() === s && !s.startsWith('-')
const platform = { platform: true, every: () => 8000 }

function Proxy({ m }: { m: Model }) {
  const v = m.view
  const [selection, select] = useState<string[]>([])
  const [restore, confirm] = useState(false)
  const { preview, plan, clear, accept, opener } = usePreview<ProxyPlanView>(m)
  const status = useQuery(m, (a, r) => a.ProxyStatus(r, selection),
    { ...platform, key: JSON.stringify([selection, v.proxyActive, v.proxyWarning.code]) })
  const data = status.partial
  const services = (data?.services ?? []).filter(safeService)
  const allowed = selection.every(s => services.includes(s)) && selection.length <= 8 &&
    (!services.length && data?.scope !== 'network_service' || selection.length > 0)
  const pending = v.proxyWarning.code || v.recovery.code === 'proxy_recovery_required' || data?.pending
  const owned = v.proxyActive || data?.active
  const refused = status.error === 'pac_configured' || status.error === 'policy_locked'
  const external = data?.external || status.error === 'external_change' || status.error === 'external_proxy'
  const canRestore = !!(pending || owned)
  const disabled = m.disabled || !status.data || !allowed || !ready(v) || v.mode === 'tun' ||
    !!(pending || owned || external || data?.warning.code)
  return <section className="panel block">
    <h2><Network aria-hidden />系统代理</h2>
    <strong role="status">{pending ? '待恢复，请保留原入口' : refused ? '无法接管，已保留原设置' : external ? '检测到外部代理或外部改动'
      : owned ? '本应用已接管' : status.loading ? '正在检查系统代理…' : status.error ? '状态待核对' : '未接管'}</strong>
    <Notice code={status.error || data?.warning.code} />
    {external && !refused && <p>不会覆盖外部设置，请先在系统中核对。</p>}
    {data && <p>{scopeName(data.scope)}{data.hasBypass ? ' · 已设置绕过列表' : ''}
      {data.host === '127.0.0.1' && port(data.port) && data.active && ' · 127.0.0.1:' + data.port}</p>}
    {!!services.length && <fieldset disabled={!!(m.blocked || owned || pending)}><legend>作用服务（最多 8 个）</legend>
      <div className="pick-list">{services.map(s => <label className="choice" key={s}>
        <input type="checkbox" checked={(owned ? data?.selected : selection)?.includes(s) ?? false}
          disabled={selection.length >= 8 && !selection.includes(s)}
          onChange={e => select(e.target.checked ? [...selection, s] : selection.filter(x => x !== s))} />{s}</label>)}</div>
    </fieldset>}
    {selection.length > 0 && <div><button disabled={m.blocked} onClick={() => select([])}>重置范围</button></div>}
    {!ready(v) && <p>接管需要已核实的本机入口。恢复不依赖内核运行。</p>}
    {v.mode === 'tun' && <p>接管前请先关闭 TUN。</p>}
    <div className="row">
      <button disabled={disabled} onClick={() => preview((a, r) => a.ProxyPreview(r, selection))}>预览接管</button>
      <button disabled={m.blocked || !canRestore} onClick={() => confirm(true)}>恢复系统代理</button>
    </div>
    {plan && <Confirm opener={opener} title="确认接管系统代理" action="确认接管" cancel={clear}
      disabled={disabled || plan.host !== '127.0.0.1' || plan.port !== v.http || !Object.hasOwn(scopes, plan.scope) ||
        (plan.services?.length ?? 0) !== selection.length || !selection.every(s => plan.services?.includes(s))}
      accept={() => accept(id => m.run('接管', (a, r) => a.ProxyTakeover(r, id), '接管已提交，请核对代理状态。'))}>
      <p>{scopeName(plan.scope)} · {plan.services?.filter(safeService).join('、')}</p>
      <p>本次授权仅用一次。HTTP 和 HTTPS 将指向 {plan.host === '127.0.0.1' && plan.port === v.http ? '127.0.0.1:' + plan.port : '未核实的入口'}，
        保留原绕过列表。停止或切换时恢复原设置，再次接管需重新确认。</p>
    </Confirm>}
    {restore && <Confirm title="确认恢复系统代理" action="确认恢复" cancel={() => confirm(false)}
      disabled={m.blocked || !canRestore} accept={() => {
        confirm(false)
        void m.run('恢复代理', (a, r) => a.ProxyRestore(r), '已请求恢复，请核对系统代理。', { recover: true })
      }}><p>恢复本应用接管前的设置，网络路径可能变化。遇到外部改动需手动核对，恢复失败将阻止后续写入。</p></Confirm>}
  </section>
}

function Tun({ m }: { m: Model }) {
  const v = m.view
  const [clean, confirm] = useState(false)
  const { preview, plan, clear, accept, opener } = usePreview<TunPlanView>(m)
  const key = JSON.stringify([v.mode, v.phase, v.proxyActive, v.tunWarning.code])
  const info = useQuery(m, (a, r) => a.InspectTun(r), { ...platform, key })
  const status = useQuery(m, (a, r) => a.TunStatus(r), { platform: true, key, enabled: !!info.data })
  const t = info.partial
  const enabled = !!(t?.enabled || v.mode === 'tun')
  const pending = !!(v.tunWarning.code || v.recovery.code === 'tun_cleanup_pending' || t?.pending)
  const wrongCore = [v.kind, t?.kind].find(k => k === 'xray' || k === 'mihomo')
  const approved = t?.approved && v.tun && t.elevated && t.resourcesReady
  const disabled = m.disabled || pending || !ready(v) || v.proxyActive || v.kind !== 'sing-box' ||
    !info.data?.available || !!t?.warning.code || status.data !== enabled || !!wrongCore || !enabled && !approved
  return <section className="panel block">
    <h2><ShieldCheck aria-hidden />TUN</h2>
    <strong role="status">{pending ? '等待清理' : enabled ? '已启用' : info.loading ? '正在检查 TUN…' :
      !t || info.error && !t.warning.code ? '状态待核对' : '未启用'}</strong>
    <Notice code={info.error || status.error || t?.warning.code} />
    {t && <Facts rows={[['版本审批', yesNo(t.approved)], ['管理员权限', yesNo(t.elevated)], ['资源就绪', yesNo(t.resourcesReady)]]} />}
    {wrongCore ? <p>{core(wrongCore)} 不支持 TUN，请先切换到兼容的 sing-box。</p> :
      !enabled && !t?.approved && <p>缺少 TUN 审批或运行证据，当前无法启用。</p>}
    {v.proxyActive && <p>请先恢复系统代理。</p>}
    {pending && <p>请先在首页停止内核，确认已退出后再清理自有网卡、路由和 DNS。</p>}
    <div className="row">
      <button disabled={disabled} onClick={() => preview((a, r) => a.PreviewTun(r, !enabled))}>{enabled ? '预览关闭 TUN' : '预览启用 TUN'}</button>
      <button disabled={m.blocked || !pending} onClick={() => confirm(true)}>清理 TUN</button>
    </div>
    {plan && <Confirm opener={opener} title={plan.enable ? '确认启用 TUN' : '确认关闭 TUN'} action={plan.enable ? '确认启用' : '确认关闭'}
      cancel={clear} disabled={disabled || plan.enable === enabled || plan.runningRevision !== v.runningRevision ||
        plan.kind !== v.kind || plan.version !== v.version}
      accept={() => accept(id => m.run('切换 TUN', (a, r) => a.SetTun(r, id), '切换已提交，请核对 TUN 状态。'))}>
      <strong>{core(plan.kind)} {version(plan.version)} · 运行修订 {plan.runningRevision}</strong>
      <p>本次确认仅使用一次，重启会中断连接，可能短暂直连。{plan.enable ?
        '需要管理员权限。IPv4、IPv6 和 DNS 将经隧道处理，不提供断网保护。失败清理后最多恢复一次本地入口。' :
        '将核验并清理自有网卡、路由和 DNS，再恢复本地入口。清理未确认时保持停止。'}</p>
    </Confirm>}
    {clean && <Confirm title="确认清理 TUN" action="确认清理" cancel={() => confirm(false)} disabled={m.blocked || !pending}
      accept={() => { confirm(false); void m.run('清理 TUN', (a, r) => a.CleanupTun(r), '清理已提交，请核对残留状态。', { recover: true }) }}>
      <p>仅核验并清理本应用遗留的网络资源，可能改变当前网络路径。</p>
    </Confirm>}
  </section>
}

function Login({ m }: { m: Model }) {
  const state = useQuery(m, (a, r) => a.AutostartStatus(r), { platform: true })
  const conflict = state.error === 'external_change' || !!state.data && state.data.present !== state.data.enabled
  const enabled = !!state.data?.enabled
  return <section className="panel block">
    <div className="heading"><h2><Power aria-hidden />登录启动</h2>
      <button role="switch" aria-label="登录时启动界面" aria-checked={enabled} className="login-switch"
        disabled={m.disabled || !state.data || conflict}
        onClick={() => m.run('登录启动', (a, r) => a.SetAutostart(r, !enabled), '请核对登录项回读状态。')}>
        <i />{conflict ? '存在冲突' : !state.data ? '待核对' : enabled ? '已开启' : '已关闭'}</button></div>
    <Notice code={state.error} />
    {conflict && <strong role="alert">登录项被外部改写，请在系统设置中核对。</strong>}
    <p>仅为当前用户登记启动界面，不自动启动内核、接管代理或启用 TUN。</p>
  </section>
}

export function Settings({ m }: { m: Model }) {
  const settings = useQuery(m, (a, r) => a.Settings(r))
  return <>
    <div className="managed-grid"><Proxy m={m} /><Tun m={m} /></div>
    <section className="panel block"><h2><Settings2 aria-hidden />托管设置</h2>
      {settings.loading && <p>正在读取设置…</p>}
      <Notice code={settings.error} />
      {settings.data && <Preferences m={m} saved={settings.data} />}
    </section>
    <Login m={m} />
  </>
}
