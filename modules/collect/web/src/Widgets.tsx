import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Bookmark, Plus, Shuffle, Sparkles } from 'lucide-react'
import { authLostEvent } from '@workbench/shell'
import { moduleSettingsTab, useShell } from './runtime'
import { useLiveEvent } from './runtime'
import { Widget } from './runtime'
import { collectApi, fmtDate, itemTitle, KIND_META, openCollectItem, openQuickCollect, type CollectItem } from './api'
import { excerptPlain, SourceText, TagChip, useCollectTags } from './tags'

let recentCache: { items: CollectItem[]; at: number } | null = null
let reviewCache: { item: CollectItem | null; off: boolean; settingsAt: number; at: number } | null = null
let collectAuthBound = false
function ensureCollectAuthReset() {
  if (collectAuthBound || typeof window === 'undefined') return
  collectAuthBound = true
  window.addEventListener(authLostEvent(), () => {
    recentCache = null
    reviewCache = null
  })
}

/** 最近收藏 */
export function CollectRecentWidget({ active }: { active: boolean }) {
  ensureCollectAuthReset()
  const [items, setItems] = useState<CollectItem[] | null>(() => recentCache?.items ?? null)
  const abortRef = useRef<AbortController | null>(null)
  const load = useCallback((force = false) => {
    if (!force && recentCache && Date.now() - recentCache.at < 15_000) return
    abortRef.current?.abort()
    const ctl = new AbortController()
    abortRef.current = ctl
    collectApi.list({ limit: 8 }, ctl.signal).then(
      (r) => {
        if (ctl.signal.aborted) return
        recentCache = { items: r.items, at: Date.now() }
        setItems(r.items)
      },
      () => {
        if (!ctl.signal.aborted) setItems((p) => p ?? [])
      },
    )
  }, [])
  useEffect(() => {
    if (!active) {
      abortRef.current?.abort()
      return
    }
    load(false)
    return () => abortRef.current?.abort()
  }, [active, load])
  useLiveEvent((m) => {
    if (m.type === 'collect.changed' || m.type === 'reset') {
      recentCache = null
      if (active) load(true)
    }
  })
  return (
    <Widget
      title="最近收藏"
      icon={Bookmark}
      iconTone="text-tone-warn bg-tone-warn-soft border-tone-warn-line"
      href="#collect"
      linkLabel="全部收藏"
      actions={
        <button type="button" className="ui-icon-btn h-6 w-6" aria-label="快速收藏" title="快速收藏" onClick={() => openQuickCollect()}>
          <Plus className="h-3.5 w-3.5" />
        </button>
      }
    >
      {!items ? (
        <div className="ui-skeleton m-3 h-24 rounded-lg" />
      ) : !items.length ? (
        <div className="px-4 py-6 text-center text-[12.5px] text-muted">还没有收藏。按 Ctrl/⌘+Shift+S 收藏剪贴板里的链接或文字。</div>
      ) : (
        <ul className="divide-y divide-hairline-soft">
          {items.map((it) => {
            const M = KIND_META[it.kind]
            return (
              <li key={it.id}>
                <button type="button" onClick={() => openCollectItem(it.id)} className="flex w-full min-w-0 items-center gap-2 px-4 py-2 text-left hover:bg-surface">
                  <M.icon className="h-3.5 w-3.5 shrink-0 text-muted-soft" />
                  <span className="min-w-0 flex-1 truncate text-[13px] text-ink">{it.kind === 'text' ? it.content.replace(/\s+/g, ' ') : itemTitle(it)}</span>
                  <span className="hidden max-w-[8rem] shrink-0 truncate text-[11.5px] text-muted-soft @sm:inline">
                    <SourceText item={it} link={false} />
                  </span>
                  <span className="shrink-0 text-[11.5px] text-muted-soft">{fmtDate(it.created_at)}</span>
                </button>
              </li>
            )
          })}
        </ul>
      )}
    </Widget>
  )
}

/** 随机回顾：每天一条较早的收藏。 */
export function CollectReviewWidget({ active }: { active: boolean }) {
  ensureCollectAuthReset()
  const { openPanelSettings } = useShell()
  const tags = useCollectTags(active)
  const tagMap = useMemo(() => new Map(tags.map((t) => [t.id, t])), [tags])
  const [item, setItem] = useState<CollectItem | null | undefined>(() => (reviewCache ? reviewCache.item : undefined))
  const [off, setOff] = useState(() => reviewCache?.off ?? false)
  const abortRef = useRef<AbortController | null>(null)
  const load = useCallback((shuffle = false, exclude = '') => {
    if (!shuffle && reviewCache && Date.now() - reviewCache.at < 15_000) return
    abortRef.current?.abort()
    const ctl = new AbortController()
    abortRef.current = ctl
    collectApi.review(shuffle, exclude, ctl.signal).then(
      (r) => {
        if (ctl.signal.aborted) return
        reviewCache = { item: r.item, off: reviewCache?.off ?? false, settingsAt: reviewCache?.settingsAt ?? 0, at: Date.now() }
        setItem(r.item)
      },
      () => {
        if (!ctl.signal.aborted) setItem((p) => (p === undefined ? null : p))
      },
    )
  }, [])
  useEffect(() => {
    if (!active) {
      abortRef.current?.abort()
      return
    }
    const ctl = new AbortController()
    if (!reviewCache || Date.now() - reviewCache.settingsAt >= 30_000) {
      collectApi.settings(ctl.signal).then(
        (r) => {
          if (ctl.signal.aborted) return
          const nextOff = !r.settings.daily_review
          reviewCache = { item: reviewCache?.item ?? null, off: nextOff, settingsAt: Date.now(), at: reviewCache?.at ?? 0 }
          setOff(nextOff)
        },
        () => {},
      )
    }
    load()
    return () => {
      ctl.abort()
      abortRef.current?.abort()
    }
  }, [active, load])
  return (
    <Widget
      title="随机回顾"
      icon={Sparkles}
      iconTone="text-tone-info bg-tone-info-soft border-tone-info-line"
      href="#collect"
      linkLabel="收藏"
      actions={
        <button type="button" className="ui-icon-btn h-6 w-6" aria-label="换一条" title="换一条" onClick={() => load(true, item?.id)}>
          <Shuffle className="h-3.5 w-3.5" />
        </button>
      }
    >
      {off ? (
        <div className="px-4 py-6 text-center text-[12.5px] text-muted">
          随机回顾已在
          <button type="button" onClick={() => openPanelSettings(moduleSettingsTab('collect'))} className="mx-1 text-tone-info hover:underline">
            收藏设置
          </button>
          中关闭。也可以在「编辑布局」里隐藏这个组件。
        </div>
      ) : item === undefined ? (
        <div className="ui-skeleton m-3 h-24 rounded-lg" />
      ) : !item ? (
        <div className="px-4 py-6 text-center text-[12.5px] text-muted">收藏多一些之后，这里每天会翻出一条旧收藏。</div>
      ) : (
        <button type="button" onClick={() => openCollectItem(item.id)} className="block w-full space-y-2 px-4 py-3 text-left hover:bg-surface">
          <div className="text-[11.5px] text-muted-soft">
            {fmtDate(item.created_at)} 收藏 · <SourceText item={item} link={false} />
          </div>
          {item.kind === 'text' ? (
            <blockquote className="line-clamp-5 border-l-2 border-hairline-strong pl-2.5 text-[13.5px] leading-relaxed text-body">{excerptPlain(item)}</blockquote>
          ) : (
            <div className="line-clamp-2 text-[14px] font-medium text-ink">{itemTitle(item)}</div>
          )}
          {item.note && <div className="line-clamp-3 text-[12.5px] text-tone-info">“{item.note}”</div>}
          {item.tag_ids.length > 0 && (
            <div className="flex flex-wrap gap-1">
              {item.tag_ids.map((t) => (tagMap.get(t) ? <TagChip key={t} tag={tagMap.get(t)!} /> : null))}
            </div>
          )}
        </button>
      )}
    </Widget>
  )
}
