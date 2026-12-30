/** 项目资料页按需查询多个来源。结果只保留在当前展开的视图中，不写浏览器缓存、偏好或同步记录。 */
import { useEffect, useLayoutEffect, useState } from 'react'
import { api, CAP, Card, openLink, useCapability, useFeatures, useLiveEvent } from './runtime'
import { useResourceVisibility } from './useResourceVisibility'
import { developmentEventKey } from './taskDevelopmentRefs'
import { checkedActivityPage, labels, orderedActivity, timelinePage, type Selection, type Page, type Pages, type Positions, type Source } from './activityTimeline'

type DateRange = { from?: string; to?: string }
type Request = DateRange & { project: string; scope: string; source: Source; query: string; cursor: string; merged?: boolean }

/** 接收 day（本地日期字符串）及 after（是否取次日零点），返回 UTC 时间。空值表示开放边界，无效日期省略。 */
function dateBound(day: string, after: boolean) {
  if (!day) return undefined
  const date = new Date(day + 'T00:00:00')
  if (!Number.isFinite(date.getTime())) return undefined
  // 夏令时切换日按本地日历推进，不能用固定毫秒数代替次日零点。
  if (after) date.setDate(date.getDate() + 1)
  return date.toISOString()
}

/** 接收 selection（来源与授权结果），返回空。只导航到所属面板或已知实体，绝不由命中内容触发执行、外链或发布。 */
function visit({ source, item }: Selection) {
  if (source === 'note') return openLink({ module: 'notes', tab: item.id })
  if (!item.project) return
  // 仅携带任务和关联身份。旧端只会打开任务，当前端在重新加载的计划内核对目标，不访问远端平台。
  const key = item.task && (source === 'review' || source === 'development') ? developmentEventKey(item.id, item.task) : ''
  const ref = item.task ? 'task:' + item.task + (key ? ':' + key : '') : item.milestone ? 'milestone:' + item.milestone :
    source === 'commit' ? 'commit:' + item.id : source === 'script' ? 'script:' + item.id :
    source === 'requirement' ? 'requirement:' + item.id : source === 'run' ? 'workflow:' + item.id : (source === 'release' || source === 'receipt') ? 'release:' + item.id : 'tab:plan'
  openLink({ module: 'projects', tab: item.project, ref })
}

/** 接收 request（独立来源、范围及游标）与 receive（处理响应的回调）。返回空节点，取消或超时不影响其他来源。 */
function SourceRequest({ request, receive }: { request: Request; receive: (value: Page | null) => void }) {
  const { project, source, scope, query, cursor, from, to, merged } = request
  useLayoutEffect(() => {
    let live = true
    const controller = new AbortController()
    // 前端保留比后端多一秒的传输窗口。失联时只清空该来源，取消后迟到的响应不得回填旧标题。
    const timeout = window.setTimeout(() => {
      // 宿主适配器可能不支持取消。先关闭结果入口并显示单来源失败，确保迟到的成功响应也不会恢复旧标题。
      live = false
      controller.abort()
      receive(null)
    }, 4000)
    // 脚本查询必须经过与控制台一致的宿主权限，不能在失败后退回公共查询入口。
    const path = source === 'script' ? '/activity/scripts' : '/activity/query'
    void api<Page>('/api/projects-hub/' + encodeURIComponent(project) + path, {
      method: 'POST', cache: 'no-store', signal: controller.signal, body: JSON.stringify({ source, scope, query, cursor, from, to, merged }),
    }).then(result => { if (live) receive(checkedActivityPage(result, source, project, scope, cursor, { from, to })) }).catch(() => { if (live) receive(null) })
      .finally(() => window.clearTimeout(timeout))
    return () => { live = false; window.clearTimeout(timeout); controller.abort() }
  }, [project, source, scope, query, cursor, from, to, merged, receive])
  return null
}

/** 接收当前组件生命周期内固定的来源列表，返回分页结果、独立版本及接收和重试函数。失败由对应来源单独显示。 */
function useActivitySources(sources: Source[]) {
  const visibility = useResourceVisibility()
  const [pages, setPages] = useState<Pages>({})
  // 只清除查询结果。独立分页栈和时间线各来源的位置留在上层，返回前台按原页重新核权，不要求用户重翻。
  useLayoutEffect(() => { setPages({}) }, [visibility])
  const [versions, setVersions] = useState<Partial<Record<Source, number>>>({})
  // 每个来源的接收函数在整页内保持不变。其他来源重试不能导致已完成的请求反复发出。
  const [receivers] = useState(() => {
    const handlers = new Map<Source, (page: Page | null) => void>()
    for (const key of sources) handlers.set(key, page => setPages(previous => ({ ...previous, [key]: page })))
    return handlers
  })

  /** 接收 source（指定来源），无返回值。只重挂该来源请求，清除旧摘要并保留其他来源的展示。 */
  function refresh(source: Source) {
    setPages(previous => ({ ...previous, [source]: undefined }))
    setVersions(previous => ({ ...previous, [source]: (previous[source] || 0) + 1 }))
  }
  return { pages, versions, receivers, refresh, visibility }
}

/** 接收 rows（已排序的稳定键与导航摘要），返回只读结果列表。空结果不推断其他来源是否存在记录。 */
function ActivityRows({ rows }: { rows: [string, Selection][] }) {
  return (
    <div className="max-h-96 overflow-auto">
      {rows.map(([key, selection]) => <button key={key} type="button" onClick={() => visit(selection)}
        className="flex w-full flex-wrap items-center gap-2 rounded-md px-2 py-2 text-left text-xs hover:bg-surface">
        <span className="text-muted">{labels[selection.source]}</span>
        <span className="min-w-32 flex-1 truncate">{selection.item.name && selection.item.name + ' · '}{selection.item.title || '无标题'}</span>
        {selection.item.at && <time className="text-muted" dateTime={selection.item.at}>{new Date(selection.item.at).toLocaleString()}</time>}
      </button>)}
    </div>
  )
}

type TimelineProps = DateRange & { project: string; scope: string; sources: Source[] }
type TimelinePosition = { positions: Positions; skipped: Source[] }

/** 接收筛选范围与来源，返回统一时间线。前进、回退重新核对所有活动来源，旧页标题随组件卸载释放。 */
function Timeline({ sources, ...range }: TimelineProps) {
  const [history, setHistory] = useState<TimelinePosition[]>(() => [{
    positions: Object.fromEntries(sources.map(source => [source, ''])), skipped: [],
  }])
  return <TimelineSlice key={history.length} {...range} sources={sources} current={history[history.length - 1]}
    index={history.length} back={() => setHistory(history.slice(0, -1))} reset={() => setHistory(history.slice(0, 1))}
    advance={position => setHistory([...history, position])} />
}

/** 接收当前页位置、页码及翻页回调，返回来源状态、最新二十项和翻页操作。
 * 任一请求失败时其他来源继续可用。只有用户明确点击跳过，后续页面才排除该来源，并一直保留缺失提示。
 */
function TimelineSlice({ project, scope, sources, from, to, current, index, back, reset, advance }: TimelineProps & {
  current: TimelinePosition; index: number; back: () => void; reset: () => void; advance: (position: TimelinePosition) => void
}) {
  const { pages, versions, receivers, refresh, visibility } = useActivitySources(sources)
  const { positions, skipped } = current
  const { active, rows, waiting, failed, unsupported, next } = timelinePage(sources, positions, pages)

  return <div className="space-y-2">
    {visibility > 0 && active.map(source => <SourceRequest key={visibility + '/' + source + '/' + (versions[source] || 0)}
      request={{ project, scope, source, query: '', cursor: positions[source] || '', from, to, merged: true }}
      receive={receivers.get(source)!} />)}
    <div className="flex flex-wrap items-center gap-2 text-xs text-muted" role="status">
      <span>时间线 · 第 {index} 页</span>
      {waiting && <span>正在核对其余来源…</span>}
      {skipped.length > 0 && <span>已跳过 {skipped.map(key => labels[key]).join('、')}，回到首页可重新核对</span>}
      {failed.map(source => <button type="button" key={source} className="ui-btn ui-btn-sm"
        onClick={() => refresh(source)}>{labels[source]}暂不可用 · 重试</button>)}
      {!waiting && !rows.length && <span>{failed.length ? '可用来源没有更多记录' : '没有更多记录'}</span>}
      {unsupported && !waiting && <span>缺少逐条翻页位置，请改选单个来源查看</span>}
    </div>
    <ActivityRows rows={rows} />
    <div className="flex flex-wrap justify-end gap-2">
      {(index > 2 || skipped.length > 0) && <button type="button" className="ui-btn ui-btn-sm" onClick={reset}>回到首页</button>}
      {index > 1 && <button type="button" className="ui-btn ui-btn-sm" onClick={back}>上一页</button>}
      {next && <button type="button" className="ui-btn ui-btn-sm"
        onClick={() => advance({ positions: next, skipped: [...skipped, ...failed] })}>
        {failed.length ? '跳过失败来源并继续' : '下一页'}
      </button>}
    </div>
  </div>
}

/** 接收项目标识、范围、查询词及来源数组，返回独立分页和按发生时间合并的视图。错误只在对应来源下展示。 */
function ActivityResults({ project, scope, query, sources, from, to }: DateRange & {
  project: string; scope: string; query: string; sources: Source[]
}) {
  // 历史栈只记各来源已用的游标。回退重新向服务端核对权限，不保留上一页的标题或正文。
  const [stacks, setStacks] = useState<Partial<Record<Source, string[]>>>({})
  const { pages, versions, receivers, refresh, visibility } = useActivitySources(sources)

  /** 接收 source（来源）与 stack（目标页的游标栈），返回空。翻页和失败重试都先清除旧内容，再挂载独立请求。 */
  function load(source: Source, stack: string[]) {
    refresh(source)
    setStacks(previous => ({ ...previous, [source]: stack }))
  }

  const rows = orderedActivity(sources, pages)

  return <div className="space-y-2">
    <div className="flex flex-wrap gap-2 text-xs text-muted">
      {sources.map(source => {
        const stack = stacks[source] || ['']
        const cursor = stack[stack.length - 1] || ''
        const page = pages[source]
        return <div key={source} className="flex items-center gap-2 rounded-md border border-hairline-soft px-2 py-1">
          {visibility > 0 && <SourceRequest key={visibility + '/' + (versions[source] || 0)} request={{ project, source, scope, query, cursor, from, to }} receive={receivers.get(source)!} />}
          {labels[source]}
          {page === undefined ? '…' : page === null
            ? <>
              <button type="button" onClick={() => load(source, stack)}>暂不可用 · 重试</button>
              {stack.length > 1 && <button type="button" onClick={() => load(source, [''])}>回到首页</button>}
            </>
            : <>
              {stack.length > 1 && <button type="button" onClick={() => load(source, stack.slice(0, -1))}>上一页</button>}
              {page.items.length ? '第 ' + stack.length + ' 页' : '暂无结果'}
              {page.next && <button type="button" onClick={() => load(source, [...stack, page.next!])}>下一页</button>}
            </>}
        </div>
      })}
    </div>
    <ActivityRows rows={rows} />
  </div>
}

/** 接收 project（当前项目标识），返回检索和时间线。显式提交才查询，关闭、切换项目或重置会话会销毁旧结果。 */
export function ProjectActivity({ project }: { project: string }) {
  const notes = useFeatures().enabled('notes')
  const scripts = useCapability(CAP.projectScripts).available
  const [runsChanged, setRunsChanged] = useState(false)
  const [scope, setScope] = useState('project')
  const [source, setSource] = useState('all')
  const [input, setInput] = useState('')
  const [start, setStart] = useState('')
  const [end, setEnd] = useState('')
  const [query, setQuery] = useState<string>()
  const [version, setVersion] = useState(0)
  useLiveEvent(event => {
    // 新运行和终态会移动时间位置。保留当前翻页进度，用户明确刷新后再从首页读取，避免反复打断浏览。
    if (event.task?.module === 'projects' && event.task.kind === 'script' && query !== undefined && scripts && (source === 'script' || source === 'all')) {
      setRunsChanged(true)
    }
    if (event.type === 'reset' || event.type === 'features.changed') {
      setRunsChanged(false)
      setInput('')
      setStart('')
      setEnd('')
      setQuery(undefined)
      setScope('project')
      setSource('all')
    } else if (event.type === 'projects.changed' || (event.type === 'notes.changed' && notes && (source === 'all' || source === 'note'))) {
      setVersion(value => value + 1)
    }
  })
  // 笔记停用后同时撤销旧的笔记查询，重新启用必须由用户主动发起。
  useEffect(() => {
    if (!notes && (source === 'note' || source === 'all')) {
      setQuery(undefined)
      if (source === 'note') setSource('all')
    }
  }, [notes, source])
  // 来源集合改变时列表按新键卸载，过期标题和翻页记录立即释放。恢复能力后须由用户主动查询。
  useEffect(() => {
    if (!scripts && source === 'script') {
      setSource('all')
      setQuery(undefined)
    }
  }, [scripts, source])
  const available = (Object.keys(labels) as Source[]).filter(key => (key !== 'note' || notes) && (key !== 'script' || scripts))
  const sources = available.filter(key => (source === 'all' || source === key) && (key !== 'release' || (!!query && !start && !end)))
  return <Card title="检索与时间线" description="留空查看最近变化。本机计划变更显示当前标题，议题、评审和研发关联按任务更新时间显示。研发关联包含已保存的分支、提交和 CI 运行，末八位用于区分同一任务的多个目标。发布回执按本机最近核实时间显示。脚本按启动或结束时间显示，只保留当前宿主进程内的近期记录。发布计划仅参与不限日期的检索。">
    <form className="mb-3 flex flex-wrap items-center gap-2" onSubmit={event => {
      event.preventDefault()
      setRunsChanged(false)
      setQuery(input.trim())
      setVersion(value => value + 1)
    }}>
      <select className="ui-select" aria-label="检索范围" value={scope} onChange={event => { setScope(event.target.value); setQuery(undefined) }}>
        <option value="project">当前项目</option><option value="group">当前项目组</option><option value="all">全部可见项目</option>
      </select>
      <select className="ui-select" aria-label="来源" value={source} onChange={event => { setSource(event.target.value); setQuery(undefined) }}>
        <option value="all">全部来源</option>
        {available.map(key => <option key={key} value={key}>{labels[key]}</option>)}
      </select>
      <label className="text-xs text-muted">从 <input className="ui-input w-auto" type="date" value={start} max={end || undefined}
        onChange={event => { setStart(event.target.value); setQuery(undefined) }} /></label>
      <label className="text-xs text-muted">至 <input className="ui-input w-auto" type="date" value={end} min={start || undefined}
        onChange={event => { setEnd(event.target.value); setQuery(undefined) }} /></label>
      <input className="ui-input min-w-36 flex-1" aria-label="检索词" autoComplete="off" value={input}
        placeholder="标题、正文、编号或研发关联" onChange={event => { setInput(event.target.value); setQuery(undefined) }} />
      <button type="submit" className="ui-btn" disabled={(!notes && source === 'note') || (source === 'release' && (!input.trim() || !!start || !!end))}>
        {input.trim() ? '检索' : '查看时间线'}
      </button>
      {query !== undefined && <button type="button" onClick={() => setQuery(undefined)}>收起</button>}
    </form>
    {query !== undefined && scripts && runsChanged && sources.includes('script') && <button type="button" className="ui-btn ui-btn-sm"
      onClick={() => { setRunsChanged(false); setVersion(value => value + 1) }}>运行记录已变化，刷新并回到首页</button>}
    {query === '' && sources.length > 1 ? <Timeline key={JSON.stringify([project, scope, sources, start, end, version])}
      project={project} scope={scope} sources={sources} from={dateBound(start, false)} to={dateBound(end, true)} />
      : query !== undefined && <ActivityResults key={JSON.stringify([project, scope, sources, query, start, end, version])}
      project={project} scope={scope} sources={sources} query={query} from={dateBound(start, false)} to={dateBound(end, true)} />}
  </Card>
}

/** 接收 project（当前归档项目），返回仅限本项目的授权资料索引。查询和翻页错误由单来源结果展示。
 * 复用资料检索的逐页核权与取消机制。索引不能把标题、页面标识或检索词写入报告的人工栏目。
 */
export function ArchiveNoteIndex({ project }: { project: string }) {
  const [input, setInput] = useState('')
  const [query, setQuery] = useState<string>()
  const [revision, setRevision] = useState(0)
  const notes = useFeatures().enabled('notes')
  // 归档也可独立展示。资料改绑或权限收窄时必须废弃在途响应，不能依赖上层报告刚好被关闭。
  useLiveEvent(event => {
    if (event.type === 'reset' || event.type === 'features.changed') {
      setInput('')
      setQuery(undefined)
    } else if (event.type === 'notes.changed' || event.type === 'projects.changed') {
      setRevision(value => value + 1)
    }
  })
  // 关闭能力后销毁检索词和页码。重新启用时需要用户再次发起读取。
  useEffect(() => {
    if (!notes) {
      setInput('')
      setQuery(undefined)
    }
  }, [notes])
  if (!notes) return <p className="text-muted">笔记不可用，资料索引未核实。</p>
  return <section className="space-y-2">
    <h4 className="font-medium">资料索引</h4>
    <p className="text-muted">按当前权限检索主目录与关联资料。打开原文核对后，在下方填写可保留的索引。</p>
    <form className="flex flex-wrap gap-2" onSubmit={event => {
      event.preventDefault()
      setQuery(input.trim())
      setRevision(value => value + 1)
    }}>
      <input type="search" className="ui-input min-w-0 flex-1" aria-label="检索归档资料" value={input}
        placeholder="标题或正文，留空查看全部" onChange={event => { setInput(event.target.value); setQuery(undefined) }} />
      <button type="submit" className="ui-btn ui-btn-sm">{input.trim() ? '检索资料' : '查看资料'}</button>
      {query !== undefined && <button type="button" className="ui-btn ui-btn-sm" onClick={() => setQuery(undefined)}>收起</button>}
    </form>
    {query !== undefined && <ActivityResults key={JSON.stringify([project, revision])} project={project}
      scope="project" query={query} sources={['note']} />}
  </section>
}
