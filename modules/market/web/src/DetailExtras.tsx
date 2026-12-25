import { useCallback, useEffect, useRef, useState } from 'react'
import {
  AlertTriangle,
  ArrowUpRight,
  Bell,
  BellOff,
  CalendarDays,
  Check,
  FilePlus2,
  Link2,
  Link2Off,
  Loader2,
  Lock,
  NotebookPen,
  Pencil,
  RefreshCw,
  Search,
  Sparkles,
  Trash2,
  X,
} from 'lucide-react'
import { useShell } from './runtime'
import { useLiveEvent } from './runtime'
import { streamSSE } from './runtime'
import { renderMarkdown } from '@workbench/ui/markdown'
import { openNote } from './setup'
import {
  alertText,
  cooldownLabel,
  fmtPct,
  fmtPrice,
  isEquityRef,
  marketApi,
  useAlerts,
  type AlertKind,
  type CorpEvent,
  type Kind,
  type LinkedNote,
  type MarketAlert,
  type NoteSearchItem,
  type Quote,
} from './api'
import { SectionState, useDetail } from './DetailSections'

// ---------------------------------------------------------------- notes

/** Notes linked to the instrument; "新建笔记" embeds its live price and trend chart and opens it. */
export function NotesPanel({ target, q, period, onLeave }: { target: string; q: Quote | null; period?: string; onLeave: () => void }) {
  const { notify } = useShell()
  const [notes, setNotes] = useState<LinkedNote[] | null>(null)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [linking, setLinking] = useState(false)
  const [searchQ, setSearchQ] = useState('')
  const [candidates, setCandidates] = useState<NoteSearchItem[] | null>(null)
  const [searching, setSearching] = useState(false)

  const load = useCallback(() => {
    marketApi.notes(target).then(
      (r) => {
        setNotes(r.notes)
        setError('')
      },
      (e) => setError(e.message),
    )
  }, [target])
  useEffect(load, [load])
  useLiveEvent((m) => {
    if (m.type === 'notes.changed' || m.type === 'market.changed') load()
  })

  useEffect(() => {
    if (!linking) return
    let alive = true
    const t = setTimeout(() => {
      setSearching(true)
      marketApi
        .searchNotes(searchQ.trim())
        .then(
          (r) => alive && setCandidates(r.notes),
          () => alive && setCandidates([]),
        )
        .finally(() => alive && setSearching(false))
    }, 180)
    return () => {
      alive = false
      clearTimeout(t)
    }
  }, [linking, searchQ])

  const linkedIds = new Set((notes || []).map((n) => n.id))

  const linkExisting = async (noteId: string) => {
    setBusy(true)
    try {
      await marketApi.newNote({ ref: target, note_id: noteId })
      setLinking(false)
      setSearchQ('')
      load()
      notify('已关联笔记')
    } catch (e: any) {
      notify('关联失败：' + e.message, true)
    } finally {
      setBusy(false)
    }
  }

  const create = async () => {
    setBusy(true)
    try {
      const r = await marketApi.newNote({
        ref: target,
        name: q?.name,
        code: q && isEquityRef(q.ref) ? q.code : undefined,
        period,
      })
      onLeave()
      openNote(r.note_id)
    } catch (e: any) {
      notify('新建笔记失败：' + e.message, true)
    } finally {
      setBusy(false)
    }
  }

  return (
    <SectionState loading={!notes && !error} error={error} onRetry={load} empty={!notes}>
      <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
        <span className="text-[12px] text-muted">新建笔记将自动插入当前资产的走势图与实时价格；也可以关联已有笔记。</span>
        <div className="flex shrink-0 items-center gap-1.5">
          <button
            type="button"
            className={`ui-btn h-7 px-2.5 text-[12px] ${linking ? 'border-primary/40 text-primary' : ''}`}
            disabled={busy}
            onClick={() => setLinking((v) => !v)}
          >
            <Link2 className="h-3.5 w-3.5" />
            关联已有
          </button>
          <button type="button" className="ui-btn ui-btn-primary h-7 px-2.5 text-[12px]" disabled={busy} onClick={create}>
            {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <FilePlus2 className="h-3.5 w-3.5" />}
            新建笔记
          </button>
        </div>
      </div>
      {linking && (
        <div className="ui-card mb-3 p-2.5">
          <div className="relative">
            <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-soft" />
            <input
              autoFocus
              value={searchQ}
              onChange={(e) => setSearchQ(e.target.value)}
              onKeyDown={(e) => e.key === 'Escape' && setLinking(false)}
              placeholder="搜索已有笔记标题…"
              className="ui-input h-8 w-full pl-8 pr-8 text-[12.5px]"
            />
            {searching ? (
              <Loader2 className="absolute right-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 animate-spin text-muted" />
            ) : (
              <button
                type="button"
                aria-label="关闭搜索"
                onClick={() => setLinking(false)}
                className="ui-icon-btn absolute right-1 top-1/2 h-6 w-6 -translate-y-1/2"
              >
                <X className="h-3.5 w-3.5" />
              </button>
            )}
          </div>
          <div className="mt-1.5 max-h-48 overflow-y-auto">
            {candidates === null ? (
              <div className="py-3 text-center text-[12px] text-muted">加载笔记列表…</div>
            ) : candidates.length === 0 ? (
              <div className="py-3 text-center text-[12px] text-muted">没有匹配的笔记</div>
            ) : (
              candidates.slice(0, 15).map((n) => {
                const already = linkedIds.has(n.id)
                return (
                  <button
                    key={n.id}
                    type="button"
                    disabled={already || busy}
                    onClick={() => linkExisting(n.id)}
                    className="flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left text-[12.5px] hover:bg-surface-strong disabled:opacity-50"
                  >
                    {n.locked && <Lock className="h-3 w-3 shrink-0 text-muted" />}
                    <span className="min-w-0 flex-1 truncate text-ink">{n.title || '无标题'}</span>
                    <span className="shrink-0 text-[11px] text-muted-soft">
                      {already ? '已关联' : new Date(n.updated_at).toLocaleDateString('zh-CN')}
                    </span>
                  </button>
                )
              })
            )}
          </div>
        </div>
      )}
      {notes && notes.length === 0 ? (
        <div className="flex flex-col items-center gap-1 py-8 text-center text-[13px] text-muted">
          <NotebookPen className="h-5 w-5 text-muted-soft" />
          还没有关于它的笔记
        </div>
      ) : (
        <div className="ui-card divide-y divide-hairline-soft overflow-hidden p-0">
          {notes?.map((n) => (
            <div key={n.id} className="group flex items-start gap-3 px-3 py-2.5 hover:bg-surface-strong/50">
              <button
                type="button"
                className="min-w-0 flex-1 text-left"
                onClick={() => {
                  onLeave()
                  openNote(n.id)
                }}
              >
                <div className="flex items-center gap-1.5 text-[13px] text-ink">
                  {n.locked && <Lock className="h-3 w-3 text-muted" />}
                  <span className="truncate">{n.title || '无标题'}</span>
                </div>
                {n.excerpt && <div className="mt-0.5 line-clamp-2 text-[12px] text-muted">{n.excerpt}</div>}
                <div className="mt-1 text-[11px] text-muted-soft">更新于 {new Date(n.updated_at).toLocaleString('zh-CN', { hour12: false })}</div>
              </button>
              <button
                type="button"
                title="取消关联（笔记本身保留）"
                className="ui-icon-btn h-7 w-7 opacity-100 sm:opacity-0 sm:group-hover:opacity-100"
                onClick={() => marketApi.unlinkNote(target, n.id).then(load, (e) => notify(e.message, true))}
              >
                <Link2Off className="h-3.5 w-3.5" />
              </button>
            </div>
          ))}
        </div>
      )}
    </SectionState>
  )
}

// ---------------------------------------------------------------- alerts

const KIND_OPTIONS: { value: AlertKind; label: string; perpOnly?: boolean }[] = [
  { value: 'price_above', label: '价格高于' },
  { value: 'price_below', label: '价格低于' },
  { value: 'pct_up', label: '涨幅达到 +%' },
  { value: 'pct_down', label: '跌幅达到 −%' },
  { value: 'pct_above', label: '涨跌幅超过 ±%' },
  { value: 'funding', label: '资金费率超过 ±%', perpOnly: true },
]

const COOLDOWN_OPTIONS: { value: number; label: string }[] = [
  { value: 0, label: '一次性' },
  { value: 60, label: '重复 · 每小时' },
  { value: 240, label: '重复 · 每 4 小时' },
  { value: 1440, label: '重复 · 每天' },
]

export function AlertRow({ a, showName, onOpen }: { a: MarketAlert; showName?: boolean; onOpen?: () => void }) {
  const { notify } = useShell()
  const [editing, setEditing] = useState(false)
  const [kind, setKind] = useState<AlertKind>(a.kind)
  const [value, setValue] = useState(String(a.value))
  const [note, setNote] = useState(a.note || '')
  const [cooldown, setCooldown] = useState(a.cooldown_min || 0)
  const [busy, setBusy] = useState(false)

  const isPerp = a.ref.includes(':perp:')
  const options = KIND_OPTIONS.filter((o) => !o.perpOnly || isPerp)

  const startEdit = () => {
    setKind(a.kind)
    setValue(String(a.value))
    setNote(a.note || '')
    setCooldown(a.cooldown_min || 0)
    setEditing(true)
  }

  const saveEdit = async (e: React.FormEvent) => {
    e.preventDefault()
    const v = Number(value)
    if (!(v > 0)) {
      notify('请输入大于 0 的数值', true)
      return
    }
    setBusy(true)
    try {
      await marketApi.updateAlert(a.id, { kind, value: v, note, enabled: true, cooldown_min: cooldown })
      setEditing(false)
      notify('已更新提醒')
    } catch (err: any) {
      notify('更新失败：' + err.message, true)
    } finally {
      setBusy(false)
    }
  }

  const toggle = () =>
    marketApi
      .updateAlert(a.id, { kind: a.kind, value: a.value, note: a.note, enabled: !a.enabled, cooldown_min: a.cooldown_min || 0 })
      .catch((e) => notify(e.message, true))

  if (editing) {
    return (
      <form onSubmit={saveEdit} className="flex flex-wrap items-center gap-2 bg-surface-strong/30 px-3 py-2.5">
        <select className="ui-input h-7 w-auto text-[12px]" value={kind} onChange={(e) => setKind(e.target.value as AlertKind)} aria-label="提醒条件">
          {options.map((o) => (
            <option key={o.value} value={o.value}>
              {o.label}
            </option>
          ))}
        </select>
        <input className="ui-input h-7 w-28 font-mono text-[12px]" inputMode="decimal" value={value} onChange={(e) => setValue(e.target.value)} aria-label="阈值" />
        <select
          className="ui-input h-7 w-auto text-[12px]"
          value={cooldown}
          onChange={(e) => setCooldown(Number(e.target.value))}
          aria-label="触发频率"
        >
          {COOLDOWN_OPTIONS.map((o) => (
            <option key={o.value} value={o.value}>
              {o.label}
            </option>
          ))}
        </select>
        <input
          className="ui-input h-7 min-w-[100px] flex-1 text-[12px]"
          placeholder="备注（可选）"
          value={note}
          maxLength={200}
          onChange={(e) => setNote(e.target.value)}
        />
        <button type="submit" disabled={busy} className="ui-btn ui-btn-primary h-7 px-2.5 text-[12px]">
          {busy ? <Loader2 className="h-3 w-3 animate-spin" /> : <Check className="h-3.5 w-3.5" />}
          保存
        </button>
        <button type="button" disabled={busy} className="ui-btn ui-btn-ghost h-7 px-2 text-[12px]" onClick={() => setEditing(false)}>
          取消
        </button>
      </form>
    )
  }

  return (
    <div className={`group flex flex-wrap items-center gap-2.5 px-3 py-2.5 sm:flex-nowrap sm:gap-3 ${a.enabled ? '' : 'opacity-70'}`}>
      {a.enabled ? <Bell className="h-4 w-4 shrink-0 text-tone-warn" /> : <BellOff className="h-4 w-4 shrink-0 text-muted-soft" />}
      <div className="min-w-0 flex-1 basis-[180px]">
        <div className="flex flex-wrap items-center gap-x-2 gap-y-0.5 text-[13px]">
          {showName && (
            <button type="button" className="font-medium text-ink hover:text-primary" onClick={onOpen}>
              {a.name}
            </button>
          )}
          <span className="text-body">{alertText(a)}</span>
          {a.cooldown_min ? (
            <span className="rounded bg-primary-soft px-1.5 text-[10.5px] leading-[16px] text-primary-ink">{cooldownLabel(a.cooldown_min)}</span>
          ) : null}
          {a.note && <span className="truncate text-[12px] text-muted">· {a.note}</span>}
        </div>
        <div className="mt-0.5 text-[11px] text-muted-soft">
          {a.triggered_at
            ? `上次于 ${new Date(a.triggered_at).toLocaleString('zh-CN', { hour12: false })} 触发${a.triggered_price ? `（${a.triggered_price.toLocaleString('en-US', { maximumFractionDigits: 8 })}）` : ''}${a.enabled ? (a.cooldown_min ? ` · ${cooldownLabel(a.cooldown_min)}重复` : ' · 已重新启用') : ''}`
            : a.enabled
              ? a.cooldown_min
                ? `等待触发 · 触发后冷却 ${cooldownLabel(a.cooldown_min).replace(/^每\s*/, '')}`
                : '等待触发 · 触发一次后自动停用'
              : '已停用'}
        </div>
      </div>
      <button type="button" title="编辑" aria-label="编辑提醒" className="ui-icon-btn h-7 w-7" onClick={startEdit}>
        <Pencil className="h-3.5 w-3.5" />
      </button>
      <button type="button" className="ui-btn h-7 px-2.5 text-[12px]" onClick={toggle}>
        {a.enabled ? '停用' : '重新启用'}
      </button>
      <button type="button" title="删除" aria-label="删除提醒" className="ui-icon-btn h-7 w-7" onClick={() => marketApi.deleteAlert(a.id).catch((e) => notify(e.message, true))}>
        <Trash2 className="h-3.5 w-3.5" />
      </button>
    </div>
  )
}

export function AlertsPanel({ target, kind, q }: { target: string; kind: Kind; q: Quote | null }) {
  const { notify } = useShell()
  const { items, reload } = useAlerts(target)
  const [k, setK] = useState<AlertKind>('price_above')
  const [value, setValue] = useState('')
  const [cooldown, setCooldown] = useState(0)
  const [note, setNote] = useState('')
  const [busy, setBusy] = useState(false)
  const equity = isEquityRef(target)
  const options = KIND_OPTIONS.filter((o) => !o.perpOnly || kind === 'perp')

  // Pre-fill a sensible threshold: ±5 % from the current price, 5 %, 0.1 %.
  useEffect(() => {
    if (!q?.price) return
    if (k === 'price_above') setValue(String(+(q.price * 1.05).toPrecision(6)))
    else if (k === 'price_below') setValue(String(+(q.price * 0.95).toPrecision(6)))
    else if (k === 'pct_above' || k === 'pct_up' || k === 'pct_down') setValue('5')
    else setValue('0.1')
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [k, !!q?.price])

  const numVal = Number(value)
  const immediateWarn =
    q && q.price > 0 && numVal > 0
      ? (k === 'price_above' && q.price >= numVal) ||
        (k === 'price_below' && q.price <= numVal) ||
        (k === 'pct_up' && q.change_pct >= numVal) ||
        (k === 'pct_down' && q.change_pct <= -numVal) ||
        (k === 'pct_above' && Math.abs(q.change_pct) >= numVal)
      : false

  const submit = async (e: React.FormEvent) => {
    e.preventDefault()
    const v = Number(value)
    if (!(v > 0)) {
      notify('请输入大于 0 的数值', true)
      return
    }
    setBusy(true)
    try {
      await marketApi.createAlert({ ref: target, name: q?.name, kind: k, value: v, note, cooldown_min: cooldown })
      setNote('')
      reload()
      notify('已添加提醒')
    } catch (err: any) {
      notify('添加失败：' + err.message, true)
    } finally {
      setBusy(false)
    }
  }

  return (
    <div>
      <form onSubmit={submit} className="ui-card flex flex-wrap items-center gap-2 px-3 py-2.5">
        <select className="ui-input h-8 w-auto text-[13px]" value={k} onChange={(e) => setK(e.target.value as AlertKind)} aria-label="提醒条件">
          {options.map((o) => (
            <option key={o.value} value={o.value}>
              {o.label}
            </option>
          ))}
        </select>
        <input className="ui-input h-8 w-28 font-mono text-[13px]" inputMode="decimal" value={value} onChange={(e) => setValue(e.target.value)} aria-label="阈值" />
        <select
          className="ui-input h-8 w-auto text-[12.5px]"
          value={cooldown}
          onChange={(e) => setCooldown(Number(e.target.value))}
          aria-label="触发频率"
        >
          {COOLDOWN_OPTIONS.map((o) => (
            <option key={o.value} value={o.value}>
              {o.label}
            </option>
          ))}
        </select>
        <input className="ui-input h-8 min-w-[120px] flex-1 text-[13px]" placeholder="备注（可选）" value={note} maxLength={200} onChange={(e) => setNote(e.target.value)} />
        <button type="submit" className="ui-btn ui-btn-primary h-8 px-3 text-[13px]" disabled={busy}>
          {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Bell className="h-3.5 w-3.5" />}
          添加提醒
        </button>
      </form>
      {immediateWarn && (
        <div className="mt-1.5 flex items-center gap-1.5 text-[11.5px] text-tone-warn">
          <AlertTriangle className="h-3.5 w-3.5 shrink-0" />
          当前行情（{fmtPrice(q!, q!.price)} / {fmtPct(q!.change_pct)}）已满足该条件，添加后将在 15 秒内立即触发。
        </div>
      )}
      <div className="mt-1.5 text-[11px] text-muted-soft">
        每 15 秒检查一次{equity ? '（A/港股在交易时段，美股含盘前盘后）' : ''}。触发后写入通知中心、弹出浏览器通知与 Web Push 推送；价格提醒线同步显示在走势图上。
        {q?.price ? ` 当前 ${fmtPrice(q, q.price)}，${fmtPct(q.change_pct)}` : ''}
      </div>
      <div className="mt-3">
        {items && items.length === 0 ? (
          <div className="py-6 text-center text-[13px] text-muted">还没有提醒</div>
        ) : (
          <div className="ui-card divide-y divide-hairline-soft overflow-hidden p-0">
            {items?.map((a) => (
              <AlertRow key={a.id} a={a} />
            ))}
          </div>
        )}
      </div>
    </div>
  )
}

// ---------------------------------------------------------------- AI

/** 「AI 解读」: streams a short read of the day from quotes, flows, announcements and news. */
export function AIPanel({ target, q, period, onLeave }: { target: string; q?: Quote | null; period?: string; onLeave?: () => void }) {
  const { openPanelSettings, notify } = useShell()
  const [text, setText] = useState('')
  const [state, setState] = useState<'idle' | 'busy' | 'done' | 'error'>('idle')
  const [error, setError] = useState('')
  const [needsKey, setNeedsKey] = useState(false)
  const [model, setModel] = useState('')
  const [savingNote, setSavingNote] = useState(false)
  const abort = useRef<AbortController | null>(null)

  const run = useCallback(
    async (force: boolean) => {
      abort.current?.abort()
      const ac = new AbortController()
      abort.current = ac
      setText('')
      setError('')
      setNeedsKey(false)
      setState('busy')
      let acc = ''
      try {
        const r = await streamSSE(
          `/api/market/ai?ref=${encodeURIComponent(target)}${force ? '&force=1' : ''}`,
          undefined,
          (d) => {
            acc += d
            setText(acc)
          },
          ac.signal,
        )
        setModel(r.model)
        setState('done')
      } catch (e: any) {
        if (e.name === 'AbortError') return
        setError(e.message)
        setNeedsKey(e.status === 412)
        setState('error')
      }
    },
    [target],
  )
  useEffect(() => () => abort.current?.abort(), [])

  const saveAsNote = async () => {
    if (!text.trim()) return
    setSavingNote(true)
    try {
      const today = new Date().toLocaleDateString('sv-SE')
      const baseName = q?.name || target.split(':').pop() || target
      const title = `${baseName} AI 解读 ${today}`
      const md = `## AI 解读（${today}）\n\n${text.trim()}`
      const r = await marketApi.newNote({
        ref: target,
        title,
        markdown: md,
        name: q?.name,
        code: q && isEquityRef(q.ref) ? q.code : undefined,
        period,
      })
      notify('已保存为关联笔记')
      onLeave?.()
      openNote(r.note_id)
    } catch (e: any) {
      notify('保存笔记失败：' + e.message, true)
    } finally {
      setSavingNote(false)
    }
  }

  if (state === 'idle')
    return (
      <div className="flex flex-col items-center gap-3 py-8 text-center">
        <Sparkles className="h-6 w-6 text-primary" />
        <div className="max-w-md text-[13px] text-muted">读取今天的走势、资金、公告和资讯，总结发生了什么。只在你点击时调用模型，结果本地缓存 2 小时。</div>
        <button type="button" className="ui-btn ui-btn-primary h-8 px-3 text-[13px]" onClick={() => run(false)}>
          <Sparkles className="h-3.5 w-3.5" />
          生成解读
        </button>
      </div>
    )
  return (
    <div>
      {error ? (
        <div className="flex flex-col items-center gap-2 py-8 text-center text-[13px]">
          <span className="text-tone-error">{needsKey ? '还没有配置 AI 模型，请前往全局「面板设置 → AI 模型」填写 API Key 后即可使用。' : `生成失败：${error}`}</span>
          {needsKey ? (
            <button type="button" className="ui-btn ui-btn-primary h-7 px-2.5 text-[12px]" onClick={() => openPanelSettings('ai')}>
              前往配置 AI 模型
              <ArrowUpRight className="h-3.5 w-3.5" />
            </button>
          ) : (
            <button type="button" className="ui-btn h-7 px-2.5 text-[12px]" onClick={() => run(true)}>
              <RefreshCw className="h-3.5 w-3.5" />
              重试
            </button>
          )}
        </div>
      ) : (
        <>
          <div className="note-prose text-[13px]" dangerouslySetInnerHTML={{ __html: renderMarkdown(text || '') }} />
          {state === 'busy' && <Loader2 className="mt-2 h-4 w-4 animate-spin text-muted" />}
          {state === 'done' && (
            <div className="mt-3 flex flex-wrap items-center justify-between gap-2 border-t border-hairline-soft pt-2 text-[11px] text-muted-soft">
              <span>由 {model || 'AI'} 生成 · 仅供参考，不构成投资建议</span>
              <div className="flex items-center gap-3">
                <button
                  type="button"
                  disabled={savingNote}
                  className="inline-flex items-center gap-1 text-primary hover:underline disabled:opacity-50"
                  onClick={saveAsNote}
                >
                  {savingNote ? <Loader2 className="h-3 w-3 animate-spin" /> : <FilePlus2 className="h-3 w-3" />}
                  保存为关联笔记
                </button>
                <button type="button" className="inline-flex items-center gap-1 text-primary hover:underline" onClick={() => run(true)}>
                  <RefreshCw className="h-3 w-3" />
                  重新生成
                </button>
              </div>
            </div>
          )}
        </>
      )}
    </div>
  )
}

// ---------------------------------------------------------------- corporate dates

const EVENT_LABEL: Record<CorpEvent['kind'], string> = { report: '财报', record: '登记', exdiv: '除权' }

/** Recent and upcoming 财报 / 分红 dates (also on the 日程 calendar). */
export function CorpEvents({ target }: { target: string }) {
  const { data, error, loading, reload } = useDetail<{ items: CorpEvent[] }>('events', target)
  const today = new Date().toLocaleDateString('sv-SE', { timeZone: 'Asia/Shanghai' })
  const items = data?.items || []
  return (
    <div className="mt-5">
      <div className="mb-2 flex items-center justify-between">
        <h3 className="flex items-center gap-1 text-[12px] font-medium text-muted">
          <CalendarDays className="h-3.5 w-3.5" />
          财报与分红日期
        </h3>
        <a href="#schedule/month" className="text-[11px] text-primary hover:underline">
          在日程中查看
        </a>
      </div>
      <SectionState loading={loading && !data} error={error} onRetry={reload} empty={!data}>
        {items.length === 0 ? (
          <div className="py-3 text-[12px] text-muted">没有近期日期</div>
        ) : (
          <div className="grid gap-x-6 gap-y-1 @[620px]:grid-cols-2">
            {items.map((e) => {
              const future = e.date >= today
              return (
                <div key={e.kind + e.date} className={`flex items-center gap-2 text-[12px] ${future ? '' : 'opacity-60'}`}>
                  <span className="w-[76px] shrink-0 font-mono tabular-nums text-body">{e.date}</span>
                  <span className={`shrink-0 rounded px-1 text-[10.5px] leading-[16px] ${e.kind === 'report' ? 'bg-tone-info-soft text-tone-info' : 'bg-tone-warn-soft text-tone-warn'}`}>
                    {EVENT_LABEL[e.kind]}
                  </span>
                  <span className="min-w-0 truncate text-ink" title={`${e.title}${e.detail ? ' · ' + e.detail : ''}`}>
                    {e.title.replace(`${e.name} `, '')}
                    {e.detail && <span className="text-muted"> · {e.detail}</span>}
                  </span>
                </div>
              )
            })}
          </div>
        )}
      </SectionState>
    </div>
  )
}
