/** 平台行的按需反查。没有展开时不订阅事件、不查询任务，也不把关联标题写入列表缓存或偏好。 */
import { useLayoutEffect, useState } from 'react'
import { api, openLink, useLiveEvent, useSettingsChanged } from './runtime'
import { validLinkedTasks, type LinkedTaskPage } from './taskDevelopmentRefs'
import { taskLinkQuery, type LinkTarget } from './taskLinkQuery'
import { useResourceVisibility } from './useResourceVisibility'

type Target = NonNullable<ReturnType<typeof taskLinkQuery>>
type Position = { scope: string; after: string }

/** 接收 project（当前项目）和 target（平台行快照），返回独立的展开入口。切换来源时卸载全部旧定位。 */
export function LinkedTasks({ project, target }: { project: string; target: LinkTarget }) {
  const query = taskLinkQuery(target)
  if (!query) return <span className="text-xs text-muted">缺少关联定位信息</span>
  return <Lookup key={JSON.stringify([project, query])} project={project} query={query} />
}

/** 接收 project（项目标识）和 query（核对过的定位参数），返回当前行按钮与展开内容。收起时释放在途查询。 */
function Lookup({ project, query }: { project: string; query: Target }) {
  const [expanded, setExpanded] = useState(false)
  return <div className="min-w-0 text-xs">
    <button type="button" className="ui-btn ui-btn-sm" aria-expanded={expanded} onClick={() => setExpanded(!expanded)}>
      {expanded ? '收起关联任务' : '查看关联任务'}
    </button>
    {expanded && <Matches project={project} query={query} />}
  </div>
}

/** 接收 project（项目标识）、query（平台对象或手工页），返回一页关联任务。跨页使用首次核对得到的范围，失效后只允许主动刷新。 */
function Matches({ project, query }: { project: string; query: Target }) {
  const visibility = useResourceVisibility()
  const [history, setHistory] = useState<Position[]>([{ scope: '', after: '' }])
  const position = history[history.length - 1]
  const [result, setResult] = useState<LinkedTaskPage>()
  const [failed, setFailed] = useState(false)
  // 用户点击时记住可见周期。浏览器合并隐藏、恢复事件时，即使中间没有渲染也不能自动查询。
  const [cycle, setCycle] = useState(visibility)
  const expired = cycle !== visibility || !cycle
  const { kind, source, object_id, page } = query

  /** 无参数和返回值。来源或项目变化后立即隐藏任务标题，禁止通过后台轮询自动恢复上轮的读取。 */
  function expire() {
    setResult(undefined)
    setCycle(0)
  }
  useSettingsChanged('git', expire)
  useLiveEvent(event => {
    if (['reset', 'features.changed', 'projects.changed'].includes(event.type)) expire()
  })

  useLayoutEffect(() => {
    setResult(undefined)
    setFailed(false)
    if (expired) return
    const controller = new AbortController()
    // 按原始字段依赖，远端轮询生成同一对象的新展示副本时不重复请求。翻页、折叠和撤权只撤销本行的读取。
    // 延后到下一次事件循环再读取，开发模式下同一次挂载的清理可以先取消定时器，避免双重平台查询。
    const timer = window.setTimeout(() => {
      void api<LinkedTaskPage>('/api/projects-hub/' + encodeURIComponent(project) + '/activity/linked-tasks', {
        method: 'POST', cache: 'no-store', signal: controller.signal, timeoutMs: 9000,
        body: JSON.stringify({ kind, source, object_id, page, ...position }),
      }).then(reply => {
        if (controller.signal.aborted) return
        if (validLinkedTasks(reply, kind, position.scope, position.after)) setResult(reply)
        else setFailed(true)
      }).catch(() => { if (!controller.signal.aborted) setFailed(true) })
    }, 0)
    return () => {
      window.clearTimeout(timer)
      controller.abort()
    }
  }, [visibility, expired, project, kind, source, object_id, page, position])

  /** 无参数，无返回值。首次前进时固定首页范围，返回首页也必须核对已选来源。没有下一页时忽略点击。 */
  function forward() {
    if (!result?.next) return
    const first = { scope: result.scope, after: '' }
    setHistory([first, ...history.slice(1), { scope: result.scope, after: result.next }])
  }

  if (!visibility) return null
  if (expired || failed) return <div className="mt-2 flex flex-wrap items-center gap-2 text-tone-warn" role="status">
    {expired ? '本次查询已失效，请重新核对。' : '无法核对关联，请刷新平台列表或重试。'}
    <button type="button" className="ui-btn ui-btn-sm" onClick={() => {
      setHistory([{ scope: '', after: '' }])
      setCycle(visibility)
    }}>从头核对</button>
  </div>
  if (!result) return <p role="status" className="mt-2 text-muted">正在核对仓库与任务…</p>

  return <div className="mt-2 space-y-2 rounded-md border border-hairline p-2">
    {!result.platform && <p className="text-tone-warn">平台身份未确认，仅显示手工填写的相同页面。</p>}
    {!result.manual && <p className="text-muted">缺少可核对的完整页面，仅显示平台身份匹配项。</p>}
    {!result.tasks.length && <p className="text-muted">当前范围没有匹配的任务。</p>}
    {result.tasks.map(row => <button type="button" key={row.id}
      className="flex w-full min-w-0 flex-wrap items-center gap-2 rounded-md px-2 py-2 text-left hover:bg-surface"
      onClick={() => openLink({ module: 'projects', tab: project, ref: 'task:' + row.id + ':' + row.key })}>
      <span className="font-mono text-muted">#{row.number}</span>
      <span className="min-w-32 flex-1 break-words">{row.title}</span>
      <span className="text-muted">{row.manual ? '手工页面' : '平台对象'}</span>
    </button>)}
    {(history.length > 1 || result.next) && <div className="flex flex-wrap items-center gap-2">
      <button type="button" className="ui-btn ui-btn-sm" disabled={history.length === 1}
        onClick={() => setHistory(history.slice(0, -1))}>上一页</button>
      <span>第 {history.length} 页</span>
      <button type="button" className="ui-btn ui-btn-sm" disabled={!result.next}
        onClick={forward}>下一页</button>
    </div>}
  </div>
}
