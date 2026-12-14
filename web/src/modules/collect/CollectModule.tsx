import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import {
  Archive,
  Bookmark,
  CheckSquare,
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
  Rss,
  Settings,
  Tag as TagIcon,
  Trash2,
  Upload,
  X,
} from 'lucide-react'
import { formatBytes } from '../../api'
import { ShellLayout, SidebarNav, type NavItem } from '../../shell/Layout'
import { LOCATION_EVENT, writeHash } from '../../shell/hash'
import { useRegisterCommands, useRegisterSearch, useShell, type CommandItem } from '../../shell/context'
import { useLiveEvent } from '../../shell/live'
import { Dialog, Field, SettingRow, Switch } from '../../ui/forms'
import { Card, EmptyState, Notice, Page, PageHeader, RowMenu, SearchField, Segmented, Toolbar } from '../../ui/kit'
import { copyText, COPY_FAILED } from '../../ui/clipboard'
import {
  bookmarkletCode,
  collectApi,
  hostOf,
  hotkeyLabel,
  itemTitle,
  KIND_META,
  KINDS,
  openCollectItem,
  openQuickCollect,
  SOURCE_LABEL,
  type CollectCounts,
  type CollectFilter,
  type CollectItem,
  type CollectLocalSettings,
  type CollectTag,
} from './api'
import { ItemCard, ItemRow, reloadTags, TagChip, useCollectTags } from './CollectUI'
import { ExtensionAccess } from './ExtensionAccess'

type View = string // all | pinned | kind:<k> | tag:<id> | source:<s> | archived | settings

function viewFilter(v: View): CollectFilter {
  if (v === 'pinned') return { pinned: true }
  if (v === 'archived') return { archived: 'only' }
  if (v.startsWith('kind:')) return { kind: v.slice(5) }
  if (v.startsWith('tag:')) return { tag: v.slice(4) }
  if (v.startsWith('source:')) return { source: v.slice(7) }
  return {}
}

function viewTitle(v: View, tags: Map<string, CollectTag>): string {
  if (v === 'pinned') return '置顶'
  if (v === 'archived') return '已归档'
  if (v === 'settings') return '收藏设置'
  if (v.startsWith('kind:')) return KIND_META[v.slice(5) as keyof typeof KIND_META]?.label || '收藏'
  if (v.startsWith('tag:')) return '#' + (tags.get(v.slice(4))?.name || '标签')
  if (v.startsWith('source:')) return '来源 · ' + (SOURCE_LABEL[v.slice(7)] || v.slice(7))
  return '全部收藏'
}

/** Reads "#collect/<tab>[/<arg>]" deep links: item/<id>, tag/<id>, new?… */
function parseDeepLink(): { view?: View; item?: string } {
  const h = window.location.hash.replace(/^#\/?/, '')
  if (!h.startsWith('collect')) return {}
  const [, a = '', b = ''] = h.split('/')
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
  const seq = useRef(0)

  const load = useCallback(() => {
    const n = ++seq.current
    collectApi.list({ ...filter, limit: 60 }).then(
      (r) => {
        if (n !== seq.current) return
        setItems(r.items)
        setNext(r.next)
      },
      () => n === seq.current && setItems((p) => p ?? []),
    )
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [key])
  useEffect(() => {
    setSel(new Set())
    load()
  }, [load])
  useLiveEvent((m) => {
    if (m.type === 'collect.changed' || m.type === 'reset') load()
  })

  const more = async () => {
    setLoadingMore(true)
    try {
      const r = await collectApi.list({ ...filter, limit: 60, cursor: next })
      setItems((p) => [...(p || []), ...r.items])
      setNext(r.next)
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
  const batch = async (op: string, extra: { tags?: string[] } = {}) => {
    try {
      const r = await collectApi.batch({ ids: Array.from(sel), op, ...extra })
      notify(`已处理 ${r.changed} 条收藏`)
      setSel(new Set())
      reloadTags()
      load()
    } catch (e: any) {
      notify(e.message, true)
    }
  }

  if (!items) return <div className="ui-skeleton h-48 rounded-xl" />
  if (!items.length) return <EmptyState icon={Bookmark} title={emptyText} description="用右上角的「收藏」、快捷键或其他模块里的收藏按钮添加。" />

  const selecting = sel.size > 0
  return (
    <div className="space-y-3">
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
          <button type="button" className="ui-btn ui-btn-sm" onClick={() => batch('pin')}>
            <Pin className="h-3 w-3" /> 置顶
          </button>
          <button type="button" className="ui-btn ui-btn-sm ui-btn-danger" onClick={() => window.confirm(`删除 ${sel.size} 条收藏？`) && batch('delete')}>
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

function SettingsView() {
  const { notify, openPanelSettings } = useShell()
  const [cfg, setCfg] = useState<CollectLocalSettings | null>(null)
  const [avail, setAvail] = useState<{ ok: boolean; reason: string }>({ ok: false, reason: '' })
  const [status, setStatus] = useState<{ local: number; local_bytes: number; remote: number; metadata_only: number } | null>(null)
  const [hotkey, setHotkey] = useState('')
  const load = useCallback(() => {
    collectApi.settings().then((r) => {
      setCfg(r.settings)
      setHotkey(r.settings.hotkey)
      setAvail({ ok: r.sync_available, reason: r.sync_unavailable_reason })
    }, () => {})
    collectApi.filesStatus().then(setStatus, () => {})
  }, [])
  useEffect(load, [load])
  const save = async (p: Partial<CollectLocalSettings>) => {
    if (!cfg) return
    try {
      const r = await collectApi.saveSettings({ ...cfg, ...p })
      setCfg(r.settings)
      setAvail({ ok: r.sync_available, reason: r.sync_unavailable_reason })
      window.dispatchEvent(new Event('dashbord:collect-settings'))
    } catch (e: any) {
      notify(e.message, true)
    }
  }
  const bm = bookmarkletCode(window.location.origin)
  if (!cfg) return <div className="ui-skeleton h-48 rounded-xl" />
  return (
    <div className="space-y-4">
      <Card title="快速收藏" description="在任意页面按快捷键打开快速收藏，会读取剪贴板里的链接或文字。">
        <SettingRow title="快捷键" description={`当前：${hotkeyLabel(cfg.hotkey)}。在笔记编辑器等输入框中按下时，该输入框自身的快捷键优先（例如删除线）。`}>
          <input className="ui-input ui-input-sm w-36" value={hotkey} onChange={(e) => setHotkey(e.target.value)} onBlur={() => hotkey !== cfg.hotkey && save({ hotkey })} placeholder="mod+shift+s" />
        </SettingRow>
        <SettingRow
          title="书签小工具"
          description="把右侧按钮拖到浏览器书签栏。在任意网页点击它即可收藏当前页面；先选中文字再点，会保存为带出处的文字摘抄。"
        >
          <a
            href={bm}
            onClick={(e) => {
              e.preventDefault()
              notify('请把这个按钮拖到书签栏')
            }}
            className="ui-btn ui-btn-primary cursor-grab"
          >
            <Bookmark className="h-3.5 w-3.5" /> 收藏到 Dashbord
          </a>
          <button type="button" className="ui-btn" onClick={() => copyText(decodeURIComponent(bm)).then((ok) => notify(ok ? '已复制书签代码' : COPY_FAILED, !ok))}>
            复制代码
          </button>
        </SettingRow>
        <SettingRow title="工作台随机回顾" description="每天在工作台展示一条较早的收藏。">
          <Switch label="随机回顾" checked={cfg.daily_review} onChange={(v) => save({ daily_review: v })} />
        </SettingRow>
      </Card>

      <ExtensionAccess />

      <Card title="文件" description="文件元数据（名称、大小、类型）始终随收藏同步；文件内容默认只在上传它的设备上。本页设置仅对本机生效。">
        {status && (
          <div className="mb-2 text-[12.5px] text-muted">
            本机文件 {status.local} 个（{formatBytes(status.local_bytes)}）· 已同步到云端 {status.remote} 个 · 仅元数据 {status.metadata_only} 个
          </div>
        )}
        {!avail.ok && (
          <Notice tone="info" action={<button type="button" className="ui-btn ui-btn-sm" onClick={() => openPanelSettings('sync')}>同步设置</button>}>
            文件内容同步需要先配置多端同步并勾选「收藏」：{avail.reason}
          </Notice>
        )}
        <SettingRow title="同步文件内容" description="打开后把本机文件加密上传到同步存储（与其他同步数据使用同一把密钥），其他设备打开时按需下载。">
          <Switch label="同步文件内容" checked={cfg.sync_files} disabled={!avail.ok && !cfg.sync_files} onChange={(v) => save({ sync_files: v })} />
        </SettingRow>
        <SettingRow
          title="快照保存图片"
          description="保存网页快照时把正文图片下载到本机（单张不超过 5 MB、每篇不超过 30 MB），原站删图或防盗链也不影响阅读。开启文件同步后图片会随之同步，否则其他设备显示原图地址。"
        >
          <Switch label="快照保存图片" checked={cfg.snapshot_images} onChange={(v) => save({ snapshot_images: v })} />
        </SettingRow>
        <SettingRow title="单文件同步上限" description="超过上限的文件只同步元数据。">
          <input
            type="number"
            min={1}
            className="ui-input ui-input-sm w-24"
            defaultValue={cfg.sync_file_max_mb}
            onBlur={(e) => Number(e.target.value) !== cfg.sync_file_max_mb && save({ sync_file_max_mb: Number(e.target.value) })}
          />
          <span className="text-[12px] text-muted">MB</span>
        </SettingRow>
        <SettingRow title="自动下载小文件" description="其他设备收藏的文件不超过此大小时自动下载到本机；0 表示只在打开时下载。">
          <input
            type="number"
            min={0}
            className="ui-input ui-input-sm w-24"
            defaultValue={cfg.auto_download_max_mb}
            onBlur={(e) => Number(e.target.value) !== cfg.auto_download_max_mb && save({ auto_download_max_mb: Number(e.target.value) })}
          />
          <span className="text-[12px] text-muted">MB</span>
        </SettingRow>
        <SettingRow title="单文件上传上限" description="本机能接收的最大文件。">
          <input
            type="number"
            min={1}
            className="ui-input ui-input-sm w-24"
            defaultValue={cfg.upload_max_mb}
            onBlur={(e) => Number(e.target.value) !== cfg.upload_max_mb && save({ upload_max_mb: Number(e.target.value) })}
          />
          <span className="text-[12px] text-muted">MB</span>
        </SettingRow>
      </Card>

      <Card title="标签" description="拖动调整顺序；重命名为已有标签时可以合并。">
        <TagManager />
      </Card>
    </div>
  )
}

export function CollectModule({ active }: { active: boolean }) {
  const { notify } = useShell()
  const tags = useCollectTags()
  const tagMap = useMemo(() => new Map(tags.map((t) => [t.id, t])), [tags])
  const [view, setView] = useState<View>(() => parseDeepLink().view || 'all')
  const [q, setQ] = useState('')
  const [dq, setDq] = useState('')
  const [sort, setSort] = useState<'created' | 'updated' | 'title'>('created')
  const [counts, setCounts] = useState<CollectCounts | null>(null)
  const [layout, setLayout] = useState<'cards' | 'compact'>('cards')
  const [dragging, setDragging] = useState(false)
  const fileRef = useRef<HTMLInputElement | null>(null)

  useEffect(() => {
    const t = setTimeout(() => setDq(q), 250)
    return () => clearTimeout(t)
  }, [q])
  useEffect(() => {
    collectApi.settings().then((r) => setLayout(r.settings.view), () => {})
  }, [])

  // Deep links: #collect/item/<id>, #collect/tag/<id>, #collect/<view>.
  useEffect(() => {
    const onHash = () => {
      const d = parseDeepLink()
      if (d.view) setView(d.view)
      if (d.item) {
        openCollectItem(d.item)
        writeHash('collect', view)
      }
    }
    onHash()
    window.addEventListener('hashchange', onHash)
    window.addEventListener(LOCATION_EVENT, onHash)
    return () => {
      window.removeEventListener('hashchange', onHash)
      window.removeEventListener(LOCATION_EVENT, onHash)
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])
  useEffect(() => {
    if (active && !/^#\/?collect\/new/.test(window.location.hash)) writeHash('collect', view)
  }, [active, view])

  const loadCounts = useCallback(() => collectApi.counts().then(setCounts, () => {}), [])
  useEffect(() => {
    if (active) loadCounts()
  }, [active, loadCounts])
  useLiveEvent((m) => {
    if (active && (m.type === 'collect.changed' || m.type === 'reset')) loadCounts()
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
    out.push({ id: 'settings', label: '设置与标签', icon: Settings, section: '其他' })
    return out
  }, [counts, tags])

  const commands = useMemo<CommandItem[]>(
    () => [
      { id: 'collect.quick', category: '操作', title: '快速收藏', sub: '收藏链接、文字或文件', keywords: ['collect', 'shoucang', '收藏', 'bookmark'], icon: Plus, module: 'collect', run: () => openQuickCollect() },
      { id: 'collect.page.all', category: '页面跳转', title: '收藏 · 全部', sub: '收藏', keywords: ['collect', '收藏'], icon: Inbox, module: 'collect', run: () => setView('all') },
      { id: 'collect.page.settings', category: '页面跳转', title: '收藏 · 设置与标签', sub: '收藏', keywords: ['collect', '收藏', '书签小工具'], icon: Settings, module: 'collect', run: () => setView('settings') },
    ],
    [],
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
  const filter: CollectFilter = { ...viewFilter(view), q: dq, sort }

  return (
    <ShellLayout nav={<SidebarNav items={nav} active={view} onSelect={setView} />}>
      <Page>
        {view === 'settings' ? (
          <>
            <PageHeader title="收藏设置" description="快捷键、书签小工具、文件同步与标签管理。" />
            <SettingsView />
          </>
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
              <SearchField value={q} onChange={setQ} placeholder="搜索，支持 tag: kind: site: 前缀" className="w-full sm:w-80" />
            </Toolbar>
            {view.startsWith('tag:') && (
              <div className="flex items-center gap-2 text-[12.5px] text-muted">
                <TagChip tag={tagMap.get(view.slice(4)) || { name: '…' }} />
                <button type="button" className="hover:underline" onClick={() => setView('all')}>
                  清除筛选
                </button>
              </div>
            )}
            <CollectList filter={filter} view={layout} selectable emptyText={dq ? '没有匹配的收藏' : '这里还没有收藏'} />
            <div className="flex items-center justify-center gap-4 pt-2 text-[11.5px] text-muted-soft">
              <span className="inline-flex items-center gap-1">
                <CheckSquare className="h-3 w-3" /> 勾选卡片可批量打标签、归档或删除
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
