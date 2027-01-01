import { useState } from 'react'
import { Activity, ArrowDown, ArrowUp, Network } from 'lucide-react'
import { bytes, core, decimal, localName, ready, timestamp, type SampleStatus } from './managed'
import { Notice } from './common'
import { useQuery, useSampling, type Model } from './useManaged'

const limit = 50
const reasons: Record<string, string> = {
  xray_unverified: '当前 Xray 统计能力未经验证。', disabled: '此运行计划未启用观测。',
  hidden: '采样已暂停。', no_sample: '尚无有效样本，请等待下一次采样。', connections_unsupported: '当前内核不提供逐连接明细。',
}
function available(m: Model, status?: SampleStatus) {
  return status && status.revision === m.view.runningRevision && status.source === m.view.kind &&
    status.available && !status.stale && !status.code
}
function Status({ m, loading, status, error }: { m: Model; loading: boolean; status?: SampleStatus; error?: string }) {
  if (loading) return <p role="status">正在读取样本…</p>
  if (error && error !== 'stats_unavailable') return <Notice code={error} />
  if (!error && status && available(m, status)) return <p className="small">{core(status.source)} · {timestamp(status.at)}</p>
  if (status && (status.revision !== m.view.runningRevision || status.source !== m.view.kind)) return <Notice code="stale_generation" />
  return <p role="status" className="stale">{status && Object.hasOwn(reasons, status.reason) ? reasons[status.reason]
    : status?.stale ? '样本已过期，等待重新采样。' : '统计不可用，请核对观测授权和版本能力。'}</p>
}

export function Traffic({ m }: { m: Model }) {
  const [wanted, toggle] = useState(true)
  const v = m.view
  const supported = ready(v) && v.observing
  const { sampling, error, loading, retry } = useSampling(m, supported && wanted)
  return <>
    <section className="panel block">
      <div className="heading"><h2><Activity aria-hidden />当前会话</h2>
        <button className="login-switch" role="switch" aria-label="流量采样" aria-checked={sampling}
          disabled={!supported || loading} onClick={() => error && wanted ? retry() : toggle(!wanted)}>
          <i />{loading ? '开启中…' : sampling ? '采样中' : error ? wanted ? '重试采样' : '停采待核对' : '已暂停'}</button></div>
      <p>仅在此页可见时采样。速率按每秒字节显示，缺少有效样本时不估算总量或速率。</p>
      <Notice code={error} />
      {!ready(v) ? <p role="status">运行入口未就绪，暂不能采样。</p>
        : !v.observing ? <p role="status">统计不可用，请核对运行计划、内核能力和观测授权。</p>
        : !wanted && <p role="status">{error ? '已停止读取，宿主停采状态待核对。' : '采样已暂停，已停止读取。'}</p>}
      {v.kind === 'xray' && <p>Xray 暂不提供逐连接明细。</p>}
    </section>
    {sampling && <Samples m={m} />}
  </>
}

function Samples({ m }: { m: Model }) {
  const [offset, turn] = useState(0)
  const totals = useQuery(m, (a, r) => a.Traffic(r), { every: () => 1000 })
  const page = useQuery(m, (a, r) => a.Connections(r, offset, limit), {
    every: () => 1000, key: String(offset), enabled: m.view.kind !== 'xray',
  })
  const t = totals.data
  const p = page.data
  const rows = p?.items ?? []
  const valid = p && Number.isSafeInteger(p.total) && p.total >= 0 && p.offset === Math.min(p.total, offset) &&
    rows.length <= limit && p.offset + rows.length <= p.total
  return <>
    <section className="panel block">
      <h2>速率与累计流量</h2>
      <Status m={m} loading={totals.loading} error={totals.error} status={totals.partial?.status} />
      {t && available(m, t.status) && <div className="channels">
        <div className="channel"><h3>上传</h3>
          <div><span><ArrowUp aria-hidden />当前速率</span><strong>{decimal(t.uploadBps, ' B/s')}</strong></div>
          <div><span>累计上传</span><strong>{bytes(t.uploadTotal)}</strong></div>
        </div>
        <div className="channel"><h3>下载</h3>
          <div><span><ArrowDown aria-hidden />当前速率</span><strong>{decimal(t.downloadBps, ' B/s')}</strong></div>
          <div><span>累计下载</span><strong>{bytes(t.downloadTotal)}</strong></div>
        </div>
      </div>}
    </section>
    {m.view.kind !== 'xray' && <section className="panel block">
      <h2><Network aria-hidden />连接明细</h2>
      <Status m={m} loading={page.loading} error={page.error} status={page.partial?.status} />
      {p && available(m, p.status) && (!valid ? <Notice code="invalid_response" /> : <>
        <p>共 {p.total} 条{p.truncated ? '（已截断）' : ''} · 仅显示本地出口编号</p>
        {rows.length ? <div className="table-wrap" tabIndex={0} role="region" aria-label="连接明细">
          <table aria-label="当前连接"><thead><tr>{['协议', '出口', '持续时间', '上传', '下载'].map(h => <th key={h} scope="col">{h}</th>)}</tr></thead>
            <tbody>{rows.map((row, i) => <tr key={i}>
              <td data-label="协议">{row.protocol === 'tcp' ? 'TCP' : row.protocol === 'udp' ? 'UDP' : '未知'}</td>
              <td data-label="出口">{row.outbound ? localName(row.outbound, '节点') : '未知'}</td>
              <td data-label="持续时间">{decimal(row.durationMs, ' ms')}</td>
              <td data-label="上传">{bytes(row.upload)}</td><td data-label="下载">{bytes(row.download)}</td>
            </tr>)}</tbody>
          </table>
        </div> : <p>{offset ? '连接数量已变化，请返回上一页。' : '当前没有连接。'}</p>}
      </>)}
      <div className="row">
        <button disabled={!offset} onClick={() => turn(Math.max(0, offset - limit))}>上一页</button>
        <span className="small">第 {offset / limit + 1} 页</span>
        <button disabled={!valid || !available(m, p?.status) || offset + limit >= p.total} onClick={() => turn(offset + limit)}>下一页</button>
      </div>
    </section>}
  </>
}
