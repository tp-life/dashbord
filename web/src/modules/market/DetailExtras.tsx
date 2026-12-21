import { useCallback, useEffect, useRef, useState } from 'react'
import { ArrowUpRight, Bell, BellOff, CalendarDays, FilePlus2, Link2Off, Loader2, Lock, NotebookPen, RefreshCw, Sparkles, Trash2 } from 'lucide-react'
import { useShell } from '../../shell/context'
import { useLiveEvent } from '../../shell/live'
import { streamSSE } from '../ai/api'
import { renderMarkdown } from '@workbench-modules/notes/markdown'
import { openNote } from '@workbench-modules/notes/api'
import { alertText, fmtPct, fmtPrice, isEquityRef, marketApi, useAlerts, type AlertKind, type CorpEvent, type Kind, type LinkedNote, type MarketAlert, type Quote } from './api'
import { SectionState, useDetail } from './DetailSections'

// ---------------------------------------------------------------- notes

/** Notes linked to the instrument; "新建笔记" embeds its live price and trend chart and opens it. */
export function NotesPanel({ target, q, period, onLeave }: { target: string; q: Quote | null; period?: string; onLeave: () => void }) {
  const { notify } = useShell()
  const [notes, setNotes] = useState<LinkedNote[] | null>(null)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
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
      <div className="mb-3 flex items-center justify-between gap-2">
        <span className="text-[12px] text-muted">新建笔记将自动插入当前资产的走势图与实时价格；笔记保存在「笔记」模块里。</span>
        <button type="button" className="ui-btn h-7 shrink-0 px-2.5 text-[12px]" disabled={busy} onClick={create}>
          {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <FilePlus2 className="h-3.5 w-3.5" />}
          新建笔记
        </button>
      </div>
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
  { value: 'pct_above', label: '涨跌幅超过 ±%' },
  { value: 'funding', label: '资金费率超过 ±%', perpOnly: true },
]

export function AlertRow({ a, showName, onOpen }: { a: MarketAlert; showName?: boolean; onOpen?: () => void }) {
  const { notify } = useShell()
  const toggle = () => marketApi.updateAlert(a.id, { kind: a.kind, value: a.value, note: a.note, enabled: !a.enabled }).catch((e) => notify(e.message, true))
  return (
    <div className={`group flex flex-wrap items-center gap-2.5 px-3 py-2.5 sm:flex-nowrap sm:gap-3 ${a.enabled ? '' : 'opacity-70'}`}>
      {a.enabled ? <Bell className="h-4 w-4 shrink-0 text-tone-warn" /> : <BellOff className="h-4 w-4 shrink-0 text-muted-soft" />}
      <div className="min-w-0 flex-1 basis-[180px]">
        <div className="flex flex-wrap items-center gap-x-2 text-[13px]">
          {showName && (
            <button type="button" className="font-medium text-ink hover:text-primary" onClick={onOpen}>
              {a.name}
            </button>
          )}
          <span className="text-body">{alertText(a)}</span>
          {a.note && <span className="truncate text-[12px] text-muted">· {a.note}</span>}
        </div>
        <div className="mt-0.5 text-[11px] text-muted-soft">
          {a.triggered_at
            ? `已于 ${new Date(a.triggered_at).toLocaleString('zh-CN', { hour12: false })} 触发${a.triggered_price ? `（${a.triggered_price.toLocaleString('en-US', { maximumFractionDigits: 8 })}）` : ''}${a.enabled ? '，已重新启用' : ''}`
            : a.enabled
              ? '等待触发 · 触发一次后自动停用'
              : '已停用'}
        </div>
      </div>
      <button type="button" className="ui-btn h-7 px-2.5 text-[12px]" onClick={toggle}>
        {a.enabled ? '停用' : '重新启用'}
      </button>
      <button type="button" title="删除" className="ui-icon-btn h-7 w-7" onClick={() => marketApi.deleteAlert(a.id).catch((e) => notify(e.message, true))}>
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
  const [note, setNote] = useState('')
  const [busy, setBusy] = useState(false)
  const equity = isEquityRef(target)
  const options = KIND_OPTIONS.filter((o) => !o.perpOnly || kind === 'perp')

  // Pre-fill a sensible threshold: ±5 % from the current price, 5 %, 0.1 %.
  useEffect(() => {
    if (!q?.price) return
    if (k === 'price_above') setValue(String(+(q.price * 1.05).toPrecision(6)))
    else if (k === 'price_below') setValue(String(+(q.price * 0.95).toPrecision(6)))
    else if (k === 'pct_above') setValue('5')
    else setValue('0.1')
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [k, !!q?.price])

  const submit = async (e: React.FormEvent) => {
    e.preventDefault()
    const v = Number(value)
    if (!(v > 0)) {
      notify('请输入大于 0 的数值', true)
      return
    }
    setBusy(true)
    try {
      await marketApi.createAlert({ ref: target, name: q?.name, kind: k, value: v, note })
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
        <input className="ui-input h-8 w-32 font-mono text-[13px]" inputMode="decimal" value={value} onChange={(e) => setValue(e.target.value)} aria-label="阈值" />
        <input className="ui-input h-8 min-w-[120px] flex-1 text-[13px]" placeholder="备注（可选）" value={note} maxLength={200} onChange={(e) => setNote(e.target.value)} />
        <button type="submit" className="ui-btn ui-btn-primary h-8 px-3 text-[13px]" disabled={busy}>
          {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Bell className="h-3.5 w-3.5" />}
          添加提醒
        </button>
      </form>
      <div className="mt-1.5 text-[11px] text-muted-soft">
        每 15 秒检查一次{equity ? '，股票只在交易时段检查' : ''}。触发后在通知中心和浏览器通知里提醒，并自动停用。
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
export function AIPanel({ target }: { target: string }) {
  const { openPanelSettings } = useShell()
  const [text, setText] = useState('')
  const [state, setState] = useState<'idle' | 'busy' | 'done' | 'error'>('idle')
  const [error, setError] = useState('')
  const [needsKey, setNeedsKey] = useState(false)
  const [model, setModel] = useState('')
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

  if (state === 'idle')
    return (
      <div className="flex flex-col items-center gap-3 py-8 text-center">
        <Sparkles className="h-6 w-6 text-primary" />
        <div className="max-w-md text-[13px] text-muted">读取今天的走势、资金、公告和资讯，总结发生了什么。只在你点击时调用模型，结果保留 2 小时。</div>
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
              <button type="button" className="inline-flex items-center gap-1 text-primary hover:underline" onClick={() => run(true)}>
                <RefreshCw className="h-3 w-3" />
                重新生成
              </button>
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
