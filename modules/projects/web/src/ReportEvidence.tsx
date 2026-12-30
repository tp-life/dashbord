/** 项目复盘的核对区只允许用户明确采纳的发布回执进入草稿，工作流、资料与部署状态仅在本机显示。 */
import { useEffect, useState } from 'react'
import { api, CAP, openLink, useCapability, useLiveEvent } from './runtime'
import { compareActivityTime, type Page } from './activityTimeline'

const labels = { plan: '本机计划变更', ci: 'CI 样本', run: '工作流', script: '本机运行', commit: '任务提交', release: '发布回执', note: '资料索引' }
export type Evidence = { source: keyof typeof labels; id?: string; title: string; at?: string; receipt?: string }

/** 接收 project（项目标识）、item（核对条目），返回空。只发起应用内只读导航，不能从记录标题或状态推导命令。 */
function inspect(project: string, item: Evidence) {
  if (!item.id) return
  if (item.source === 'note') return openLink({ module: 'notes', tab: item.id })
  if (item.source === 'plan') {
    // 事件键只用于排序。只允许通过计划模块支持的稳定任务或里程碑标识跳转。
    if (/^(task|milestone):[A-Za-z0-9_.-]{1,128}$/.test(item.id)) openLink({ module: 'projects', tab: project, ref: item.id })
    return
  }
  const ref = item.source === 'script' ? 'script:' + item.id : item.source === 'ci' ? 'run:' + item.id : item.source === 'release' ? 'release:' + item.id :
    item.source === 'commit' ? 'commit:' + item.id : 'workflow:' + item.id
  openLink({ module: 'projects', tab: project, ref })
}

type ScriptWindow = { from: string; to: string }

/**
 * 接收 project（项目标识）和 window（可选故障期间），返回本机运行摘要与刷新操作。授权丢失或请求失败时不展示旧结果。
 * 使用服务端返回的 UTC 边界，避免设备时区或夏令时与报告选择不同。运行完成后只提示复核，不会修改人工记录。
 */
function useIncidentRuns(project: string, window?: ScriptWindow) {
  const available = useCapability(CAP.projectScripts).available
  const [revision, setRevision] = useState(0)
  const [changed, setChanged] = useState(false)
  const [loaded, setLoaded] = useState<{ key: string; rows: Evidence[]; failed: boolean }>()
  const from = window?.from
  const to = window?.to
  const key = JSON.stringify([project, from, to, revision])
  useLiveEvent(event => {
    if (available && window && event.task?.module === 'projects' && event.task.kind === 'script') setChanged(true)
  })

  /** 无参数，返回取消函数。关闭报告、改变范围或丢失权限时撤销请求，迟到结果不得覆盖另一份复盘。 */
  useEffect(() => {
    setLoaded(undefined)
    setChanged(false)
    if (!available || !from || !to) return
    const controller = new AbortController()
    /** 无参读取受限来源，返回 Promise<void>。错误只影响当前来源，禁止改用无权限要求的通用检索。 */
    async function load() {
      try {
        const page = await api<Page>('/api/projects-hub/' + encodeURIComponent(project) + '/activity/scripts', {
          method: 'POST', cache: 'no-store', signal: controller.signal, timeoutMs: 4000,
          body: JSON.stringify({ source: 'script', scope: 'project', from, to }),
        })
        if (controller.signal.aborted) return
        const rows: Evidence[] = page.items.filter(item => item.project === project && item.id && item.at)
          .map(item => ({ source: 'script', id: item.id, title: item.title, at: item.at }))
        if (!rows.length) rows.push({ source: 'script', title: '期间没有仍可查看的运行记录' })
        if (page.next) rows.push({ source: 'script', title: '仅列最近 20 项，可在项目检索中继续翻页' })
        setLoaded({ key, rows, failed: false })
      } catch {
        if (!controller.signal.aborted) setLoaded({ key, rows: [], failed: true })
      }
    }
    void load()
    return () => controller.abort()
  }, [available, project, from, to, key])

  if (!available || !window) return undefined
  const current = loaded?.key === key ? loaded : undefined
  return { rows: current?.rows || [], pending: !current, failed: current?.failed, changed,
    refresh: () => setRevision(value => value + 1) }
}

/** 接收 project（项目标识）、items（本机摘要）、scriptWindow（故障期间）及 receipt（可选回执采纳入口），返回来源列表。缺失的样本明确标为未核实。 */
export function ReportEvidence({ project, items, receipt, scriptWindow }: {
  project: string; items: Evidence[]; scriptWindow?: ScriptWindow
  receipt?: { field: string; text: string; append: (field: string, text: string) => void }
}) {
  const runs = useIncidentRuns(project, scriptWindow)
  if (!items.length && !runs) return null
  // 合并只在当前核对区进行。脚本名、运行标识和状态不会经笔记保存、下载或模型润色带出。
  const timeline = runs ? [...items, ...runs.rows].sort((a, b) => compareActivityTime(a.at, b.at)) : items
  return <section className="space-y-2 rounded-md border border-hairline-soft p-3">
    <h4 className="font-medium">本机核对 · 仅手动加入草稿的回执随报告导出</h4>
    <p className="text-muted">按记录时间排列，时间以浏览器本地时区显示。计划变化仅包含当前设备记录的操作，展示当前可见标题。</p>
    {runs && <div className="flex flex-wrap items-center gap-2 text-xs text-muted">
      <span role="status">{runs.pending ? '正在读取本机运行…' : runs.failed ? '本机运行暂不可用' : runs.changed ? '运行状态已变化，请重新核对' :
        '脚本和本地 CI 仅含本机仍保留的记录，按启动或结束时间显示。'}</span>
      <button type="button" className="ui-btn ui-btn-sm" disabled={runs.pending} onClick={runs.refresh}>{runs.failed ? '重试' : '刷新本机运行'}</button>
    </div>}
    <ul className="max-h-60 space-y-1 overflow-auto">
      {timeline.map((item, index) => <li key={item.source + ':' + index} className="flex flex-wrap items-baseline gap-x-2">
        <span className="text-muted">{labels[item.source]}</span>
        {item.at && <time dateTime={item.at}>{new Date(item.at).toLocaleString()}</time>}
        {item.id ? <button className="min-w-0 break-all py-1 text-left underline" type="button" onClick={() => inspect(project, item)}>
          {item.title || '无标题'}
        </button> : <span>{item.title}</span>}
        {receipt && item.source === 'release' && item.receipt && <details className="w-full">
          <summary className="cursor-pointer">核对可采纳的发布回执</summary>
          <p className="break-all">{item.receipt}</p>
          <button type="button" className="ui-btn ui-btn-sm" disabled={receipt.text.includes(item.receipt)}
            onClick={() => item.receipt && receipt.append(receipt.field, item.receipt)}>
            {receipt.text.includes(item.receipt) ? '已加入草稿' : '加入「' + receipt.field + '」'}
          </button>
        </details>}
      </li>)}
    </ul>
  </section>
}

