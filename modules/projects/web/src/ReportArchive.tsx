/** 归档核对区按来源独立授权。每次重新生成报告都重新读取运行态，未采纳的证据不进入 Markdown。 */
import { useEffect, useMemo, useState } from 'react'
import { api, CAP, openLink, useCapability, useFeatures, useLiveEvent } from './runtime'
import type { ProjectRunStats } from './contract'
import { ArchiveNoteIndex } from './ProjectActivity'
import { deploymentFact, resourceFact, type ResourceObservation, type ResourceSource } from './archiveResources'

type Adoption = { text: string; append: (field: string, text: string) => void }
const field = '运行资源处置'

/** 接收 fact（已核实候选）、text（当前人工栏目）与 append（写入本页草稿），返回单项采纳入口。
 * 仅去重同一次读取，刷新不能自动替换已编辑内容或触发服务操作，无网络写入。
 */
function Candidate({ fact, text, append }: Adoption & { fact: string }) {
  const added = text.includes(fact)
  return <div className="flex flex-wrap items-center gap-2">
    <span className="min-w-0 flex-auto break-words">{fact}</span>
    <button type="button" className="ui-btn ui-btn-sm" disabled={added} onClick={() => append(field, fact)}>
      {added ? '已加入草稿' : '加入「运行资源处置」'}
    </button>
  </div>
}

/** 接收 project（当前项目）、source（能力已开启的来源）、version（string，原归档版本）和草稿操作，返回本次采样、重试及只读导航。
 * 每次刷新都卸载旧值，取消迟到请求。设备状态变化后要求重新读取，不能由脚本完成事件推断其他命令已经结束。
 */
function DeviceResource({ project, source, version, ...adoption }: Adoption & { project: string; source: ResourceSource; version: string }) {
  const [revision, setRevision] = useState(0)
  const [result, setResult] = useState<{ revision: number; fact?: string }>()
  const [changed, setChanged] = useState(false)
  const commands = source === 'active'
  const label = commands ? '本机命令' : '本机服务'
  useLiveEvent(event => {
    if (commands && event.task?.module === 'projects' && event.task.kind === 'script') setChanged(true)
  })
  useEffect(() => {
    const controller = new AbortController()
    /** 无参数，返回读取结束的 Promise。权限、超时和响应校验错误只影响该来源，不自动重试。 */
    async function load() {
      try {
        const data = await api<ResourceObservation>('/api/projects-hub/' + encodeURIComponent(project) + '/reports/' + source,
          // 仅在请求头回传原窗口版本，防止写入地址、历史记录或导航链接。
          { cache: 'no-store', headers: { 'X-Project-Archive': version }, signal: controller.signal, timeoutMs: 4000 })
        if (!controller.signal.aborted) setResult({ revision, fact: resourceFact(project, source, data) })
      } catch {
        if (!controller.signal.aborted) setResult({ revision })
      }
    }
    void load()
    return () => controller.abort()
  }, [project, source, version, revision])
  const current = result?.revision === revision ? result : undefined
  return <div className="space-y-1.5 border-t border-hairline-soft pt-2">
    <div className="flex flex-wrap items-center gap-2">
      <button type="button" className="ui-btn ui-btn-sm" onClick={() => openLink(commands
        ? { module: 'projects', tab: project, ref: 'tab:scripts' }
        : { module: 'projects', tab: 'local-services' })}>查看{label}</button>
      <button type="button" className="ui-btn ui-btn-sm" disabled={!current && !changed}
        onClick={() => { setChanged(false); setRevision(value => value + 1) }}>重新读取</button>
      {(changed || !current?.fact) && <span role="status" className="text-muted">{changed ? '运行有变化，请重新核对' :
        !current ? '正在读取…' : label + '未核实，请检查权限并重新生成报告'}</span>}
    </div>
    {!changed && current?.fact && <Candidate fact={current.fact} {...adoption} />}
  </div>
}

/** 接收 project（项目标识）、version（string，可选归档版本）、stats（可选部署统计）及草稿内容与采纳回调，返回分来源的资源和资料核对区。
 * 各来源只反映读取当时可见的本机事实。能力缺失时卸载对应组件，保留用户已确认写入的历史文字。
 */
export function ReportArchive({ project, version, stats, ...adoption }: Adoption & { project: string; version?: string; stats?: ProjectRunStats }) {
  const local = useFeatures().enabled('local')
  const services = useCapability(CAP.localServices).available
  const scripts = useCapability(CAP.projectScripts).available
  const deploy = useMemo(() => deploymentFact(stats, Date.now()), [stats])
  return <section className="space-y-3 rounded-md border border-hairline-soft p-3">
    <h4 className="font-medium">归档前核对运行资源</h4>
    <p className="text-muted">以下是当前设备可见的状态，可能超出报告日期范围，各类数量不能相加。只有手动加入的摘要随报告导出。请另行记录保留、移交或停止情况。</p>
    {deploy ? <>
      <button type="button" className="ui-btn ui-btn-sm" onClick={() => openLink({ module: 'projects', tab: project, ref: 'tab:deploy' })}>查看部署</button>
      <Candidate fact={deploy} {...adoption} />
    </> : <p>部署统计未核实</p>}
    {/* 旧预览缺少版本时不自动查询。版本改变时卸载旧组件，防止旧样本在下一次请求前短暂显示。 */}
    {!version && <p>缺少归档预览版本，请更新服务并重新生成报告。</p>}
    {version && local && services ? <DeviceResource key={'services:' + version} version={version} project={project} source="services" {...adoption} />
      : version && <p>本机服务不可用或未授权，状态未核实。</p>}
    {version && scripts ? <DeviceResource key={'active:' + version} version={version} project={project} source="active" {...adoption} />
      : version && <p>命令权限不可用，脚本、本地 CI 和工作流未核实。</p>}
    <ArchiveNoteIndex key={project} project={project} />
  </section>
}
