// 路线知识图谱和手填资料索引共享一张只读快照。检索词、筛选项和当前焦点只在本页保留，不发送给模型或同步服务。
import { useEffect, useMemo, useState } from 'react'
import { ArrowRight, BookOpen, Network } from 'lucide-react'
import { api, Card, Notice, Page, PageHeader } from './runtime'
import { errText } from './shared'
import { MaterialShelf } from './MaterialShelf'
import type { Seed } from './materials'
import { KnowledgeRelations, type Relation } from './KnowledgeRelations'
import type { Goal, Attachment } from './GoalsView'

const states = { ready: '可开始', blocked: '等待前置', learning: '学习中', done: '已完成', skipped: '已跳过' }
const levels = ['未评估', 'L1 接触', 'L2 理解', 'L3 应用', 'L4 熟练', 'L5 精通']
type Usage = {
  original?: string
  version: string; goal: string; title: string; scene: string; status: string; node: string; step: string
  source: string; state: keyof typeof states; level: number; before?: string[]; after?: string[]
}
type Point = { id: string; names: string[]; uses: Usage[] }
type Selection = Pick<Usage, 'goal' | 'node' | 'version'>
type Preview = { goal: Goal; missing: number }
type Graph = { redirects?: Record<string, string>; relations: Relation[]; points: Point[]; unlinked: Usage[] }
type Props = {
  materials: boolean; rev: number; initial?: string
  openGoal: (goal?: string) => void; openPoint: (point: string) => void
  draft: (goal: Goal, refs?: Attachment[]) => void
  mastery: (point: string, scene: string) => void
}

/** goalsOf 接收引用列表，返回去重后的目标标识集合。一个目标中的多个步骤只计一次，无外部错误。 */
function goalsOf(uses: Usage[]) {
  return new Map(uses.map(use => [use.goal, use.title]))
}

/** Connections 接收单条路线引用、当前概念名称、可用节点和点击回调，返回有方向的关系视图。只展示当前路线中的直接前置，不跨路线补边。 */
function Connections({ use, name, points, jump }: {
  use: Usage; name: string; points: Map<string, Point>; jump: (id: string) => void
}) {
  if (!use.before?.length && !use.after?.length) return null

  /** column 接收关系标题与可选节点号，返回能继续探索的相邻概念。缺少一侧关系时显示空提示，无异常。 */
  function column(label: string, ids?: string[]) {
    return <div className="min-w-0 flex-1 space-y-1">
      <div className="text-xs text-muted">{label}</div>
      {ids?.length ? ids.map(id => <button key={id} className="block w-full break-words rounded-lg border border-hairline p-2 text-sm hover:border-primary"
        onClick={() => jump(id)}>{points.get(id)?.names[0] || '知识点已变化'}</button>) : <span className="text-sm text-muted">无</span>}
    </div>
  }
  return <div className="flex flex-col items-stretch gap-2 rounded-xl bg-canvas p-3 text-center sm:flex-row sm:items-center">
    {column('前置知识', use.before)}
    <ArrowRight aria-hidden className="h-4 w-4 shrink-0 rotate-90 self-center text-muted sm:rotate-0" />
    <div className="min-w-0 flex-1 break-words rounded-lg bg-primary-soft p-2 text-sm font-semibold text-primary">{name}</div>
    <ArrowRight aria-hidden className="h-4 w-4 shrink-0 rotate-90 self-center text-muted sm:rotate-0" />
    {column('后续知识', use.after)}
  </div>
}

/** KnowledgeView 接收模式、刷新号、初始概念、草案交付与导航回调，返回图谱或资料位置。网络失败可重试，实时更新不能用旧回执覆盖新快照。 */
export function KnowledgeView({ materials, rev, initial, openGoal, openPoint, mastery, draft }: Props) {
  const [seed, setSeed] = useState<Seed>()
  const [graph, setGraph] = useState<Graph>()
  const [error, setError] = useState('')
  const [retry, setRetry] = useState(0)
  const [selected, setSelected] = useState(initial || '')
  const [query, setQuery] = useState('')
  const [scene, setScene] = useState('')
  const [goal, setGoal] = useState('')
  const [state, setState] = useState('')
  const [shared, setShared] = useState(false)
  const [limit, setLimit] = useState(40)
  const [selection, setSelection] = useState<Selection[]>([])
  const [preview, setPreview] = useState<Preview>()
  const [failure, setFailure] = useState('')
  const [busy, setBusy] = useState(false)

  useEffect(() => {
    let stale = false
    api<Graph>('/api/practice/knowledge').then(data => {
      if (!stale) { setGraph(data); setError('') }
    }).catch(e => {
      if (stale) return
      // 暂时断网时保留当前表单和已核对的版本。身份失效时必须立即移除页面内容，禁止展示上一工作区的资料。
      if (e?.status === 401 || e?.status === 403) setGraph(undefined)
      setError(errText(e, '读取知识图谱失败'))
    })
    return () => { stale = true }
  }, [rev, retry])
  useEffect(() => { setLimit(40) }, [goal, state, query, shared, scene])
  // 保留同一位置在不同目标中的实际引用。相同字符串可能是不同书籍的同一页，不能据此合并原件或猜测访问权限。
  const { points, rows, goals, scenes, groups, redirects } = useMemo(() => {
    const points = new Map((graph?.points ?? []).map(point => [point.id, point]))
    const rows: { point?: Point; use: Usage }[] = []
    for (const point of points.values()) {
      for (const use of point.uses) if (!materials || use.source) rows.push({ point, use })
    }
    if (materials) for (const use of graph?.unlinked ?? []) rows.push({ use })
    const uses = rows.map(row => row.use)
    // 只汇总已生效的同义合并。同一来源在两个目标中各保留引用，跳转、评分和后续编辑始终使用原始编号。
    const redirects = new Map(Object.entries(graph?.redirects ?? {}))
    const groups = new Map(points)
    for (const [from, to] of redirects) {
      const source = points.get(from)
      const target = points.get(to)
      if (!source || !target) continue
      groups.delete(source.id)
      groups.set(target.id, {
        id: target.id, names: [...new Set([...target.names, ...source.names])],
        uses: [target, source].flatMap(p => p.uses.map(use => ({ ...use, original: p.id }))),
      })
    }
    return { points, rows, groups, redirects, goals: goalsOf(uses), scenes: [...new Set(uses.map(use => use.scene))].sort() }
  }, [graph, materials])

  // 过滤不会移除勾选项。实时刷新一旦发现旧版本，禁止继续交付预览，避免把已回收位置带进编辑器。
  const stale = materials && selection.some(ref => !rows.some(({ use }) =>
    ref.goal === use.goal && ref.node === use.node && ref.version === use.version))

  /** choose 接收当前引用与是否选中的布尔值，更新有序选择，无返回值或存储写入。每次改变范围都使原预览失效。 */
  function choose(use: Usage, checked: boolean) {
    const { goal, node, version } = use
    setSelection(checked ? [...selection, { goal, node, version }] : selection.filter(ref => ref.goal !== goal || ref.node !== node))
    setPreview(undefined)
    setFailure('')
  }

  /** generate 无参数，向学习服务提交版本化定位，异步更新只读预览。校验失败时不丢失选择，允许重新读取后再核对。 */
  async function generate() {
    if (busy || stale || !selection.length) return
    setBusy(true)
    setFailure('')
    try {
      setPreview(await api<Preview>('/api/practice/knowledge/preview', { method: 'POST', body: JSON.stringify(selection) }))
    } catch (e) {
      setFailure(errText(e, '暂时无法生成草案'))
    } finally { setBusy(false) }
  }

  /** matches 接收单条引用和可选概念，返回是否同时匹配所有筛选项。每个关键词都需命中同一条引用，避免把多个目标的条件拼接成误命中。 */
  function matches(use: Usage, point?: Point) {
    if ((scene && scene !== use.scene) || (goal && goal !== use.goal) || (state && state !== use.state)) return false
    const text = [use.scene, use.title, use.source, use.step, ...(point?.names ?? [])].join(' ').toLowerCase()
    return query.trim().toLowerCase().split(/\s+/).every(word => text.includes(word))
  }
  const visible = [...groups.values()].filter(p => (!shared || goalsOf(p.uses).size > 1) && p.uses.some(use => matches(use, p)))
  const sources = materials ? rows.filter(row => matches(row.use, row.point)) : []
  const current = visible.find(point => point.id === (redirects.get(selected) ?? selected)) ?? visible[0]
  const count = materials ? sources.length : visible.length

  /** reset 接收可选的目标概念号，清空限制并定位邻居，无返回值。关联节点可能位于其他进度或目标分组，不能让旧筛选挡住跳转。 */
  function reset(id = '') {
    setQuery(''); setState(''); setScene(''); setGoal(''); setShared(false); setSelected(id)
  }

  /** details 接收步骤和可选概念，返回该引用的来源、进度、关系和操作。手填位置一律按纯文本显示，无隐式外链、权限检查或下载。 */
  function details(use: Usage, point?: Point) {
    // 保留原始场景的等级和跳转。用户在合并视图查看一条证据时，应打开该步骤实际绑定的概念。
    if (use.original) point = points.get(use.original)
    const picked = materials && selection.some(ref => ref.goal === use.goal && ref.node === use.node)
    return <article key={JSON.stringify([use.goal, use.node])} className="min-w-0 space-y-3 break-words rounded-xl border border-hairline bg-surface p-4">
      <div className="space-y-1">
        <div className="text-xs text-muted">{use.scene} · {use.title}{use.status === 'archived' && '（已归档）'} · {states[use.state]}</div>
        <h3 className="font-semibold">{use.step}</h3>
        {use.original && <p className="text-xs text-muted">原知识点 · {point?.names[0]} · {use.original.slice(0, 8)}</p>}
      </div>
      {use.source && <div className="flex items-start gap-2 text-sm">
        <BookOpen className="mt-0.5 h-4 w-4 shrink-0 text-muted" />
        <span className="whitespace-pre-wrap">{use.source}</span>
      </div>}
      {!materials && point && <Connections use={use} name={point.names[0]} points={points} jump={reset} />}
      <div className="flex flex-wrap items-center gap-2">
        {materials && <label className="flex min-h-9 items-center gap-2 text-sm">
          <input aria-label={'选择资料 ' + use.step} type="checkbox" disabled={busy || (!picked && selection.length >= 200)}
            checked={picked} onChange={e => choose(use, e.target.checked)} />加入新路线
        </label>}
        {materials && <button className="ui-btn ui-btn-sm" onClick={() => setSeed({ goal: use.goal, node: use.node, title: use.step, anchor: use.source, subject: use.scene })}>加入资料库</button>}
        {materials && point && <button className="ui-btn ui-btn-sm" onClick={() => openPoint(point.id)}><Network className="h-4 w-4" />{point.names[0]}</button>}
        {point && <button className="ui-btn ui-btn-sm" onClick={() => mastery(point.id, use.scene)}>{levels[use.level]} · 查看依据</button>}
        <button className="ui-btn ui-btn-sm" onClick={() => openGoal(use.goal)}>查看路线</button>
      </div>
    </article>
  }

  // 即使所有目标都被回收，用户仍可检查悬空关系和恢复历史，不能把管理入口绑在可用知识点数量上。
  const relations = graph && !materials && <KnowledgeRelations current={current?.id} relations={graph.relations ?? []}
    points={points} redirects={redirects} jump={reset} reload={() => setRetry(n => n + 1)} />
  return <Page>
    <PageHeader title={materials ? '学习资料' : '知识图谱'} description={materials
      ? '跨目标管理资料，按章节、页码或时间位置继续学习。'
      : '选择知识点，沿前置和后续关系探索路线。不同学科的掌握度分别计算。'} />
    {materials && <><MaterialShelf rev={rev} draft={draft} concepts={[...groups.values()]} seed={seed} clearSeed={() => setSeed(undefined)} openGoal={openGoal} />
      <h2 className="text-base font-semibold">路线中的手填位置</h2></>}
    {error && <Notice tone="error">{error} <button className="underline" onClick={() => setRetry(n => n + 1)}>重试</button></Notice>}
    {!graph && !error && <div className="ui-skeleton h-32 rounded-xl" />}
    {materials && graph && selection.length > 0 && <Card title={'已选择 ' + selection.length + ' 处资料位置'}
      description="按勾选顺序生成草案，保留知识点和所选步骤之间的依赖。原目标的验收、成绩和历史记录不会复制。">
      {stale && <Notice tone="warn">选中的路线已变更，请清空后重新选择。</Notice>}
      {failure && <Notice tone="error">{failure} <button className="underline" onClick={() => setRetry(n => n + 1)}>刷新资料</button></Notice>}
      {preview && !stale && <div className="mb-3 space-y-2 text-sm">
        <p>{preview.goal.subject} · 预计共 {preview.goal.nodes.reduce((sum, node) => sum + node.minutes, 0)} 分钟</p>
        {preview.missing > 0 && <Notice tone="warn">有 {preview.missing} 个前置步骤不在选择范围内。可调整选择，或进入编辑器补充。</Notice>}
        <ol className="max-h-52 list-decimal space-y-1 overflow-auto pl-5">{preview.goal.nodes.map(node =>
          <li key={node.id} className="break-words">{node.title} · {node.minutes} 分钟 · {node.source}</li>)}</ol>
      </div>}
      <div className="flex flex-wrap gap-2">
        {preview && !stale ? <button className="ui-btn ui-btn-primary" onClick={() => draft(preview.goal)}>编辑目标草案</button>
          : <button className="ui-btn ui-btn-primary" disabled={busy || stale} onClick={generate}>{busy ? '正在核对…' : '预览新路线'}</button>}
        <button className="ui-btn" disabled={busy} onClick={() => { setSelection([]); setPreview(undefined); setFailure('') }}>清空选择</button>
      </div>
    </Card>}
    {!current && !!graph?.relations?.length && relations}
    {graph && (!rows.length ? <Card title={materials ? '还没有资料位置' : '还没有知识点'}
      description={materials ? '编辑学习目标，在步骤的来源定位里填写资料与位置。' : '在学习目标里填写知识点，或从模板开始。跨目标使用同一概念时，请选择已有知识点。'}>
      <button className="ui-btn ui-btn-primary" onClick={() => openGoal()}>学习目标</button>
    </Card> : <>
      <div className="flex flex-wrap items-center gap-2">
        <input type="search" className="ui-input min-w-0 flex-auto" aria-label="检索路线知识" placeholder="知识点、步骤或资料位置" value={query} onChange={e => setQuery(e.target.value)} />
        <select className="ui-select max-w-full" aria-label="筛选学科" value={scene} onChange={e => setScene(e.target.value)}>
          <option value="">全部学科</option>{scenes.map(id => <option key={id}>{id}</option>)}
        </select>
        <select className="ui-select max-w-full" aria-label="筛选目标" value={goal} onChange={e => setGoal(e.target.value)}>
          <option value="">全部目标</option>{[...goals].map(([id, title]) => <option key={id} value={id}>{title}</option>)}
        </select>
        <select className="ui-select max-w-full" aria-label="筛选进度" value={state} onChange={e => setState(e.target.value)}>
          <option value="">全部进度</option>{Object.entries(states).map(([id, label]) => <option key={id} value={id}>{label}</option>)}
        </select>
        {!materials && <label className="flex items-center gap-1 text-sm"><input type="checkbox" checked={shared} onChange={e => setShared(e.target.checked)} />跨目标复用</label>}
        <button className="ui-btn" onClick={() => reset()}>清除筛选</button>
      </div>
      {initial && !points.has(initial) && <Notice>原知识点已移除或位于回收站，请重新选择。</Notice>}
      {!count && <p role="status" className="py-6 text-center text-sm text-muted">没有符合条件的记录</p>}
      {materials ? <div className="grid gap-3 lg:grid-cols-2">{sources.slice(0, limit).map(row => details(row.use, row.point))}</div> :
        current && <div className="grid min-w-0 items-start gap-4 md:grid-cols-[minmax(12rem,1fr)_minmax(0,2fr)]">
          <div className="min-w-0">
            <h2 className="pb-2 text-sm text-muted">知识点 · {visible.length}</h2>
            <div className="max-h-48 space-y-1 overflow-y-auto md:max-h-[58vh]">
              {visible.slice(0, limit).map(point => <button key={point.id} aria-pressed={point.id === current.id}
                className={'block w-full rounded-lg px-3 py-2 text-left ' + (point.id === current.id ? 'bg-primary-soft text-primary' : 'hover:bg-canvas')}
                onClick={() => setSelected(point.id)}>
                <span className="block break-words text-sm font-medium">{point.names.join(' / ')}</span>
                <span className="block truncate text-xs text-muted">{goalsOf(point.uses).size} 个目标 · {point.uses[0].title}</span>
              </button>)}
            </div>
          </div>
          <div className="min-w-0 space-y-3">
            <h2 className="break-words text-lg font-semibold">{current.names.join(' / ')}</h2>
            {relations}
            {current.uses.filter(use => matches(use, current)).map(use => details(use, current))}
          </div>
        </div>}
      {count > limit && <button className="ui-btn" onClick={() => setLimit(n => n + 40)}>显示更多（剩余 {count - limit}）</button>}
    </>)}
  </Page>
}
