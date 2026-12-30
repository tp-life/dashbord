/** 项目内只读比较。方向和文件选择仅在当前组件有效，不提供暂存、应用补丁或自动写入入口。 */
import { useLayoutEffect, useId, useMemo, useRef, useState } from 'react'
import { api, useShell } from './runtime'
import { openApi, projectsApi, type GitRef, type HubProject } from './api'
import { useNarrowPanel } from './useNarrowPanel'
import { compareViewMatches } from './sourceSnapshots'
import { useExecutionScope } from './useExecutionScope'
import { compareRows, type CompareLine } from './compareRows'
import { CompareImages, useLineEditors, type SourceImage } from './SourceMedia'

const kinds = { commit: '提交', branch: '分支', tag: '标签', index: '索引', worktree: '工作树' } as const
const status: Record<string, string> = { A: '新增', D: '删除', M: '修改', T: '类型变化', U: '冲突' }
type End = { kind: keyof typeof kinds; ref: string }
type Side = { mode: string; object?: string; size: number; image?: SourceImage; digest?: string; kind?: string }
type Item = { path: string; status: string; left: Side; right: Side }
type Detail = Item & { deferred?: boolean; patch?: string; reason?: string; truncated?: boolean }
type View = { workspace: string; base: string; target: string; version: string; items?: Item[]; detail?: Detail; limit: number; maximum: number }
type Options = { refs: GitRef[]; commits: { sha: string; subject: string }[] }

/** 接收 ref（Git 引用），返回包含完整命名空间的名字。同名分支与标签必须分开，不能按列表顺序猜测。 */
function fullName(ref: GitRef) {
  return (ref.kind === 'tag' ? 'refs/tags/' : ref.kind === 'local' ? 'refs/heads/' : 'refs/remotes/') + ref.name
}

/** 输入 label（方向）、end（已选来源）、options（仓库选项）及 change（修改回调）。返回选择器，列表缺席时仍可粘贴完整提交号。 */
function Endpoint({ label, end, options, change }: { label: string; end: End; options: Options; change: (end: End) => void }) {
  const id = useId()
  const refs = options.refs.filter(item => end.kind === 'tag' ? item.kind === 'tag' : item.kind !== 'tag')
  return <fieldset className="min-w-0 flex-1 space-y-1">
    <legend className="text-xs font-medium text-muted">{label}</legend>
    <div className="flex flex-wrap gap-2">
      <select className="ui-input" aria-label={label + '来源'} value={end.kind} onChange={event => {
        const kind = event.target.value as End['kind']
        change({ kind, ref: kind === 'commit' ? 'HEAD' : '' })
      }}>
        {(Object.keys(kinds) as End['kind'][]).map(kind => <option key={kind} value={kind}>{kinds[kind]}</option>)}
      </select>
      {end.kind === 'commit' && <>
        <input className="ui-input min-w-0 flex-1 font-mono" aria-label={label + '提交'} list={id} value={end.ref}
          onChange={e => change({ ...end, ref: e.target.value.trim() })} placeholder="HEAD 或完整提交号" />
        <datalist id={id}><option value="HEAD">当前提交</option>
          {options.commits.map(c => <option key={c.sha} value={c.sha}>{c.subject}</option>)}
        </datalist>
      </>}
      {(end.kind === 'branch' || end.kind === 'tag') && <select className="ui-input min-w-0 flex-1" aria-label={label + kinds[end.kind]}
        value={end.ref} onChange={e => change({ ...end, ref: e.target.value })}>
        <option value="">请选择{kinds[end.kind]}</option>
        {refs.map(item => <option key={fullName(item)} value={fullName(item)}>{item.kind === 'remote' ? '远端 · ' : ''}{item.name}</option>)}
      </select>}
    </div>
  </fieldset>
}

/** 接收 project（当前项目版本），返回方向控制、已跟踪变化列表和选中文件的比较。请求取消、错位与版本变化均不沿用旧正文。 */
export function CompareBrowser({ project }: { project: HubProject }) {
  const [base, setBase] = useState<End>({ kind: 'commit', ref: 'HEAD' })
  const [target, setTarget] = useState<End>({ kind: 'worktree', ref: '' })
  const [options, setOptions] = useState<Options>({ refs: [], commits: [] })
  const [refError, setRefError] = useState(false)
  const [refresh, setRefresh] = useState(0)
  const [view, setView] = useState<View>()
  const [detail, setDetail] = useState<Detail>()
  const [selected, setSelected] = useState('')
  const [filter, setFilter] = useState('')
  const [count, setCount] = useState(100)
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const pending = useRef<AbortController | null>(null)
  const [split, setSplit] = useState(true)
  const { id, updated_at } = project

  // 引用和最近提交独立读取，缺少一组不阻断另一组；只在本机 Git 上读取，不刷新远端。
  useLayoutEffect(() => {
    const ctl = new AbortController()
    void Promise.allSettled([projectsApi.refs(id, ctl.signal), projectsApi.commitPage(id, { skip: 0, all: true, q: '', author: '', path: '' }, ctl.signal)]).then(([refs, commits]) => {
      if (ctl.signal.aborted) return
      setRefError(refs.status === 'rejected' || commits.status === 'rejected')
      setOptions({ refs: refs.status === 'fulfilled' ? refs.value : [], commits: commits.status === 'fulfilled' ? commits.value.items : [] })
    })
    return () => ctl.abort()
  }, [id, refresh])
  useLayoutEffect(() => () => pending.current?.abort(), [])

  /** 接收 a（基准）和 b（目标），无返回值。方向改变立即清除旧结果，防止旧请求迟到覆盖新方向。 */
  function select(a: End, b: End) {
    pending.current?.abort()
    pending.current = null
    setLoading(false)
    setBase(a)
    setTarget(b)
    setSelected('')
    setView(undefined)
    setDetail(undefined)
    setError('')
  }

  /** 接收 path（空串请求清单）与 large（用户主动请求大文件），返回本次读取结束通知。只接受对应清单和路径的结果，不自动重试。 */
  async function load(path = '', large = false) {
    if (path && !view) return
    pending.current?.abort()
    const ctl = new AbortController()
    pending.current = ctl
    setError('')
    setSelected(path)
    setLoading(true)
    setDetail(undefined)
    if (!path) { setView(undefined); setCount(100); setFilter('') }
    try {
      const result = await api<View>('/api/projects-hub/' + encodeURIComponent(id) + '/git/compare/view', {
        method: 'POST', cache: 'no-store', signal: ctl.signal, timeoutMs: 25000,
        body: JSON.stringify({ updated_at, base, target, path, version: path ? view?.version : undefined, large }),
      })
      if (ctl.signal.aborted || pending.current !== ctl) return
      if (!compareViewMatches(base, target, path, view, result)) {
        setView(undefined)
        throw new Error('文件版本已变化，请重新比较')
      }
      if (path) setDetail(result.detail)
      else setView(result)
    } catch (reason) {
      if (ctl.signal.aborted || pending.current !== ctl) return
      // 授权或版本失效时连同路径清单一并撤下。普通连接错误仍可在当前清单重新选择。
      if ([401, 403, 404, 409].includes((reason as { status?: number })?.status ?? 0)) setView(undefined)
      setError(reason instanceof Error ? reason.message : '比较失败，请重新选择')
    } finally {
      if (pending.current === ctl) { setLoading(false); pending.current = null }
    }
  }

  const items = useMemo(() => (view?.items ?? []).filter(item => item.path.toLowerCase().includes(filter.toLowerCase())), [filter, view])
  const valid = [base, target].every(end => end.ref || end.kind === 'index' || end.kind === 'worktree') && (base.kind !== target.kind || base.ref !== target.ref)
  return <section aria-label="多来源比较" className="min-w-0 space-y-3 text-[13px]">
    <div className="space-y-3 rounded-lg border border-hairline bg-surface p-3">
      <div className="grid min-w-0 items-end gap-2 md:grid-cols-[minmax(0,1fr)_auto_minmax(0,1fr)]">
        <Endpoint label="左侧基准" end={base} options={options} change={a => select(a, target)} />
        <button type="button" className="ui-btn ui-btn-sm" onClick={() => select(target, base)}>交换方向</button>
        <Endpoint label="右侧目标" end={target} options={options} change={b => select(base, b)} />
      </div>
      <div className="flex flex-wrap items-center gap-2">
        <button type="button" className="ui-btn ui-btn-primary" disabled={!valid || loading} onClick={() => void load()}>{view ? '重新比较' : '比较变化'}</button>
        <button type="button" className="ui-btn ui-btn-sm" onClick={() => { select(base, target); setRefresh(n => n + 1) }}>刷新引用</button>
        {loading && <button type="button" className="ui-btn ui-btn-sm" onClick={() => { pending.current?.abort(); setSelected('') }}>取消读取</button>}
        <span className="text-xs text-muted">基准 → 目标 · 只比较已跟踪文件 · 重命名按删除和新增展示</span>
      </div>
      {refError && <p className="text-tone-warn">部分引用读取失败，可刷新引用或输入完整提交号。</p>}
      {view && <div className="flex flex-wrap items-center gap-2 break-all font-mono text-xs">
        <span>基准 {base.ref || kinds[base.kind]} {base.ref && view.base}</span>→
        <span>目标 {target.ref || kinds[target.kind]} {target.ref && view.target}</span>
      </div>}
    </div>
    {error && <p role="alert" className="text-tone-warn">{error}</p>}
    {loading && <p role="status" className="break-all">正在读取{selected || '文件清单'}…</p>}
    {view && !view.items?.length && <p>两个来源没有已跟踪的文件变化。</p>}
    {!!view?.items?.length && <div className="grid min-w-0 items-start gap-3 xl:grid-cols-[minmax(13rem,20%)_minmax(0,1fr)]">
      <div className="min-w-0 space-y-2">
        <input className="ui-input w-full" aria-label="筛选比较路径" placeholder={'筛选 ' + view.items.length + ' 项变化'} value={filter}
          onChange={e => { setFilter(e.target.value); setCount(100) }} />
        <div className="max-h-64 divide-y divide-hairline overflow-auto rounded-lg border border-hairline xl:max-h-[65vh]">
          {items.slice(0, count).map(item => <button key={item.path} type="button" aria-pressed={item.path === selected}
            className={'flex w-full gap-2 p-2 text-left hover:bg-surface-sunken ' + (selected === item.path ? 'bg-tone-info-soft' : '')}
            onClick={() => void load(item.path)}>
            <span className="shrink-0 text-xs text-muted">{status[item.status] ?? item.status}</span><span className="whitespace-pre-wrap break-all">{item.path}</span>
          </button>)}
          {!items.length && <p className="p-2 text-muted">没有匹配路径</p>}
          {items.length > count && <button type="button" className="ui-btn w-full" onClick={() => setCount(count + 100)}>继续显示 · 剩余 {items.length - count}</button>}
        </div>
      </div>
      <div className="min-w-0 space-y-2">
        {!selected && <p className="text-muted">选择文件查看差异，超过 {view.limit / 1024} KiB 时先显示元数据。</p>}
        {detail && <>
          <strong className="block whitespace-pre-wrap break-all">{detail.path}</strong>
          <div className="grid grid-cols-2 gap-2">
            <Metadata label="基准" side={detail.left} /><Metadata label="目标" side={detail.right} />
          </div>
          {detail.deferred && <button type="button" className="ui-btn" onClick={() => void load(selected, true)}>按需加载 · 单侧上限 {view.maximum / 1048576} MiB</button>}
          {detail.reason && <p className="text-muted">{detail.reason} · 按需上限 {view.maximum / 1048576} MiB</p>}
          {detail.truncated && <p role="status" className="text-tone-warn">差异超过 1 MiB 或 12000 行，仅显示完整行。请在本机核对，不能用于完整补丁。</p>}
          {(detail.left.image || detail.right.image) && <CompareImages left={detail.left.image} right={detail.right.image} />}
          {detail.patch && <TextComparison project={project} workspace={view.workspace} detail={detail} split={split} setSplit={setSplit} />}
        </>}
      </div>
    </div>}
  </section>
}

/** 接收 label（方向描述）及 side（该侧元信息），返回文件模式、格式、大小和版本定位；不存在时不误报为空文件。 */
function Metadata({ label, side }: { label: string; side: Side }) {
  const kind = side.image ? side.image.format + ' ' + side.image.width + ' × ' + side.image.height :
    side.kind === 'text' ? '文本' : side.kind === 'binary' ? '二进制' : ''
  return <div className="space-y-1 rounded border border-hairline p-2 text-xs text-muted">
    <div>{label} · {side.mode === '000000' ? '不存在' : side.mode + ' ' + kind + (side.kind === 'special' ? '' : ' ' + side.size + ' B')}</div>
    {side.mode !== '000000' && <code className="block select-text break-all">{side.object || side.digest}</code>}
  </div>
}

/** 接收 project（项目）、workspace（工作树摘要字符串）、detail（只读差异）、split（是否双栏）及 setSplit（显示切换）。返回限制渲染量的行视图，定位失败保留原页。 */
function TextComparison({ project, workspace, detail, split, setSplit }: { project: HubProject; workspace: string; detail: Detail; split: boolean; setSplit: (value: boolean) => void }) {
  const { notify } = useShell()
  const { editor, chooser } = useLineEditors()
  const canLocate = useExecutionScope(editor, !!editor)
  const [limit, setLimit] = useState(500)
  const [opening, setOpening] = useState(false)
  // 依据比较区而非整窗宽度决定布局。侧栏挤窄时暂用统一视图，恢复宽度后沿用用户本次选择。
  const { ref, narrow } = useNarrowPanel(660)
  const paired = split && !narrow
  const rows = useMemo(() => compareRows(detail.patch ?? '', paired), [detail.patch, paired])

  /** 输入 side（点击行所属的版本）和 line（准确的单侧行号），返回启动结束通知。工作树与所选侧不一致时拒绝，不降级到其他文件。 */
  async function locate(side: Side, line: CompareLine) {
    if (opening || !canLocate() || !side.digest) return
    setOpening(true)
    try {
      await openApi.open(project.id, editor, detail.path, project.local_dir, line.no, undefined, side.digest, workspace)
    } catch (reason) { if (canLocate()) notify(reason instanceof Error ? reason.message : '编辑器定位失败', true) }
    finally { setOpening(false) }
  }

  /** 接收 side（基准或目标）、line（可选行），返回独立行号按钮。缺行或缺少编辑器时禁止触发定位，无异常。 */
  function number(side: 'left' | 'right', line?: CompareLine) {
    return <button type="button" className={'shrink-0 select-none break-all pr-1 text-right text-muted enabled:hover:text-tone-info ' + (narrow ? 'w-11 enabled:min-h-11' : 'w-14')}
      aria-label={line ? (side === 'left' ? '基准' : '目标') + '第 ' + line.no + ' 行' : undefined}
      disabled={!line || !editor || !detail[side].digest || opening} title={(side === 'left' ? '基准' : '目标') + '行号'}
      onClick={() => { if (line) void locate(detail[side], line) }}>{line?.no}</button>
  }

  /** 输入 line（源码行）与 minus（是否为删除侧），返回原样文本和末尾换行提示。空白占位不分配行号。 */
  function body(line: CompareLine | undefined, minus: boolean) {
    if (!line) return null
    return <code className="min-w-0 select-text whitespace-pre-wrap break-all">
      <span className="mr-2 select-none text-muted">{line.changed ? minus ? '−' : '+' : ' '}</span>{line.text}
      {line.noNewline && <span className="ml-2 select-none text-tone-warn">文件末尾无换行</span>}
    </code>
  }

  return <div ref={ref} role="region" aria-label="文本差异" className="min-w-0 space-y-2">
    <div className="flex flex-wrap items-center gap-2">
      <button type="button" className="ui-btn ui-btn-sm" disabled={narrow} aria-pressed={paired} onClick={() => setSplit(true)}>双栏</button>
      <button type="button" className="ui-btn ui-btn-sm" aria-pressed={!paired} onClick={() => setSplit(false)}>统一</button>
      {narrow && <span className="text-xs text-muted">空间较窄，当前使用统一视图</span>}
      {chooser}{editor && <span className="text-xs text-muted">点击行号定位，所选侧需与本机文件一致</span>}
    </div>
    <div className="max-h-[65vh] overflow-auto rounded-lg border border-hairline font-mono text-xs leading-5">
      <div className={paired ? 'min-w-[40rem]' : 'min-w-0'}>
        {rows.slice(0, limit).map(({ header, left, right }, index) => header ?
          <div key={index} className="break-all bg-tone-info-soft px-2 text-muted">{header}</div> :
          paired ? <div key={index} className="grid grid-cols-2 divide-x divide-hairline">
            <div className={'flex items-start ' + (left?.changed ? 'bg-tone-error-soft' : '')}>{number('left', left)}{body(left, true)}</div>
            <div className={'flex items-start ' + (right?.changed ? 'bg-tone-ok-soft' : '')}>{number('right', right)}{body(right, false)}</div>
          </div> : <div key={index} className={'flex items-start ' + (left?.changed ? 'bg-tone-error-soft' : right?.changed ? 'bg-tone-ok-soft' : '')}>
            {number('left', left)}{number('right', right)}{body(left ?? right, !!left)}
          </div>)}
      </div>
      {rows.length > limit && <button type="button" className="ui-btn w-full" onClick={() => setLimit(limit + 500)}>显示更多 · 剩余 {rows.length - limit} 行</button>}
    </div>
  </div>
}
