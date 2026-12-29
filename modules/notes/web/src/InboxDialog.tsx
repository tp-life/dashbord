/** 收件箱按来源记录整理进度。只把选中项的 ID 和预览版本发回服务端，不在列表中持久化一份正文。 */
import { useCallback, useEffect, useRef, useState } from 'react'
import { ExternalLink, Inbox, Loader2, Plus } from 'lucide-react'
import { useCapabilityAvailable } from '@workbench/shell'
import { scheduleLink } from './scheduleLink'
import { Dialog, getNotesContext, Segmented, useLiveEvent, useShell } from './runtime'
import { capturesApi, type CaptureItem, type Note, type OrganizeInput } from './api'
import { organizeCapture, prepareCapture, sendCapture } from './captureClient'
import { cachedInbox } from './offlineStore'
import { isLikelyNetworkError } from './draftStore'
import { openSearchLocation } from './searchLocation'

const sources: Record<string, string> = {
  home: '首页随手记',
  quick_note: '笔记页随手记',
  catcher: '快速捕手',
  browser: '浏览器',
  flash: '闪记',
  manual: '手动加入',
}
const actions = {
  extract: '提取为新笔记',
  move: '移动并留链接',
  append: '追加静态摘录',
  quote_ref: '插入实时引用',
  freeze_ref: '将引用转为静态摘录',
  tag: '添加标签',
  done: '完成整理',
  archive: '归档',
  reopen: '重新入箱',
}
const reasons = {
  ok: '',
  locked: '来源已加锁',
  deleted: '来源已删除',
  missing: '段落已失效',
  pending_sync: '等待段落同步',
  cycle: '循环引用',
}
type Kind = OrganizeInput['action_kind']
type Filter = CaptureItem['status'] | 'all'
type Feedback = { id: string; label: string; failed: boolean }
type Props = {
  open: boolean
  onClose: () => void
  onOpenNote: (noteId: string) => void
  onMutated?: () => void
  notes: Note[]
  activeId: string
  selectedCapture?: string
}

/** 接收窗口状态、当前笔记、目录与导航回调，返回收件箱弹窗。查询失败、离线排队和冲突分别反馈给用户。 */
export function InboxDialog({ open, onClose, onOpenNote, onMutated, notes, activeId, selectedCapture }: Props) {
  const { notify } = useShell()
  const canMakeCards = useCapabilityAvailable('practice.generate_cards.v1')
  const canSchedule = useCapabilityAvailable('schedule.open_event_editor.v1')
  const [status, setStatus] = useState<Filter>('pending')
  const [source, setSource] = useState('all')
  const [date, setDate] = useState('')
  const [page, setPage] = useState(0)
  const [items, setItems] = useState<CaptureItem[] | null>(null)
  const [offline, setOffline] = useState(false)
  const [picked, setPicked] = useState<string[]>([])
  const [feedback, setFeedback] = useState<Feedback[]>([])
  const [busy, setBusy] = useState(false)
  const [flash, setFlash] = useState('')
  const [kind, setKind] = useState<Kind>('extract')
  const [target, setTarget] = useState('')
  const [title, setTitle] = useState('')
  const [tags, setTags] = useState('')
  const [complete, setComplete] = useState(false)
  const seq = useRef(0)
  const pending = useRef<ReturnType<typeof prepareCapture> | null>(null)
  const selected = (items || []).filter((it) => picked.includes(it.id))
  const active = notes.find((n) => n.id === activeId)
  const appending = kind === 'append' || kind === 'quote_ref' || kind === 'freeze_ref'
  const destination = notes.find((n) => n.id === target)
  const usesContent = appending || kind === 'move' || kind === 'extract' || kind === 'tag'
  const requiresTitle = kind === 'extract' || (kind === 'move' && !target)
  const failed = feedback.filter((r) => r.failed)

  /** 无参数，刷新当前分页，返回完成信号。序号防止慢查询覆盖新筛选，网络断开时只展示已授权本地缓存。 */
  const load = useCallback(async () => {
    const ticket = ++seq.current
    try {
      let rows: CaptureItem[]
      let local = false
      try {
        rows = await capturesApi.list(status, source, date, page * 100)
      } catch (error) {
        if (!isLikelyNetworkError(error)) throw error
        local = true
        rows = (await cachedInbox())
          .filter(
            (it) =>
              (status === 'all' || it.status === status) &&
              (source === 'all' || it.source === source) &&
              (!date || it.captured_date === date),
          )
          .slice(page * 100, (page + 1) * 100)
      }
      if (ticket !== seq.current) return
      setOffline(local)
      setItems(rows)
      setPicked((ids) => ids.filter((id) => rows.some((row) => row.id === id)))
    } catch (error) {
      if (ticket === seq.current) {
        setItems([])
        notify('加载收件箱失败：' + (error as Error).message, true)
      }
    }
  }, [status, source, date, page, notify])

  useEffect(() => {
    if (!open) return
    setPicked(selectedCapture ? [selectedCapture] : [])
    setFeedback([])
    setPage(0)
    if (selectedCapture) {
      setStatus('pending')
      setSource('all')
      setDate('')
    }
  }, [open, selectedCapture])
  useEffect(() => {
    if (!open) return
    setItems(null)
    void load()
    return () => {
      seq.current++
    }
  }, [open, load])
  useLiveEvent((event) => {
    if (open && !busy && (event.type === 'notes.changed' || event.type === 'reset')) void load()
  })

  /** 参数 manual 为是否标记当前页面。返回完成信号，入队或服务端确认后才清空已提交输入。 */
  const add = async (manual: boolean) => {
    if (busy || (!manual && !flash.trim())) return
    setBusy(true)
    try {
      const input = manual
        ? { mode: 'manual' as const, note_id: activeId, source_updated_at: active?.updated_at }
        : { mode: 'flash' as const, content: flash.trim() }
      if (
        !pending.current ||
        pending.current.note_id !== input.note_id ||
        pending.current.content !== input.content ||
        pending.current.source_updated_at !== input.source_updated_at
      )
        pending.current = prepareCapture(input)
      const result = await sendCapture(pending.current)
      pending.current = null
      if (!manual) setFlash('')
      notify(result ? (manual ? '已将当前笔记加入收件箱' : '已追加到今日笔记并加入收件箱') : '已暂存本机，等待联网')
      if (result) {
        setStatus('pending')
        setDate('')
        setSource('all')
        setPage(0)
        await load()
        onMutated?.()
      }
    } catch (error) {
      notify((error as Error).message, true)
    } finally {
      setBusy(false)
    }
  }

  /** 按页面版本依次提交每一条，返回完成信号。只复用本批次自己写出的新版本，其他窗口的变动必须重新预览。 */
  const submit = async () => {
    if (busy || !selected.length) return
    const results: Feedback[] = []
    const versions = new Map<string, string>()
    setBusy(true)
    setFeedback([])
    try {
      for (const item of selected) {
        const label = (item.snippet || item.note_title || item.captured_date || item.id).slice(0, 30)
        try {
          if (usesContent && item.reference_status && item.reference_status !== 'ok') throw new Error(reasons[item.reference_status])
          const toExisting = appending || (kind === 'move' && !!target)
          const request: OrganizeInput = {
            action_kind: kind,
            target_title: requiresTitle
              ? title.trim() || item.source_title || item.snippet?.slice(0, 32) || item.note_title || '整理笔记'
              : undefined,
            target_note_id: toExisting ? target : undefined,
            target_updated_at: toExisting ? versions.get(target) || destination?.updated_at : undefined,
            complete: kind === 'append' && complete,
            tags: kind === 'tag' ? tags.split(/[，,\s]+/).filter(Boolean) : undefined,
          }
          const result = await organizeCapture(
            { ...item, source_updated_at: versions.get(item.note_id) || item.source_updated_at },
            request,
          )
          for (const [id, version] of Object.entries(result?.versions || {})) versions.set(id, version)
          results.push({
            id: item.id,
            label: label + ' · ' + (result?.action.result_summary || '已暂存本机，等待联网'),
            failed: false,
          })
        } catch (error) {
          results.push({ id: item.id, label: label + ' · ' + (error as Error).message, failed: true })
        }
        setFeedback([...results])
      }
      setPicked(results.filter((r) => r.failed).map((r) => r.id))
      setTitle('')
      await load()
      onMutated?.()
    } finally {
      setBusy(false)
    }
  }

  /**
   * 把唯一选中记录交给公开能力。参数 cards 指定生成卡片或转日程，返回完成信号。
   * 不重放模型请求，取消、缺失确认、网络错误均保留待整理。跨模块只发送本地定义的版本化消息。
   */
  const convert = async (cards: boolean) => {
    const item = selected[0]
    if (!item || busy || offline) return
    setBusy(true)
    try {
      const ref = await capturesApi.resolveReference(item.anchor_id || '', item.note_id)
      if (ref.status !== 'ok' || !ref.note_id || ref.updated_at !== item.source_updated_at) throw new Error('来源已变更，请刷新后确认')
      if (cards && ref.ai_excluded) throw new Error('来源已排除 AI，不能生成知识卡片')
      const text = ref.content?.trim() || ref.note_title || ''
      let saved = false
      if (cards) {
        const ctx = getNotesContext()
        if (!ctx) throw new Error('卡片能力不可用')
        type CardInput = { source_kind: 'note'; source_id: string; title: string; text: string }
        const result = await ctx.capabilities.call<CardInput, { saved?: boolean }>('practice.generate_cards.v1', {
          source_kind: 'note',
          source_id: ref.note_id,
          title: ref.note_title || '笔记',
          text,
        })
        saved = result?.saved === true
      } else {
        const result = await scheduleLink.openNew({ note_id: ref.note_id, title: text.slice(0, 150) })
        saved = result.saved === true
      }
      if (saved) {
        const result = await organizeCapture(item, { action_kind: 'done' })
        notify(result ? '已完成整理' : '产物已保存，整理状态等待联网')
        await load()
        onMutated?.()
      }
    } catch (error) {
      notify((error as Error).message, true)
    } finally {
      setBusy(false)
    }
  }

  /** 接收一条记录，在当前权限下解析最新段落后导航，无返回值。失效、锁定或连接失败时保留弹窗。 */
  const jump = async (item: CaptureItem) => {
    if (!item.anchor_id || offline) {
      onOpenNote(item.note_id)
      onClose()
      return
    }
    try {
      const ref = await capturesApi.resolveReference(item.anchor_id, item.note_id)
      if (ref.status !== 'ok' || !ref.note_id) {
        notify(reasons[ref.status] || '无法定位来源', true)
        return
      }
      openSearchLocation(ref.note_id, {
        paragraph_index: ref.paragraph_index || 0,
        anchor_id: item.anchor_id,
        snippet: item.snippet || '',
        updated_at: ref.updated_at,
      })
      onClose()
    } catch (error) {
      notify((error as Error).message, true)
    }
  }
  return (
    <Dialog open={open} onClose={onClose} title="收件箱与闪记整理" wide>
      <div className="space-y-3">
        <form
          className="flex flex-wrap gap-2"
          onSubmit={(e) => {
            e.preventDefault()
            void add(false)
          }}
        >
          <input
            aria-label="闪记内容"
            className="ui-input min-w-36 flex-1"
            placeholder="记一条闪记，追加到今日笔记…"
            value={flash}
            disabled={busy}
            onChange={(e) => setFlash(e.target.value)}
          />
          <button disabled={busy || !flash.trim()} className="ui-btn ui-btn-primary ui-btn-sm">
            <Plus className="size-4" />
            记闪记
          </button>
          {active && (
            <button type="button" disabled={busy || active.locked} className="ui-btn ui-btn-sm" onClick={() => void add(true)}>
              加入当前笔记
            </button>
          )}
        </form>
        <fieldset disabled={busy} className="flex flex-wrap items-center gap-2">
          <Segmented<Filter>
            value={status}
            onChange={(v) => {
              setStatus(v)
              setPage(0)
            }}
            options={[
              { value: 'pending', label: '待整理' },
              { value: 'done', label: '已整理' },
              { value: 'archived', label: '已归档' },
              { value: 'all', label: '全部' },
            ]}
          />
          <select
            className="ui-input w-auto"
            aria-label="来源筛选"
            value={source}
            onChange={(e) => {
              setSource(e.target.value)
              setPage(0)
            }}
          >
            <option value="all">全部来源</option>
            {Object.entries(sources).map(([id, label]) => (
              <option value={id} key={id}>
                {label}
              </option>
            ))}
          </select>
          <input
            type="date"
            aria-label="采集日期"
            className="ui-input w-auto"
            value={date}
            onChange={(e) => {
              setDate(e.target.value)
              setPage(0)
            }}
          />
          {date && (
            <button
              className="ui-btn ui-btn-sm"
              onClick={() => {
                setPage(0)
                setDate('')
              }}
            >
              清除日期
            </button>
          )}
        </fieldset>
        {offline && <p className="text-xs text-muted">当前离线，仅显示已缓存记录。整理操作将暂存本机。</p>}
        <fieldset disabled={busy} className="space-y-2">
          <div className="flex flex-wrap items-center gap-2">
            <label className="flex items-center gap-1 text-xs">
              <input
                type="checkbox"
                checked={!!items?.length && selected.length === items.length}
                onChange={(e) => setPicked(e.target.checked ? (items || []).map((i) => i.id) : [])}
              />
              全选本页 · 已选 {selected.length}
            </label>
            <select
              aria-label="整理操作"
              className="ui-input w-auto"
              value={kind}
              onChange={(e) => {
                setKind(e.target.value as Kind)
                setTarget('')
              }}
            >
              {Object.entries(actions).map(([value, label]) => (
                <option key={value} value={value}>
                  {label}
                </option>
              ))}
            </select>
            {(appending || kind === 'move') && (
              <select
                className="ui-input max-w-60 flex-1"
                aria-label="目标笔记"
                value={target}
                onChange={(e) => setTarget(e.target.value)}
              >
                <option value="">{kind === 'move' ? '移动到新笔记' : '选择已有笔记'}</option>
                {notes
                  .filter((n) => !n.deleted_at)
                  .map((n) => (
                    <option key={n.id} value={n.id} disabled={n.locked || selected.some((it) => it.note_id === n.id)}>
                      {n.locked ? '已加锁' : n.title || '无标题'}
                      {n.ai_exclude ? ' · 排除 AI' : ''}
                    </option>
                  ))}
              </select>
            )}
            {requiresTitle && (
              <input
                className="ui-input min-w-32 flex-1"
                aria-label="新笔记标题"
                placeholder="标题留空时按各条内容命名"
                value={title}
                onChange={(e) => setTitle(e.target.value)}
              />
            )}
            {kind === 'tag' && (
              <input
                className="ui-input flex-1"
                aria-label="标签"
                placeholder="标签用逗号分隔"
                value={tags}
                onChange={(e) => setTags(e.target.value)}
              />
            )}
            <button
              className="ui-btn ui-btn-sm ui-btn-primary"
              disabled={!selected.length || (appending && !target) || (kind === 'tag' && !tags.trim())}
              onClick={() => void submit()}
            >
              {busy ? <Loader2 className="size-4 animate-spin" /> : null}
              {failed.length && selected.length === failed.length ? '重试所选' : '执行整理'}
            </button>
          </div>
          {selected.length === 1 && !offline && selected[0].status === 'pending' && selected[0].reference_status === 'ok' && (
            <div className="flex gap-2">
              {canSchedule && (
                <button className="ui-btn ui-btn-sm" onClick={() => void convert(false)}>
                  转为日程
                </button>
              )}
              {canMakeCards && !selected[0].ai_excluded && (
                <button className="ui-btn ui-btn-sm" onClick={() => void convert(true)}>
                  生成知识卡片
                </button>
              )}
            </div>
          )}
          <div className="text-xs text-muted">
            {kind === 'append' && (
              <label className="mr-2 inline-flex items-center gap-1">
                <input type="checkbox" checked={complete} onChange={(e) => setComplete(e.target.checked)} />
                追加并完成整理
              </label>
            )}
            {kind === 'move'
              ? '原位置将替换为链接。移动整篇时原笔记只留下链接。'
              : kind === 'extract'
                ? '各条分别新建笔记，保留原文并继承 AI 排除。'
                : kind === 'quote_ref'
                  ? '只保存引用，跟随原文更新，保留待整理。'
                  : kind === 'tag'
                    ? '标签添加到来源笔记，保留待整理。'
                    : kind === 'reopen'
                      ? '保留此前产物，恢复待整理状态。'
                      : ''}
          </div>
        </fieldset>
        {feedback.length > 0 && (
          <div aria-live="polite" className="max-h-24 overflow-y-auto rounded bg-surface-strong p-2 text-xs">
            {feedback.map((r) => (
              <p className={r.failed ? 'text-danger' : 'text-muted'} key={r.id}>
                {r.label}
              </p>
            ))}
          </div>
        )}
        <div className="max-h-[44vh] space-y-2 overflow-y-auto">
          {items === null ? (
            <Loader2 className="mx-auto size-5 animate-spin" />
          ) : !items.length ? (
            <div className="py-10 text-center text-sm text-muted">
              <Inbox className="mx-auto mb-2 size-5" />
              当前筛选下暂无记录
            </div>
          ) : (
            items.map((it) => {
              const restricted = it.reference_status && reasons[it.reference_status]
              return (
                <div key={it.id} className="rounded-lg border border-hairline p-3">
                  <div className="flex flex-wrap items-center gap-2 text-xs text-muted">
                    <label className="flex items-center gap-2">
                      <input
                        type="checkbox"
                        disabled={busy}
                        aria-label={'选择 ' + (it.snippet || it.note_title || it.id)}
                        checked={picked.includes(it.id)}
                        onChange={(e) =>
                          setPicked((prev) => (e.target.checked ? [...prev, it.id] : prev.filter((id) => id !== it.id)))
                        }
                      />
                      {it.captured_date} · {sources[it.source] || it.source}
                    </label>
                    {it.ai_excluded && <span>已排除 AI</span>}
                    <button
                      className="inline-flex items-center gap-1 text-primary hover:underline"
                      disabled={!!restricted}
                      onClick={() => void jump(it)}
                    >
                      {it.note_title || '查看来源'}
                      <ExternalLink className="size-3" />
                    </button>
                    <span className="ml-auto">{it.status === 'pending' ? '待整理' : it.status === 'done' ? '已整理' : '已归档'}</span>
                    {it.status !== 'pending' && (
                      <button
                        className="ui-btn ui-btn-sm"
                        disabled={busy}
                        onClick={() => {
                          setKind('reopen')
                          setPicked([it.id])
                        }}
                      >
                        重新入箱
                      </button>
                    )}
                  </div>
                  <p className="mt-1 break-words text-[13px] leading-relaxed">
                    {restricted || it.snippet || it.note_title || '暂无正文'}
                  </p>
                  {it.actions?.map((a) => (
                    <button
                      key={a.id}
                      disabled={!a.target_note_id}
                      className="mr-2 mt-1 text-xs text-primary disabled:text-muted"
                      onClick={() => {
                        if (a.target_note_id) {
                          onOpenNote(a.target_note_id)
                          onClose()
                        }
                      }}
                    >
                      {a.result_summary || a.action_kind}
                      {a.target_note_id ? ' ↗' : ''}
                    </button>
                  ))}
                </div>
              )
            })
          )}
        </div>
        {(page > 0 || items?.length === 100) && (
          <div className="flex items-center justify-end gap-2 text-xs">
            <button className="ui-btn ui-btn-sm" disabled={busy || !page} onClick={() => setPage(page - 1)}>
              上一页
            </button>
            第 {page + 1} 页
            <button className="ui-btn ui-btn-sm" disabled={busy || items?.length !== 100} onClick={() => setPage(page + 1)}>
              下一页
            </button>
          </div>
        )}
      </div>
    </Dialog>
  )
}
