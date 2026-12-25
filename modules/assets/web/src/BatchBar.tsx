import { useMemo, useState, type ReactNode } from 'react'
import { ArrowDownToLine, ArrowUpToLine, CheckSquare, Copy, FolderPlus, Image as ImageIcon, Loader2, RefreshCw, RotateCcw, Scale, Sparkles, Star, Tag as TagIcon, Trash2 } from 'lucide-react'
import { Dialog, Field } from './runtime'
import { Notice, Segmented } from './runtime'
import {
  assetsApi,
  LICENSE_META,
  type AssetCollection,
  type AssetJob,
  type AssetLicense,
  type AssetSource,
  type AssetTag,
  type AssetView,
} from './api'
import { batchProblems, type BatchRunner } from './useBatchRunner'
import type { AssetSelection } from './useAssetList'

const message = (e: unknown) => (e instanceof Error ? e.message : String(e))

type Panel = 'tags' | 'collection' | 'license' | 'copy'

/** Actions on the selected assets. Which ones appear depends on the view. */
export function BatchBar({
  view,
  collectionId,
  onMove,
  onSetCover,
  items,
  selection,
  tags,
  collections,
  sources,
  runner,
  onPurge,
  onJobStarted,
  onDone,
  onNotify,
}: {
  view: 'normal' | 'trashed' | 'missing'
  /** The collection on screen, if any. */
  collectionId: string
  /** Set while the collection shows its own order: moves the selection to either end. */
  onMove?: (to: 'first' | 'last') => void
  onSetCover?: (item: AssetView) => void
  items: AssetView[]
  selection: AssetSelection
  tags: AssetTag[]
  collections: AssetCollection[]
  sources: AssetSource[]
  runner: BatchRunner
  onPurge: (picked: AssetView[]) => void
  onJobStarted?: (job: AssetJob) => void
  onDone: () => void
  onNotify: (msg: string, isError?: boolean) => void
}) {
  const [panel, setPanel] = useState<Panel | null>(null)
  const [busy, setBusy] = useState('')
  const picked = useMemo(() => items.filter((it) => selection.ids.includes(it.id)), [items, selection.ids])
  const ids = selection.ids
  const locked = busy !== '' || runner.progress !== null
  const allStarred = picked.length > 0 && picked.every((it) => it.favorite)
  const copyTargets = useMemo(() => sources.filter((s) => s.kind === 's3' && !s.read_only), [sources])

  const finish = () => {
    selection.clear()
    setPanel(null)
    onDone()
  }

  /** One request for the whole selection; it changes everything or nothing. */
  const apply = async (
    action: string,
    done: (n: number) => string,
    extra?: { tag_ids?: string[]; collection_id?: string; license_type?: string },
  ) => {
    if (ids.length === 0 || locked) return
    setBusy(action)
    try {
      const res = await assetsApi.batchItems({ ids, action, ...extra })
      onNotify(done(res.affected))
      finish()
    } catch (e) {
      onNotify(message(e), true)
    } finally {
      setBusy('')
    }
  }

  const aiTag = async () => {
    if (ids.length === 0 || locked) return
    setBusy('ai')
    try {
      const job = await assetsApi.startAITagJob(ids, true)
      onJobStarted?.(job)
      onNotify(`已启动后台 AI 批量打标任务（共 ${ids.length} 项），可在任务条或右上角任务托盘查看与取消`)
      selection.clear()
      setPanel(null)
    } catch (e) {
      onNotify(message(e), true)
    } finally {
      setBusy('')
    }
  }

  const probeBatch = async () => {
    if (ids.length === 0 || locked) return
    setBusy('probe')
    try {
      const job = await assetsApi.startProbeJob({ ids })
      onJobStarted?.(job)
      onNotify(`已启动后台元信息补全任务（共 ${ids.length} 项）`)
      selection.clear()
      setPanel(null)
    } catch (e) {
      onNotify(message(e), true)
    } finally {
      setBusy('')
    }
  }

  const copyTo = async (target: AssetSource, prefix: string) => {
    const todo = picked.filter((it) => it.source_id !== target.id).map((it) => it.id)
    if (todo.length === 0) {
      onNotify(`所选素材都已经在「${target.name}」里`, true)
      return
    }
    setPanel(null)
    const r = await runner.run(`复制到「${target.name}」`, todo, 3, (chunk) =>
      assetsApi.batchItems({ ids: chunk, action: 'copy_to_source', target_source_id: target.id, target_prefix: prefix }),
    )
    if (!r) return
    const same = ids.length - todo.length
    onNotify(`已复制 ${r.affected} 项到「${target.name}」${same ? `，跳过本来就在那里的 ${same} 项` : ''}${batchProblems(r)}`, r.failed.length > 0 || r.error !== '')
    if (r.affected > 0) finish()
  }

  const button = (key: string, icon: ReactNode, label: string, onClick: () => void, opts?: { title?: string; danger?: boolean }) => (
    <button
      key={key}
      type="button"
      className={`ui-btn text-xs ${opts?.danger ? 'text-rose-500' : ''}`}
      disabled={locked}
      title={opts?.title}
      onClick={onClick}
    >
      {busy === key ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : icon} {label}
    </button>
  )

  if (ids.length === 0) return null

  return (
    <div className="flex flex-wrap items-center justify-between gap-2 border-t border-hairline-soft bg-surface px-4 py-2 text-xs shadow-lg">
      <div className="flex items-center gap-2">
        <CheckSquare className="h-4 w-4 text-primary" />
        <span className="font-medium text-ink">已选 {ids.length} 项</span>
        <button type="button" className="text-muted hover:text-ink" onClick={selection.clear}>
          取消选择
        </button>
      </div>
      <div className="flex flex-wrap items-center gap-1.5">
        {view === 'trashed' ? (
          <>
            {button('restore', <RotateCcw className="h-3.5 w-3.5" />, '批量还原', () => void apply('restore', (n) => `已还原 ${n} 项`))}
            {button('delete', <Trash2 className="h-3.5 w-3.5" />, '彻底删除', () => onPurge(picked), { danger: true })}
          </>
        ) : (
          <>
            {button('tags', <TagIcon className="h-3.5 w-3.5" />, '标签', () => setPanel('tags'))}
            {button('collection', <FolderPlus className="h-3.5 w-3.5" />, '素材集', () => setPanel('collection'))}
            {onMove && button('first', <ArrowUpToLine className="h-3.5 w-3.5" />, '移到最前', () => onMove('first'))}
            {onMove && button('last', <ArrowDownToLine className="h-3.5 w-3.5" />, '移到最后', () => onMove('last'))}
            {onSetCover && picked.length === 1 && (picked[0].kind === 'image' || picked[0].kind === 'video') && button('cover', <ImageIcon className="h-3.5 w-3.5" />, '设为封面', () => onSetCover(picked[0]))}
            {button('license', <Scale className="h-3.5 w-3.5" />, '授权', () => setPanel('license'))}
            {allStarred
              ? button('unfavorite', <Star className="h-3.5 w-3.5" fill="currentColor" />, '取消星标', () => void apply('unfavorite', (n) => `已取消 ${n} 项星标`))
              : button('favorite', <Star className="h-3.5 w-3.5" />, '星标', () => void apply('favorite', (n) => `已星标 ${n} 项`))}
            {view === 'normal' && (
              <>
                {copyTargets.length > 0 && button('copy', <Copy className="h-3.5 w-3.5" />, '复制到…', () => setPanel('copy'), { title: '复制到另一个 OSS 桶' })}
                {button('ai', <Sparkles className="h-3.5 w-3.5 text-primary" />, 'AI 打标', () => void aiTag(), {
                  title: '启动后台任务批量识别标签与画面摘要（无数量上限，支持中途取消）',
                })}
                {button('probe', <RefreshCw className="h-3.5 w-3.5" />, '补全元信息', () => void probeBatch(), {
                  title: '启动后台任务提取尺寸、时长、缩略图与音频波形',
                })}
              </>
            )}
            {view === 'missing' && button('delete', <Trash2 className="h-3.5 w-3.5" />, '移出素材库', () => onPurge(picked), { danger: true })}
            {button('trash', <Trash2 className="h-3.5 w-3.5" />, '移入回收站', () => void apply('trash', (n) => `已把 ${n} 项移入回收站`), { danger: true })}
          </>
        )}
      </div>

      {panel === 'tags' && (
        <TagsPanel
          picked={picked}
          tags={tags}
          busy={busy !== ''}
          onClose={() => setPanel(null)}
          onApply={(add, tagIds) =>
            void apply(add ? 'add_tags' : 'remove_tags', (n) => (add ? `已给 ${n} 项添加标签` : `已从 ${n} 项移除标签`), { tag_ids: tagIds })
          }
        />
      )}
      {panel === 'collection' && (
        <CollectionPanel
          picked={picked}
          collections={collections}
          current={collectionId}
          busy={busy !== ''}
          onClose={() => setPanel(null)}
          onNotify={onNotify}
          onApply={(add, coll) =>
            apply(
              add ? 'add_collection' : 'remove_collection',
              (n) => (add ? `已把 ${n} 项加入「${coll.name}」` : `已从「${coll.name}」移出 ${n} 项`),
              { collection_id: coll.id },
            )
          }
        />
      )}
      {panel === 'license' && (
        <LicensePanel
          count={ids.length}
          busy={busy !== ''}
          onClose={() => setPanel(null)}
          onApply={(license) => void apply('set_license', (n) => `已把 ${n} 项改为「${LICENSE_META[license].label}」`, { license_type: license })}
        />
      )}
      {panel === 'copy' && (
        <CopyPanel count={ids.length} targets={copyTargets} onClose={() => setPanel(null)} onApply={(target, prefix) => void copyTo(target, prefix)} />
      )}
    </div>
  )
}

function PanelFooter({ label, disabled, onClose, onApply }: { label: string; disabled: boolean; onClose: () => void; onApply: () => void }) {
  return (
    <>
      <button type="button" className="ui-btn" onClick={onClose}>
        取消
      </button>
      <button type="button" className="ui-btn ui-btn-primary" disabled={disabled} onClick={onApply}>
        {label}
      </button>
    </>
  )
}

const chip = (on: boolean) =>
  `rounded-full border px-2.5 py-1 text-xs ${on ? 'border-primary bg-primary text-white' : 'border-hairline-soft bg-surface text-ink hover:border-primary/50'}`

function TagsPanel({
  picked,
  tags,
  busy,
  onClose,
  onApply,
}: {
  picked: AssetView[]
  tags: AssetTag[]
  busy: boolean
  onClose: () => void
  onApply: (add: boolean, tagIds: string[]) => void
}) {
  const [mode, setMode] = useState<'add' | 'remove'>('add')
  const [chosen, setChosen] = useState<string[]>([])
  const used = useMemo(() => {
    const n = new Map<string, number>()
    for (const it of picked) for (const id of it.tag_ids ?? []) n.set(id, (n.get(id) ?? 0) + 1)
    return n
  }, [picked])
  const shown = mode === 'add' ? tags : tags.filter((t) => used.has(t.id))

  return (
    <Dialog
      onClose={onClose}
      title={`批量标签（${picked.length} 项）`}
      footer={
        <PanelFooter
          label={mode === 'add' ? '添加所选标签' : '移除所选标签'}
          disabled={chosen.length === 0 || busy}
          onClose={onClose}
          onApply={() => onApply(mode === 'add', chosen)}
        />
      }
    >
      <Segmented
        value={mode}
        onChange={(v) => {
          setMode(v as 'add' | 'remove')
          setChosen([])
        }}
        options={[
          { value: 'add', label: '添加' },
          { value: 'remove', label: '移除' },
        ]}
      />
      {shown.length === 0 ? (
        <div className="text-xs text-muted">{mode === 'add' ? '还没有标签，可以先在素材详情里新建' : '所选素材都没有标签'}</div>
      ) : (
        <div className="flex flex-wrap gap-1.5">
          {shown.map((t) => {
            const on = chosen.includes(t.id)
            return (
              <button
                key={t.id}
                type="button"
                aria-pressed={on}
                className={chip(on)}
                onClick={() => setChosen((prev) => (on ? prev.filter((x) => x !== t.id) : [...prev, t.id]))}
              >
                {t.name}
                {mode === 'remove' && <span className="ml-1 opacity-70">{used.get(t.id)}</span>}
              </button>
            )
          })}
        </div>
      )}
    </Dialog>
  )
}

function CollectionPanel({
  picked,
  collections,
  current,
  busy,
  onClose,
  onApply,
  onNotify,
}: {
  picked: AssetView[]
  collections: AssetCollection[]
  current: string
  busy: boolean
  onClose: () => void
  onApply: (add: boolean, coll: AssetCollection) => Promise<void>
  onNotify: (msg: string, isError?: boolean) => void
}) {
  const inside = useMemo(() => new Set(picked.flatMap((it) => it.collection_ids ?? [])), [picked])
  // Inside a collection the likely wish is to take items out of it.
  const [mode, setMode] = useState<'add' | 'remove'>(current ? 'remove' : 'add')
  const [chosen, setChosen] = useState(current)
  const [name, setName] = useState('')
  const [creating, setCreating] = useState(false)
  const shown = mode === 'add' ? collections.filter((c) => !c.archived) : collections.filter((c) => inside.has(c.id))
  const target = shown.find((c) => c.id === chosen)

  const submit = async () => {
    if (mode === 'add' && name.trim()) {
      setCreating(true)
      try {
        await onApply(true, await assetsApi.createCollection({ name: name.trim() }))
      } catch (e) {
        onNotify(message(e), true)
      } finally {
        setCreating(false)
      }
    } else if (target) {
      await onApply(mode === 'add', target)
    }
  }

  return (
    <Dialog
      onClose={onClose}
      title={`素材集（${picked.length} 项）`}
      footer={
        <PanelFooter
          label={mode === 'remove' ? '移出素材集' : name.trim() ? '新建并加入' : '加入素材集'}
          disabled={busy || creating || !(target || (mode === 'add' && name.trim()))}
          onClose={onClose}
          onApply={() => void submit()}
        />
      }
    >
      <Segmented
        value={mode}
        onChange={(v) => {
          setMode(v as 'add' | 'remove')
          setChosen('')
          setName('')
        }}
        options={[
          { value: 'add', label: '加入' },
          { value: 'remove', label: '移出' },
        ]}
      />
      {shown.length > 0 ? (
        <div className="flex flex-wrap gap-1.5">
          {shown.map((c) => (
            <button
              key={c.id}
              type="button"
              aria-pressed={chosen === c.id}
              className={chip(chosen === c.id)}
              onClick={() => {
                setChosen(chosen === c.id ? '' : c.id)
                setName('')
              }}
            >
              {c.name}
              <span className="ml-1 opacity-70">{c.item_count ?? 0}</span>
            </button>
          ))}
        </div>
      ) : (
        <div className="text-xs text-muted">{mode === 'add' ? '还没有素材集，在下面新建一个' : '所选素材不在任何素材集里'}</div>
      )}
      {mode === 'add' ? (
        <Field label="或新建素材集">
          <input
            className="ui-input"
            value={name}
            placeholder="素材集名称"
            onChange={(e) => {
              setName(e.target.value)
              setChosen('')
            }}
          />
        </Field>
      ) : (
        <div className="text-xs text-muted">只移出素材集，素材本身不受影响。</div>
      )}
    </Dialog>
  )
}

function LicensePanel({ count, busy, onClose, onApply }: { count: number; busy: boolean; onClose: () => void; onApply: (l: AssetLicense) => void }) {
  const [license, setLicense] = useState<AssetLicense | ''>('')
  return (
    <Dialog
      onClose={onClose}
      title={`修改授权（${count} 项）`}
      footer={<PanelFooter label="应用" disabled={!license || busy} onClose={onClose} onApply={() => license && onApply(license)} />}
    >
      <div className="flex flex-wrap gap-1.5">
        {(Object.keys(LICENSE_META) as AssetLicense[]).map((k) => (
          <button key={k} type="button" aria-pressed={license === k} className={chip(license === k)} onClick={() => setLicense(k)}>
            {LICENSE_META[k].label}
          </button>
        ))}
      </div>
      <div className="text-xs text-muted">只改授权类型，已填写的来源和署名文字保持不变。</div>
    </Dialog>
  )
}

function CopyPanel({
  count,
  targets,
  onClose,
  onApply,
}: {
  count: number
  targets: AssetSource[]
  onClose: () => void
  onApply: (target: AssetSource, prefix: string) => void
}) {
  const [targetId, setTargetId] = useState(targets.length === 1 ? targets[0].id : '')
  const [prefix, setPrefix] = useState('')
  const target = targets.find((t) => t.id === targetId)
  return (
    <Dialog
      onClose={onClose}
      title={`复制到其他存储源（${count} 项）`}
      footer={<PanelFooter label="开始复制" disabled={!target} onClose={onClose} onApply={() => target && onApply(target, prefix.trim())} />}
    >
      <Field label="目标存储源">
        <select className="ui-input" value={targetId} onChange={(e) => setTargetId(e.target.value)}>
          <option value="">请选择</option>
          {targets.map((t) => (
            <option key={t.id} value={t.id}>
              {t.name}（{t.bucket}）
            </option>
          ))}
        </select>
      </Field>
      <Field label="目标目录（可选）">
        <input className="ui-input" value={prefix} onChange={(e) => setPrefix(e.target.value)} placeholder={target?.upload_prefix || '留空则用该存储源的默认上传目录'} />
      </Field>
      <Notice tone="info">原文件保留不动；目标目录里的同名文件不会被覆盖。标签、备注和授权会一起带过去。</Notice>
    </Dialog>
  )
}
