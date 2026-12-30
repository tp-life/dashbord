// 收藏页面负责接收宿主导航，标记和版本只在本次阅读期间驻留内存。
import { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import {
  Archive,
  Bookmark,
  BookOpen,
  CheckSquare,
  FileX2,
  GripVertical,
  Hash,
  Inbox,
  LayoutGrid,
  List,
  Loader2,
  Merge,
  Pencil,
  Pin,
  Plus,
  RotateCcw,
  Rss,
  Settings,
  Tag as TagIcon,
  Trash2,
  Unlink,
  Upload,
  X,
} from 'lucide-react'
import { ShellLayout, SidebarNav, type NavItem } from './runtime'
import { locationEvent, writeHash } from './runtime'
import { moduleSettingsTab, useRegisterCommands, useRegisterSearch, useShell, type CommandItem } from './runtime'
import { useLiveEvent } from './runtime'
import { Dialog, Field } from './runtime'
import { Card, EmptyState, Notice, Page, PageHeader, RowMenu, SearchField, Segmented, Toolbar } from './runtime'
import {
  collectApi,
  hostOf,
  itemTitle,
  KIND_META,
  KINDS,
  openCollectItem,
  openQuickCollect,
  SOURCE_LABEL,
  type CollectCounts,
  type CollectFilter,
  type CollectItem,
  type CollectLinkCheck,
  type CollectTag,
} from './api'
import { ItemCard, ItemRow, reloadTags, TagChip, useCollectTags } from './CollectUI'

/** 延迟载入阅读器，无参数，返回包含组件的异步模块。加载异常由宿主页面的错误边界处理。 */
const LinkedSnapshot = lazy(() => import('./SnapshotReader').then(m => ({ default: m.LinkedSnapshot })))
type SnapshotLink = { mark: string; stamp: string }

/** 每次只装入一页，避免同步后重绘整个收藏库。 */
const PAGE_SIZE = 60

type View = string // all | pinned | kind:<k> | tag:<id> | source:<s> | archived | settings (tag management; id kept for old links)

function viewFilter(v: View): CollectFilter {
  if (v === 'pinned') return { pinned: true }
  if (v === 'archived') return { archived: 'only' }
  if (v === 'links') return { link: 'dead' }
  if (v === 'nosnap') return { no_snapshot: true }
  if (v.startsWith('kind:')) return { kind: v.slice(5) }
  if (v.startsWith('tag:')) return { tag: v.slice(4) }
  if (v.startsWith('source:')) return { source: v.slice(7) }
  return {}
}

function viewTitle(v: View, tags: Map<string, CollectTag>): string {
  if (v === 'pinned') return '置顶'
  if (v === 'archived') return '已归档'
  if (v === 'trash') return '回收站'
  if (v === 'links') return '失效链接'
  if (v === 'nosnap') return '没有正文的链接'
  if (v === 'settings') return '标签管理'
  if (v.startsWith('kind:')) return KIND_META[v.slice(5) as keyof typeof KIND_META]?.label || '收藏'
  if (v.startsWith('tag:')) return '#' + (tags.get(v.slice(4))?.name || '标签')
  if (v.startsWith('source:')) return '来源 · ' + (SOURCE_LABEL[v.slice(7)] || v.slice(7))
  return '全部收藏'
}

/** parseDeepLink 无参数，返回当前收藏视图、条目或快照引用。损坏的快照路由回到列表，不用原始地址拼装请求。 */
function parseDeepLink(): { view?: View; item?: string; snapshot?: SnapshotLink } {
  const h = window.location.hash.replace(/^#\/?/, '')
  if (!h.startsWith('collect')) return {}
  const [, a = '', b = ''] = h.split('/')
  if (a === 'snapshot') {
    const match = /^collect\/snapshot\/([a-f0-9]{8}-(?:[a-f0-9]{4}-){3}[a-f0-9]{12})\/([a-f0-9]{64})$/.exec(h)
    return match ? { snapshot: { mark: match[1], stamp: match[2] } } : { view: 'all' }
  }
  if (a === 'item' && b) return { item: decodeURIComponent(b) }
  if (a === 'tag' && b) return { view: 'tag:' + decodeURIComponent(b) }
  if (a && !a.startsWith('new')) return { view: decodeURIComponent(a) }
  return {}
}

/** List of items for a filter: used by the module page and embedded views (reader's 收藏 tab). */
export function CollectList({
  filter,
  view = 'cards',
  selectable,
  emptyText = '这里还没有收藏',
  activeId,
  onOpen,
}: {
  filter: CollectFilter
  view?: 'cards' | 'compact'
  selectable?: boolean
  emptyText?: string
  /** Highlighted item (host shows it next to the list). */
  activeId?: string
  /** Replaces the default (detail drawer) when an item is clicked. */
  onOpen?: (it: CollectItem) => void
}) {
  const { notify } = useShell()
  const tags = useCollectTags()
  const tagMap = useMemo(() => new Map(tags.map((t) => [t.id, t])), [tags])
  const [items, setItems] = useState<CollectItem[] | null>(null)
  const [next, setNext] = useState('')
  const [loadingMore, setLoadingMore] = useState(false)
  const [sel, setSel] = useState<Set<string>>(new Set())
  const [batchTag, setBatchTag] = useState(false)
  const key = JSON.stringify(filter)
  const [error, setError] = useState('')
  const seq = useRef(0)
  const loaded = useRef(0)
  loaded.current = items?.length || 0

  // keep: refresh in place, re-reading as many items as are on screen (the server caps a page at 500).
  const load = useCallback((keep = false) => {
    const n = ++seq.current
    const limit = keep ? Math.min(500, Math.max(PAGE_SIZE, loaded.current)) : PAGE_SIZE
    collectApi.list({ ...filter, limit }).then(
      (r) => {
        if (n !== seq.current) return
        setItems(r.items)
        setNext(r.next)
        setError('')
      },
      (e: any) => n === seq.current && setError(e.message || '加载失败'),
    )
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [key])
  useEffect(() => {
    setSel(new Set())
    load()
  }, [load])
  useLiveEvent((m) => {
    if (m.type === 'collect.changed' || m.type === 'reset') load(true)
  })

  const more = async () => {
    const n = seq.current
    setLoadingMore(true)
    try {
      const r = await collectApi.list({ ...filter, limit: PAGE_SIZE, cursor: next })
      // The filter changed or the list was refreshed meanwhile: this page no longer fits.
      if (n !== seq.current) return
      setItems((p) => {
        const have = new Set((p || []).map((i) => i.id))
        return [...(p || []), ...r.items.filter((i) => !have.has(i.id))]
      })
      setNext(r.next)
    } catch (e: any) {
      notify(`加载更多失败：${e.message}`, true)
    } finally {
      setLoadingMore(false)
    }
  }
  const toggle = (id: string) =>
    setSel((s) => {
      const n = new Set(s)
      if (n.has(id)) n.delete(id)
      else n.add(id)
      return n
    })
  // Saving page bodies is slow (one download each): done from here two at a time, with progress.
  const [snap, setSnap] = useState<{ done: number; total: number } | null>(null)
  const saveBodies = async () => {
    const list = (items || []).filter((i) => sel.has(i.id) && i.kind === 'link' && i.url)
    if (!list.length) return notify('选中的收藏里没有网页链接', true)
    const queue = [...list]
    let failed = 0
    let done = 0
    setSnap({ done, total: list.length })
    const worker = async () => {
      for (let it = queue.shift(); it; it = queue.shift()) {
        await collectApi.saveSnapshot(it.id).catch(() => failed++)
        setSnap({ done: ++done, total: list.length })
      }
    }
    await Promise.all([worker(), worker()])
    setSnap(null)
    setSel(new Set())
    notify(failed ? `已保存 ${list.length - failed} 篇正文，${failed} 篇失败` : `已保存 ${list.length} 篇正文`, failed === list.length)
  }
  const batch = async (op: string, extra: { tags?: string[] } = {}) => {
    try {
      const ids = Array.from(sel)
      const r = await collectApi.batch({ ids, op, ...extra })
      if (op === 'delete')
        notify(`已将 ${r.changed} 条收藏移入回收站`, {
          duration: 8000,
          buttons: [{ label: '撤销', onClick: () => collectApi.batch({ ids, op: 'restore' }).then((x) => notify(`已恢复 ${x.changed} 条收藏`), (e: any) => notify(e.message, true)) }],
        })
      else notify(`已处理 ${r.changed} 条收藏`)
      setSel(new Set())
      reloadTags()
      load(true)
    } catch (e: any) {
      notify(e.message, true)
    }
  }

  const failed = error && (
    <Notice
      action={
        <button type="button" className="ui-btn ui-btn-sm" onClick={() => load(true)}>
          重试
        </button>
      }
    >
      收藏加载失败：{error}
    </Notice>
  )
  if (!items) return failed || <div className="ui-skeleton h-48 rounded-xl" />
  if (failed && !items.length) return failed
  if (!items.length) return <EmptyState icon={Bookmark} title={emptyText} description="用右上角的「收藏」、快捷键或其他模块里的收藏按钮添加。" />

  const selecting = sel.size > 0
  return (
    <div className="space-y-3">
      {failed}
      {selectable && selecting && (
        <div className="sticky top-0 z-10 flex flex-wrap items-center gap-2 rounded-xl border border-hairline bg-canvas/95 px-3 py-2 shadow-sm backdrop-blur">
          <span className="text-[13px] text-body">已选 {sel.size} 条</span>
          <button type="button" className="ui-btn ui-btn-sm" onClick={() => setSel(new Set(items.map((i) => i.id)))}>
            全选
          </button>
          <span className="mx-1 h-4 w-px bg-hairline" />
          <button type="button" className="ui-btn ui-btn-sm" onClick={() => setBatchTag(true)}>
            <TagIcon className="h-3 w-3" /> 打标签
          </button>
          <button type="button" className="ui-btn ui-btn-sm" onClick={() => batch(filter.archived === 'only' ? 'unarchive' : 'archive')}>
            <Archive className="h-3 w-3" /> {filter.archived === 'only' ? '取消归档' : '归档'}
          </button>
          <button type="button" className="ui-btn ui-btn-sm" disabled={!!snap} onClick={saveBodies}>
            {snap ? <Loader2 className="h-3 w-3 animate-spin" /> : <BookOpen className="h-3 w-3" />} {snap ? `${snap.done}/${snap.total}` : '保存正文'}
          </button>
          <button type="button" className="ui-btn ui-btn-sm" onClick={() => batch('pin')}>
            <Pin className="h-3 w-3" /> 置顶
          </button>
          <button type="button" className="ui-btn ui-btn-sm ui-btn-danger" onClick={() => batch('delete')}>
            <Trash2 className="h-3 w-3" /> 删除
          </button>
          <button type="button" className="ui-icon-btn ml-auto h-7 w-7" aria-label="取消选择" onClick={() => setSel(new Set())}>
            <X className="h-3.5 w-3.5" />
          </button>
        </div>
      )}
      {view === 'cards' ? (
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 xl:grid-cols-3 2xl:grid-cols-4">
          {items.map((it) => (
            <ItemCard
              key={it.id}
              item={it}
              tags={tagMap}
              selected={sel.has(it.id)}
              selecting={selecting}
              onToggle={selectable ? () => toggle(it.id) : undefined}
              onOpen={() => (onOpen ? onOpen(it) : openCollectItem(it.id))}
              onTag={(t) => (window.location.hash = '#collect/tag:' + t)}
            />
          ))}
        </div>
      ) : (
        <div className="ui-card overflow-hidden">
          {items.map((it) => (
            <ItemRow
              key={it.id}
              item={it}
              tags={tagMap}
              selected={sel.has(it.id) || (!selectable && !!activeId && activeId === it.id)}
              selecting={selecting}
              onToggle={selectable ? () => toggle(it.id) : undefined}
              onOpen={() => (onOpen ? onOpen(it) : openCollectItem(it.id))}
            />
          ))}
        </div>
      )}
      {next && (
        <div className="flex justify-center">
          <button type="button" className="ui-btn" disabled={loadingMore} onClick={more}>
            {loadingMore && <Loader2 className="h-3.5 w-3.5 animate-spin" />} 加载更多
          </button>
        </div>
      )}
      {batchTag && <BatchTagDialog count={sel.size} onClose={() => setBatchTag(false)} onApply={(tags, remove) => (setBatchTag(false), batch(remove ? 'untag' : 'tag', { tags }))} />}
    </div>
  )
}

function BatchTagDialog({ count, onClose, onApply }: { count: number; onClose: () => void; onApply: (tags: string[], remove: boolean) => void }) {
  const [names, setNames] = useState<string[]>([])
  const [remove, setRemove] = useState(false)
  const tags = useCollectTags()
  return (
    <Dialog
      title={`为 ${count} 条收藏${remove ? '移除' : '添加'}标签`}
      onClose={onClose}
      footer={
        <>
          <button type="button" className="ui-btn" onClick={onClose}>
            取消
          </button>
          <button type="button" className="ui-btn ui-btn-primary" disabled={!names.length} onClick={() => onApply(names, remove)}>
            确定
          </button>
        </>
      }
    >
      <Segmented value={remove ? 'rm' : 'add'} onChange={(v) => setRemove(v === 'rm')} options={[{ value: 'add', label: '添加' }, { value: 'rm', label: '移除' }]} />
      <div className="flex flex-wrap gap-1.5">
        {tags.map((t) => {
          const on = names.includes(t.name)
          return (
            <button
              key={t.id}
              type="button"
              onClick={() => setNames(on ? names.filter((n) => n !== t.name) : [...names, t.name])}
              className={`rounded-md border px-2 py-0.5 text-[12.5px] ${on ? 'border-primary bg-primary-soft text-primary-ink' : 'border-hairline text-body hover:bg-surface'}`}
            >
              #{t.name}
            </button>
          )
        })}
      </div>
      {!remove && (
        <Field label="新标签" hint="输入后回车">
          <input
            className="ui-input"
            onKeyDown={(e) => {
              const v = (e.target as HTMLInputElement).value.trim()
              if (e.key === 'Enter' && v && !e.nativeEvent.isComposing) {
                e.preventDefault()
                if (!names.includes(v)) setNames([...names, v])
                ;(e.target as HTMLInputElement).value = ''
              }
            }}
          />
        </Field>
      )}
    </Dialog>
  )
}

function TagManager() {
  const { notify } = useShell()
  const tags = useCollectTags()
  const [editing, setEditing] = useState<CollectTag | null>(null)
  const [name, setName] = useState('')
  const [color, setColor] = useState('')
  const [merge, setMerge] = useState<{ from: CollectTag; into: string } | null>(null)
  const dragFrom = useRef<number | null>(null)
  const [order, setOrder] = useState<CollectTag[]>(tags)
  useEffect(() => setOrder(tags), [tags])

  const save = async () => {
    if (!editing) return
    try {
      await collectApi.updateTag(editing.id, { name, color })
      reloadTags()
      setEditing(null)
    } catch (e: any) {
      if (e.status === 409) setMerge({ from: editing, into: tags.find((t) => t.name.toLowerCase() === name.trim().toLowerCase())?.id || '' })
      else notify(e.message, true)
    }
  }
  if (!tags.length) return <div className="text-[13px] text-muted">还没有标签。收藏时输入标签即可创建。</div>
  return (
    <div>
      <div className="divide-y divide-hairline-soft">
        {order.map((t, i) => (
          <div
            key={t.id}
            draggable
            onDragStart={() => (dragFrom.current = i)}
            onDragOver={(e) => e.preventDefault()}
            onDrop={() => {
              const from = dragFrom.current
              dragFrom.current = null
              if (from === null || from === i) return
              const next = [...order]
              const [m] = next.splice(from, 1)
              next.splice(i, 0, m)
              setOrder(next)
              collectApi.reorderTags(next.map((x) => x.id)).then(reloadTags, (e) => notify(e.message, true))
            }}
            className="flex items-center gap-2 py-2"
          >
            <GripVertical className="h-3.5 w-3.5 cursor-grab text-muted-soft" />
            <TagChip tag={t} />
            <span className="text-[12px] text-muted-soft">{t.count} 条</span>
            <span className="ml-auto" />
            <RowMenu
              size="sm"
              items={[
                { label: '重命名 / 颜色', icon: Pencil, onClick: () => (setEditing(t), setName(t.name), setColor(t.color)) },
                { label: '合并到…', icon: Merge, onClick: () => setMerge({ from: t, into: '' }) },
                {
                  label: '删除标签',
                  icon: Trash2,
                  danger: true,
                  onClick: () =>
                    window.confirm(`删除标签 #${t.name}？收藏条目不会被删除。`) &&
                    collectApi.deleteTag(t.id).then(reloadTags, (e) => notify(e.message, true)),
                },
              ]}
            />
          </div>
        ))}
      </div>
      {editing && (
        <Dialog
          title="编辑标签"
          onClose={() => setEditing(null)}
          footer={
            <>
              <button type="button" className="ui-btn" onClick={() => setEditing(null)}>
                取消
              </button>
              <button type="button" className="ui-btn ui-btn-primary" onClick={save}>
                保存
              </button>
            </>
          }
        >
          <Field label="名称">
            <input className="ui-input" value={name} onChange={(e) => setName(e.target.value)} autoFocus />
          </Field>
          <Field label="颜色">
            <div className="flex flex-wrap gap-1.5">
              {['', 'red', 'orange', 'green', 'blue', 'purple'].map((c) => (
                <button
                  key={c || 'none'}
                  type="button"
                  onClick={() => setColor(c)}
                  className={`rounded-md border px-2 py-0.5 text-[12px] ${color === c ? 'border-primary' : 'border-hairline'}`}
                >
                  <TagChip tag={{ name: c || '默认', color: c }} />
                </button>
              ))}
            </div>
          </Field>
        </Dialog>
      )}
      {merge && (
        <Dialog
          title={`合并 #${merge.from.name}`}
          description="已有同名标签时可以合并：条目改用目标标签，原标签删除。"
          onClose={() => setMerge(null)}
          footer={
            <>
              <button type="button" className="ui-btn" onClick={() => setMerge(null)}>
                取消
              </button>
              <button
                type="button"
                className="ui-btn ui-btn-primary"
                disabled={!merge.into}
                onClick={() =>
                  collectApi.mergeTag(merge.from.id, merge.into).then(
                    () => {
                      reloadTags()
                      setMerge(null)
                      setEditing(null)
                      notify('已合并标签')
                    },
                    (e) => notify(e.message, true),
                  )
                }
              >
                合并
              </button>
            </>
          }
        >
          <Field label="合并到">
            <select className="ui-input" value={merge.into} onChange={(e) => setMerge({ ...merge, into: e.target.value })}>
              <option value="">选择标签</option>
              {tags
                .filter((t) => t.id !== merge.from.id)
                .map((t) => (
                  <option key={t.id} value={t.id}>
                    #{t.name}
                  </option>
                ))}
            </select>
          </Field>
        </Dialog>
      )}
    </div>
  )
}

/** 收藏 › 标签管理. The other collect settings live in the settings center (SettingsPane.tsx). */
function TagsView() {
  return (
    <Card title="标签" description="拖动调整顺序；重命名为已有标签时可以合并。">
      <TagManager />
    </Card>
  )
}

/** Starts / cancels a link check and switches between its two kinds of findings. */
function LinkCheckBar({ show, onShow }: { show: 'dead' | 'unknown'; onShow: (v: 'dead' | 'unknown') => void }) {
  const { notify } = useShell()
  const [check, setCheck] = useState<CollectLinkCheck | null>(null)
  const run = (p: Promise<CollectLinkCheck>) => p.then(setCheck, (e: any) => notify(e.message, true))
  useEffect(() => {
    run(collectApi.linkCheck())
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])
  const running = !!check?.state.running
  useEffect(() => {
    if (!running) return
    const t = setInterval(() => collectApi.linkCheck().then(setCheck, () => {}), 1000)
    return () => clearInterval(t)
  }, [running])
  useLiveEvent((m) => {
    if (m.type === 'collect.changed' || m.type === 'reset') collectApi.linkCheck().then(setCheck, () => {})
  })
  if (!check) return null
  const { state, summary } = check
  return (
    <div className="flex flex-wrap items-center gap-3 text-[12.5px] text-muted">
      {running ? (
        <>
          <span className="inline-flex items-center gap-1.5">
            <Loader2 className="h-3.5 w-3.5 animate-spin" /> 正在检查 {state.done}/{state.total}
          </span>
          <button type="button" className="ui-btn ui-btn-sm" onClick={() => run(collectApi.cancelLinkCheck())}>
            停止
          </button>
        </>
      ) : (
        <>
          <button type="button" className="ui-btn ui-btn-sm" onClick={() => run(collectApi.startLinkCheck())}>
            检查全部链接
          </button>
          <span>{summary.checked_at ? `上次检查：${new Date(summary.checked_at).toLocaleString('zh-CN', { hour12: false })}${state.cancelled ? '（中途停止）' : ''}` : '还没有检查过'}</span>
        </>
      )}
      <Segmented
        value={show}
        onChange={onShow}
        options={[
          { value: 'dead', label: `失效 ${summary.dead}` },
          { value: 'unknown', label: `无法确认 ${summary.unknown}` },
        ]}
      />
      {show === 'unknown' && <span className="w-full">这些网站拒绝访问、限流、出错或超时，链接不一定失效，请自行打开确认。</span>}
    </div>
  )
}

/** 回收站: restore or permanently delete; items leave by themselves after the retention period. */
function TrashView() {
  const { notify, confirm } = useShell()
  const [items, setItems] = useState<CollectItem[] | null>(null)
  const [next, setNext] = useState('')
  const [days, setDays] = useState(30)
  const [error, setError] = useState('')
  const seq = useRef(0)
  const load = useCallback((cursor = '') => {
    const n = ++seq.current
    collectApi.trash({ cursor }).then(
      (r) => {
        if (n !== seq.current) return
        setItems((p) => (cursor ? [...(p || []), ...r.items] : r.items))
        setNext(r.next)
        setDays(r.retention_days)
        setError('')
      },
      (e: any) => n === seq.current && setError(e.message || '加载失败'),
    )
  }, [])
  useEffect(() => load(), [load])
  useLiveEvent((m) => {
    if (m.type === 'collect.changed' || m.type === 'reset') load()
  })
  const act = (p: Promise<unknown>, ok: string) =>
    p.then(
      () => (notify(ok), reloadTags(), load()),
      (e: any) => notify(e.message, true),
    )
  const daysLeft = (it: CollectItem) => Math.max(0, Math.ceil((new Date(it.deleted_at!).getTime() + days * 86_400_000 - Date.now()) / 86_400_000))
  return (
    <div className="space-y-4">
      <PageHeader
        title="回收站"
        description={`删除的收藏保留 ${days} 天，之后自动彻底删除。标签、快照和文件在此期间都保留。`}
        actions={
          items?.length ? (
            <button
              type="button"
              className="ui-btn ui-btn-danger"
              onClick={() =>
                confirm({
                  title: '清空回收站？',
                  description: '里面的收藏会在所有同步设备上彻底删除，无法恢复。',
                  confirmLabel: '清空',
                  danger: true,
                  onConfirm: () => act(collectApi.emptyTrash(), '已清空回收站'),
                })
              }
            >
              <Trash2 className="h-3.5 w-3.5" /> 清空
            </button>
          ) : undefined
        }
      />
      {error && (
        <Notice
          action={
            <button type="button" className="ui-btn ui-btn-sm" onClick={() => load()}>
              重试
            </button>
          }
        >
          回收站加载失败：{error}
        </Notice>
      )}
      {!items ? (
        !error && <div className="ui-skeleton h-48 rounded-xl" />
      ) : !items.length ? (
        !error && <EmptyState icon={Trash2} title="回收站是空的" />
      ) : (
        <div className="ui-card overflow-hidden">
          {items.map((it) => {
            const M = KIND_META[it.kind]
            return (
              <div key={it.id} className="flex min-w-0 items-center gap-2.5 border-b border-hairline-soft px-3 py-2 last:border-b-0">
                <M.icon className="h-4 w-4 shrink-0 text-muted-soft" />
                <div className="min-w-0 flex-1">
                  <div className="truncate text-[13px] text-ink">{itemTitle(it)}</div>
                  <div className="truncate text-[12px] text-muted">
                    {[it.source_label || hostOf(it.url), `${daysLeft(it)} 天后彻底删除`].filter(Boolean).join(' · ')}
                  </div>
                </div>
                <button type="button" className="ui-btn ui-btn-sm" onClick={() => act(collectApi.restore(it.id), '已恢复收藏')}>
                  <RotateCcw className="h-3 w-3" /> 恢复
                </button>
                <button
                  type="button"
                  className="ui-icon-btn h-7 w-7"
                  aria-label="彻底删除"
                  title="彻底删除"
                  onClick={() =>
                    confirm({
                      title: '彻底删除这条收藏？',
                      description: `「${itemTitle(it)}」会在所有同步设备上删除，无法恢复。`,
                      confirmLabel: '彻底删除',
                      danger: true,
                      onConfirm: () => act(collectApi.purge(it.id), '已彻底删除'),
                    })
                  }
                >
                  <Trash2 className="h-3.5 w-3.5" />
                </button>
              </div>
            )
          })}
        </div>
      )}
      {next && (
        <div className="flex justify-center">
          <button type="button" className="ui-btn" onClick={() => load(next)}>
            加载更多
          </button>
        </div>
      )}
    </div>
  )
}

/** CollectModule 接收宿主激活标志，返回收藏页面或空视图。标记失效交给阅读器提示，不影响列表浏览。 */
export function CollectModule({ active }: { active: boolean }) {
  const { notify, openPanelSettings } = useShell()
  const tags = useCollectTags()
  const tagMap = useMemo(() => new Map(tags.map((t) => [t.id, t])), [tags])
  const [snapshot, setSnapshot] = useState<SnapshotLink>()
  const [view, setView] = useState<View>(() => parseDeepLink().view || 'all')
  const [q, setQ] = useState('')
  const [dq, setDq] = useState('')
  const [sort, setSort] = useState<'created' | 'updated' | 'title'>('created')
  const [counts, setCounts] = useState<CollectCounts | null>(null)
  const [layout, setLayout] = useState<'cards' | 'compact'>('cards')
  const [dragging, setDragging] = useState(false)
  const [linkShow, setLinkShow] = useState<'dead' | 'unknown'>('dead')
  const fileRef = useRef<HTMLInputElement | null>(null)

  useEffect(() => {
    const t = setTimeout(() => setDq(q), 250)
    return () => clearTimeout(t)
  }, [q])
  useEffect(() => {
    collectApi.settings().then((r) => setLayout(r.settings.view), () => {})
  }, [])

  // 宿主的站内跳转和浏览器导航分别触发不同事件，两个入口都要消费一次性定位。
  useEffect(() => {
    /** onHash 无参数，消费当前路由，无返回值。先替换历史记录，再保存临时引用，防止同步触发的地址事件清掉新引用。 */
    const onHash = () => {
      const d = parseDeepLink()
      if (d.snapshot) {
        writeHash('collect', 'all')
        setSnapshot(d.snapshot)
        return
      }
      // 缓存页面复用时，宿主可能在写回列表地址后再次派发同一路由。只在真正离开列表时销毁阅读状态。
      if (d.view !== 'all') setSnapshot(undefined)
      if (d.view) setView(d.view)
      if (d.item) {
        openCollectItem(d.item)
        writeHash('collect', view)
      }
    }
    onHash()
    window.addEventListener('hashchange', onHash)
    window.addEventListener(locationEvent(), onHash)
    return () => {
      window.removeEventListener('hashchange', onHash)
      window.removeEventListener(locationEvent(), onHash)
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])
  useEffect(() => {
    // 宿主恢复缓存页面时，激活效果可能先于 hashchange。保留仍未消费的快照地址，交给上面的入口解析。
    if (active && !/^#\/?collect\/(?:new|snapshot\/)/.test(window.location.hash)) writeHash('collect', view)
  }, [active, view])

  const loadCounts = useCallback(() => collectApi.counts().then(setCounts, () => {}), [])
  const countsLoadedRef = useRef(false)
  const countsDirtyRef = useRef(false)
  useEffect(() => {
    if (!active) return
    if (countsLoadedRef.current && !countsDirtyRef.current) return
    countsLoadedRef.current = true
    countsDirtyRef.current = false
    loadCounts()
  }, [active, loadCounts])
  useLiveEvent((m) => {
    if (m.type !== 'collect.changed' && m.type !== 'reset') return
    if (!active) {
      countsDirtyRef.current = true
      return
    }
    loadCounts()
  })

  const nav = useMemo<NavItem<View>[]>(() => {
    const out: NavItem<View>[] = [
      { id: 'all', label: '全部', icon: Inbox, badge: counts?.all },
      { id: 'pinned', label: '置顶', icon: Pin, badge: counts?.pinned || undefined },
    ]
    for (const k of KINDS) {
      const n = counts?.kinds[k] || 0
      if (n || k === 'link' || k === 'text') out.push({ id: 'kind:' + k, label: KIND_META[k].label, icon: KIND_META[k].icon, badge: n || undefined, section: '类型' })
    }
    for (const t of tags) out.push({ id: 'tag:' + t.id, label: t.name, icon: Hash, badge: t.count || undefined, section: '标签' })
    for (const [s, n] of Object.entries(counts?.sources || {})) {
      if (s === 'manual' || !n) continue
      out.push({ id: 'source:' + s, label: SOURCE_LABEL[s] || s, icon: s === 'rss' ? Rss : Bookmark, badge: n, section: '来源' })
    }
    out.push({ id: 'archived', label: '已归档', icon: Archive, badge: counts?.archived || undefined, section: '其他' })
    out.push({ id: 'links', label: '失效链接', icon: Unlink, section: '其他' })
    out.push({ id: 'nosnap', label: '没有正文', icon: FileX2, section: '其他' })
    out.push({ id: 'trash', label: '回收站', icon: Trash2, badge: counts?.trash || undefined, section: '其他' })
    out.push({ id: 'settings', label: '标签管理', icon: TagIcon, section: '其他' })
    return out
  }, [counts, tags])

  const commands = useMemo<CommandItem[]>(
    () => [
      { id: 'collect.quick', category: '操作', title: '快速收藏', sub: '收藏链接、文字或文件', keywords: ['collect', 'shoucang', '收藏', 'bookmark'], icon: Plus, module: 'collect', run: () => openQuickCollect() },
      { id: 'collect.page.all', category: '页面跳转', title: '收藏 · 全部', sub: '收藏', keywords: ['collect', '收藏'], icon: Inbox, module: 'collect', run: () => setView('all') },
      { id: 'collect.page.settings', category: '页面跳转', title: '收藏 · 标签管理', sub: '收藏', keywords: ['collect', '收藏', '标签'], icon: TagIcon, module: 'collect', run: () => setView('settings') },
      { id: 'collect.settings', category: '设置', title: '收藏设置', sub: '快捷键、书签小工具、浏览器扩展、文件', keywords: ['collect', '收藏', '书签小工具', '扩展'], icon: Settings, module: 'collect', run: () => openPanelSettings(moduleSettingsTab('collect')) },
    ],
    [openPanelSettings],
  )
  useRegisterCommands('collect', commands)
  // ⌘K: plain text plus the tag: / kind: / site: prefixes (shared tag names with notes).
  useRegisterSearch('collect', async (query) => {
    if (!query.trim()) return []
    const r = await collectApi.list({ q: query.trim(), limit: 8 })
    return r.items.map((it) => ({
      id: 'collect.' + it.id,
      category: '收藏',
      title: it.kind === 'text' ? it.content.slice(0, 80) : itemTitle(it),
      sub: [KIND_META[it.kind].label, it.source_label || hostOf(it.url), it.note].filter(Boolean).join(' · '),
      icon: KIND_META[it.kind].icon,
      module: 'collect',
      run: () => openCollectItem(it.id),
    }))
  })

  const uploadFiles = async (files: FileList | File[]) => {
    const list = Array.from(files)
    if (list.length === 1) {
      openQuickCollect({ files: list })
      return
    }
    let ok = 0
    for (const f of list) {
      try {
        const r = await collectApi.upload(f)
        await collectApi.create({ kind: r.kind, file_sha256: r.blob.sha256, title: f.name })
        ok++
      } catch (e: any) {
        notify(`${f.name}：${e.message}`, true)
      }
    }
    if (ok) notify(`已收藏 ${ok} 个文件`)
  }

  if (!active) return null
  const filter: CollectFilter = { ...viewFilter(view), ...(view === 'links' ? { link: linkShow } : {}), q: dq, sort }

  return (
    <ShellLayout nav={<SidebarNav items={nav} active={view} onSelect={setView} />}>
      {snapshot && <Suspense fallback={<p role="status">正在打开收藏快照…</p>}>
        <LinkedSnapshot key={snapshot.mark + snapshot.stamp} link={snapshot} onClose={() => setSnapshot(undefined)} />
      </Suspense>}
      <Page>
        {view === 'settings' ? (
          <>
            <PageHeader
              title="标签管理"
              description="快捷键、书签小工具、浏览器扩展与文件同步在设置中心。"
              actions={
                <button type="button" className="ui-btn" onClick={() => openPanelSettings(moduleSettingsTab('collect'))}>
                  <Settings className="h-3.5 w-3.5" /> 收藏设置
                </button>
              }
            />
            <TagsView />
          </>
        ) : view === 'trash' ? (
          <TrashView />
        ) : (
          <div
            onDragOver={(e) => {
              if (e.dataTransfer.types.includes('Files')) {
                e.preventDefault()
                setDragging(true)
              }
            }}
            onDragLeave={() => setDragging(false)}
            onDrop={(e) => {
              setDragging(false)
              if (e.dataTransfer.files.length) {
                e.preventDefault()
                uploadFiles(e.dataTransfer.files)
              }
            }}
            onPaste={(e) => {
              if ((e.target as HTMLElement).closest('input,textarea,[contenteditable="true"]')) return
              if (e.clipboardData.files.length) {
                e.preventDefault()
                uploadFiles(e.clipboardData.files)
                return
              }
              const text = e.clipboardData.getData('text')
              if (text.trim()) {
                e.preventDefault()
                openQuickCollect({ text })
              }
            }}
            tabIndex={-1}
            className={`space-y-4 outline-none ${dragging ? 'rounded-xl ring-2 ring-primary ring-offset-4' : ''}`}
          >
            <PageHeader
              title={viewTitle(view, tagMap)}
              description="链接、文字摘抄、视频、音频和文件。可以直接粘贴链接或文字，也可以把文件拖进来。"
              actions={
                <>
                  <button type="button" className="ui-btn" onClick={() => fileRef.current?.click()}>
                    <Upload className="h-3.5 w-3.5" /> 上传文件
                  </button>
                  <input ref={fileRef} type="file" multiple hidden onChange={(e) => e.target.files && uploadFiles(e.target.files)} />
                  <button type="button" className="ui-btn ui-btn-primary" onClick={() => openQuickCollect(view.startsWith('kind:') ? { kind: view.slice(5) as any } : {})}>
                    <Plus className="h-3.5 w-3.5" /> 收藏
                  </button>
                </>
              }
            />
            <Toolbar
              end={
                <div className="flex items-center gap-2">
                  <select className="ui-input ui-input-sm h-8 w-28" value={sort} onChange={(e) => setSort(e.target.value as any)} aria-label="排序">
                    <option value="created">收藏时间</option>
                    <option value="updated">更新时间</option>
                    <option value="title">标题</option>
                  </select>
                  <Segmented
                    value={layout}
                    onChange={(v) => {
                      setLayout(v)
                      collectApi.settings().then((r) => collectApi.saveSettings({ ...r.settings, view: v }), () => {})
                    }}
                    options={[
                      { value: 'cards', label: '卡片' },
                      { value: 'compact', label: '列表' },
                    ]}
                  />
                </div>
              }
            >
              <SearchField value={q} onChange={setQ} placeholder='搜索，支持 tag: kind: site: 前缀和 "短语"' className="w-full sm:w-80" />
            </Toolbar>
            {view === 'links' && <LinkCheckBar show={linkShow} onShow={setLinkShow} />}
            {view.startsWith('tag:') && (
              <div className="flex items-center gap-2 text-[12.5px] text-muted">
                <TagChip tag={tagMap.get(view.slice(4)) || { name: '…' }} />
                <button type="button" className="hover:underline" onClick={() => setView('all')}>
                  清除筛选
                </button>
              </div>
            )}
            <CollectList filter={filter} view={layout} selectable emptyText={dq ? '没有匹配的收藏' : view === 'links' ? '没有这类链接' : view === 'nosnap' ? '所有链接都已保存正文' : '这里还没有收藏'} />
            <div className="flex items-center justify-center gap-4 pt-2 text-[11.5px] text-muted-soft">
              <span className="inline-flex items-center gap-1">
                <CheckSquare className="h-3 w-3" /> 勾选卡片可批量打标签、保存正文、归档或删除
              </span>
              <span className="inline-flex items-center gap-1">
                {layout === 'cards' ? <LayoutGrid className="h-3 w-3" /> : <List className="h-3 w-3" />} 视图选择仅保存在本机
              </span>
            </div>
          </div>
        )}
      </Page>
    </ShellLayout>
  )
}
