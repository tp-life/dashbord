/** 复盘的远端证据仅在当前预览中有效。读取与采纳分开，取消、切换报告或授权变化均停止读取，不自动把平台信息写入正文。 */
import { useEffect, useRef, useState } from 'react'
import { api, useLiveEvent } from './runtime'

type Scope = { kind: string; day: string; end: string; zone: string; plan: string; base: string }
type Run = { id: string; revision: string; sha: string; status: string; at: string; attempt?: number }
type Artifact = { name: string; bytes: number; expired: boolean; expires?: string; digest?: string }
type Sample = { provider: string; checked: string; runs: Run[]; artifacts: Artifact[]; hidden: number; partial: boolean }
type Props = {
  project: string; version: string; range: Scope; details: Record<string, string>
  append: (field: string, text: string) => void
}

/** 接收 run（单条运行）、sample（平台采样），返回带来源和时刻的可编辑文本，无异常。避免把平台运行状态解释为发布或故障结论。 */
function runFact(run: Run, sample: Sample) {
  const attempt = run.attempt ? ' · 尝试 ' + run.attempt : ''
  return sample.provider + ' 运行 #' + run.id + attempt + ' · 提交 ' + run.sha + ' · ' + run.status +
    ' · 平台更新 ' + run.at + ' · 核对 ' + sample.checked
}

/** 接收 item（经服务端过滤的产物），返回平台元数据的单行摘要，无异常。名称仅作行内代码，摘要来源与实物校验明确区分。 */
function artifactFact(item: Artifact) {
  const expires = item.expires ? ' · 到期 ' + item.expires : ' · 到期时间未知'
  return '产物 `' + item.name + '` · ' + item.bytes + ' 字节' + expires +
    (item.expired ? ' · 已过期' : ' · 可下载性未核实') +
    (item.digest ? ' · 平台摘要 ' + item.digest : ' · 无可核实的平台摘要') + ' · 未下载校验'
}

/** 接收项目、预览版本、期间和草稿回调（Props），返回运行与单次产物核对区。失败只清除本次请求对应的数据，手工正文不受影响。 */
export function ReportCI({ project, version, range, details, append }: Props) {
  const [sample, setSample] = useState<Sample>()
  const [selected, setSelected] = useState<string>()
  const [artifacts, setArtifacts] = useState<Sample>()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const active = useRef<AbortController | null>(null)
  const release = range.kind === 'release'
  const runField = release ? 'CI 结论' : '故障时间线'
  const artifactField = release ? '产物与校验依据' : '证据与原因'

  /** 无参数清理本次访问，无返回值或异常。先取消未完成的请求，避免刷新后旧账号的结果重新出现。 */
  function clear() {
    active.current?.abort()
    active.current = null
    setBusy(false)
    setError('')
    setSample(undefined)
    setSelected(undefined)
    setArtifacts(undefined)
  }

  /** 接收宿主事件，权限、账号或运行可能变化时撤下暂存证据。无返回值，不主动重读平台。 */
  useLiveEvent(event => {
    if (['projects.changed', 'projects.ci', 'features.changed', 'reset'].includes(event.type)) clear()
  })

  /** 无参登记卸载清理，返回取消函数。父组件按项目和预览范围重新挂载，不保留跨报告的平台结果。 */
  useEffect(() => () => active.current?.abort(), [])

  /** 接收 run（可选，指定时只核对该运行的产物），返回 Promise<void>。超时和权限错误要求人工重读，不后台重试。 */
  async function read(run?: Run) {
    if (active.current) return
    const ctrl = new AbortController()
    active.current = ctrl
    setBusy(true)
    setError('')
    if (!run) setSample(undefined)
    setSelected(run?.id)
    setArtifacts(undefined)
    try {
      const data = await api<Sample>('/api/projects-hub/' + encodeURIComponent(project) + '/reports/ci', {
        method: 'POST', signal: ctrl.signal, timeoutMs: 23000,
        body: JSON.stringify({ range, version, run: run?.id, revision: run?.revision }),
      })
      if (ctrl.signal.aborted) return
      if (!data.checked || !Array.isArray(data.runs) || !Array.isArray(data.artifacts)) throw new Error('平台没有返回有效证据')
      if (run) setArtifacts(data)
      else setSample(data)
    } catch (e) {
      if (!ctrl.signal.aborted) {
        // 身份或运行变化也可能仅在读取产物时被发现。整份列表失效后不能继续从旧样本采纳。
        setSample(undefined)
        setSelected(undefined)
        setError(e instanceof Error ? e.message : '平台核对失败，请重新生成报告')
      }
    } finally {
      if (active.current === ctrl) {
        active.current = null
        setBusy(false)
      }
    }
  }

  /** 接收 field（报告栏目）和 text（可见采样内容），返回单项采纳按钮，无异常。按完整文本避免重复追加同一份快照。 */
  function adopt(field: string, text: string) {
    const stored = details[field]?.includes(text)
    return <button type="button" className="ui-btn ui-btn-sm" disabled={busy || stored} onClick={() => append(field, text)}>
      {stored ? '已加入草稿' : '加入「' + field + '」'}
    </button>
  }

  return <section className="space-y-2 rounded-md border border-hairline-soft p-3">
    <h4 className="font-medium">平台 CI 与产物</h4>
    <p className="text-muted">点击后访问当前 GitHub 或 GitLab 仓库，按报告时区筛选最近 20 条运行{range.plan && '，仅核对目标版本提交'}。只读取元数据，已加入草稿的文字会随报告导出或保存。</p>
    <div className="flex flex-wrap gap-2">
      <button type="button" className="ui-btn ui-btn-sm" disabled={busy} onClick={() => void read()}>{sample ? '重新核对运行' : '从平台读取运行'}</button>
      {(sample || busy) && <button type="button" className="ui-btn ui-btn-sm" onClick={clear}>{busy ? '取消读取' : '清空平台样本'}</button>}
    </div>
    {busy && <p role="status">正在核对{selected ? '所选运行与产物' : '仓库和运行'}…</p>}
    {error && <p role="alert">{error}</p>}
    {sample && <>
      <p>采样时间 {sample.checked}{sample.partial && ' · 清单可能不完整，请到平台查看其他运行'}</p>
      {!sample.runs.length && <p>本次样本没有匹配的运行，无法据此判断期间是否执行过 CI。</p>}
      <ul className="max-h-80 space-y-3 overflow-auto">
        {sample.runs.map(run => <li key={run.id} className="space-y-1 border-t pt-2">
          <p className="break-all">{runFact(run, sample)}</p>
          <div className="flex flex-wrap gap-2">
            {adopt(runField, runFact(run, sample))}
            <button type="button" className="ui-btn ui-btn-sm" disabled={busy} onClick={() => void read(run)}>核对产物</button>
          </div>
          {selected === run.id && artifacts && <div className="space-y-2 pl-3">
            <p>产物核对时间 {artifacts.checked} · 平台清单按运行归属，不能证明来自某次尝试或已部署。</p>
            {artifacts.partial && <p>仅核对首批作业或产物，清单可能不完整。</p>}
            {artifacts.hidden > 0 && <p>已隐藏 {artifacts.hidden} 项敏感或格式异常的记录。</p>}
            {!artifacts.artifacts.length && <p>本批没有可展示的产物。</p>}
            {artifacts.artifacts.map((item, index) => <div key={index}>
              <p className="break-all">{artifactFact(item)}</p>
              {adopt(artifactField, artifacts.provider + ' 运行 #' + run.id + ' · 提交 ' + run.sha + ' · 核对 ' + artifacts.checked + ' · ' + artifactFact(item))}
            </div>)}
          </div>}
        </li>)}
      </ul>
    </>}
  </section>
}
