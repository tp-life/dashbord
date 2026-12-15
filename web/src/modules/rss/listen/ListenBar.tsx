import { useEffect, useRef, useState, type CSSProperties } from 'react'
import { Headphones, Loader2, Pause, Play, Settings2, SkipBack, SkipForward, Timer, X } from 'lucide-react'
import { useShell } from '../../../shell/context'
import { LISTEN_RATES, listBrowserVoices, narrator, onBrowserVoicesChanged, useNarrator, type AttachSource, type SpeechSource } from './narrator'

/** Colours of the bar: the app's tokens in articles, the book theme inside the shelf reader. */
export type ListenTone = 'app' | 'book'

const TONES: Record<ListenTone, CSSProperties> = {
  app: {
    ['--lb-bg' as string]: 'var(--color-surface, #fff)',
    ['--lb-fg' as string]: 'var(--color-ink, #1f2532)',
    ['--lb-muted' as string]: 'var(--color-muted, #64748b)',
    ['--lb-border' as string]: 'var(--color-hairline, rgba(15,23,42,.1))',
    ['--lb-accent' as string]: 'var(--color-primary, #3b6cf6)',
    ['--lb-pill' as string]: 'var(--color-surface-sunken, rgba(15,23,42,.05))',
  },
  book: {
    ['--lb-bg' as string]: 'var(--bk-chrome)',
    ['--lb-fg' as string]: 'var(--bk-fg)',
    ['--lb-muted' as string]: 'var(--bk-muted)',
    ['--lb-border' as string]: 'var(--bk-border)',
    ['--lb-accent' as string]: 'var(--bk-accent)',
    ['--lb-pill' as string]: 'var(--bk-pill-bg)',
  },
}

/** Toolbar button: starts 听书 for this work, or shows that it is the one playing. */
export function ListenButton({ sourceKey, make, className, style, disabled }: { sourceKey: string; make: () => SpeechSource | null; className?: string; style?: CSSProperties; disabled?: boolean }) {
  const st = useNarrator()
  const mine = st.key === sourceKey && st.status !== 'idle'
  return (
    <button
      type="button"
      className={className}
      style={mine ? { ...style, color: 'var(--lb-accent, var(--color-primary))' } : style}
      disabled={disabled}
      title={mine ? '停止听书' : '听书：从当前位置朗读'}
      aria-label="听书"
      aria-pressed={mine}
      onClick={() => {
        if (mine) return narrator.stop()
        const src = make()
        if (src) void narrator.start(src)
      }}
    >
      <Headphones className="h-4 w-4" />
    </button>
  )
}

/**
 * Player inside the reader, shown while sourceKey is being read. When the reader is closed or
 * hidden, reading goes on in the background (ListenDock); attach gives it back to this page.
 */
export function ListenBar({ sourceKey, tone = 'app', attach, ready = true }: { sourceKey: string; tone?: ListenTone; attach: AttachSource; ready?: boolean }) {
  const st = useNarrator()
  const { openPanelSettings } = useShell()
  const [menu, setMenu] = useState(false)
  const [, setTick] = useState(0)
  const boxRef = useRef<HTMLDivElement | null>(null)
  useEffect(() => onBrowserVoicesChanged(() => setTick((t) => t + 1)), [])
  const rootRef = useRef<HTMLDivElement | null>(null)
  const attachRef = useRef(attach)
  attachRef.current = attach
  const reading = st.key === sourceKey && st.status !== 'idle'
  // Modules stay mounted but hidden when another one is open, so watch what is really on screen.
  useEffect(() => {
    const el = rootRef.current
    if (!reading || !ready || !el) return
    const io = new IntersectionObserver((entries) => {
      if (entries[entries.length - 1].isIntersecting) narrator.show(sourceKey, (at) => attachRef.current(at))
      else narrator.hide(sourceKey)
    })
    io.observe(el)
    return () => io.disconnect()
  }, [reading, ready, sourceKey])
  useEffect(() => () => narrator.hide(sourceKey), [sourceKey])
  useEffect(() => {
    if (!menu) return
    const close = (e: PointerEvent) => {
      if (!boxRef.current?.contains(e.target as Node)) setMenu(false)
    }
    document.addEventListener('pointerdown', close)
    return () => document.removeEventListener('pointerdown', close)
  }, [menu])
  // Sleep-timer countdown.
  useEffect(() => {
    if (!st.sleepAt) return
    const t = window.setInterval(() => setTick((x) => x + 1), 15_000)
    return () => window.clearInterval(t)
  }, [st.sleepAt])

  // Idle with the key kept = finished / could not start: only the notice is shown.
  if (st.key !== sourceKey) return null
  const active = st.status !== 'idle'
  if (!active && !st.notice) return null
  const voices = menu ? listBrowserVoices() : []
  const sleepLeft = st.sleepAt ? Math.max(1, Math.round((st.sleepAt - Date.now()) / 60_000)) : 0
  const voiceLabel = st.mode === 'cloud' ? st.cloudVoice || '朗读声音' : '浏览器声音'

  return (
    <div ref={rootRef} className="pointer-events-none absolute inset-x-0 bottom-3 z-30 flex justify-center px-3" style={TONES[tone]}>
      <div ref={boxRef} className="pointer-events-auto relative w-full max-w-[620px]">
        {st.notice && (active || st.notice !== 'hint') && (
          <div
            className="mb-1.5 flex items-start gap-2 rounded-xl border px-3 py-2 text-[12px] leading-relaxed shadow-sm backdrop-blur"
            style={{ background: 'var(--lb-bg)', borderColor: 'var(--lb-border)', color: 'var(--lb-fg)' }}
          >
            <span className="min-w-0 flex-1">
              {st.notice === 'hint' ? (
                <>
                  正在用浏览器自带的声音朗读。想要更像真人的声音，可以在{' '}
                  <button type="button" className="underline underline-offset-2" style={{ color: 'var(--lb-accent)' }} onClick={() => openPanelSettings('ai')}>
                    面板设置 → AI 模型 → 朗读声音
                  </button>{' '}
                  里配置（OpenAI、硅基流动或本地 Kokoro）。
                </>
              ) : (
                st.notice
              )}
            </span>
            <button type="button" aria-label="关闭提示" className="shrink-0 opacity-60 hover:opacity-100" onClick={() => (active ? narrator.dismissNotice() : narrator.stop())}>
              <X className="h-3.5 w-3.5" />
            </button>
          </div>
        )}
        {active && (
          <div
            className="flex items-center gap-1 rounded-full border py-1 pl-1 pr-1.5 shadow-[0_8px_28px_-10px_rgba(15,23,42,.35)] backdrop-blur"
            style={{ background: 'var(--lb-bg)', borderColor: 'var(--lb-border)', color: 'var(--lb-fg)' }}
          >
            <BarBtn label="上一句" onClick={() => narrator.skip(-1)}>
              <SkipBack className="h-3.5 w-3.5" />
            </BarBtn>
            <button
              type="button"
              aria-label={st.status === 'paused' ? '继续' : '暂停'}
              title={st.status === 'paused' ? '继续（空格）' : '暂停（空格）'}
              className="inline-flex h-9 w-9 shrink-0 items-center justify-center rounded-full text-white transition-transform active:scale-[0.92]"
              style={{ background: 'var(--lb-accent)' }}
              onClick={() => narrator.toggle()}
            >
              {st.status === 'loading' ? <Loader2 className="h-4 w-4 animate-spin" /> : st.status === 'paused' ? <Play className="ml-0.5 h-4 w-4" /> : <Pause className="h-4 w-4" />}
            </button>
            <BarBtn label="下一句" onClick={() => narrator.skip(1)}>
              <SkipForward className="h-3.5 w-3.5" />
            </BarBtn>
            <div className="min-w-0 flex-1 px-1.5">
              <div className="truncate text-[12.5px] leading-tight">{st.current?.text || (st.status === 'loading' ? '准备中…' : '')}</div>
              <div className="truncate text-[11px] leading-tight" style={{ color: 'var(--lb-muted)' }}>
                {[st.current?.where, voiceLabel, st.rate !== 1 ? `${st.rate}×` : '', sleepLeft ? `${sleepLeft} 分钟后暂停` : ''].filter(Boolean).join(' · ')}
              </div>
            </div>
            <BarBtn label="朗读设置" active={menu} onClick={() => setMenu((m) => !m)}>
              <Settings2 className="h-3.5 w-3.5" />
            </BarBtn>
            <BarBtn label="停止听书" onClick={() => narrator.stop()}>
              <X className="h-3.5 w-3.5" />
            </BarBtn>
          </div>
        )}
        {active && menu && (
          <div
            className="absolute bottom-full right-0 mb-2 w-[300px] max-w-full space-y-3 rounded-xl border p-3 text-[12px] shadow-lg backdrop-blur"
            style={{ background: 'var(--lb-bg)', borderColor: 'var(--lb-border)', color: 'var(--lb-fg)' }}
          >
            <Section title="语速">
              <div className="flex flex-wrap gap-1">
                {LISTEN_RATES.map((r) => (
                  <Chip key={r} on={st.rate === r} onClick={() => narrator.setRate(r)}>
                    {r}×
                  </Chip>
                ))}
              </div>
            </Section>
            <Section title="声音">
              <div className="flex flex-wrap gap-1">
                <Chip on={st.mode === 'cloud'} disabled={!st.cloudReady} onClick={() => narrator.setMode('cloud')} title={st.cloudReady ? '' : '先在面板设置 → AI 模型里配置朗读声音'}>
                  真人感 · {st.cloudVoice || '未配置'}
                </Chip>
                <Chip on={st.mode === 'browser'} onClick={() => narrator.setMode('browser')}>
                  浏览器
                </Chip>
              </div>
              {st.mode === 'browser' && voices.length > 0 && (
                <select
                  className="mt-1.5 w-full rounded-md border bg-transparent px-2 py-1 text-[12px]"
                  style={{ borderColor: 'var(--lb-border)', color: 'var(--lb-fg)' }}
                  value={st.browserVoice}
                  onChange={(e) => narrator.setBrowserVoice(e.target.value)}
                >
                  <option value="">自动挑选最自然的声音</option>
                  {voices.map((v) => (
                    <option key={v.voiceURI} value={v.voiceURI}>
                      {v.name}（{v.lang}）
                    </option>
                  ))}
                </select>
              )}
              {!st.cloudReady && (
                <button type="button" className="mt-1.5 underline underline-offset-2" style={{ color: 'var(--lb-accent)' }} onClick={() => openPanelSettings('ai')}>
                  配置真人感朗读声音…
                </button>
              )}
            </Section>
            <Section title="定时关闭" icon={<Timer className="h-3 w-3" />}>
              <div className="flex flex-wrap gap-1">
                {[0, 15, 30, 60, 90].map((m) => (
                  <Chip key={m} on={m === 0 ? !st.sleepAt : false} onClick={() => narrator.setSleep(m)}>
                    {m === 0 ? '不定时' : `${m} 分钟`}
                  </Chip>
                ))}
              </div>
            </Section>
          </div>
        )}
      </div>
    </div>
  )
}

function BarBtn({ label, active, onClick, children }: { label: string; active?: boolean; onClick: () => void; children: React.ReactNode }) {
  return (
    <button
      type="button"
      title={label}
      aria-label={label}
      className="inline-flex h-8 w-8 shrink-0 items-center justify-center rounded-full transition-[background-color,transform] hover:bg-[var(--lb-pill)] active:scale-[0.92]"
      style={{ color: active ? 'var(--lb-accent)' : 'var(--lb-muted)', background: active ? 'var(--lb-pill)' : undefined }}
      onClick={onClick}
    >
      {children}
    </button>
  )
}

function Section({ title, icon, children }: { title: string; icon?: React.ReactNode; children: React.ReactNode }) {
  return (
    <div>
      <div className="mb-1 flex items-center gap-1 text-[11px] font-medium" style={{ color: 'var(--lb-muted)' }}>
        {icon}
        {title}
      </div>
      {children}
    </div>
  )
}

function Chip({ on, disabled, title, onClick, children }: { on: boolean; disabled?: boolean; title?: string; onClick: () => void; children: React.ReactNode }) {
  return (
    <button
      type="button"
      disabled={disabled}
      title={title}
      className="rounded-full border px-2.5 py-0.5 transition-colors disabled:opacity-40"
      style={{
        borderColor: on ? 'var(--lb-accent)' : 'var(--lb-border)',
        color: on ? 'var(--lb-accent)' : 'var(--lb-fg)',
        background: on ? 'var(--lb-pill)' : 'transparent',
      }}
      onClick={onClick}
    >
      {children}
    </button>
  )
}
