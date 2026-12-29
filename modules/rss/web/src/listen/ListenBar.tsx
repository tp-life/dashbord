import { useEffect, useRef, useState, type CSSProperties } from 'react'
import { Headphones, Loader2, Pause, Play, Settings2, SkipBack, SkipForward, Timer, X } from 'lucide-react'
import { useLiveEvent, useShell } from '../runtime'
import { LISTEN_RATES, listBrowserVoices, narrator, onBrowserVoicesChanged, useNarrator, type AttachSource, type SpeechSource } from './narrator'

/** 文章使用应用配色，书籍使用阅读器主题。 */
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

/** 按作品标识、阅读源工厂和可选按钮样式生成听书入口，阅读源未就绪时忽略启动请求。 */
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
 * 按作品标识、配色、页面定位回调和就绪标志返回听书栏。页面隐藏时由后台继续朗读，定位失败时保留原进度。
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
  // 仅活动的阅读器响应设备和偏好变更，避免所有隐藏的书页同时发起请求。
  useLiveEvent((event) => {
    if (reading && (event.type === 'preferences.changed' || event.type === 'local_models.changed')) void narrator.refreshLocalStatus()
  })
  // 切换模块后旧页面仍可能挂载，依据实际可见性决定是否跟随高亮。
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
  // 倒计时仅在定时暂停启用期间刷新。
  useEffect(() => {
    if (!st.sleepAt) return
    const t = window.setInterval(() => setTick((x) => x + 1), 15_000)
    return () => window.clearInterval(t)
  }, [st.sleepAt])

  // 朗读已完成或无法启动时仅保留对应通知。
  if (st.key !== sourceKey) return null
  const active = st.status !== 'idle'
  if (!active && !st.notice) return null
  const voices = menu ? listBrowserVoices() : []
  const sleepLeft = st.sleepAt ? Math.max(1, Math.round((st.sleepAt - Date.now()) / 60_000)) : 0
  const voiceLabel =
    st.mode === 'local'
      ? `本地 AI · ${st.localVoiceName || st.localVoice || 'Mei'}`
      : st.mode === 'cloud'
        ? st.cloudVoice || '云端声音'
        : '浏览器声音'

  return (
    <div ref={rootRef} className="pointer-events-none absolute inset-x-0 bottom-3 z-30 flex justify-center px-3" style={TONES[tone]}>
      <div ref={boxRef} className="pointer-events-auto relative w-full max-w-[620px]">
        {st.localInstalling && (
          <div
            className="mb-1.5 space-y-1.5 rounded-xl border px-3 py-2 text-[12px] leading-relaxed shadow-sm backdrop-blur"
            style={{ background: 'var(--lb-bg)', borderColor: 'var(--lb-border)', color: 'var(--lb-fg)' }}
          >
            <div className="flex items-center justify-between gap-2">
              <span className="flex items-center gap-1.5">
                <Loader2 className="h-3.5 w-3.5 animate-spin" style={{ color: 'var(--lb-accent)' }} />
                {st.localInstallMessage || '正在安装 NeuTTS Mini 1…'}
              </span>
              <span className="font-mono text-[11px]" style={{ color: 'var(--lb-muted)' }}>
                {st.localInstallPercent}%
              </span>
            </div>
            <div className="h-1 w-full overflow-hidden rounded-full" style={{ background: 'var(--lb-pill)' }}>
              <div className="h-full rounded-full transition-[width] duration-300" style={{ width: `${Math.max(4, st.localInstallPercent)}%`, background: 'var(--lb-accent)' }} />
            </div>
          </div>
        )}
        {st.notice && !st.localInstalling && (active || st.notice !== 'hint') && (
          <div
            className="mb-1.5 flex items-start gap-2 rounded-xl border px-3 py-2 text-[12px] leading-relaxed shadow-sm backdrop-blur"
            style={{ background: 'var(--lb-bg)', borderColor: 'var(--lb-border)', color: 'var(--lb-fg)' }}
          >
            <span className="min-w-0 flex-1">
              {st.notice === 'hint' ? (
                st.localSupported && st.localCanInstall ? (
                  <>
                    正在使用浏览器自带声音。推荐启用 Dashbord 托管的{' '}
                    <strong>NeuTTS Mini 1</strong>（本地离线免费 · 78.6 MB）：{' '}
                    {st.localDetectedCache ? (
                      <button
                        type="button"
                        className="font-medium underline underline-offset-2"
                        style={{ color: 'var(--lb-accent)' }}
                        onClick={() => void narrator.quickInstallLocalFromCache()}
                      >
                        检测到本机缓存，一键导入并启用
                      </button>
                    ) : (
                      <button
                        type="button"
                        className="font-medium underline underline-offset-2"
                        style={{ color: 'var(--lb-accent)' }}
                        onClick={() => openPanelSettings('ai')}
                      >
                        前往下载并启用
                      </button>
                    )}
                    ，或配置自定义云端朗读。
                  </>
                ) : (
                  <>
                    正在用浏览器自带的声音朗读。想要更像真人的声音，可以在{' '}
                    <button type="button" className="underline underline-offset-2" style={{ color: 'var(--lb-accent)' }} onClick={() => openPanelSettings('ai')}>
                      面板设置 → AI 模型 → 朗读声音
                    </button>{' '}
                    里配置（OpenAI、硅基流动或本地模型）。
                  </>
                )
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
                <Chip
                  on={st.mode === 'local'}
                  disabled={!st.localReady}
                  onClick={() => narrator.setMode('local')}
                  title={st.localReady ? 'Dashbord 托管本地模型 NeuTTS Mini 1' : '在「面板设置 → AI 模型 → 朗读声音 → 本机 NeuTTS」中下载并启用'}
                >
                  本地 AI · {st.localReady ? st.localVoiceName || st.localVoice || 'Mei' : st.localInstalled ? '未就绪' : '未安装'}
                </Chip>
                <Chip on={st.mode === 'cloud'} disabled={!st.cloudReady} onClick={() => narrator.setMode('cloud')} title={st.cloudReady ? '' : '在「面板设置 → AI 模型 → 朗读声音 → 云端与自定义」中配置接口'}>
                  云端 · {st.cloudVoice || '未配置'}
                </Chip>
                <Chip on={st.mode === 'browser'} onClick={() => narrator.setMode('browser')}>
                  浏览器
                </Chip>
              </div>
              {st.mode === 'local' && st.localVoices.length > 0 && (
                <select
                  className="mt-1.5 w-full rounded-md border bg-transparent px-2 py-1 text-[12px]"
                  style={{ borderColor: 'var(--lb-border)', color: 'var(--lb-fg)' }}
                  value={st.localVoice || 'mei'}
                  onChange={(e) => void narrator.setLocalVoice(e.target.value)}
                >
                  {st.localVoices.map((v) => (
                    <option key={v.id} value={v.id}>
                      {v.name} {v.description ? `· ${v.description}` : `（${v.language}）`}
                    </option>
                  ))}
                </select>
              )}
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
                      {v.name}（{v.lang} · {v.localService ? '本机' : '联网'}）
                    </option>
                  ))}
                </select>
              )}
              {!st.localReady && (
                <div className="mt-1.5 flex flex-wrap items-center gap-2">
                  {st.localDetectedCache && st.localCanInstall ? (
                    <button type="button" className="underline underline-offset-2" style={{ color: 'var(--lb-accent)' }} onClick={() => void narrator.quickInstallLocalFromCache()}>
                      一键导入本地模型…
                    </button>
                  ) : (
                    <button type="button" className="underline underline-offset-2" style={{ color: 'var(--lb-accent)' }} onClick={() => openPanelSettings('ai')}>
                      {st.localInstalled ? '前往启用本地模型…' : '下载本地 AI 朗读模型…'}
                    </button>
                  )}
                </div>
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

/** 接收标签、激活状态、点击回调和内容，返回播放按钮，无外部请求。 */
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

/** 接收标题、可选图标和内容，返回设置分组，无外部请求。 */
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

/** 接收选中和禁用状态、提示、点击回调与内容，返回声音选项，禁用时忽略操作。 */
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
