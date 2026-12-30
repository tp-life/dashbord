// 手动知识关系只表达用户确认的观点，不会自动合并知识点、迁移证据或改写路线。表单和搜索词留在本次页面会话。
import { suggestRelations } from './conceptSuggestions'
import { useMemo, useRef, useState } from 'react'
import { ArrowLeftRight, Plus } from 'lucide-react'
import { api, Dialog, Field, Notice } from './runtime'
import { ConceptMerge } from './ConceptMerge'
import { errText, newID } from './shared'

const meanings = {
  synonym: ['与', '同义'], category: ['是', '的上位概念'], prerequisite: ['是', '的前置知识'], implementation: ['是', '的一种实现'],
  comparison: ['可与', '对比'], application: ['是', '的一种应用'], version: ['是', '的新版本'], conflict: ['与', '冲突'],
}
const names = {
  synonym: '同义', category: '上下位', prerequisite: '前置', implementation: '实现',
  comparison: '对比', application: '应用', version: '版本', conflict: '冲突',
}
const statuses = { active: '已生效', conflict: '版本待核对', cycle: '前置成环', overlap: '合并归属待核对', incomplete: '等待同步', missing: '知识点不可用', removed: '已移除' }
type Value = { from: string; to: string; kind: keyof typeof names; scope: string; source: string; note: string }
type Revision = { id: string; edge: string; value: Value; removed: boolean; merged?: boolean; seq: number; at: number }
export type Relation = { edge: string; status: keyof typeof statuses; heads: string[]; history: Revision[]; path?: string[] }
type Points = Map<string, { names: string[]; uses: { title: string }[] }>
type Edit = { original?: Relation; from: string; to?: string; kind?: Value['kind'] }

/** title 接收可用概念及稳定编号，返回显示名称。回收或未同步的概念只显示短编号，不利用旧版记录猜测标题，无异常。 */
function title(points: Points, id: string) {
  return points.get(id)?.names[0] || '不可用 · ' + id.slice(0, 8)
}

/** Statement 接收关系值、概念字典和可选跳转回调，返回方向、版本范围与出处。来源是纯文本，不自动访问链接或执行内容。 */
function Statement({ value, points, jump }: { value: Value; points: Points; jump?: (id: string) => void }) {
  /** endpoint 接收端点标识，可访问时返回跳转按钮，否则返回静态名称，无外部错误。 */
  function endpoint(id: string) {
    return jump && points.has(id) ? <button className="break-words font-semibold text-primary hover:underline" onClick={() => jump(id)}>
      {title(points, id)}</button> : <strong>{title(points, id)}</strong>
  }
  return <div className="min-w-0 space-y-1 break-words text-sm">
    <div>{endpoint(value.from)} <span className="text-muted">{meanings[value.kind][0]}</span> {endpoint(value.to)} {meanings[value.kind][1]}</div>
    {value.scope && <p className="text-xs text-muted">适用范围 · {value.scope}</p>}
    {value.note && <p className="whitespace-pre-wrap">{value.note}</p>}
    {value.source && <p className="text-xs text-muted">出处 · {value.source}</p>}
  </div>
}

/** RelationEditor 接收打开时的版本、当前版本、概念字典、保存及退出回调，返回可核对所有分支的编辑器。提交失败保留输入和操作号。 */
function RelationEditor({ edit, latest, points, saved, close, reload }: {
  edit: Edit; latest?: Relation; points: Points; saved: () => void; close: () => void; reload: () => void
}) {
  const base = edit.original
  const last = base?.history.at(-1)
  const [value, setValue] = useState<Value>(last?.value ?? { from: edit.from, to: edit.to ?? '', kind: edit.kind ?? 'prerequisite', scope: '', source: '', note: '' })
  const [chosen, setChosen] = useState(base?.status !== 'conflict')
  const [remove, setRemove] = useState(false)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const retry = useRef({ body: '', id: '' })
  const writing = useRef(false)
  const stale = base && base.heads.join() !== latest?.heads.join()
  const pending = base?.status === 'conflict'
  const valid = value.from && value.to && value.from !== value.to && chosen
  const unchanged = last && !last.removed && !pending && (Object.keys(value) as (keyof Value)[]).every(key => last.value[key] === value[key])

  /** submit 接收是否移除的布尔值，异步保存并刷新。只重用同一意图的操作号，确认删除总是针对打开时看到的关系，不提交未保存的编辑。 */
  async function submit(removed: boolean) {
    if (writing.current || stale || (!removed && !valid)) return
    writing.current = true
    setBusy(true)
    setError('')
    try {
      const payload = { value: removed && last ? last.value : value, parents: base?.heads ?? [], removed }
      const body = JSON.stringify(payload)
      if (body !== retry.current.body) retry.current = { body, id: newID() }
      const id = retry.current.id
      await api('/api/practice/knowledge/relations', {
        method: 'POST', body: JSON.stringify({ ...payload, id, edge: base?.edge ?? id }),
      })
      saved()
    } catch (e) {
      setError(errText(e, '未能保存知识关系'))
      reload()
    } finally { writing.current = false; setBusy(false) }
  }

  /** selector 接收端点方向，返回保留缺失引用的下拉框。重名时额外显示目标和编号，避免按名称替换概念，无外部错误。 */
  function selector(key: 'from' | 'to') {
    const label = key === 'from' ? '起点知识' : '关联知识'
    return <Field label={label}>
      <select className="ui-select w-full min-w-0" aria-label={label} value={value[key]} onChange={e => setValue({ ...value, [key]: e.target.value })}>
        <option value="">选择知识点</option>
        {value[key] && !points.has(value[key]) && <option value={value[key]}>{title(points, value[key])}</option>}
        {[...points].map(([id, p]) => <option key={id} value={id}>{p.names[0]} · {p.uses[0].title} · {id.slice(0, 8)}</option>)}
      </select>
    </Field>
  }

  return <div className="space-y-3">
    {pending && <Notice tone="warn">不同设备保存了不同版本。请先选择一份，再核对或合并内容。保存后会同时处理全部当前分支。</Notice>}
    {base && <details open={pending || undefined}>
      <summary className="cursor-pointer text-sm font-semibold">修订历史 · {base.history.length}</summary>
      <div className="max-h-64 space-y-2 overflow-y-auto py-2">
        {[...base.history].reverse().map(row => <div key={row.id} className="space-y-2 rounded-lg border border-hairline p-3">
          <div className="text-xs text-muted">版本 {row.seq} · {new Date(row.at * 1000).toLocaleString()}
            {base.heads.includes(row.id) && ' · 当前分支'}{row.removed && ' · 已移除'}{row.merged && ' · 已合并知识点'}</div>
          <Statement points={points} value={row.value} />
          <button className="ui-btn ui-btn-sm" disabled={busy || !!stale} onClick={() => {
            setValue(row.value); setChosen(true); setRemove(false); setError('')
          }}>采用此版内容</button>
        </div>)}
      </div>
    </details>}
    <fieldset disabled={busy || !!stale || !chosen || remove} className="min-w-0 space-y-3">
      {selector('from')}
      <div className="flex flex-wrap items-center gap-2">
        <select aria-label="关系类型" className="ui-select min-w-0 flex-1" value={value.kind}
          onChange={e => setValue({ ...value, kind: e.target.value as Value['kind'] })}>
          {Object.entries(names).map(([key, label]) => <option value={key} key={key}>{label}</option>)}
        </select>
        <button className="ui-btn" onClick={() => setValue({ ...value, from: value.to, to: value.from })}>
          <ArrowLeftRight className="h-4 w-4" />交换方向
        </button>
      </div>
      {selector('to')}
      {valid && <p className="break-words rounded-lg bg-primary-soft p-2 text-sm text-primary">{title(points, value.from)} {meanings[value.kind][0]} {title(points, value.to)} {meanings[value.kind][1]}</p>}
      {value.from && value.to === value.from && <Notice tone="warn">请选择两个不同的知识点。</Notice>}
      {value.kind === 'synonym' && <p className="text-xs text-muted">同义关系保留两个独立知识点和各自的证据。</p>}
      {value.kind === 'prerequisite' && <p className="text-xs text-muted">前置关系会核对路线中的依赖，不改变实际排课顺序。</p>}
      <Field label="适用范围或版本"><input className="ui-input w-full" aria-label="关系适用范围" placeholder="例如 Go 1.23 及以上" maxLength={160} value={value.scope} onChange={e => setValue({ ...value, scope: e.target.value })} /></Field>
      <Field label="出处"><input className="ui-input w-full" aria-label="关系出处" placeholder="资料名称、章节或时间位置" maxLength={500} value={value.source} onChange={e => setValue({ ...value, source: e.target.value })} /></Field>
      <Field label="说明"><textarea className="ui-textarea w-full" aria-label="关系说明" rows={3} maxLength={2000} value={value.note} onChange={e => setValue({ ...value, note: e.target.value })} /></Field>
    </fieldset>
    {stale && <Notice tone="warn">关系已在别处修改，本次输入仍在上方。请关闭后打开最新版本核对。</Notice>}
    {error && <Notice tone="error">{error}</Notice>}
    {remove && <Notice tone="warn">{pending ? '确认移除所有当前分支？' : '确认移除原关系？'}未保存的编辑将丢弃。历史仍可恢复，不影响目标和证据。</Notice>}
    <div className="flex flex-wrap justify-end gap-2">
      {base && base.status !== 'removed' && <button className="ui-btn mr-auto" disabled={busy || !!stale} onClick={() => setRemove(!remove)}>{remove ? '返回编辑' : '移除关系'}</button>}
      <button className="ui-btn" disabled={busy} onClick={close}>取消</button>
      <button className="ui-btn ui-btn-primary" disabled={busy || !!stale || (!remove && (!valid || !!unchanged))} onClick={() => submit(remove)}>
        {remove ? '确认移除' : pending ? '确认合并' : last?.removed ? '恢复关系' : '保存关系'}
      </button>
    </div>
  </div>
}

/** KnowledgeRelations 接收当前概念、全量关系状态、概念字典和跳转与刷新回调，返回当前关联及跨概念管理入口。
 * 编辑时保留打开时的分支快照，实时更新仅用于提示过期。失效关系仍可通过全部关系找到，不要求先恢复原目标。
 */
export function KnowledgeRelations({ current, relations, points, jump, reload, redirects }: {
  current?: string; redirects: Map<string, string>; relations: Relation[]; points: Points; jump: (id: string) => void; reload: () => void
}) {
  const [mode, setMode] = useState<'current' | 'all' | 'pending' | 'removed'>('current')
  const [edit, setEdit] = useState<Edit>()
  const suggestions = useMemo(() => current ? suggestRelations(current, points, relations, redirects) : [], [current, points, relations, redirects])
  const [merge, setMerge] = useState<Relation>()
  /** selected 接收原始概念号，返回它是否属于当前展示组。分组只影响查找，不改写任何关系端点，无异常。 */
  function selected(id: string) { return (redirects.get(id) ?? id) === current }
  const pending = relations.filter(item => item.status !== 'removed' && item.status !== 'active').length
  const list = relations.filter(item => {
    if (mode === 'removed') return item.status === 'removed'
    if (item.status === 'removed') return false
    if (mode === 'pending') return item.status !== 'active'
    if (mode === 'all') return true
    return item.history.some(row => item.heads.includes(row.id) && (selected(row.value.from) || selected(row.value.to)))
  })
  /** close 无参数，结束编辑并销毁临时输入，不发起写入，无返回值或异常。 */
  function close() { setEdit(undefined) }
  return <section className="space-y-3 rounded-xl border border-hairline bg-surface p-3" aria-label="知识关系">
    <div className="flex flex-wrap items-center justify-between gap-2">
      <h3 className="text-sm font-semibold">知识关系</h3>
      <div className="flex flex-wrap gap-2">
        <select aria-label="显示知识关系" className="ui-select max-w-full" value={mode} onChange={e => setMode(e.target.value as typeof mode)}>
          <option value="current">当前知识点</option>
          <option value="all">全部关系</option>
          <option value="pending">待处理（{pending}）</option>
          <option value="removed">已移除</option>
        </select>
        {current && points.size > 1 && <button className="ui-btn ui-btn-sm" onClick={() => setEdit({ from: current })}><Plus className="h-4 w-4" />新增关系</button>}
      </div>
    </div>
    {mode === 'current' && suggestions.length > 0 && <details className="rounded-lg bg-surface-subtle p-3 text-sm">
      <summary className="cursor-pointer font-medium">待核对的知识关系 · {suggestions.length}</summary>
      <p className="mt-2 text-xs text-muted">仅按名称和本地词表匹配。请先核对来源和含义，保存关系后仍需另行确认合并。</p>
      {suggestions.map(item => <div key={item.from + '/' + item.to} className="mt-3 flex flex-wrap items-center justify-between gap-2">
        <div className="min-w-0 break-words">
          <p>{title(points, item.from)} {meanings[item.kind][0]} {title(points, item.to)} {meanings[item.kind][1]}</p>
          <p className="text-xs text-muted">{item.reason} · {points.get(item.from)?.uses[0]?.title} / {points.get(item.to)?.uses[0]?.title}</p>
        </div>
        <button className="ui-btn ui-btn-sm" onClick={() => setEdit(item)}>核对关系</button>
      </div>)}
    </details>}
    {pending > 0 && mode !== 'pending' && <button className="text-sm text-primary" onClick={() => setMode('pending')}>查看 {pending} 条未生效的关系</button>}
    {!list.length && <p className="text-xs leading-5 text-muted">{mode === 'current' && points.size < 2
      ? '为路线添加至少两个知识点后可以建立关系。' : mode === 'current' ? '还没有手动关系。可以记录同义、前置或相互冲突的观点。' : '这里暂时没有记录。'}</p>}
    {list.map(item => {
      const last = item.history[item.history.length - 1]
      const conflict = item.status === 'conflict'
      return <div className="space-y-2 border-t border-hairline pt-3" key={item.edge}>
        <div className="flex flex-wrap items-center justify-between gap-2">
          <span className="text-xs text-muted">{conflict ? item.heads.length + ' 个分支' : names[last.value.kind]} · {statuses[item.status]}</span>
          {!conflict && item.status !== 'incomplete' && (last.merged || (item.status === 'active' && last.value.kind === 'synonym')) &&
            <button className="ui-btn ui-btn-sm" onClick={() => setMerge(item)}>{last.merged ? '撤销合并' : '预览合并'}</button>}
          {item.status !== 'incomplete' && (conflict || !last.merged) && <button className="ui-btn ui-btn-sm" onClick={() => setEdit({ from: last.value.from, original: item })}>
            {conflict ? '核对分支' : item.status === 'removed' ? '查看与恢复' : '编辑关系'}
          </button>}
        </div>
        {last.merged && item.status === 'active' && <p className="text-xs text-primary">已合并知识点 · 保留原编号</p>}
        {conflict ? item.history.filter(row => item.heads.includes(row.id)).map(row => <div className="border-l-2 border-hairline pl-2" key={row.id}>
          {row.merged && <p className="text-xs text-muted">合并请求 · 裁决后需重新预览</p>}
          {row.removed && <p className="text-xs text-muted">移除请求</p>}
          <Statement points={points} value={row.value} />
        </div>) : <Statement points={points} value={last.value} jump={id => { setMode('current'); jump(id) }} />}
        {item.path && <p className="break-words text-sm text-tone-error">循环路径 · {item.path.map(id => title(points, id)).join(' → ')}</p>}
      </div>
    })}
    <Dialog open={!!merge} title="核对知识点归属" onClose={() => setMerge(undefined)}>
      {merge && <ConceptMerge relation={merge} label={id => title(points, id)} close={() => setMerge(undefined)}
        done={() => { setMerge(undefined); setMode('all'); reload() }} />}
    </Dialog>
    <Dialog open={!!edit} title={edit?.original ? '核对知识关系' : '新增知识关系'} onClose={close}>
      {edit && <RelationEditor edit={edit} points={points} latest={relations.find(r => r.edge === edit.original?.edge)}
        close={close} reload={reload} saved={() => { close(); reload(); setMode('all') }} />}
    </Dialog>
  </section>
}
