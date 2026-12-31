import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { authLostEvent } from '@workbench/shell'
import {
  AlertOctagon,
  CheckCircle2,
  ChevronDown,
  ChevronLeft,
  ChevronRight,
  ExternalLink,
  Flame,
  Loader2,
  Pause,
  Play,
  Plus,
  RotateCcw,
  ShieldAlert,
  Trash2,
} from 'lucide-react'
import { Dialog, EmptyState, Field, Notice, Pill, Segmented, Tag, Widget, useFeatures, useLiveEvent, useShell, type Tone } from './runtime'
import { LEVEL_META, WARNING_SCENES, warningsApi, type Warning, type WarningLevel, type WarningStatus } from './api'

const EVENT_LABEL: Record<string, string> = {
  relapse: '又犯了',
  resolve: '已解除',
  reopen: '重新启用',
  pause: '暂停',
  resume: '恢复',
}

const LEVEL_TONE: Record<WarningLevel, Tone> = {
  critical: 'error',
  warning: 'warn',
  notice: 'neutral',
}

const LEVEL_BAR: Record<WarningLevel, string> = {
  critical: 'before:bg-tone-error-bright',
  warning: 'before:bg-tone-warn-bright',
  notice: 'before:bg-hairline-strong',
}

function fmtDate(iso?: string): string {
  if (!iso) return ''
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return iso
  return d.toLocaleString('zh-CN', { month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hour12: false })
}

// ---------------------------------------------------------------- Shared dialogs

export function WarningEditorModal({
  initial,
  sourceNoteId,
  defaultText,
  onClose,
  onSaved,
}: {
  initial?: Warning
  sourceNoteId?: string
  defaultText?: string
  onClose: () => void
  onSaved: (w: Warning) => void
}) {
  const { notify } = useShell()
  const { enabled } = useFeatures()

  const [text, setText] = useState(initial?.text || defaultText || '')
  const [detail, setDetail] = useState(initial?.detail || '')
  const [level, setLevel] = useState<WarningLevel>(initial?.level || 'warning')
  const [scenes, setScenes] = useState<string[]>(initial?.scenes || [])
  const [saving, setSaving] = useState(false)

  const toggleScene = (id: string) => {
    setScenes((prev) => (prev.includes(id) ? prev.filter((x) => x !== id) : [...prev, id]))
  }

  const submit = async () => {
    if (!text.trim()) return
    setSaving(true)
    try {
      const saved = initial
        ? await warningsApi.patch(initial.id, { text: text.trim(), detail, level, scenes })
        : await warningsApi.create({
            text: text.trim(),
            detail,
            level,
            scenes,
            source_kind: sourceNoteId ? 'note' : 'manual',
            source_note_id: sourceNoteId,
          })
      notify(initial ? '已更新警示' : '已添加警示')
      onSaved(saved)
      onClose()
    } catch (err: any) {
      notify(`保存失败：${err.message}`, true)
    } finally {
      setSaving(false)
    }
  }

  return (
    <Dialog
      title={initial ? '编辑警示' : '新建自我警示'}
      description="把踩过的坑提炼成一句提醒，按级别展示在工作台或危险操作确认框中。"
      onClose={onClose}
      footer={
        <>
          <button type="button" onClick={onClose} className="ui-btn">
            取消
          </button>
          <button type="button" disabled={saving || !text.trim()} onClick={submit} className="ui-btn ui-btn-primary">
            {saving && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
            保存
          </button>
        </>
      }
    >
      <Field label="一句话警示（≤ 200 字）">
        <input
          autoFocus
          required
          maxLength={200}
          value={text}
          onChange={(e) => setText(e.target.value)}
          placeholder="例如：上线前必须先跑数据库迁移并核对回滚脚本"
          className="ui-input"
        />
      </Field>

      <div>
        <span className="ui-label">严重级别</span>
        <div className="grid grid-cols-3 gap-2">
          {(
            [
              ['critical', '严重', '首页顶部常驻横幅'],
              ['warning', '警示', '工作台警示组件'],
              ['notice', '提醒', '折叠显示在下方'],
            ] as const
          ).map(([lv, label, hint]) => (
            <button
              key={lv}
              type="button"
              onClick={() => setLevel(lv)}
              className={`rounded-lg border p-2.5 text-left transition-colors ${
                level === lv ? 'border-primary bg-primary-soft/55' : 'border-hairline bg-surface hover:border-hairline-strong'
              }`}
            >
              <div className={`text-[13px] font-medium ${level === lv ? 'text-primary-ink' : 'text-ink'}`}>{label}</div>
              <div className="mt-0.5 text-[11px] text-muted">{hint}</div>
            </button>
          ))}
        </div>
      </div>

      <div>
        <span className="ui-label">场景触发提醒（可选）</span>
        <div className="flex flex-wrap gap-1.5">
          {WARNING_SCENES.map((sc) => {
            const disabled = Boolean(sc.feature && !enabled(sc.feature))
            const on = scenes.includes(sc.id)
            return (
              <button
                key={sc.id}
                type="button"
                disabled={disabled}
                title={disabled ? `${sc.desc}（所属模块已停用）` : sc.desc}
                onClick={() => toggleScene(sc.id)}
                className={`rounded-md border px-2.5 py-1 text-[12px] transition-colors ${
                  disabled
                    ? 'cursor-not-allowed border-hairline-soft bg-surface-sunken text-muted-soft opacity-55'
                    : on
                      ? 'border-primary/50 bg-primary-soft font-medium text-primary-ink'
                      : 'border-hairline bg-surface text-body hover:border-hairline-strong'
                }`}
              >
                {sc.label}
              </button>
            )
          })}
        </div>
      </div>

      <Field label="当时发生了什么（可选，支持 Markdown）">
        <textarea
          rows={3}
          value={detail}
          onChange={(e) => setDetail(e.target.value)}
          placeholder="记录踩坑经过和根因，提醒自己为什么不能再犯…"
          className="ui-textarea"
        />
      </Field>
    </Dialog>
  )
}

export function WarningActionModal({
  warning,
  mode,
  onClose,
  onDone,
}: {
  warning: Warning
  mode: 'relapse' | 'resolve' | 'pause'
  onClose: () => void
  onDone: () => void
}) {
  const { notify } = useShell()
  const [note, setNote] = useState('')
  const [pauseDays, setPauseDays] = useState<number>(1)
  const [busy, setBusy] = useState(false)

  const submit = async () => {
    if (mode === 'resolve' && !note.trim()) return
    setBusy(true)
    try {
      await warningsApi.addEvent(warning.id, {
        kind: mode,
        note: note.trim(),
        pause_days: mode === 'pause' ? pauseDays : undefined,
      })
      notify(mode === 'relapse' ? '已记录一次再犯，坚持天数已重置' : mode === 'resolve' ? '已解除该警示' : '已暂停该警示')
      onDone()
      onClose()
    } catch (err: any) {
      notify(`操作失败：${err.message}`, true)
    } finally {
      setBusy(false)
    }
  }

  return (
    <Dialog
      title={mode === 'relapse' ? '记录「我又犯了」' : mode === 'resolve' ? '解除警示 · 写下反思' : '暂停显示此警示'}
      onClose={onClose}
      footer={
        <>
          <button type="button" onClick={onClose} className="ui-btn">
            取消
          </button>
          <button type="button" disabled={busy || (mode === 'resolve' && !note.trim())} onClick={submit} className="ui-btn ui-btn-primary">
            {busy && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
            确认
          </button>
        </>
      }
    >
      <div className="rounded-lg border border-hairline-soft bg-surface px-3.5 py-2.5 text-[13px] font-medium text-ink">{warning.text}</div>

      {mode === 'pause' ? (
        <div>
          <span className="ui-label">暂停时长</span>
          <Segmented
            value={String(pauseDays)}
            onChange={(v) => setPauseDays(Number(v))}
            options={[
              { value: '1', label: '暂停 1 天' },
              { value: '7', label: '暂停 7 天' },
              { value: '0', label: '直到手动恢复' },
            ]}
          />
        </div>
      ) : (
        <Field label={mode === 'resolve' ? '我是怎么改掉的？（必填）' : '发生了什么？（可选）'}>
          <textarea
            autoFocus
            required={mode === 'resolve'}
            rows={3}
            value={note}
            onChange={(e) => setNote(e.target.value)}
            placeholder={mode === 'resolve' ? '例如：已经写成自动化检查脚本并加入发布门禁，连续 60 天未再发生' : '简短记一下原因和触发条件…'}
            className="ui-textarea"
          />
        </Field>
      )}
    </Dialog>
  )
}

function WarningDetailModal({ warning, onClose, onReload }: { warning: Warning; onClose: () => void; onReload: () => void }) {
  const { notify } = useShell()
  const [editing, setEditing] = useState(false)
  const [action, setAction] = useState<'relapse' | 'resolve' | 'pause' | null>(null)

  const lm = LEVEL_META[warning.level]
  return (
    <>
      <Dialog
        wide
        title={warning.text}
        description={
          <span className="mt-1 flex flex-wrap items-center gap-2">
            <Pill tone={LEVEL_TONE[warning.level]} dot>
              {lm.label}
            </Pill>
            <span>
              坚持 {warning.streak_days} 天未犯 · 再犯 {warning.relapse_count} 次
            </span>
            {warning.status === 'resolved' && <Pill tone="ok">已解除</Pill>}
            {warning.status === 'paused' && <Pill tone="neutral">已暂停</Pill>}
          </span>
        }
        onClose={onClose}
        footer={
          <div className="flex w-full flex-wrap items-center justify-between gap-2">
            <button type="button" onClick={() => setEditing(true)} className="ui-btn ui-btn-sm">
              编辑
            </button>
            <div className="flex items-center gap-1.5">
              {warning.status === 'active' && (
                <>
                  <button type="button" onClick={() => setAction('relapse')} className="ui-btn ui-btn-sm text-tone-error">
                    <Flame className="h-3.5 w-3.5" /> 我又犯了
                  </button>
                  <button type="button" onClick={() => setAction('pause')} className="ui-btn ui-btn-sm">
                    <Pause className="h-3.5 w-3.5" /> 暂停
                  </button>
                  <button type="button" onClick={() => setAction('resolve')} className="ui-btn ui-btn-primary ui-btn-sm">
                    <CheckCircle2 className="h-3.5 w-3.5" /> 解除
                  </button>
                </>
              )}
              {warning.status === 'paused' && (
                <button
                  type="button"
                  onClick={async () => {
                    try {
                      await warningsApi.addEvent(warning.id, { kind: 'resume' })
                      notify('已恢复警示')
                      onReload()
                      onClose()
                    } catch (e: any) {
                      notify(e.message, true)
                    }
                  }}
                  className="ui-btn ui-btn-primary ui-btn-sm"
                >
                  <Play className="h-3.5 w-3.5" /> 恢复生效
                </button>
              )}
              {warning.status === 'resolved' && (
                <button
                  type="button"
                  onClick={async () => {
                    try {
                      await warningsApi.addEvent(warning.id, { kind: 'reopen' })
                      notify('已重新启用该警示')
                      onReload()
                      onClose()
                    } catch (e: any) {
                      notify(e.message, true)
                    }
                  }}
                  className="ui-btn ui-btn-sm"
                >
                  <RotateCcw className="h-3.5 w-3.5" /> 重新启用
                </button>
              )}
            </div>
          </div>
        }
      >
        {warning.detail && (
          <div>
            <div className="ui-eyebrow mb-1.5">当时发生了什么</div>
            <div className="whitespace-pre-wrap rounded-lg border border-hairline-soft bg-surface p-3.5 text-[13px] leading-relaxed text-body">
              {warning.detail}
            </div>
          </div>
        )}

        {warning.reflection && (
          <div>
            <div className="ui-eyebrow mb-1.5">解除反思</div>
            <Notice tone="ok">{warning.reflection}</Notice>
          </div>
        )}

        {warning.scenes.length > 0 && (
          <div>
            <div className="ui-eyebrow mb-1.5">绑定场景</div>
            <div className="flex flex-wrap gap-1.5">
              {warning.scenes.map((s) => (
                <Tag key={s}>{WARNING_SCENES.find((x) => x.id === s)?.label || s}</Tag>
              ))}
            </div>
          </div>
        )}

        {warning.source_note_id && (
          <div className="flex items-center justify-between rounded-lg border border-hairline-soft bg-surface px-3.5 py-2.5 text-[12px]">
            <span className="text-muted">来源：{warning.source_note_deleted ? '来源笔记已删除（已保留为独立警示）' : '关联笔记警示块'}</span>
            {!warning.source_note_deleted && (
              <a href={`#notes/${warning.source_note_id}`} onClick={onClose} className="inline-flex items-center gap-1 text-primary hover:underline">
                打开来源笔记 <ExternalLink className="h-3 w-3" />
              </a>
            )}
          </div>
        )}

        <div>
          <div className="ui-eyebrow mb-2">事件时间线</div>
          {!warning.events || warning.events.length === 0 ? (
            <div className="text-[12px] text-muted">创建于 {fmtDate(warning.created_at)}，尚无再犯或状态变更记录。</div>
          ) : (
            <div className="divide-y divide-hairline-soft overflow-hidden rounded-lg border border-hairline-soft bg-surface">
              {[...warning.events].reverse().map((ev) => (
                <div key={ev.id} className="flex items-start justify-between gap-2 px-3.5 py-2.5 text-[12px]">
                  <div>
                    <span className="font-medium text-ink">{EVENT_LABEL[ev.kind] || ev.kind}</span>
                    {ev.note && <span className="ml-2 text-body">{ev.note}</span>}
                  </div>
                  <span className="shrink-0 font-mono text-[11px] tabular-nums text-muted-soft">{fmtDate(ev.at)}</span>
                </div>
              ))}
            </div>
          )}
        </div>
      </Dialog>

      {editing && (
        <WarningEditorModal
          initial={warning}
          onClose={() => setEditing(false)}
          onSaved={() => {
            onReload()
            onClose()
          }}
        />
      )}
      {action && (
        <WarningActionModal
          warning={warning}
          mode={action}
          onClose={() => setAction(null)}
          onDone={() => {
            onReload()
            onClose()
          }}
        />
      )}
    </>
  )
}

function AllWarningsModal({ onClose, onReload }: { onClose: () => void; onReload: () => void }) {
  const { notify, confirm } = useShell()
  const [tab, setTab] = useState<WarningStatus>('active')
  const [items, setItems] = useState<Warning[]>([])
  const [loading, setLoading] = useState(true)
  const [creating, setCreating] = useState(false)
  const [detail, setDetail] = useState<Warning | null>(null)

  const load = useCallback(() => {
    setLoading(true)
    warningsApi
      .list({ status: tab })
      .then(setItems)
      .catch(() => setItems([]))
      .finally(() => setLoading(false))
  }, [tab])

  useEffect(() => {
    load()
  }, [load])

  const del = (w: Warning) => {
    if (w.source_kind === 'note' && !w.source_note_deleted) {
      notify('来自笔记的警示请到对应笔记中删除警示块，或在首页点击「解除」', true)
      return
    }
    confirm({
      title: '彻底删除这条警示？',
      description: `将删除「${w.text}」及其所有历史记录，此操作会同步到其他设备。`,
      confirmLabel: '删除',
      danger: true,
      onConfirm: async () => {
        try {
          await warningsApi.remove(w.id)
          notify('已删除警示')
          load()
          onReload()
        } catch (e: any) {
          notify(`删除失败：${e.message}`, true)
        }
      },
    })
  }

  return (
    <>
      <Dialog wide title="全部自我警示" description="按状态查看生效中、已暂停与已解除的历史自我警示。" onClose={onClose}>
        <div className="flex flex-wrap items-center justify-between gap-2">
          <Segmented
            value={tab}
            onChange={setTab}
            options={[
              { value: 'active', label: '生效中' },
              { value: 'paused', label: '已暂停' },
              { value: 'resolved', label: '已解除' },
            ]}
          />
          <button type="button" onClick={() => setCreating(true)} className="ui-btn ui-btn-primary ui-btn-sm">
            <Plus className="h-3.5 w-3.5" /> 新建警示
          </button>
        </div>

        {loading ? (
          <div className="space-y-2">
            <div className="ui-skeleton h-14 rounded-lg" />
            <div className="ui-skeleton h-14 rounded-lg" />
          </div>
        ) : items.length === 0 ? (
          <EmptyState
            icon={ShieldAlert}
            title="该分类下暂无警示"
            description="把踩过的坑写成一条自我提醒，在相关场景下自动提示。"
            action={
              <button type="button" onClick={() => setCreating(true)} className="ui-btn ui-btn-primary">
                <Plus className="h-3.5 w-3.5" /> 新建警示
              </button>
            }
          />
        ) : (
          <div className="divide-y divide-hairline-soft overflow-hidden rounded-xl border border-hairline-soft bg-surface">
            {items.map((w) => {
              const lm = LEVEL_META[w.level]
              return (
                <div key={w.id} className="ui-row-hover flex items-start justify-between gap-3 px-4 py-3">
                  <button type="button" onClick={() => setDetail(w)} className="min-w-0 flex-1 text-left">
                    <div className="flex flex-wrap items-center gap-2">
                      <Pill tone={LEVEL_TONE[w.level]}>{lm.label}</Pill>
                      <span className="text-[13px] font-medium text-ink hover:text-primary">{w.text}</span>
                    </div>
                    <div className="mt-1 text-[12px] text-muted">
                      坚持 {w.streak_days} 天未犯 · 再犯 {w.relapse_count} 次
                      {w.reflection ? ` · 反思：${w.reflection}` : ''}
                    </div>
                  </button>
                  <div className="flex shrink-0 items-center gap-1.5">
                    {w.source_kind === 'note' && !w.source_note_deleted ? (
                      <a href={`#notes/${w.source_note_id}`} onClick={onClose} title="来自笔记的警示请到笔记中删除警示块" className="ui-btn ui-btn-sm">
                        <ExternalLink className="h-3 w-3" /> 来源笔记
                      </a>
                    ) : (
                      <button type="button" onClick={() => del(w)} className="ui-icon-btn h-7 w-7 hover:text-tone-error" aria-label="删除" title="删除">
                        <Trash2 className="h-3.5 w-3.5" />
                      </button>
                    )}
                  </div>
                </div>
              )
            })}
          </div>
        )}
      </Dialog>

      {creating && (
        <WarningEditorModal
          onClose={() => setCreating(false)}
          onSaved={() => {
            load()
            onReload()
          }}
        />
      )}
      {detail && (
        <WarningDetailModal
          warning={detail}
          onClose={() => setDetail(null)}
          onReload={() => {
            load()
            onReload()
          }}
        />
      )}
    </>
  )
}

// ---------------------------------------------------------------- Shared active-warnings loader (dedupes Banner + Home Widget)

let warningsWidgetCache: { items: Warning[]; at: number } | null = null
let warningsInflight: Promise<Warning[]> | null = null
let warningsAuthBound = false
function ensureWarningsAuthReset() {
  if (warningsAuthBound || typeof window === 'undefined') return
  warningsAuthBound = true
  window.addEventListener(authLostEvent(), () => {
    warningsWidgetCache = null
    warningsInflight = null
  })
}

function fetchActiveWarnings(force = false): Promise<Warning[]> {
  ensureWarningsAuthReset()
  if (!force && warningsWidgetCache && Date.now() - warningsWidgetCache.at < 15_000) {
    return Promise.resolve(warningsWidgetCache.items)
  }
  if (!force && warningsInflight) {
    return warningsInflight
  }
  const p = warningsApi
    .list({ status: 'active' })
    .then((next) => {
      warningsWidgetCache = { items: next, at: Date.now() }
      return next
    })
    .finally(() => {
      if (warningsInflight === p) warningsInflight = null
    })
  warningsInflight = p
  return p
}

// ---------------------------------------------------------------- Home Critical Banner

export function CriticalWarningsBanner() {
  ensureWarningsAuthReset()
  const [items, setItems] = useState<Warning[]>(() => (warningsWidgetCache?.items || []).filter((w) => w.level === 'critical'))
  const [idx, setIdx] = useState(0)
  const [detail, setDetail] = useState<Warning | null>(null)
  const [relapsing, setRelapsing] = useState<Warning | null>(null)
  const hostRef = useRef<HTMLDivElement | null>(null)
  const abortRef = useRef<AbortController | null>(null)

  const load = useCallback((force = false) => {
    abortRef.current?.abort()
    const ctl = new AbortController()
    abortRef.current = ctl
    fetchActiveWarnings(force)
      .then((list) => {
        if (!ctl.signal.aborted) setItems(list.filter((w) => w.level === 'critical'))
      })
      .catch(() => {})
  }, [])

  useEffect(() => {
    load(false)
    return () => abortRef.current?.abort()
  }, [load])
  useLiveEvent((m) => {
    if (m.type === 'warnings.changed' || m.type === 'reset') {
      warningsWidgetCache = null
      // Skip background fetches while Home is detached inside HomeModule's off-screen portal.
      if (hostRef.current && !hostRef.current.isConnected) return
      load(true)
    }
  })

  useEffect(() => {
    if (items.length <= 1) return
    const t = setInterval(() => {
      if (document.hidden || (hostRef.current && !hostRef.current.isConnected)) return
      setIdx((i) => (i + 1) % items.length)
    }, 8000)
    return () => clearInterval(t)
  }, [items.length])

  if (items.length === 0) return <div ref={hostRef} hidden />
  const cur = items[idx % items.length]

  return (
    <>
      <div ref={hostRef} className="mb-4">
        <Notice
          tone="error"
          icon={AlertOctagon}
          action={
            <div className="flex shrink-0 items-center gap-1.5">
              <Tag mono>已坚持 {cur.streak_days} 天</Tag>
              <button type="button" onClick={() => setRelapsing(cur)} className="ui-btn ui-btn-sm text-tone-error">
                我又犯了
              </button>
              {items.length > 1 && (
                <div className="flex items-center gap-0.5 pl-1">
                  <button
                    type="button"
                    aria-label="上一条"
                    onClick={() => setIdx((i) => (i - 1 + items.length) % items.length)}
                    className="ui-icon-btn h-6 w-6"
                  >
                    <ChevronLeft className="h-3.5 w-3.5" />
                  </button>
                  <span className="font-mono text-[11px] tabular-nums text-muted">
                    {(idx % items.length) + 1}/{items.length}
                  </span>
                  <button type="button" aria-label="下一条" onClick={() => setIdx((i) => (i + 1) % items.length)} className="ui-icon-btn h-6 w-6">
                    <ChevronRight className="h-3.5 w-3.5" />
                  </button>
                </div>
              )}
            </div>
          }
        >
          <button type="button" onClick={() => setDetail(cur)} className="truncate text-left font-medium text-ink hover:text-primary hover:underline">
            {cur.text}
          </button>
        </Notice>
      </div>
      {detail && <WarningDetailModal warning={detail} onClose={() => setDetail(null)} onReload={() => load(true)} />}
      {relapsing && <WarningActionModal warning={relapsing} mode="relapse" onClose={() => setRelapsing(null)} onDone={() => load(true)} />}
    </>
  )
}

// ---------------------------------------------------------------- Home Widget

export function WarningsWidget({ active }: { active: boolean }) {
  ensureWarningsAuthReset()
  const [items, setItems] = useState<Warning[] | null>(() => warningsWidgetCache?.items ?? null)
  const [showNotice, setShowNotice] = useState(false)
  const [creating, setCreating] = useState(false)
  const [manageOpen, setManageOpen] = useState(false)
  const [detail, setDetail] = useState<Warning | null>(null)
  const [action, setAction] = useState<{ w: Warning; mode: 'relapse' | 'resolve' | 'pause' } | null>(null)
  const abortRef = useRef<AbortController | null>(null)

  const load = useCallback((force = false) => {
    if (!force && warningsWidgetCache && Date.now() - warningsWidgetCache.at < 15_000) {
      setItems(warningsWidgetCache.items)
      return
    }
    abortRef.current?.abort()
    const ctl = new AbortController()
    abortRef.current = ctl
    fetchActiveWarnings(force)
      .then((next) => {
        if (!ctl.signal.aborted) setItems(next)
      })
      .catch(() => {
        if (!ctl.signal.aborted) setItems((p) => p ?? [])
      })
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
    if (m.type === 'warnings.changed' || m.type === 'reset') {
      warningsWidgetCache = null
      if (active) load(true)
    }
  })

  const { mainItems, noticeItems } = useMemo(() => {
    const all = items || []
    return {
      mainItems: all.filter((w) => w.level === 'critical' || w.level === 'warning'),
      noticeItems: all.filter((w) => w.level === 'notice'),
    }
  }, [items])

  const renderRow = (w: Warning) => {
    const lm = LEVEL_META[w.level]
    return (
      <div
        key={w.id}
        className={`relative overflow-hidden rounded-lg border border-hairline-soft bg-surface py-2.5 pl-4 pr-3 before:absolute before:inset-y-0 before:left-0 before:w-[3px] ${LEVEL_BAR[w.level]}`}
      >
        <div className="flex items-start justify-between gap-2">
          <button type="button" onClick={() => setDetail(w)} className="min-w-0 flex-1 text-left">
            <div className="flex items-center gap-2">
              <Pill tone={LEVEL_TONE[w.level]}>{lm.label}</Pill>
              <span className="truncate text-[13px] font-medium text-ink hover:text-primary">{w.text}</span>
            </div>
            <div className="mt-1 text-[11px] text-muted">
              坚持 {w.streak_days} 天未犯{w.relapse_count > 0 ? ` · 再犯 ${w.relapse_count} 次` : ''}
            </div>
          </button>
          <div className="flex shrink-0 items-center gap-1">
            <button
              type="button"
              onClick={() => setAction({ w, mode: 'relapse' })}
              title="我又犯了"
              className="rounded-md px-1.5 py-1 text-[11px] text-tone-error hover:bg-surface-strong"
            >
              又犯了
            </button>
            <button
              type="button"
              onClick={() => setAction({ w, mode: 'resolve' })}
              title="解除（写反思）"
              className="rounded-md px-1.5 py-1 text-[11px] text-tone-ok hover:bg-surface-strong"
            >
              解除
            </button>
            <button
              type="button"
              aria-label="暂停"
              onClick={() => setAction({ w, mode: 'pause' })}
              title="暂停"
              className="ui-icon-btn h-6 w-6"
            >
              <Pause className="h-3 w-3" />
            </button>
          </div>
        </div>
      </div>
    )
  }

  return (
    <>
      <Widget
        title="自我警示"
        icon={ShieldAlert}
        iconTone="text-tone-warn bg-tone-warn-soft border-tone-warn-line"
        meta={items && <span className="font-mono text-[11px] font-normal tabular-nums text-muted">{items.length} 条生效</span>}
        actions={
          <>
            <button type="button" onClick={() => setManageOpen(true)} className="rounded-md px-1.5 py-0.5 text-[12px] text-muted hover:bg-surface-strong/75 hover:text-ink">
              全部警示
            </button>
            <button type="button" onClick={() => setCreating(true)} aria-label="新建警示" title="新建警示" className="ui-icon-btn h-7 w-7">
              <Plus className="h-3.5 w-3.5" />
            </button>
          </>
        }
      >
        <div className="flex-1 p-4">
          {items === null ? (
            <div className="space-y-2">
              <div className="ui-skeleton h-12 rounded-lg" />
              <div className="ui-skeleton h-12 rounded-lg" />
            </div>
          ) : items.length === 0 ? (
            <div className="py-6 text-center text-[12px] text-muted">还没有生效中的自我警示。把踩过的坑写在这里，时刻提醒自己。</div>
          ) : (
            <div className="space-y-2">
              {mainItems.map(renderRow)}
              {noticeItems.length > 0 && (
                <div className="pt-1">
                  <button
                    type="button"
                    onClick={() => setShowNotice((v) => !v)}
                    className="flex items-center gap-1 text-[12px] text-muted hover:text-ink"
                  >
                    <ChevronDown className={`h-3.5 w-3.5 transition-transform ${showNotice ? '' : '-rotate-90'}`} />
                    提醒级别（{noticeItems.length} 条）
                  </button>
                  {showNotice && <div className="mt-2 space-y-2">{noticeItems.map(renderRow)}</div>}
                </div>
              )}
            </div>
          )}
        </div>
      </Widget>

      {creating && <WarningEditorModal onClose={() => setCreating(false)} onSaved={() => load(true)} />}
      {manageOpen && <AllWarningsModal onClose={() => setManageOpen(false)} onReload={() => load(true)} />}
      {detail && <WarningDetailModal warning={detail} onClose={() => setDetail(null)} onReload={() => load(true)} />}
      {action && <WarningActionModal warning={action.w} mode={action.mode} onClose={() => setAction(null)} onDone={() => load(true)} />}
    </>
  )
}

// ---------------------------------------------------------------- Panel-open daily modal

export function PanelOpenWarningsModal() {
  const [items, setItems] = useState<Warning[]>([])
  const [open, setOpen] = useState(false)

  useEffect(() => {
    const d = new Date()
    const today = `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`
    try {
      if (localStorage.getItem('dashbord_warnings_panel_open_day') === today) return
    } catch {
      // ignore
    }
    let alive = true
    warningsApi
      .list({ status: 'active', scene: 'panel_open' })
      .then((list) => {
        if (!alive || list.length === 0) return
        setItems(list)
        setOpen(true)
        try {
          localStorage.setItem('dashbord_warnings_panel_open_day', today)
        } catch {
          // ignore
        }
      })
      .catch(() => {})
    return () => {
      alive = false
    }
  }, [])

  return (
    <Dialog
      open={open}
      title="今日自我警示提醒"
      description="以下警示绑定了「打开面板」场景，每天首次打开工作台时展示一次。"
      onClose={() => setOpen(false)}
      footer={
        <button type="button" onClick={() => setOpen(false)} className="ui-btn ui-btn-primary">
          我已知晓
        </button>
      }
    >
      <div className="space-y-2">
        {items.map((w) => {
          const lm = LEVEL_META[w.level]
          return (
            <div
              key={w.id}
              className={`relative overflow-hidden rounded-lg border border-hairline-soft bg-surface py-3 pl-4 pr-3.5 before:absolute before:inset-y-0 before:left-0 before:w-[3px] ${LEVEL_BAR[w.level]}`}
            >
              <div className="flex flex-wrap items-center gap-2">
                <Pill tone={LEVEL_TONE[w.level]}>{lm.label}</Pill>
                <span className="text-[13px] font-medium text-ink">{w.text}</span>
              </div>
              <div className="mt-1 text-[12px] text-muted">
                已坚持 {w.streak_days} 天未犯{w.relapse_count > 0 ? ` · 再犯 ${w.relapse_count} 次` : ''}
              </div>
              {w.detail && <div className="mt-1.5 whitespace-pre-wrap text-[12px] text-body">{w.detail}</div>}
            </div>
          )
        })}
      </div>
    </Dialog>
  )
}
