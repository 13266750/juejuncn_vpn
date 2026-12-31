import { useLayoutEffect, useState, type ReactNode } from 'react'
import { Globe, Power } from 'lucide-react'
import type { GeoChange, Result } from './business'
import { bytes, Confirm, Notice, seconds } from './common'
import { CoreSettings } from './CoreSettings'
import type { Controller, Ready } from './useBusiness'
import { useRead } from './useRead'

function Login({ model }: { model: Controller }) {
  const { session, visible, platform, free, gate } = model
  const state = useRead(session, 'login', visible, session.api.AutostartStatus)
  const { data, issue } = state
  const external = issue?.code === 'external_change' || !issue?.code && data?.present && !data.enabled
  const known = state.ready && !!data && !issue?.code && !external
  const enabled = !!(data?.present && data.enabled)
  const allowed = known && platform && free && !model.writeBlocked
  async function toggle() {
    if (!allowed) return
    const reply = await session.mutate('login', (g, q) => session.api.SetAutostart(g, q, !enabled))
    if (reply) state.adopt(reply.data, reply.issue, reply.requestId)
    else state.refresh()
  }
  return <section className="panel block">
    <div className="heading"><h2><Power />登录启动</h2>
      <button disabled={!platform || state.loading || !free} onClick={state.refresh}>复查登录项</button></div>
    <div className="heading">
      <strong role="status">{gate.exclusive === 'login' ? '正在核对登记…' : external ? '登录项被外部改写，请在系统设置中核对'
        : !known ? '登录启动状态未知' : enabled ? '已登记，内容一致' : '未登记'}</strong>
      {known && <button role="switch" aria-checked={enabled} aria-label="登录时启动界面" className="login-switch"
        disabled={!allowed} onClick={toggle}><i />{enabled ? '已开启' : '已关闭'}</button>}
    </div>
    <Notice issue={issue} />
    <p>仅登记当前用户的界面程序。系统可能另行禁止登录启动，登记成功不保证登录后实际运行。</p>
  </section>
}

const files = new Set(['geoip.dat', 'geosite.dat'])
const outcomes: Record<string, string> = { downloaded: '已下载', skipped: '已跳过', failed: '下载失败' }
function Downloads({ result: { data, issue } }: { result: Result<GeoChange> }) {
  const pending = data?.downloading || issue.code === 'pending'
  return <div className="stack inset">
    <Notice issue={issue} /><Notice issue={data?.readback} title="清单回读异常" />
    {pending ? <p role="status">仍在下载，请稍后复查清单。当前清单只说明文件是否存在。</p>
      : issue.code === 'timeout' || !data?.files?.length ? <p>下载结果未知，请复查清单。</p>
      : <ol>{data.files.filter(f => files.has(f.name)).map(f => <li key={f.name}>
          <strong>{f.name} · {outcomes[f.state] ?? '结果待核对'}</strong><Notice issue={f.issue} />
        </li>)}</ol>}
  </div>
}

function Geo({ model }: { model: Ready }) {
  const { session, free, allowed, gate } = model
  const list = useRead(session, 'geo', !model.stale, session.api.GeoAssets)
  const [receipt, setReceipt] = useState<Result<GeoChange>>()
  const [confirm, ask] = useState<boolean>()
  const locked = !allowed || !free || !list.ready || !list.data || !!list.issue?.code
  useLayoutEffect(() => { ask(undefined) }, [allowed, list.result])
  async function update(onlyMissing: boolean) {
    ask(undefined)
    if (locked) return
    setReceipt(undefined)
    const reply = await session.mutate('geo', (g, q) => session.api.UpdateGeoAssets(g, q, onlyMissing))
    if (!reply) return
    setReceipt(reply)
    if (reply.data?.current) list.adopt(reply.data.current, reply.data.readback, reply.requestId)
  }
  return <section className="panel block">
    <div className="heading"><h2><Globe />地理文件</h2>
      <button disabled={model.stale || !free || list.loading} onClick={list.refresh}>复查清单</button></div>
    {list.result?.requestId !== receipt?.requestId && <Notice issue={list.issue} />}
    {!list.data ? <p>{list.loading ? '正在读取清单…' : '清单待核对。'}</p> :
      <ol>{[...files].map(name => {
        const file = list.data?.find(item => item.name === name)
        return <li key={name} className="heading"><strong>{name}</strong>
          <span className="small">{!file ? '未知' : !file.present ? '缺失' :
            '已存在 · ' + bytes(file.sizeBytes) + ' · 更新于 ' + seconds(file.updatedAtSec)}</span></li>
      })}</ol>}
    <div className="row">
      <button disabled={locked} onClick={() => ask(true)}>仅补缺失</button>
      <button disabled={locked} onClick={() => ask(false)}>全部更新</button>
      {gate.exclusive === 'geo' && <span role="status">正在等待下载结果…</span>}
    </div>
    {receipt && <Downloads result={receipt} />}
    {confirm !== undefined && <Confirm title={confirm ? '补齐缺失的地理文件' : '更新全部地理文件'} action="确认下载"
      cancel={() => ask(undefined)} disabled={locked} accept={() => update(confirm)}>
      <p>上游将访问下载源，{confirm ? '仅下载缺失文件。' : '重新下载并更新 geoip.dat 和 geosite.dat。'}</p>
    </Confirm>}
  </section>
}

export function Settings({ model, preferences, access, backup }: {
  model: Controller; preferences: ReactNode; access: ReactNode; backup: () => void
}) {
  const ready = model.online && model.view ? { ...model, view: model.view } : undefined
  return <>
    <section className="panel block">
      <div className="heading"><h2>界面偏好</h2>{preferences}</div>
      <p>外观仅在本窗口生效。关窗时会先检查代理恢复，再停止自有进程并退出。</p>
    </section>
    <Login model={model} />
    {ready ? <><CoreSettings model={ready} /><Geo model={ready} /></>
      : <section className="panel block"><h2>内核设置与地理文件</h2><p>核心就绪后可查看设置和文件清单。</p></section>}
    {access}
    <section className="panel block">
      <div className="heading"><h2>备份与恢复</h2><button onClick={backup}>管理备份</button></div>
      <p>选择要保存的部分，或先检查可信的本地归档再决定替换范围。</p>
    </section>
  </>
}
