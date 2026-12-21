import { useState } from 'react'
import { ChevronUp, Headphones, Loader2, Minus, Pause, Play, SkipBack, SkipForward, X } from 'lucide-react'
import { usePresence } from '../shell/motion'
import { openArticle } from '@workbench-modules/rss/api'
import { LISTEN_RATES, narrator, useNarrator } from '@workbench-modules/rss/listen/narrator'

const COLLAPSED_KEY = 'dashbord_listen_dock_collapsed' // per device, like the podcast player's: not synced

/** Back to the article / book being read ("article:<id>" or "book:<id>"). */
function openWork(key: string) {
  const at = key.indexOf(':')
  const id = key.slice(at + 1)
  if (key.slice(0, at) === 'book') window.location.hash = `#rss/books/${id}`
  else openArticle(id)
}

/** 听书 controls while its reader is closed or hidden, next to the podcast's floating player. */
export function ListenDock() {
  const st = useNarrator()
  const [collapsed, setCollapsed] = useState(() => localStorage.getItem(COLLAPSED_KEY) === '1')
  const presence = usePresence(st.background && st.status !== 'idle', 150)
  if (!presence.mounted || !st.key) return null

  const fold = (v: boolean) => {
    localStorage.setItem(COLLAPSED_KEY, v ? '1' : '0')
    setCollapsed(v)
  }
  const paused = st.status === 'paused'
  const icon = st.status === 'loading' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : paused ? <Play className="h-3.5 w-3.5 translate-x-[0.5px]" /> : <Pause className="h-3.5 w-3.5" />
  const back = () => openWork(st.key)
  const title = st.title || '听书'

  if (collapsed)
    return (
      <div
        data-state={presence.state}
        className="ui-pop ui-glass-menu pointer-events-auto flex h-10 max-w-[268px] items-center gap-2 rounded-full border border-hairline pl-3 pr-1.5 shadow-xl"
      >
        <button type="button" onClick={back} title={`${title} — 点击回到正文`} className="flex min-w-0 flex-1 items-center gap-2 text-left">
          <Headphones className="h-3.5 w-3.5 shrink-0 text-primary" />
          <span className="truncate text-[12.5px] font-medium text-ink hover:text-primary">{title}</span>
        </button>
        <button type="button" onClick={() => narrator.toggle()} title={paused ? '继续' : '暂停'} aria-label={paused ? '继续听书' : '暂停听书'} className="ui-icon-btn h-7 w-7 shrink-0 !text-primary">
          {icon}
        </button>
        <button type="button" onClick={() => fold(false)} title="展开" aria-label="展开听书播放器" className="ui-icon-btn h-7 w-7 shrink-0">
          <ChevronUp className="h-3.5 w-3.5" />
        </button>
        <button type="button" onClick={() => narrator.stop()} title="停止听书" aria-label="停止听书" className="ui-icon-btn h-7 w-7 shrink-0 hover:!text-tone-error">
          <X className="h-3.5 w-3.5" />
        </button>
      </div>
    )

  const nextRate = LISTEN_RATES[(LISTEN_RATES.findIndex((r) => r === st.rate) + 1) % LISTEN_RATES.length]
  return (
    <section
      aria-label="后台听书播放器"
      data-state={presence.state}
      className="ui-pop ui-glass-menu pointer-events-auto w-[332px] max-w-[calc(100vw-2rem)] rounded-xl border border-hairline p-3 shadow-xl"
    >
      <div className="flex items-start gap-2.5">
        <button type="button" onClick={back} title={`${title} — 点击回到正文`} className="group flex min-w-0 flex-1 items-start gap-2.5 text-left">
          <span className="flex h-9 w-9 shrink-0 items-center justify-center rounded-lg bg-primary-soft text-primary-ink">
            <Headphones className="h-4 w-4" />
          </span>
          <span className="min-w-0 flex-1">
            <span className="block truncate text-[13px] font-medium leading-snug text-ink group-hover:text-primary">{title}</span>
            <span className="block truncate text-[11.5px] text-muted">{st.current?.where || '听书'}</span>
          </span>
        </button>
        <div className="flex shrink-0 items-center gap-0.5">
          <button type="button" onClick={() => fold(true)} title="折叠为迷你胶囊" aria-label="折叠听书播放器" className="ui-icon-btn h-6 w-6">
            <Minus className="h-3.5 w-3.5" />
          </button>
          <button type="button" onClick={() => narrator.stop()} title="停止听书" aria-label="停止听书" className="ui-icon-btn h-6 w-6 hover:!text-tone-error">
            <X className="h-3.5 w-3.5" />
          </button>
        </div>
      </div>
      <p className="mt-2 line-clamp-2 text-[12px] leading-relaxed text-muted">{(st.notice !== 'hint' && st.notice) || st.current?.text || '准备中…'}</p>
      <div className="mt-1.5 flex items-center justify-between">
        <div className="flex items-center gap-1">
          <button type="button" onClick={() => narrator.skip(-1)} title="上一句" aria-label="上一句" className="ui-icon-btn h-7 w-7">
            <SkipBack className="h-3.5 w-3.5" />
          </button>
          <button type="button" onClick={() => narrator.toggle()} title={paused ? '继续' : '暂停'} aria-label={paused ? '继续听书' : '暂停听书'} className="ui-btn ui-btn-primary h-8 w-8 rounded-full !p-0">
            {icon}
          </button>
          <button type="button" onClick={() => narrator.skip(1)} title="下一句" aria-label="下一句" className="ui-icon-btn h-7 w-7">
            <SkipForward className="h-3.5 w-3.5" />
          </button>
        </div>
        <button type="button" onClick={() => narrator.setRate(nextRate)} title="切换语速" aria-label={`语速 ${st.rate}x`} className="ui-btn h-7 px-2 font-mono text-[11px] tabular-nums">
          {st.rate}x
        </button>
      </div>
    </section>
  )
}
