import { useCallback, useEffect, useMemo, useRef, useState, type KeyboardEvent, type ReactNode } from 'react'
import {
  Archive,
  ArchiveRestore,
  BookOpen,
  Check,
  Copy,
  Download,
  ExternalLink,
  FileText,
  GraduationCap,
  Highlighter,
  Images,
  Loader2,
  NotebookPen,
  Pin,
  PinOff,
  Play,
  RefreshCw,
  Save,
  Trash2,
  Upload,
  X,
} from 'lucide-react'
import { formatBytes } from '../../api'
import { useShell } from '../../shell/context'
import { useFeatures } from '../../shell/features'
import { openLink, useLiveEvent } from '../../shell/live'
import { useAudioPlayer } from '../../shell/audio'
import { useVideoPlayer } from '../../shell/video'
import { Dialog, Drawer, Field } from '../../ui/forms'
import { SaveFromCollectModal } from '../assets/SaveFromCollectModal'
import { SnapshotReader } from './SnapshotReader'
import { openArticle, videoApi } from '../rss/api'
import { articleFragment } from '../rss/articleHtml'
import { renderMarkdown } from '@workbench-modules/notes/markdown'
import { Notice, Segmented } from '../../ui/kit'
import { SlotActionBar } from '../../components/SlotHost'
import { copyText, COPY_FAILED } from '../../ui/clipboard'
import {
  blobURL,
  collectApi,
  collectLookup,
  detectKind,
  fmtDate,
  hostOf,
  isRSSItem,
  isURL,
  itemTitle,
  KIND_META,
  KINDS,
  kindForFile,
  NOTE_MAX,
  openRSSArticle,
  resolveRSSArticle,
  SOURCE_LABEL,
  sourceKey,
  videoRef,
  type CollectItem,
  type CollectKind,
  type CollectPatch,
  type CollectTag,
  type QuickCollectRequest,
} from './api'

// ---------------------------------------------------------------- tags

let tagsCache: CollectTag[] | null = null
const tagSubs = new Set<(t: CollectTag[]) => void>()

function loadTags() {
  collectApi.tags().then(
    (t) => {
      tagsCache = t
      for (const s of tagSubs) s(t)
    },
    () => {},
  )
}

/** Shared tag list (refreshed on collect.changed). */
export function useCollectTags(): CollectTag[] {
  const [tags, setTags] = useState<CollectTag[]>(tagsCache || [])
  useEffect(() => {
    tagSubs.add(setTags)
    if (!tagsCache) loadTags()
    return () => {
      tagSubs.delete(setTags)
    }
  }, [])
  useLiveEvent((m) => {
    if (m.type === 'collect.changed' || m.type === 'reset') loadTags()
  })
  return tags
}

export function reloadTags() {
  loadTags()
}

const TAG_COLORS: Record<string, string> = {
  red: 'bg-tone-error-soft text-tone-error',
  orange: 'bg-tone-warn-soft text-tone-warn',
  green: 'bg-tone-ok-soft text-tone-ok',
  blue: 'bg-tone-info-soft text-tone-info',
  purple: 'bg-primary-soft text-primary-ink',
}

export function TagChip({ tag, onRemove, onClick }: { tag: { name: string; color?: string }; onRemove?: () => void; onClick?: () => void }) {
  const tone = (tag.color && TAG_COLORS[tag.color]) || 'bg-surface-strong text-body'
  return (
    <span className={`inline-flex max-w-[12rem] items-center gap-0.5 rounded-md px-1.5 py-0.5 text-[11.5px] ${tone}`}>
      <button type="button" onClick={onClick} className={`truncate ${onClick ? 'hover:underline' : 'cursor-default'}`}>
        #{tag.name}
      </button>
      {onRemove && (
        <button type="button" aria-label={`移除标签 ${tag.name}`} onClick={onRemove} className="-mr-0.5 rounded hover:bg-black/10">
          <X className="h-3 w-3" />
        </button>
      )}
    </span>
  )
}

/** Tag names editor with autocomplete; values are display names (created on save). */
export function TagInput({ value, onChange, autoFocus }: { value: string[]; onChange: (v: string[]) => void; autoFocus?: boolean }) {
  const tags = useCollectTags()
  const [text, setText] = useState('')
  const [active, setActive] = useState(0)
  const norm = (s: string) => s.trim().replace(/^#/, '').toLowerCase()
  const suggestions = useMemo(() => {
    const q = norm(text)
    const chosen = new Set(value.map(norm))
    return tags.filter((t) => !chosen.has(norm(t.name)) && (!q || norm(t.name).includes(q))).slice(0, 6)
  }, [tags, text, value])
  const add = (name: string) => {
    const n = name.trim().replace(/^#/, '')
    if (!n) return
    if (!value.some((v) => norm(v) === norm(n))) onChange([...value, n])
    setText('')
    setActive(0)
  }
  return (
    <div className="relative">
      <div className="ui-input flex min-h-9 flex-wrap items-center gap-1 py-1">
        {value.map((v) => (
          <TagChip key={v} tag={{ name: v, color: tags.find((t) => norm(t.name) === norm(v))?.color }} onRemove={() => onChange(value.filter((x) => x !== v))} />
        ))}
        <input
          autoFocus={autoFocus}
          value={text}
          onChange={(e) => setText(e.target.value)}
          onKeyDown={(e) => {
            if (e.nativeEvent.isComposing) return
            if ((e.key === 'Enter' || e.key === ',' || e.key === '，') && (text.trim() || suggestions.length)) {
              e.preventDefault()
              add(text.trim() && !(suggestions[active] && e.key === 'Enter' && text.trim() !== suggestions[active].name) ? text : suggestions[active]?.name || text)
            } else if (e.key === 'Tab' && text.trim() && suggestions[active]) {
              e.preventDefault()
              add(suggestions[active].name)
            } else if (e.key === 'Backspace' && !text && value.length) {
              onChange(value.slice(0, -1))
            } else if (e.key === 'ArrowDown') {
              e.preventDefault()
              setActive((i) => Math.min(i + 1, suggestions.length - 1))
            } else if (e.key === 'ArrowUp') {
              e.preventDefault()
              setActive((i) => Math.max(i - 1, 0))
            }
          }}
          onBlur={() => text.trim() && add(text)}
          placeholder={value.length ? '' : '输入标签，回车添加'}
          className="min-w-[6rem] flex-1 bg-transparent text-[13px] outline-none"
        />
      </div>
      {text.trim() !== '' && suggestions.length > 0 && (
        <div className="absolute inset-x-0 top-full z-10 mt-1 overflow-hidden rounded-lg border border-hairline bg-canvas py-1 shadow-lg">
          {suggestions.map((t, i) => (
            <button
              key={t.id}
              type="button"
              onMouseDown={(e) => e.preventDefault()}
              onClick={() => add(t.name)}
              className={`flex w-full items-center justify-between px-3 py-1.5 text-left text-[13px] ${i === active ? 'bg-surface-strong' : 'hover:bg-surface'}`}
            >
              <span>#{t.name}</span>
              <span className="text-[11px] text-muted-soft">{t.count}</span>
            </button>
          ))}
        </div>
      )}
    </div>
  )
}

export function NoteField({ value, onChange, onToNote }: { value: string; onChange: (v: string) => void; onToNote?: () => void }) {
  const len = [...value].length
  const near = len > NOTE_MAX * 0.8
  return (
    <div>
      <textarea
        value={value}
        onChange={(e) => onChange(e.target.value)}
        rows={3}
        maxLength={NOTE_MAX + 50}
        placeholder="一两句评价或为什么收藏（可选）"
        className="ui-input min-h-[4.5rem] resize-y py-2 text-[13px]"
      />
      <div className={`mt-1 flex items-center justify-between text-[11.5px] ${len > NOTE_MAX ? 'text-tone-error' : 'text-muted-soft'}`}>
        <span>
          {near &&
            (onToNote ? (
              <button type="button" onClick={onToNote} className="text-tone-info hover:underline">
                内容较多，转为笔记？
              </button>
            ) : (
              '内容较多时可以保存后转为笔记'
            ))}
        </span>
        <span>
          {len}/{NOTE_MAX}
        </span>
      </div>
    </div>
  )
}

// ---------------------------------------------------------------- display

export function KindBadge({ kind }: { kind: CollectKind }) {
  const M = KIND_META[kind]
  return (
    <span className="inline-flex items-center gap-1 rounded-md bg-surface-strong px-1.5 py-0.5 text-[11px] text-muted">
      <M.icon className="h-3 w-3" />
      {M.label}
    </span>
  )
}

export function SourceText({ item, link = true }: { item: CollectItem; link?: boolean }) {
  const key = sourceKey(item.source)
  const site = item.meta?.site || hostOf(item.url)
  const label = item.source_label || site || SOURCE_LABEL[key] || key
  if (link && key === 'note' && item.source.length > 5) {
    return (
      <button type="button" className="truncate hover:underline" onClick={() => openLink({ module: 'notes', tab: item.source.slice(5) })}>
        {label || '笔记'}
      </button>
    )
  }
  return <span className="truncate">{label}</span>
}

function Favicon({ item }: { item: CollectItem }) {
  const [bad, setBad] = useState(false)
  const src = item.meta?.favicon
  if (!src || bad) {
    const M = KIND_META[item.kind]
    return <M.icon className="h-3.5 w-3.5 shrink-0 text-muted-soft" />
  }
  return <img src={src} alt="" className="h-3.5 w-3.5 shrink-0 rounded-sm" referrerPolicy="no-referrer" onError={() => setBad(true)} loading="lazy" />
}

function LinkStatusMark({ item }: { item: CollectItem }) {
  if (item.link_status !== 'dead') return null
  return (
    <span className="shrink-0 rounded bg-tone-warn-soft px-1 text-[11px] text-tone-warn" title="上次检查时链接已失效（404、410 或域名不存在）">
      失效
    </span>
  )
}

/** Keyboard access for a clickable card / row (its own checkbox and tag buttons keep their keys). */
function openableProps(label: string, open: () => void) {
  return {
    role: 'button',
    tabIndex: 0,
    'aria-label': label,
    onKeyDown: (e: KeyboardEvent<HTMLElement>) => {
      if (e.target !== e.currentTarget || (e.key !== 'Enter' && e.key !== ' ')) return
      e.preventDefault()
      open()
    },
  }
}

export function ItemCard({
  item,
  tags,
  selected,
  selecting,
  onToggle,
  onOpen,
  onTag,
}: {
  item: CollectItem
  tags: Map<string, CollectTag>
  selected?: boolean
  selecting?: boolean
  onToggle?: () => void
  onOpen: () => void
  onTag?: (id: string) => void
}) {
  const cover = item.meta?.cover as string | undefined
  const [badCover, setBadCover] = useState(false)
  const showCover = !!cover && !badCover && (item.kind === 'link' || item.kind === 'video' || item.kind === 'audio')
  const showImage = !showCover && item.kind === 'file' && !!item.file?.mime?.startsWith('image/') && item.file.local
  // Without a picture the checkbox sits on the text: make room while it is visible.
  const pad = !onToggle || showCover || showImage ? '' : selecting ? 'pl-8' : '[@media(hover:none)]:pl-8'
  return (
    <div
      {...openableProps(itemTitle(item), selecting && onToggle ? onToggle : onOpen)}
      className={`group relative flex min-w-0 cursor-pointer flex-col overflow-hidden rounded-xl border bg-canvas shadow-xs transition-colors ${selected ? 'border-primary ring-1 ring-primary' : 'border-hairline hover:border-hairline-strong'}`}
      onClick={() => (selecting ? onToggle?.() : onOpen())}
    >
      {onToggle && (
        <input
          type="checkbox"
          aria-label="选择"
          checked={!!selected}
          onClick={(e) => e.stopPropagation()}
          onChange={onToggle}
          className={`absolute left-2 top-2 z-10 h-4 w-4 ${selecting || selected ? '' : 'opacity-0 focus-visible:opacity-100 group-hover:opacity-100 [@media(hover:none)]:opacity-100'}`}
        />
      )}
      {item.pinned && <Pin className="absolute right-2 top-2 z-10 h-3.5 w-3.5 fill-current text-tone-warn" />}
      {showCover ? (
        <div className="relative aspect-[16/9] overflow-hidden bg-surface">
          <img src={cover} alt="" loading="lazy" referrerPolicy="no-referrer" onError={() => setBadCover(true)} className="h-full w-full object-cover" />
          {(item.kind === 'video' || item.kind === 'audio') && (
            <span className="absolute bottom-1.5 right-1.5 rounded bg-black/60 px-1.5 py-0.5 text-[11px] text-white">
              {item.meta?.duration_s ? fmtDuration(item.meta.duration_s) : KIND_META[item.kind].label}
            </span>
          )}
        </div>
      ) : showImage && item.file ? (
        <div className="aspect-[16/9] overflow-hidden bg-surface">
          <img src={blobURL(item.file.sha256)} alt="" loading="lazy" className="h-full w-full object-cover" />
        </div>
      ) : null}
      <div className={`flex min-w-0 flex-1 flex-col gap-1.5 p-3 ${pad}`}>
        {item.kind === 'text' ? (
          <ExcerptBody item={item} className="line-clamp-5 border-l-2 border-hairline-strong pl-2.5 text-[13px] leading-relaxed text-body" />
        ) : (
          <div className="line-clamp-2 text-[13.5px] font-medium leading-snug text-ink">{itemTitle(item)}</div>
        )}
        {item.kind === 'link' && item.content && !cover && <div className="line-clamp-2 text-[12px] text-muted">{item.content}</div>}
        {item.kind === 'file' && item.file && (
          <div className="text-[12px] text-muted">
            {formatBytes(item.file.size)}
            {!item.file.local && ' · 仅元数据'}
          </div>
        )}
        {item.note && <div className="line-clamp-2 text-[12px] text-tone-info">“{item.note}”</div>}
        <div className="mt-auto flex min-w-0 flex-wrap items-center gap-1 pt-1 text-[11.5px] text-muted-soft">
          <Favicon item={item} />
          <span className="min-w-0 max-w-[50%] truncate">
            <SourceText item={item} link={false} />
          </span>
          <span>· {fmtDate(item.created_at)}</span>
          <LinkStatusMark item={item} />
          {item.tag_ids.slice(0, 3).map((t) =>
            tags.get(t) ? (
              <span key={t} onClick={(e) => e.stopPropagation()}>
                <TagChip tag={tags.get(t)!} onClick={onTag ? () => onTag(t) : undefined} />
              </span>
            ) : null,
          )}
        </div>
      </div>
    </div>
  )
}

export function ItemRow({
  item,
  tags,
  selected,
  selecting,
  onToggle,
  onOpen,
}: {
  item: CollectItem
  tags: Map<string, CollectTag>
  selected?: boolean
  selecting?: boolean
  onToggle?: () => void
  onOpen: () => void
}) {
  const M = KIND_META[item.kind]
  return (
    <div
      onClick={() => (selecting ? onToggle?.() : onOpen())}
      {...openableProps(itemTitle(item), selecting && onToggle ? onToggle : onOpen)}
      className={`group flex min-w-0 cursor-pointer items-center gap-2.5 border-b border-hairline-soft px-3 py-2 last:border-b-0 ${selected ? 'bg-primary-soft' : 'hover:bg-surface'}`}
    >
      {onToggle && (
        <input type="checkbox" aria-label="选择" checked={!!selected} onClick={(e) => e.stopPropagation()} onChange={onToggle} className="h-4 w-4 shrink-0" />
      )}
      <M.icon className="h-4 w-4 shrink-0 text-muted-soft" />
      <div className="min-w-0 flex-1">
        <div className="flex min-w-0 items-center gap-1.5">
          <LinkStatusMark item={item} />
          {item.pinned && <Pin className="h-3 w-3 shrink-0 fill-current text-tone-warn" />}
          <span className="truncate text-[13px] text-ink">{item.kind === 'text' ? excerptPlain(item) : itemTitle(item)}</span>
        </div>
        {item.note && <div className="truncate text-[12px] text-muted">{item.note}</div>}
      </div>
      <div className="hidden shrink-0 items-center gap-1 sm:flex">
        {item.tag_ids.slice(0, 2).map((t) => (tags.get(t) ? <TagChip key={t} tag={tags.get(t)!} /> : null))}
      </div>
      <span className="hidden w-28 shrink-0 truncate text-right text-[12px] text-muted-soft md:block">
        <SourceText item={item} link={false} />
      </span>
      <span className="w-14 shrink-0 text-right text-[12px] text-muted-soft">{fmtDate(item.created_at)}</span>
    </div>
  )
}

export function fmtDuration(sec: number): string {
  const s = Math.round(Number(sec) || 0)
  const h = Math.floor(s / 3600)
  const m = Math.floor((s % 3600) / 60)
  const r = s % 60
  return h ? `${h}:${String(m).padStart(2, '0')}:${String(r).padStart(2, '0')}` : `${m}:${String(r).padStart(2, '0')}`
}

// ---------------------------------------------------------------- preview / players

function FileMissing({ item, onPulled }: { item: CollectItem; onPulled: () => void }) {
  const { notify } = useShell()
  const [busy, setBusy] = useState(false)
  const origin = item.meta?.origin_device || '其他设备'
  return (
    <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-dashed border-hairline bg-surface px-3 py-2.5 text-[12.5px] text-muted">
      <span>仅元数据 · 文件内容在「{origin}」上</span>
      <button
        type="button"
        className="ui-btn ui-btn-sm"
        disabled={busy}
        onClick={async () => {
          setBusy(true)
          try {
            await collectApi.pullBlob(item.file!.sha256)
            notify('已下载到本机')
            onPulled()
          } catch (e: any) {
            notify(e.message, true)
          } finally {
            setBusy(false)
          }
        }}
      >
        {busy ? <Loader2 className="h-3 w-3 animate-spin" /> : <Download className="h-3 w-3" />}
        点击下载
      </button>
    </div>
  )
}

/** Local RSS article of an item collected from 阅读: undefined while resolving, null when absent here. */
export function useRSSArticle(item: Pick<CollectItem, 'id' | 'source'> | null): string | null | undefined {
  const { enabled } = useFeatures()
  const [aid, setAid] = useState<string | null | undefined>(undefined)
  const id = item?.id || ''
  const src = item?.source || ''
  const on = enabled('rss')
  useEffect(() => {
    if (!id || !on || !isRSSItem({ source: src })) {
      setAid(null)
      return
    }
    let live = true
    setAid(undefined)
    resolveRSSArticle({ id, source: src }).then((a) => live && setAid(a))
    return () => {
      live = false
    }
  }, [id, src, on])
  return aid
}

export function ItemPreview({ item, onChanged, onReader }: { item: CollectItem; onChanged: () => void; onReader?: () => void }) {
  const audio = useAudioPlayer()
  const video = useVideoPlayer()
  const [snapshot, setSnapshot] = useState<string | null>(null)
  const [reading, setReading] = useState(false)
  const cover = item.meta?.cover as string | undefined

  if (item.kind === 'text') {
    // A video time point from the extension: timestamp link and, when captured, the frame.
    const vt = item.meta?.video as { timestamp_s?: number; url?: string } | undefined
    return (
      <div className="space-y-2">
        <ExcerptBody item={item} className="rounded-lg border-l-[3px] border-hairline-strong bg-surface px-4 py-3 text-[14px] leading-relaxed text-body" />
        {vt && typeof vt.timestamp_s === 'number' && (
          <a href={vt.url || item.url} target="_blank" rel="noopener noreferrer" className="inline-flex items-center gap-1 text-[12px] text-primary hover:underline">
            <Play className="h-3 w-3" /> 视频 {fmtDuration(Math.floor(vt.timestamp_s))} 处
          </a>
        )}
        {item.file?.local && item.file.mime.startsWith('image/') && (
          <img src={blobURL(item.file.sha256)} alt="视频画面" className="max-h-[50vh] w-full rounded-lg border border-hairline object-contain" />
        )}
      </div>
    )
  }

  const file = item.file
  if (file && !file.local && (item.kind === 'file' || !item.url)) return <FileMissing item={item} onPulled={onChanged} />

  if (item.kind === 'video') {
    const ref = item.url ? videoRef(item.url) : null
    if (ref) {
      return (
        <button
          type="button"
          className="group relative block aspect-video w-full overflow-hidden rounded-lg bg-black"
          onClick={() =>
            video.playVideo(
              { articleId: 'collect:' + item.id, platform: ref.platform, videoId: ref.id, title: itemTitle(item), feedTitle: item.source_label || '收藏', articleUrl: item.url, image: cover },
              'mini',
            )
          }
        >
          {cover && <img src={cover} alt="" referrerPolicy="no-referrer" className="h-full w-full object-cover opacity-90" />}
          <span className="absolute inset-0 flex items-center justify-center">
            <span className="flex h-12 w-12 items-center justify-center rounded-full bg-black/60 text-white group-hover:bg-black/80">
              <Play className="h-5 w-5 fill-current" />
            </span>
          </span>
        </button>
      )
    }
    const src = file?.local ? blobURL(file.sha256) : item.url
    return src ? <video src={src} controls className="max-h-[60vh] w-full rounded-lg bg-black" preload="metadata" /> : null
  }

  if (item.kind === 'audio') {
    const src = file?.local ? blobURL(file.sha256) : item.meta?.audio_url || item.url
    return (
      <div className="flex items-center gap-3 rounded-lg border border-hairline bg-surface p-3">
        {cover && <img src={cover} alt="" referrerPolicy="no-referrer" className="h-14 w-14 shrink-0 rounded-md object-cover" />}
        <div className="min-w-0 flex-1">
          <div className="truncate text-[13px] font-medium text-ink">{itemTitle(item)}</div>
          <div className="text-[12px] text-muted">{item.meta?.duration_s ? fmtDuration(item.meta.duration_s) : item.source_label}</div>
        </div>
        <button
          type="button"
          className="ui-btn ui-btn-primary"
          disabled={!src}
          onClick={() =>
            audio.playTrack({ articleId: 'collect:' + item.id, audioUrl: src, title: itemTitle(item), feedTitle: item.source_label || '收藏', author: item.meta?.author, image: cover, articleUrl: item.url || undefined })
          }
        >
          <Play className="h-3.5 w-3.5" /> 播放
        </button>
      </div>
    )
  }

  if (item.kind === 'file' && file) {
    const url = blobURL(file.sha256)
    if (file.mime.startsWith('image/')) return <img src={url} alt={file.name} className="max-h-[60vh] w-full rounded-lg border border-hairline object-contain" />
    if (file.mime === 'application/pdf') return <iframe src={url} title={file.name} sandbox="" className="h-[60vh] w-full rounded-lg border border-hairline" />
    return (
      <div className="flex items-center gap-3 rounded-lg border border-hairline bg-surface p-3">
        <FileText className="h-8 w-8 shrink-0 text-muted-soft" />
        <div className="min-w-0 flex-1">
          <div className="truncate text-[13px] font-medium text-ink">{file.name || '文件'}</div>
          <div className="text-[12px] text-muted">
            {file.mime} · {formatBytes(file.size)}
          </div>
        </div>
        <a href={blobURL(file.sha256, true)} className="ui-btn">
          <Download className="h-3.5 w-3.5" /> 下载
        </a>
      </div>
    )
  }

  // link (articles collected from 阅读 open in the reader; others open the original page)
  const cardBody = (
    <>
      {cover && <img src={cover} alt="" referrerPolicy="no-referrer" className="aspect-[2/1] w-full object-cover" />}
      <div className="p-3">
        <div className="flex items-center gap-1.5 text-[12px] text-muted">
          <Favicon item={item} />
          {onReader ? item.source_label || item.meta?.site || hostOf(item.url) : item.meta?.site || hostOf(item.url)}
          {onReader ? <BookOpen className="h-3 w-3" /> : <ExternalLink className="h-3 w-3" />}
        </div>
        {item.content && <div className="mt-1 line-clamp-4 text-[13px] text-body">{item.content}</div>}
      </div>
    </>
  )
  const cardClass = 'block w-full overflow-hidden rounded-lg border border-hairline text-left hover:border-hairline-strong'
  return (
    <div className="space-y-3">
      {onReader ? (
        <button type="button" className={cardClass} title="在阅读中打开" onClick={onReader}>
          {cardBody}
        </button>
      ) : (
        <a href={item.url} target="_blank" rel="noopener noreferrer" className={cardClass}>
          {cardBody}
        </a>
      )}
      {item.has_snapshot &&
        (snapshot === null ? (
          <div className="flex flex-wrap gap-2">
            <button type="button" className="ui-btn ui-btn-primary" onClick={() => setReading(true)} title="全屏阅读快照：AI 译文 / 摘要、伴读、划线、制卡">
              <BookOpen className="h-3.5 w-3.5" /> 沉浸阅读
            </button>
            <button type="button" className="ui-btn" onClick={() => collectApi.snapshot(item.id).then((r) => setSnapshot(r.html), () => setSnapshot(''))}>
              预览快照
            </button>
          </div>
        ) : (
          <div className="rounded-lg border border-hairline">
            <div className="flex items-center justify-between border-b border-hairline-soft px-3 py-1.5 text-[12px] text-muted">
              网页快照
              <button type="button" className="ui-icon-btn h-6 w-6" aria-label="收起快照" onClick={() => setSnapshot(null)}>
                <X className="h-3.5 w-3.5" />
              </button>
            </div>
            {/* Sanitized at save time by the reader's extractor and again here (DOMPurify). */}
            <SnapshotBody html={snapshot} />
          </div>
        ))}
      {reading && <SnapshotReader item={item} onClose={() => setReading(false)} />}
    </div>
  )
}

/** Whether a 收藏 item can open in the video workbench (转写学习). */
function studyable(item: CollectItem): boolean {
  const mime = item.file?.mime || ''
  if (mime.startsWith('audio/') || mime.startsWith('video/')) return true
  if (item.url && videoRef(item.url)) return true
  if (item.kind === 'audio' && (item.meta?.audio_url || /\.(mp3|m4a|aac|ogg|oga|opus|wav|flac|weba)(\?|$)/i.test(item.url || ''))) return true
  return false
}

function StudyButton({ item }: { item: CollectItem }) {
  const { notify } = useShell()
  const [busy, setBusy] = useState(false)
  if (!studyable(item)) return null
  const isVideo = item.kind === 'video' || (item.file?.mime || '').startsWith('video/')
  return (
    <div className="flex flex-wrap items-center gap-2">
      <button
        type="button"
        className="ui-btn ui-btn-sm"
        disabled={busy}
        title="在视频工作台里学习：带时间轴的字幕 / 文字稿、搜索、AI 章节、双语与制卡"
        onClick={async () => {
          setBusy(true)
          try {
            const r = await videoApi.study({ collect_item_id: item.id })
            openArticle(r.article.id)
          } catch (e: any) {
            notify('进入学习失败：' + e.message, true)
          } finally {
            setBusy(false)
          }
        }}
      >
        {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <GraduationCap className="h-3.5 w-3.5" />}
        {isVideo ? '进入视频学习' : '进入学习'}
      </button>
    </div>
  )
}

/** EPUB / PDF files open in 阅读 › 书架 (same file, deduplicated by sha256; annotations live with the book). */
function BookButton({ item, onOpened }: { item: CollectItem; onOpened?: () => void }) {
  const { notify } = useShell()
  const [busy, setBusy] = useState(false)
  const f = item.file
  if (item.kind !== 'file' || !f) return null
  const isBook = f.mime === 'application/pdf' || f.mime === 'application/epub+zip' || /\.(epub|pdf)$/i.test(f.name || '')
  if (!isBook) return null
  return (
    <button
      type="button"
      className="ui-btn ui-btn-sm"
      disabled={busy || !f.local}
      title={f.local ? '加入书架并打开：支持进度、多色划线、笔记与 AI 伴读' : '先把文件下载到本机'}
      onClick={async () => {
        setBusy(true)
        try {
          const { booksApi } = await import('../rss/books/api')
          const r = await booksApi.fromCollect(item.id)
          onOpened?.()
          window.location.hash = `#rss/books/${r.book.id}`
        } catch (e: any) {
          notify('加入书架失败：' + e.message, true)
        } finally {
          setBusy(false)
        }
      }}
    >
      {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <BookOpen className="h-3.5 w-3.5" />}
      在书架中阅读
    </button>
  )
}

// ---------------------------------------------------------------- detail drawer

interface ItemForm {
  title: string
  note: string
  content: string
  source_label: string
  tags: string[]
}
const TEXT_FIELDS = ['title', 'note', 'content', 'source_label'] as const
const EMPTY_FORM: ItemForm = { title: '', note: '', content: '', source_label: '', tags: [] }

function formOf(it: CollectItem, tags: Map<string, CollectTag>): ItemForm {
  return { title: it.title, note: it.note, content: it.content, source_label: it.source_label, tags: it.tag_ids.map((t) => tags.get(t)?.name).filter(Boolean) as string[] }
}

/** Takes over a newer stored version: untouched fields follow it, edited ones (and tag edits) stay. */
function rebaseForm({ form, base }: { form: ItemForm; base: ItemForm }, next: ItemForm): { form: ItemForm; base: ItemForm } {
  const out: ItemForm = { ...next, tags: [...next.tags.filter((t) => !base.tags.includes(t) || form.tags.includes(t)), ...form.tags.filter((t) => !base.tags.includes(t) && !next.tags.includes(t))] }
  for (const k of TEXT_FIELDS) if (form[k] !== base[k]) out[k] = form[k]
  return { form: out, base: next }
}

function formPatch(form: ItemForm, base: ItemForm): CollectPatch {
  const p: CollectPatch = {}
  for (const k of TEXT_FIELDS) if (form[k] !== base[k]) p[k] = form[k]
  const add = form.tags.filter((t) => !base.tags.includes(t))
  const remove = base.tags.filter((t) => !form.tags.includes(t))
  if (add.length) p.add_tags = add
  if (remove.length) p.remove_tags = remove
  return p
}

export function ItemDrawer({ id, onClose }: { id: string; onClose: () => void }) {
  const { notify } = useShell()
  const { enabled } = useFeatures()
  const tags = useCollectTags()
  const [item, setItem] = useState<CollectItem | null | 'missing'>(null)
  const [edit, setEdit] = useState<{ form: ItemForm; base: ItemForm }>({ form: EMPTY_FORM, base: EMPTY_FORM })
  const [busy, setBusy] = useState('')
  const [saveAssetOpen, setSaveAssetOpen] = useState(false)
  const readerId = useRSSArticle(item && item !== 'missing' ? item : null)

  const load = useCallback(() => {
    collectApi.get(id).then(
      (it) => setItem(it),
      () => setItem('missing'),
    )
  }, [id])
  useEffect(() => {
    load()
  }, [load])
  useLiveEvent((m) => {
    if (m.type === 'collect.changed' || m.type === 'reset') load()
  })
  const tagMap = useMemo(() => new Map(tags.map((t) => [t.id, t])), [tags])
  useEffect(() => {
    if (item && item !== 'missing') setEdit((p) => rebaseForm(p, formOf(item, tagMap)))
  }, [item, tagMap])

  if (item === 'missing') {
    return (
      <Drawer title="收藏" onClose={onClose}>
        <Notice tone="warn">这条收藏不存在或已被删除。</Notice>
      </Drawer>
    )
  }
  if (!item) {
    return (
      <Drawer title="收藏" onClose={onClose}>
        <div className="ui-skeleton h-40 rounded-xl" />
      </Drawer>
    )
  }

  const { form, base } = edit
  const { note, tags: tagNames } = form
  const set = (p: Partial<ItemForm>) => setEdit((x) => ({ ...x, form: { ...x.form, ...p } }))
  const patch = formPatch(form, base)
  const dirty = Object.keys(patch).length > 0

  const save = async () => {
    setBusy('save')
    try {
      // Only edited fields are sent: the others may have changed in another window or device.
      const it = await collectApi.update(item.id, patch)
      setEdit((p) => {
        const next = { ...p.form }
        // Show what the server stored (trimmed, default title) unless typed on meanwhile.
        for (const k of TEXT_FIELDS) if (p.form[k] === form[k]) next[k] = it[k]
        return { form: next, base: { ...p.base, ...Object.fromEntries(TEXT_FIELDS.map((k) => [k, it[k]])) } }
      })
      setItem(it)
      reloadTags()
      notify('已保存')
      return true
    } catch (e: any) {
      notify(e.message, true)
    } finally {
      setBusy('')
    }
  }
  const act = async (key: string, fn: () => Promise<any>, ok?: string) => {
    setBusy(key)
    try {
      const r = await fn()
      if (r && typeof r === 'object' && 'id' in r && 'kind' in r) setItem(r as CollectItem)
      if (ok) notify(ok)
    } catch (e: any) {
      notify(e.message, true)
    } finally {
      setBusy('')
    }
  }
  const toNote = async () => {
    if (dirty && !(await save())) return
    setBusy('note')
    try {
      const r = await collectApi.toNote(item.id)
      notify(`已转为笔记「${r.note.title}」`, { link: { module: 'notes', tab: r.note.id }, actionLabel: '打开笔记' })
      load()
    } catch (e: any) {
      notify(`转为笔记失败：${e.message}`, true)
    } finally {
      setBusy('')
    }
  }
  const remove = async () => {
    setBusy('delete')
    try {
      await collectApi.remove(item.id)
      collectLookup.invalidate()
      notify('已移入回收站', {
        duration: 8000,
        buttons: [{ label: '撤销', onClick: () => collectApi.restore(item.id).then(() => (collectLookup.invalidate(), notify('已恢复收藏')), (e: any) => notify(e.message, true)) }],
      })
      onClose()
    } catch (e: any) {
      notify(e.message, true)
      setBusy('')
    }
  }
  const openReader = async () => {
    if (!readerId) return
    if (dirty && !(await save())) return
    onClose()
    openRSSArticle(readerId)
  }
  const links = item.note_links || []
  const derived = links.filter((l) => l.kind === 'derived')
  const embeds = links.filter((l) => l.kind === 'embed' && !derived.some((d) => d.note_id === l.note_id))

  return (
    <Drawer
      title={<span className="flex items-center gap-2">{KIND_META[item.kind].label}收藏</span>}
      description={
        <span className="flex flex-wrap items-center gap-x-2 text-[12px]">
          <span>收藏于 {new Date(item.created_at).toLocaleString('zh-CN', { hour12: false })}</span>
          <span>·</span>
          <SourceText item={item} />
        </span>
      }
      onClose={onClose}
      width="lg"
      footer={
        <>
          <button type="button" className="ui-btn ui-btn-danger mr-auto" disabled={!!busy} onClick={remove}>
            <Trash2 className="h-3.5 w-3.5" /> 删除
          </button>
          {dirty && (
            <button type="button" className="ui-btn ui-btn-primary" disabled={busy === 'save' || [...note].length > NOTE_MAX} onClick={save}>
              {busy === 'save' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Save className="h-3.5 w-3.5" />} 保存
            </button>
          )}
        </>
      }
    >
      <div className="space-y-4">
        <ItemPreview item={item} onChanged={load} onReader={readerId ? openReader : undefined} />
        {enabled('rss') && <StudyButton item={item} />}
        {enabled('rss') && <BookButton item={item} onOpened={onClose} />}
        {readerId === null && isRSSItem(item) && enabled('rss') && (
          <p className="text-[12px] text-muted">本机阅读里没有这篇文章（未订阅该源或文章已被清理），可以阅读快照或打开原链接。</p>
        )}
        <div className="flex flex-wrap gap-1.5">
          {readerId && (
            <button type="button" className="ui-btn ui-btn-sm ui-btn-primary" onClick={openReader}>
              <BookOpen className="h-3 w-3" /> 在阅读中打开
            </button>
          )}
          {item.url && (
            <a href={item.url} target="_blank" rel="noopener noreferrer" className="ui-btn ui-btn-sm">
              <ExternalLink className="h-3 w-3" /> 打开原链接
            </a>
          )}
          {item.url && (
            <button type="button" className="ui-btn ui-btn-sm" onClick={() => copyText(item.url).then((ok) => notify(ok ? '已复制链接' : COPY_FAILED, !ok))}>
              <Copy className="h-3 w-3" /> 复制链接
            </button>
          )}
          {item.kind === 'text' && (
            <button type="button" className="ui-btn ui-btn-sm" onClick={() => copyText(item.content).then((ok) => notify(ok ? '已复制' : COPY_FAILED, !ok))}>
              <Copy className="h-3 w-3" /> 复制原文
            </button>
          )}
          <button type="button" className="ui-btn ui-btn-sm" disabled={!!busy} onClick={() => act('pin', () => collectApi.update(item.id, { pinned: !item.pinned }))}>
            {item.pinned ? <PinOff className="h-3 w-3" /> : <Pin className="h-3 w-3" />} {item.pinned ? '取消置顶' : '置顶'}
          </button>
          <SlotActionBar
            slot="collect.item.actions"
            payload={{
              itemId: item.id,
              title: itemTitle(item),
              url: item.url || '',
              kind: item.kind,
            }}
          />
          <button
            type="button"
            className="ui-btn ui-btn-sm"
            disabled={!!busy}
            onClick={() => act('arch', () => collectApi.update(item.id, { archived: !item.archived }), item.archived ? '已取消归档' : '已归档')}
          >
            {item.archived ? <ArchiveRestore className="h-3 w-3" /> : <Archive className="h-3 w-3" />} {item.archived ? '取消归档' : '归档'}
          </button>
          {item.url && item.kind !== 'text' && (
            <button type="button" className="ui-btn ui-btn-sm" disabled={!!busy} onClick={() => act('meta', () => collectApi.refreshMeta(item.id), '已重新获取')}>
              <RefreshCw className={`h-3 w-3 ${busy === 'meta' ? 'animate-spin' : ''}`} /> 重新获取
            </button>
          )}
          {item.url && item.kind === 'link' && (
            <button
              type="button"
              className="ui-btn ui-btn-sm"
              disabled={!!busy}
              onClick={() => act('snap', () => collectApi.saveSnapshot(item.id), item.has_snapshot ? '快照已更新' : '已保存网页快照')}
            >
              {busy === 'snap' ? <Loader2 className="h-3 w-3 animate-spin" /> : <BookOpen className="h-3 w-3" />} {item.has_snapshot ? '更新快照' : '保存正文'}
            </button>
          )}
          {item.file?.local && (
            <a href={blobURL(item.file.sha256, true)} className="ui-btn ui-btn-sm">
              <Download className="h-3 w-3" /> 保存到本机
            </a>
          )}
          {enabled('notes') && (
            <button type="button" className="ui-btn ui-btn-sm" disabled={!!busy} onClick={toNote}>
              {busy === 'note' ? <Loader2 className="h-3 w-3 animate-spin" /> : <NotebookPen className="h-3 w-3" />} 转为笔记
            </button>
          )}
          {enabled('assets') && (Boolean(item.file?.local) || (item.kind !== 'text' && Boolean(item.url))) && (
            <button type="button" className="ui-btn ui-btn-sm" disabled={!!busy} onClick={() => setSaveAssetOpen(true)}>
              <Images className="h-3 w-3" /> 转存到素材中心
            </button>
          )}
        </div>

        <Field label="标题">
          <input
            value={form.title}
            onChange={(e) => set({ title: e.target.value })}
            className="ui-input"
            placeholder={item.url || '标题'}
          />
        </Field>
        {item.kind === 'text' && (
          <>
            <Field label="摘抄原文">
              <textarea value={form.content} onChange={(e) => set({ content: e.target.value })} rows={4} className="ui-input resize-y py-2" />
            </Field>
            <Field label="出处说明" hint="书名、作者或文章名；有链接时可以留空">
              <input value={form.source_label} onChange={(e) => set({ source_label: e.target.value })} className="ui-input" />
            </Field>
          </>
        )}
        <Field label="标签">
          <TagInput value={tagNames} onChange={(tags) => set({ tags })} />
        </Field>
        <Field label="备注">
          <NoteField value={note} onChange={(note) => set({ note })} onToNote={enabled('notes') ? toNote : undefined} />
        </Field>

        {item.url && <PageHighlights item={item} notesOn={enabled('notes')} />}

        {(derived.length > 0 || embeds.length > 0) && (
          <div>
            <div className="ui-label">关联笔记</div>
            <div className="space-y-1">
              {[...derived, ...embeds].map((l) => (
                <div key={l.kind + l.note_id} className="flex items-center gap-2 text-[13px]">
                  <NotebookPen className="h-3.5 w-3.5 text-muted-soft" />
                  {l.note_title ? (
                    <button type="button" className="truncate text-tone-info hover:underline" onClick={() => openLink({ module: 'notes', tab: l.note_id })}>
                      {l.note_title}
                    </button>
                  ) : (
                    <span className="text-muted">笔记不在本机（已删除或尚未同步）</span>
                  )}
                  <span className="text-[11px] text-muted-soft">{l.kind === 'derived' ? '由此收藏生成' : '引用了此收藏'}</span>
                </div>
              ))}
            </div>
          </div>
        )}
      </div>
      {saveAssetOpen && (
        <SaveFromCollectModal
          collectItemId={item.id}
          title={itemTitle(item)}
          onClose={() => setSaveAssetOpen(false)}
          onSaved={(saved) => {
            notify(`已转存到素材中心「${saved.title}」`, {
              link: { module: 'assets', tab: `item/${saved.id}` },
              actionLabel: '查看素材',
            })
          }}
          onNotify={notify}
        />
      )}
    </Drawer>
  )
}

// ---------------------------------------------------------------- quick collect dialog

interface Draft {
  kind: CollectKind
  url: string
  title: string
  content: string
  note: string
  source_label: string
  tags: string[]
  meta: Record<string, any>
  file_sha256: string
  fileName: string
  snapshot: boolean
}

function draftFrom(req: QuickCollectRequest): Draft {
  const url = (req.url || '').trim()
  const text = (req.text || '').trim()
  let kind: CollectKind = req.kind || (url ? detectKind(url) : text ? detectKind(text) : 'link')
  let finalURL = url
  if (!url && isURL(text)) finalURL = text
  // Selected text on a page → excerpt with the page as source.
  if (!req.kind && url && text && !isURL(text)) kind = 'text'
  // Shared files: the shared link stays as the file's source link, the shared text becomes the note.
  const sharedFile = !!req.files?.length
  if (sharedFile) kind = kindForFile(req.files![0])
  return {
    kind,
    url: finalURL,
    title: req.title || '',
    content: kind === 'text' ? (isURL(text) ? '' : text) : '',
    note: sharedFile && text && !isURL(text) ? [...text].slice(0, NOTE_MAX).join('') : '',
    source_label: req.source_label || '',
    tags: [],
    meta: req.meta || {},
    file_sha256: '',
    fileName: '',
    snapshot: false,
  }
}

export function QuickCollectDialog({ req, onClose }: { req: QuickCollectRequest; onClose: (saved?: CollectItem) => void }) {
  const { notify } = useShell()
  const [d, setD] = useState<Draft>(() => draftFrom(req))
  const [busy, setBusy] = useState('')
  const [dups, setDups] = useState<CollectItem[]>([])
  const [metaErr, setMetaErr] = useState('')
  const fileRef = useRef<HTMLInputElement | null>(null)
  const set = (p: Partial<Draft>) => setD((x) => ({ ...x, ...p }))
  const fetched = useRef('')

  // Clipboard prefill (hotkey without payload).
  useEffect(() => {
    if (req.url || req.text || req.files?.length || !navigator.clipboard?.readText) return
    navigator.clipboard.readText().then(
      (t) => {
        const v = t.trim()
        if (!v || v.length > 8000) return
        setD((x) => (x.url || x.content ? x : { ...draftFrom({ text: v }), tags: x.tags, note: x.note }))
      },
      () => {},
    )
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  const upload = useCallback(
    async (f: File) => {
      setBusy('upload')
      try {
        const r = await collectApi.upload(f)
        setD((x) => ({ ...x, kind: kindForFile(f), file_sha256: r.blob.sha256, fileName: f.name, title: x.title || f.name }))
      } catch (e: any) {
        notify(`上传失败：${e.message}`, true)
      } finally {
        setBusy('')
      }
    },
    [notify],
  )
  useEffect(() => {
    if (req.files?.length) upload(req.files[0])
  }, [req.files, upload])

  // Metadata preview + duplicate check for URLs.
  useEffect(() => {
    const url = d.url.trim()
    if (!isURL(url) || fetched.current === url) return
    const t = setTimeout(() => {
      fetched.current = url
      setBusy((b) => b || 'meta')
      collectApi
        .fetchMeta(url)
        .then((r) => {
          setDups(r.duplicates || [])
          setMetaErr(r.error || '')
          setD((x) => {
            if (x.url.trim() !== url) return x
            const meta = { ...(r.meta || {}), ...x.meta }
            const kind = x.kind === 'text' || x.file_sha256 ? x.kind : req.kind || r.kind || x.kind
            return { ...x, kind, title: x.title || r.title || '', meta }
          })
        })
        .catch(() => {})
        .finally(() => setBusy((b) => (b === 'meta' ? '' : b)))
    }, 350)
    return () => clearTimeout(t)
  }, [d.url, req.kind])

  const save = async (opts: { allowDup?: boolean } = {}) => {
    setBusy('save')
    try {
      const r = await collectApi.create({
        kind: d.kind,
        title: d.title,
        url: d.url.trim(),
        content: d.content,
        note: d.note,
        source: req.source || (req.popup ? 'bookmarklet' : 'manual'),
        source_label: d.source_label,
        meta: d.meta,
        file_sha256: d.file_sha256,
        tags: d.tags,
        snapshot: d.snapshot,
        allow_dup: opts.allowDup || dups.length > 0 || d.kind === 'text' || !!d.file_sha256,
      })
      reloadTags()
      collectLookup.invalidate()
      if (r.snapshot_error) notify(`已收藏，但正文保存失败：${r.snapshot_error}`, true)
      else notify(r.existed ? '已在收藏中' : '已收藏', { onClick: () => openCollectEdit(r.item.id), actionLabel: '编辑' })
      onClose(r.item)
    } catch (e: any) {
      if (e.status === 409) {
        try {
          const l = await collectApi.lookupURL(d.url)
          setDups(l.items.filter((x) => x.kind !== 'text'))
        } catch {
          /* ignore */
        }
      } else notify(e.message, true)
    } finally {
      setBusy('')
    }
  }
  const mergeDup = async (target: CollectItem) => {
    const extra = d.note.trim()
    const merged = extra && !target.note.includes(extra) ? [target.note, extra].filter(Boolean).join('\n') : target.note
    if ([...merged].length > NOTE_MAX) {
      notify(`合并后的备注超过 ${NOTE_MAX} 字，请先缩短备注，或打开已有收藏转为笔记`, true)
      return
    }
    setBusy('save')
    try {
      await collectApi.update(target.id, { add_tags: d.tags, ...(merged !== target.note ? { note: merged } : {}) })
      reloadTags()
      let snapErr = ''
      if (d.snapshot && d.kind === 'link' && !target.has_snapshot) await collectApi.saveSnapshot(target.id).catch((e: any) => (snapErr = e.message || '未知错误'))
      if (snapErr) notify(`已合并，但正文保存失败：${snapErr}`, true)
      else notify('已合并到已有收藏')
      onClose(target)
    } catch (e: any) {
      notify(e.message, true)
    } finally {
      setBusy('')
    }
  }

  const needsSource = d.kind === 'text' && !d.url.trim() && !d.source_label.trim()
  const canSave =
    !busy.startsWith('save') &&
    busy !== 'upload' &&
    [...d.note].length <= NOTE_MAX &&
    (d.kind === 'text' ? d.content.trim() && !needsSource : d.kind === 'file' ? !!d.file_sha256 : d.url.trim() || d.file_sha256)

  return (
    <Dialog
      title="快速收藏"
      onClose={() => onClose()}
      mobileFullscreen
      footer={
        <>
          <span className="mr-auto text-[11.5px] text-muted-soft">回车保存 · Esc 关闭</span>
          <button type="button" className="ui-btn" onClick={() => onClose()}>
            取消
          </button>
          <button type="button" className="ui-btn ui-btn-primary" disabled={!canSave} onClick={() => save()}>
            {busy === 'save' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Check className="h-3.5 w-3.5" />}
            {dups.length && d.kind !== 'text' && !d.file_sha256 ? '仍然新建' : '保存'}
          </button>
        </>
      }
    >
      <div
        className="space-y-3.5"
        onKeyDown={(e) => {
          if (e.key === 'Enter' && !e.shiftKey && !e.nativeEvent.isComposing && (e.target as HTMLElement).tagName === 'INPUT' && canSave) {
            const t = e.target as HTMLInputElement
            if (t.dataset.tagInput) return
            e.preventDefault()
            save()
          }
        }}
        onPaste={(e) => {
          const f = e.clipboardData.files?.[0]
          if (f) {
            e.preventDefault()
            upload(f)
          }
        }}
        onDragOver={(e) => e.preventDefault()}
        onDrop={(e) => {
          const f = e.dataTransfer.files?.[0]
          if (f) {
            e.preventDefault()
            upload(f)
          }
        }}
      >
        <Segmented
          value={d.kind}
          onChange={(k) => set({ kind: k as CollectKind })}
          options={KINDS.map((k) => ({ value: k, label: KIND_META[k].label }))}
        />
        {(d.kind !== 'file' || d.url) && (
          <Field label={d.kind === 'text' ? '出处链接（可选）' : d.file_sha256 || d.kind === 'file' ? '来源链接（可选）' : '链接'}>
            <div className="relative">
              <input
                autoFocus={!d.url}
                value={d.url}
                onChange={(e) => set({ url: e.target.value })}
                placeholder="https://…"
                className="ui-input pr-8"
              />
              {busy === 'meta' && <Loader2 className="absolute right-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 animate-spin text-muted-soft" />}
            </div>
          </Field>
        )}
        {(d.kind === 'file' || ((d.kind === 'audio' || d.kind === 'video') && !d.url.trim())) && (
          <div className="flex items-center gap-2 rounded-lg border border-dashed border-hairline-strong bg-surface px-3 py-3 text-[13px]">
            <Upload className="h-4 w-4 text-muted-soft" />
            <span className="min-w-0 flex-1 truncate text-muted">{d.fileName || '拖入、粘贴或选择一个文件'}</span>
            <button type="button" className="ui-btn ui-btn-sm" disabled={busy === 'upload'} onClick={() => fileRef.current?.click()}>
              {busy === 'upload' ? <Loader2 className="h-3 w-3 animate-spin" /> : null} 选择文件
            </button>
            <input ref={fileRef} type="file" hidden onChange={(e) => e.target.files?.[0] && upload(e.target.files[0])} />
          </div>
        )}
        {dups.length > 0 && d.kind !== 'text' && !d.file_sha256 && (
          <Notice tone="info">
            <div className="space-y-1.5">
              <div>已收藏于 {fmtDate(dups[0].created_at)}：{itemTitle(dups[0])}</div>
              <div className="flex flex-wrap gap-1.5">
                <button type="button" className="ui-btn ui-btn-sm" onClick={() => (onClose(), openCollectEdit(dups[0].id))}>
                  打开已有
                </button>
                <button type="button" className="ui-btn ui-btn-sm" disabled={busy === 'save'} onClick={() => mergeDup(dups[0])}>
                  合并备注和标签到已有
                </button>
              </div>
            </div>
          </Notice>
        )}
        {d.kind === 'text' && (
          <>
            <Field label="摘抄">
              <textarea autoFocus={!!d.url} value={d.content} onChange={(e) => set({ content: e.target.value })} rows={4} className="ui-input resize-y py-2" placeholder="原文摘抄" />
            </Field>
            <Field label="出处说明" hint={needsSource ? '文字摘抄需要出处：填写链接或这里的说明（书名、作者…）' : undefined}>
              <input value={d.source_label} onChange={(e) => set({ source_label: e.target.value })} className="ui-input" placeholder="例如《人类简史》· 第 3 章" />
            </Field>
          </>
        )}
        <Field label="标题">
          <input value={d.title} onChange={(e) => set({ title: e.target.value })} className="ui-input" placeholder={metaErr ? '没能自动获取标题，可以手动填写' : '自动获取'} />
        </Field>
        <Field label="标签">
          <TagInput value={d.tags} onChange={(tags) => set({ tags })} />
        </Field>
        <Field label="备注">
          <NoteField value={d.note} onChange={(note) => set({ note })} />
        </Field>
        {d.kind === 'link' && isURL(d.url) && (
          <label className="flex items-center gap-2 text-[13px] text-body">
            <input type="checkbox" checked={d.snapshot} onChange={(e) => set({ snapshot: e.target.checked })} />
            保存正文（网页快照，原网页失效后仍可阅读）
          </label>
        )}
      </div>
    </Dialog>
  )
}

// ---------------------------------------------------------------- same-page highlights

const HIGHLIGHT_DOT: Record<string, string> = { yellow: '#facc15', green: '#4ade80', blue: '#60a5fa', purple: '#c084fc' }

function highlightOf(it: CollectItem): { color?: string; timestamp_s?: number } | undefined {
  const h = it.meta?.highlight
  return h && typeof h === 'object' ? h : undefined
}

/** Every highlight / excerpt saved for the same page (url_norm), in reading order, with a button
 * that gathers them into one reading note. */
function PageHighlights({ item, notesOn }: { item: CollectItem; notesOn: boolean }) {
  const { notify } = useShell()
  const [marks, setMarks] = useState<CollectItem[] | null>(null)
  const [busy, setBusy] = useState(false)
  const load = useCallback(() => {
    collectApi.lookupURL(item.url).then(
      (r) => {
        const list = r.items.filter((it) => it.kind === 'text')
        const ts = (it: CollectItem) => highlightOf(it)?.timestamp_s ?? -1
        list.sort((a, b) => {
          const ta = ts(a)
          const tb = ts(b)
          if (ta >= 0 && tb >= 0) return ta - tb
          if (ta >= 0 || tb >= 0) return ta >= 0 ? -1 : 1
          return a.created_at.localeCompare(b.created_at)
        })
        setMarks(list)
      },
      () => setMarks([]),
    )
  }, [item.url])
  useEffect(load, [load])
  useLiveEvent((m) => {
    if (m.type === 'collect.changed') load()
  })
  if (!marks || marks.length === 0 || (marks.length === 1 && marks[0].id === item.id)) return null
  const synthesize = async () => {
    setBusy(true)
    try {
      const r = await collectApi.synthesizeNote(item.url)
      notify(`已汇总 ${r.count} 处划线为笔记「${r.note.title}」`, { link: { module: 'notes', tab: r.note.id }, actionLabel: '打开笔记' })
    } catch (e: any) {
      notify(`汇总失败：${e.message}`, true)
    } finally {
      setBusy(false)
    }
  }
  return (
    <div>
      <div className="mb-1 flex items-center justify-between">
        <span className="ui-label mb-0">同页划线与摘抄（{marks.length}）</span>
        {notesOn && (
          <button type="button" className="ui-btn ui-btn-sm" disabled={busy} onClick={synthesize}>
            {busy ? <Loader2 className="h-3 w-3 animate-spin" /> : <NotebookPen className="h-3 w-3" />} 汇总为读书笔记
          </button>
        )}
      </div>
      <ul className="space-y-1.5">
        {marks.map((m) => {
          const h = highlightOf(m)
          return (
            <li key={m.id}>
              <button
                type="button"
                className={`flex w-full gap-2 rounded-md border px-2.5 py-1.5 text-left text-[12.5px] hover:bg-surface-strong ${m.id === item.id ? 'border-tone-info-line' : 'border-hairline'}`}
                onClick={() => m.id !== item.id && openCollectEdit(m.id)}
              >
                {h ? (
                  <span className="mt-1.5 h-2 w-2 shrink-0 rounded-full" style={{ background: HIGHLIGHT_DOT[h.color || 'yellow'] }} />
                ) : (
                  <Highlighter className="mt-0.5 h-3.5 w-3.5 shrink-0 text-muted-soft" />
                )}
                <span className="min-w-0 flex-1">
                  {h?.timestamp_s != null && <span className="mr-1 font-mono text-tone-info">{fmtDuration(h.timestamp_s)}</span>}
                  <span className="line-clamp-3 text-body">{excerptPlain(m)}</span>
                  {m.note && <span className="mt-0.5 block line-clamp-2 text-muted">{m.note}</span>}
                </span>
              </button>
            </li>
          )
        })}
      </ul>
    </div>
  )
}

export function openCollectEdit(id: string) {
  window.dispatchEvent(new CustomEvent<string>('dashbord:collect-edit', { detail: id }))
}

export function Empty({ children }: { children: ReactNode }) {
  return <div className="py-10 text-center text-[13px] text-muted">{children}</div>
}

// ---------------------------------------------------------------- excerpt / snapshot bodies

const isMarkdown = (item: CollectItem) => item.meta?.format === 'markdown'

/** Plain text of an excerpt for one-line rows (Markdown markers dropped). */
export function excerptPlain(item: CollectItem): string {
  const t = isMarkdown(item)
    ? item.content
        .replace(/!\[[^\]]*\]\([^)]*\)/g, '')
        .replace(/\[([^\]]*)\]\([^)]*\)/g, '$1')
        .replace(/[*_`>#~]+/g, '')
    : item.content
  return t.replace(/\s+/g, ' ').trim()
}

/** An excerpt: formatted (Markdown from the browser extension) or plain text. */
function ExcerptBody({ item, className }: { item: CollectItem; className: string }) {
  if (isMarkdown(item)) return <blockquote className={`note-prose ${className}`} dangerouslySetInnerHTML={{ __html: renderMarkdown(item.content) }} />
  return <blockquote className={`whitespace-pre-wrap ${className}`}>{item.content}</blockquote>
}

/** A web snapshot rendered inline like a reader article (same-origin, so local images load); a local
 * image that cannot be loaded falls back to its original address (data-orig-src). */
function SnapshotBody({ html }: { html: string }) {
  const ref = useRef<HTMLDivElement | null>(null)
  useEffect(() => {
    const el = ref.current
    if (!el) return
    el.replaceChildren(articleFragment(html))
    el.querySelectorAll<HTMLImageElement>('img[data-orig-src]').forEach((img) => {
      img.addEventListener(
        'error',
        () => {
          const orig = img.getAttribute('data-orig-src')
          if (orig && img.src !== orig) img.src = orig
        },
        { once: true },
      )
    })
  }, [html])
  return <div ref={ref} className="note-prose rss-prose max-h-[60vh] overflow-y-auto px-4 py-3" />
}
