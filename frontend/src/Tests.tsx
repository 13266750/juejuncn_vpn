import { useState } from 'react'
import { Gauge, Globe } from 'lucide-react'
import { explain, localName, protocol, ready, supportsTCP, type NodeView, type TestItemView, type TestPlanView, type TestTarget } from './managed'
import { Confirm, Notice } from './common'
import { usePreview, useQuery, type Model } from './useManaged'

const tcp = 'tcp_connect'
const https = 'proxy_https'
const tcpNotice = '直接解析并连接所选节点的配置端口，解析服务和节点可能看到本机网络信息。仅测 TCP 建连耗时，不验证代理可用性。'
const httpsNotice = '通过本机 HTTP 入口向固定内置目标 Cloudflare（cp.cloudflare.com/generate_204）发送一次 HTTPS 请求。目标可见出口地址和时间，当前策略可能直连并暴露本机公网地址。'
const maxTargets = 20

export function Tests({ m, target }: { m: Model; target?: TestTarget }) {
  const v = m.view
  const active = ready(v) && v.runningRevision > 0
  const list = useQuery(m, (a, r) => a.Nodes(r, v.runningProfileId), { key: v.runningProfileId, enabled: active && !!v.runningProfileId })
  const running = new Set(v.runningNodes)
  const nodes = (list.data ?? []).filter(n => running.has(n.id))
  const usable = nodes.filter(n => supportsTCP(n.protocol))
  const validTarget = target && target.generation === v.generation && target.profileId === v.runningProfileId &&
    target.runningRevision === v.runningRevision && running.has(target.nodeId)
  const [chosen, select] = useState<string[]>(validTarget ? [target.nodeId] : [])
  const [kind, chooseKind] = useState(tcp)
  const { plan, preview, accept, clear, opener } = usePreview<TestPlanView>(m)
  const selected = usable.filter(n => chosen.includes(n.id))
  const locked = m.disabled || !active
  const canTest = chosen.length > 0 && chosen.length <= maxTargets && chosen.length === selected.length
  const ids = kind === tcp ? chosen : []
  const verified = plan && plan.kind === kind && plan.runningRevision === v.runningRevision &&
    ids.length === (plan.nodeIds?.length ?? 0) && ids.every((id, i) => id === plan.nodeIds?.[i])
  function inspect(type: string) {
    chooseKind(type)
    void preview((a, r) => a.PreviewTest(r, type, type === tcp ? chosen : []))
  }
  async function start(id: string) {
    const result = await m.run('启动测试', (a, r) => a.StartTest(r, id))
    if (!result || result.error || !m.scope.active) return
    const job = result.data
    if (!job?.id || job.kind !== kind || job.runningRevision !== v.runningRevision) {
      return m.notify({ error: 'invalid_response' })
    }
    m.trackTest({ generation: v.generation, runningRevision: job.runningRevision, id: job.id })
  }
  return <>
    {!active && <p className="panel block" role="status">当前入口未就绪，请先在首页核对运行计划。测试不会自动启动内核。</p>}
    {(active || v.operation === 'test') && m.testId && <Job key={m.testId} m={m} nodes={nodes} />}
    <div className="managed-grid">
      <section className="panel block">
        <h2><Gauge aria-hidden />节点 TCP 建连</h2>
        <p>{tcpNotice}</p>
        {active && <>
          <Notice code={list.error} />
          {list.loading && v.runningProfileId && <p role="status">正在读取运行节点…</p>}
          {(!list.loading || !v.runningProfileId) && !list.error && <>
            {(nodes.length < running.size || target && (!validTarget || !usable.some(n => n.id === target.nodeId))) &&
              <p role="alert">运行代次已变化或节点已消失，请重新核对目标。</p>}
            {!usable.length ? <p>运行计划中没有可选的 TCP 节点。</p> :
              <fieldset disabled={locked}><legend>运行节点（已选 {selected.length} / {maxTargets}）</legend>
                <div className="pick-list">{usable.map(n =>
                  <label className="choice" key={n.id}>
                    <input type="checkbox" checked={chosen.includes(n.id)}
                      disabled={chosen.length >= maxTargets && !chosen.includes(n.id)}
                      onChange={e => select(e.target.checked ? [...chosen, n.id] : chosen.filter(id => id !== n.id))} />
                    {localName(n.label, '节点')} · {protocol(n.protocol)}
                  </label>)}</div>
              </fieldset>}
            {chosen.length > 0 && <div><button className="link" disabled={locked} onClick={() => select([])}>清空选择</button></div>}
          </>}
        </>}
        <div><button className="primary" disabled={locked || !canTest} onClick={() => inspect(tcp)}>预览 TCP 测试</button></div>
      </section>
      <section className="panel block">
        <h2><Globe aria-hidden />当前出口验证</h2>
        <p>{httpsNotice}</p>
        <p>验证当前策略路径是否返回预期的空响应，无法据此确定实际使用的出口节点。</p>
        <div><button className="primary" disabled={locked} onClick={() => inspect(https)}>预览出口验证</button></div>
      </section>
    </div>
    {plan && <Confirm title="确认测试范围" action="确认开始测试" cancel={clear} opener={opener}
      disabled={locked || !verified || kind === tcp && !canTest} accept={() => accept(start)}>
      <strong>{kind === tcp ? '直接建连 · ' + selected.map(n => localName(n.label, '节点')).join('、') : '当前策略路径 · HTTPS'}</strong>
      <p>{kind === tcp ? tcpNotice : httpsNotice}</p>
      {!verified && <Notice code="invalid_response" />}
    </Confirm>}
  </>
}

function Job({ m, nodes }: { m: Model; nodes: NodeView[] }) {
  const id = m.testId
  const v = m.view
  const query = useQuery(m, (a, r) => a.Job(r, id), {
    enabled: !m.interrupting,
    every: j => j?.id === id && j.runningRevision === v.runningRevision && j.state === 'running' ? 800 : 0,
  })
  const job = query.data
  const valid = job?.id === id && job.runningRevision === v.runningRevision && [tcp, https].includes(job.kind) &&
    ['running', 'canceled', 'completed'].includes(job.state)
  const pending = valid ? job.state === 'running' : v.operation === 'test' && v.operationId === id
  const canCancel = !m.interrupting && !m.busy && (!v.operationId || v.operation === 'test' && v.operationId === id)
  return <section className="panel block" aria-label="测试任务">
    <div className="heading"><h2>测试任务</h2>
      <strong role="status">{m.interrupting ? '正在取消…' : query.loading ? '正在核对任务…' : !valid ? '结果待核对'
        : pending ? '测试中' : job.state === 'canceled' ? '已取消' : '测试结束'}</strong>
      {pending && <button disabled={!canCancel} onClick={() =>
        m.run('取消测试', (a, r) => a.CancelJob(r, id), '', { interrupt: true })}>取消测试</button>}
    </div>
    <Notice code={query.error || (!query.loading && !valid ? 'invalid_response' : '')} />
    {valid && <ol>{job.results?.map((item, i) => {
      const node = nodes.find(n => n.id === item.nodeId)
      return <li key={i} className="heading">
        <strong>{job.kind === https ? '当前策略路径' : node ? localName(node.label, '节点') : '节点待核对'}</strong>
        <span>{item.stage === 'queued' ? '排队' : item.stage === 'resolve' ? '解析' : item.stage === tcp ? 'TCP 建连'
          : item.stage === https ? 'HTTPS 验证' : '阶段未知'}</span>
        <span>{item.viaProxy ? '经本机代理入口' : job.kind === tcp ? '直接建连' : '入口未证实'}</span>
        <span>{resultText(item, job.kind === https, pending)}</span>
      </li>
    })}</ol>}
  </section>
}

function resultText(item: TestItemView, proxy: boolean, pending: boolean) {
  if (item.code) return explain(item.code)
  const ms = item.latencyMs
  if (ms === null) return pending ? '等待结果' : '无耗时记录'
  if (!Number.isSafeInteger(ms) || ms < 0 || proxy !== item.viaProxy || item.stage !== (proxy ? https : tcp)) return '结果待核对'
  return ms + ' ms'
}
