/** 笔记批量管理。选择和版本快照只在本次弹窗内保留，关闭后丢弃，不写入偏好或同步。 */
import { useMemo, useState } from 'react'
import { FileText, Loader2, Lock, Pin, Search } from 'lucide-react'
import { api, Dialog, useShell } from './runtime'
import { noteTitle, trashApi, type Note } from './api'
import { hasTag, useTagCounts } from './tags'

const actions = {
  move: '移动到',
  add_tags: '添加标签',
  remove_tags: '移除标签',
  pin: '置顶',
  unpin: '取消置顶',
  trash: '移入回收站',
}
type Action = keyof typeof actions
type Result = { changed: number; batch_id?: string; sync_failures?: number }
type Props = { notes: Note[]; initialTag: string; onClose: () => void; onChanged: () => void }

/**
 * 根据 notes（Note[]，打开时的目录快照）建立父子索引。返回子页面、页面和受保护范围，纯计算无异常。
 * 用队列传播加密状态，避免深目录递归溢出，遇到同步产生的环也只访问一次。
 */
function indexNotes(notes: Note[]) {
  const byId = new Map<string, Note>()
  const children = new Map<string, string[]>()
  const locked = new Set<string>()
  for (const n of notes) {
    byId.set(n.id, n)
    if (n.locked) locked.add(n.id)
    const siblings = children.get(n.parent_id) ?? []
    siblings.push(n.id)
    children.set(n.parent_id, siblings)
  }
  return { byId, children, locked: withChildren(locked, children) }
}

/** 将 ids（Set<string>，选中页面）按 children（父子 ID 索引）扩展至全部后代。返回去重集合，无异常。 */
function withChildren(ids: Set<string>, children: Map<string, string[]>) {
  const all = new Set(ids)
  // Set 迭代器也会遍历本轮新加入的元素。重复 ID 不会再次入队，父子同时勾选时只计一次。
  for (const id of all) for (const child of children.get(id) ?? []) all.add(child)
  return all
}

/**
 * 展示批量管理弹窗。props（Props）提供笔记列表、起始标签、关闭和刷新回调，返回弹窗元素。
 * 网络异常保留选择，版本冲突要求重新查看列表，避免后台刷新悄悄改变已确认的页面范围。
 */
export function NoteBatchDialog({ notes, initialTag, onClose, onChanged }: Props) {
  const { notify } = useShell()
  // 固定本轮版本，避免同步刷新改变全选范围。关闭后再次进入即可读取最新列表。
  const [snapshot] = useState(notes)
  const { byId, children, locked } = useMemo(() => indexNotes(snapshot), [snapshot])
  const counts = useTagCounts(snapshot)
  const [query, setQuery] = useState('')
  const [filter, setFilter] = useState(initialTag)
  const [limit, setLimit] = useState(50)
  const [selected, setSelected] = useState(new Set<string>())
  const [onlySelected, setOnlySelected] = useState(false)
  const [action, setAction] = useState<Action>('move')
  const [parent, setParent] = useState<string | null>(null)
  const [tagText, setTagText] = useState('')
  const [busy, setBusy] = useState(false)
  const [reviewing, setReviewing] = useState(false)
  const [targetQuery, setTargetQuery] = useState('')
  const [targetLimit, setTargetLimit] = useState(100)
  const [error, setError] = useState('')
  const tree = action === 'move' || action === 'trash'
  const tagging = action === 'add_tags' || action === 'remove_tags'
  const tags = tagText.split(/[,，、]/).map((s) => s.trim()).filter(Boolean)
  const affected = useMemo(() => tree ? withChildren(selected, children) : selected, [tree, selected, children])
  const extra = affected.size - selected.size
  const includesLocked = [...affected].some((id) => locked.has(id))
  const canSubmit = !busy && selected.size > 0 && !includesLocked && (!tagging || tags.length > 0)
    && (action !== 'move' || (parent !== null && !affected.has(parent)))
  // 查看已选需要越过当前筛选，便于提交前核对隐藏在其他标签下的选择。
  const filtered = useMemo(() => {
    const needle = query.trim().toLowerCase()
    return snapshot.filter((n) => {
      if (onlySelected) return selected.has(n.id)
      if (filter && !hasTag(n, filter)) return false
      return !needle || noteTitle(n).toLowerCase().includes(needle) || n.tags?.some((t) => t.toLowerCase().includes(needle))
    })
  }, [snapshot, onlySelected, selected, filter, query])
  // 大库只渲染首批目标选项。搜索和展开均不影响已勾选的页面或已确认的版本。
  const targets = useMemo(() => {
    if (action !== 'move') return []
    const needle = targetQuery.trim().toLowerCase()
    return snapshot.filter((n) => !affected.has(n.id) && !locked.has(n.id) && (!needle || noteTitle(n).toLowerCase().includes(needle)))
  }, [snapshot, action, affected, locked, targetQuery])
  const selectable = filtered.filter((n) => !locked.has(n.id))
  const allChecked = selectable.length > 0 && selectable.every((n) => selected.has(n.id))

  /** 按 checked（boolean）增删 rows（Note[]）的选择，保留其他筛选下已选页面。无返回值，无异常。 */
  function toggle(rows: Note[], checked: boolean) {
    const next = new Set(selected)
    for (const n of rows) {
      if (checked) next.add(n.id)
      else next.delete(n.id)
    }
    setSelected(next)
    if (!next.size) setOnlySelected(false)
    // 勾选新父页面或取消勾选后，目标候选可能跨过分页边界，不能沿用一个下拉框里看不见的目标。
    if (parent && (withChildren(next, children).has(parent) || snapshot.length > targetLimit)) setParent(null)
    setError('')
  }

  /** 以 batch（string，回收批次号）整体撤销回收。返回 Promise<void>，恢复失败时提示并保留回收记录。 */
  async function undo(batch: string) {
    try {
      const result = await trashApi.restore(batch)
      notify(`已恢复 ${result.restored} 篇笔记`)
      onChanged()
    } catch (e) {
      notify('恢复失败，请在回收站重试。' + (e instanceof Error ? e.message : ''), true)
    }
  }

  /** 提交本次操作，无参数，返回 Promise<void>。请求在途时禁止重复提交，响应丢失时不自动重放写入。 */
  async function apply() {
    if (!canSubmit) return
    setBusy(true)
    setError('')
    try {
      const versions = Object.fromEntries([...affected].map((id) => [id, byId.get(id)!.updated_at]))
      const result = await api<Result>('/api/notes/batch', {
        method: 'POST',
        body: JSON.stringify({ action, versions, tags: tagging ? tags : undefined, parent_id: action === 'move' ? parent : undefined }),
      })
      onChanged()
      onClose()
      const batch = result.batch_id
      if (result.sync_failures) notify(`本机已修改 ${result.changed} 篇，其中 ${result.sync_failures} 篇同步登记失败，请检查同步状态。`, true)
      else if (batch) notify(`已将 ${result.changed} 篇笔记移入回收站`, { actionLabel: '撤销', onClick: () => undo(batch) })
      else notify(result.changed ? `已更新 ${result.changed} 篇笔记` : '所选笔记已经符合条件')
    } catch (e) {
      setError(e instanceof Error ? e.message : '操作失败，请刷新后核对结果')
      onChanged()
    } finally {
      setBusy(false)
    }
  }

  // 在原弹窗中切换到确认页，确保键盘焦点不会被两层模态框争用，点返回仍保留筛选和勾选。
  if (reviewing) {
    return (
      <Dialog wide title={`将 ${affected.size} 篇笔记移入回收站？`} onClose={() => { if (!busy) setReviewing(false) }}
        footer={<>
          <button type="button" className="ui-btn" disabled={busy} onClick={() => setReviewing(false)}>返回修改</button>
          <button type="button" className="ui-btn text-tone-error" disabled={!canSubmit} onClick={apply}>
            {busy && <Loader2 className="h-4 w-4 animate-spin" />}确认移入回收站
          </button>
        </>}>
        <p className="mb-3 text-[13px] text-body">已选 {selected.size} 篇，另有 {extra} 篇子页面会一起移入。30 天内可整批恢复。已发布的远程文件会保留。</p>
        <ul className="max-h-[38dvh] divide-y divide-hairline-soft overflow-y-auto rounded-lg border border-hairline text-[13px]">
          {[...affected].slice(0, limit).map((id) => <li key={id} className="flex items-center gap-2 px-3 py-2">
            <span className="truncate">{noteTitle(byId.get(id)!)}</span>
            {!selected.has(id) && <span className="shrink-0 text-xs text-muted">随父页面</span>}
          </li>)}
        </ul>
        {affected.size > limit && <button type="button" className="ui-btn ui-btn-ghost" onClick={() => setLimit(limit + 50)}>显示更多（还有 {affected.size - limit} 篇）</button>}
        {error && <p role="alert" className="mt-2 text-xs text-tone-error">{error}</p>}
      </Dialog>
    )
  }

  return (
    <Dialog wide title="批量管理笔记" onClose={() => { if (!busy) onClose() }}
      footer={
        <div className="flex w-full flex-wrap items-center justify-end gap-2">
          <span className="mr-auto text-[13px] text-muted" aria-live="polite">已选 {selected.size} 篇{extra > 0 && `，另含 ${extra} 篇子页面`}</span>
          <button className="ui-btn" type="button" disabled={busy} onClick={onClose}>取消</button>
          <button type="button" className={action === 'trash' ? 'ui-btn text-tone-error' : 'ui-btn ui-btn-primary'} disabled={!canSubmit} onClick={() => action === 'trash' ? setReviewing(true) : void apply()}>
            {busy && <Loader2 className="h-4 w-4 animate-spin" />}{action === 'move' ? '确认移动' : actions[action]}
          </button>
        </div>
      }
    >
      <fieldset disabled={busy} className="min-w-0 space-y-3 text-[13px]">
        <div className="flex flex-wrap gap-2">
          <label className="relative min-w-36 flex-1">
            <Search className="absolute left-2.5 top-1/2 h-4 w-4 -translate-y-1/2 text-muted" />
            <input className="ui-input w-full pl-9" aria-label="筛选笔记" placeholder="搜索标题或标签" value={query}
              onChange={(e) => { setQuery(e.target.value); setOnlySelected(false); setLimit(50) }} />
          </label>
          <select className="ui-select max-w-[45%]" aria-label="筛选标签" value={filter}
            onChange={(e) => { setFilter(e.target.value); setOnlySelected(false); setLimit(50) }}>
            <option value="">全部标签</option>
            {counts.map(({ tag, count }) => <option key={tag} value={tag}>#{tag} · {count}</option>)}
          </select>
        </div>
        <div className="flex flex-wrap items-center gap-3">
          <label className="flex items-center gap-2">
            <input type="checkbox" checked={allChecked} disabled={!selectable.length} onChange={(e) => toggle(selectable, e.target.checked)} />
            全选{onlySelected ? '已选' : '筛选结果'}（{selectable.length}）
          </label>
          <button type="button" className="ml-auto text-primary disabled:text-muted-soft" disabled={!selected.size}
            onClick={() => setOnlySelected(!onlySelected)}>{onlySelected ? '返回筛选' : '查看已选'}</button>
          <button type="button" className="text-muted hover:text-ink disabled:text-muted-soft" disabled={!selected.size}
            onClick={() => { setSelected(new Set()); setOnlySelected(false); setError('') }}>清空选择</button>
        </div>
        <div className="max-h-[38dvh] divide-y divide-hairline-soft overflow-y-auto rounded-lg border border-hairline" role="group" aria-label="待管理笔记">
          {filtered.slice(0, limit).map((n) => (
            <label key={n.id} className={`flex items-center gap-2.5 px-3 py-2 ${locked.has(n.id) ? 'cursor-not-allowed opacity-60' : 'cursor-pointer hover:bg-surface-strong'} ${selected.has(n.id) ? 'bg-primary-soft' : ''}`}>
              <input type="checkbox" aria-label={noteTitle(n)} disabled={locked.has(n.id)} checked={selected.has(n.id)} onChange={(e) => toggle([n], e.target.checked)} />
              {locked.has(n.id) ? <Lock className="h-4 w-4 shrink-0" /> : <FileText className="h-4 w-4 shrink-0 text-muted" />}
              <span className="min-w-0 flex-1">
                <span className="block truncate text-ink">{noteTitle(n)}</span>
                <span className="block truncate text-[11.5px] text-muted">{byId.has(n.parent_id) ? noteTitle(byId.get(n.parent_id)!) : '顶层'}{n.tags?.map((t) => '  #' + t)}</span>
              </span>
              {n.pinned && <Pin className="h-3.5 w-3.5 text-muted" aria-label="已置顶" />}
              {tree && affected.has(n.id) && !selected.has(n.id) && <span className="text-xs text-muted">随父页面</span>}
            </label>
          ))}
          {!filtered.length && <p className="p-5 text-center text-muted">没有符合条件的笔记</p>}
          {filtered.length > limit && <button type="button" className="ui-btn ui-btn-ghost w-full" onClick={() => setLimit(limit + 50)}>显示更多（还有 {filtered.length - limit} 篇）</button>}
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <select aria-label="批量操作" className="ui-select w-auto" value={action} onChange={(e) => { setAction(e.target.value as Action); setError('') }}>
            {Object.entries(actions).map(([value, label]) => <option key={value} value={value}>{label}</option>)}
          </select>
          {action === 'move' && (
            <>
              {snapshot.length > 100 && <input className="ui-input min-w-32 flex-1" aria-label="搜索移动目标" value={targetQuery} placeholder="搜索目标标题"
                onChange={(e) => { setTargetQuery(e.target.value); setParent(null); setTargetLimit(100) }} />}
              <select aria-label="移动目标" className="ui-select min-w-36 flex-1" value={parent ?? '__choose__'} onChange={(e) => { setParent(e.target.value); setError('') }}>
                <option disabled value="__choose__">选择目标页面</option>
                <option value="">顶层</option>
                {targets.slice(0, targetLimit).map((n) => (
                  <option key={n.id} value={n.id}>{byId.has(n.parent_id) ? noteTitle(byId.get(n.parent_id)!) + ' / ' : ''}{noteTitle(n)}</option>
                ))}
              </select>
              {targets.length > targetLimit && <button type="button" className="ui-btn ui-btn-sm" onClick={() => setTargetLimit(targetLimit + 100)}>更多目标</button>}
            </>
          )}
          {tagging && <input className="ui-input min-w-36 flex-1" list="batch-note-tags" aria-label="批量标签" placeholder="多个标签用逗号分隔" value={tagText} onChange={(e) => { setTagText(e.target.value); setError('') }} />}
          <datalist id="batch-note-tags">{counts.map(({ tag }) => <option key={tag} value={tag} />)}</datalist>
        </div>
        <p className="text-xs text-muted">{tree ? '子页面会随父页面一起处理，保留层级。' : '只修改勾选的页面。'}加密笔记请单独处理。</p>
        {(error || includesLocked) && <p role="alert" className="text-xs text-tone-error">{error || '所选目录含加密子页面，请取消选择该目录。'}</p>}
      </fieldset>
    </Dialog>
  )
}
