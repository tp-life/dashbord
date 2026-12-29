import { useEffect, useRef, useState } from 'react'
import { AlertTriangle, CheckSquare, FileText, Loader2, Replace, RotateCcw, Search, Square } from 'lucide-react'
import { Dialog, Notice, Pill, Segmented, useShell } from './runtime'
import {
  queryApi,
  replaceApi,
  type BatchReplaceApplyRes,
  type BatchReplacePreviewRes,
  type NoteQueryHit,
  type NoteQueryRes,
} from './api'

/**
 * 独立全文检索与批量替换面板（Phase 2）：
 * - 与侧栏快搜、全局搜索共用 /api/notes/query 解析与排序引擎；
 * - 严格通过请求序号防慢响应覆盖当前查询；
 * - 批量替换支持预览、逐篇勾选、跳过原因说明、版本冲突保护与整批撤销。
 */
export function SearchReplacePanel({
  open,
  initialQuery = '',
  onClose,
  onOpenNote,
  onMutated,
}: {
  open: boolean
  initialQuery?: string
  onClose: () => void
  onOpenNote: (noteId: string) => void
  onMutated?: () => void
}) {
  const { notify } = useShell()
  const [tab, setTab] = useState<'search' | 'replace'>('search')

  // 全文检索状态
  const [q, setQ] = useState(initialQuery)
  const [searching, setSearching] = useState(false)
  const [res, setRes] = useState<NoteQueryRes | null>(null)
  const [selectedId, setSelectedId] = useState('')
  const seqRef = useRef(0)

  // 批量替换状态
  const [findText, setFindText] = useState('')
  const [replaceText, setReplaceText] = useState('')
  const [caseSensitive, setCaseSensitive] = useState(false)
  const [wholeWord, setWholeWord] = useState(false)
  const [useRegex, setUseRegex] = useState(false)
  const [previewing, setPreviewing] = useState(false)
  const [applying, setApplying] = useState(false)
  const [preview, setPreview] = useState<BatchReplacePreviewRes | null>(null)
  const [checkedIds, setCheckedIds] = useState<Record<string, boolean>>({})
  const [lastBatch, setLastBatch] = useState<BatchReplaceApplyRes | null>(null)

  useEffect(() => {
    if (open && initialQuery) setQ(initialQuery)
  }, [open, initialQuery])

  useEffect(() => {
    if (!open || tab !== 'search') return
    const query = q.trim()
    const mySeq = ++seqRef.current
    if (!query) {
      setRes(null)
      setSelectedId('')
      setSearching(false)
      return
    }
    setSearching(true)
    const timer = setTimeout(() => {
      queryApi
        .search({ query, limit: 80 })
        .then((r) => {
          if (seqRef.current !== mySeq) return
          setRes(r)
          setSelectedId((prev) => (r.hits.some((h) => h.id === prev) ? prev : r.hits[0]?.id || ''))
        })
        .catch((e: Error) => {
          if (seqRef.current !== mySeq) return
          notify('搜索失败：' + e.message, true)
        })
        .finally(() => {
          if (seqRef.current === mySeq) setSearching(false)
        })
    }, 150)
    return () => clearTimeout(timer)
  }, [open, tab, q, notify])

  const selectedHit: NoteQueryHit | null = res?.hits.find((h) => h.id === selectedId) || null

  const runPreview = async () => {
    if (!findText) return
    setPreviewing(true)
    try {
      const r = await replaceApi.preview({
        find: findText,
        replace: replaceText,
        query: q.trim() || undefined,
        case_sensitive: caseSensitive,
        whole_word: wholeWord,
        use_regex: useRegex,
      })
      setPreview(r)
      const next: Record<string, boolean> = {}
      for (const it of r.items) next[it.note_id] = true
      setCheckedIds(next)
    } catch (e: any) {
      notify('生成替换预览失败：' + e.message, true)
    } finally {
      setPreviewing(false)
    }
  }

  const runApply = async () => {
    if (!preview) return
    const targets = preview.items
      .filter((it) => checkedIds[it.note_id])
      .map((it) => ({ note_id: it.note_id, base_updated_at: it.base_updated_at }))
    if (targets.length === 0) return
    setApplying(true)
    try {
      const r = await replaceApi.apply({
        find: findText,
        replace: replaceText,
        case_sensitive: caseSensitive,
        whole_word: wholeWord,
        use_regex: useRegex,
        targets,
      })
      setLastBatch(r)
      notify(`已完成批量替换：更新 ${r.applied_count} 篇，共替换 ${r.total_replaced} 处`)
      onMutated?.()
      await runPreview()
    } catch (e: any) {
      notify('批量替换失败：' + e.message, true)
    } finally {
      setApplying(false)
    }
  }

  const runUndo = async () => {
    if (!lastBatch) return
    setApplying(true)
    try {
      const r = await replaceApi.undo(lastBatch.batch_id)
      notify(`已撤销 ${r.restored_ids.length} 篇笔记${r.skipped?.length ? `（跳过 ${r.skipped.length} 篇已继续编辑的笔记）` : ''}`)
      setLastBatch(null)
      onMutated?.()
    } catch (e: any) {
      notify('整批撤销失败：' + e.message, true)
    } finally {
      setApplying(false)
    }
  }

  return (
    <Dialog open={open} onClose={onClose} title="全库检索与批量替换" wide>
      <div className="space-y-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <Segmented<'search' | 'replace'>
            value={tab}
            onChange={setTab}
            options={[
              { value: 'search', label: '全文检索' },
              { value: 'replace', label: '批量替换' },
            ]}
          />
          <span className="text-[11.5px] text-muted-soft">
            支持多词、&quot;精确短语&quot;、tag:、in:、title:、after:、has:image、-排除词
          </span>
        </div>

        {tab === 'search' ? (
          <div className="space-y-3">
            <div className="relative">
              <Search className="pointer-events-none absolute left-3 top-2.5 h-4 w-4 text-muted-soft" />
              <input
                type="text"
                autoFocus
                value={q}
                onChange={(e) => setQ(e.target.value)}
                placeholder='输入关键词或过滤语法，例如：tag:技术 "Go 并发" -测试'
                className="ui-input w-full pl-9 pr-8"
              />
              {searching && <Loader2 className="absolute right-3 top-2.5 h-4 w-4 animate-spin text-muted" />}
            </div>

            {res?.parse_errors && res.parse_errors.length > 0 && (
              <Notice tone="warn" icon={AlertTriangle}>
                {res.parse_errors.join('；')}
              </Notice>
            )}

            {res && (
              <div className="flex items-center justify-between text-[12px] text-muted">
                <span>
                  共命中 <strong className="text-ink">{res.total_notes}</strong> 篇笔记 ·{' '}
                  <strong className="text-ink">{res.total_matches}</strong> 处内容
                </span>
                {res.fts_available && <Pill tone="neutral">全文引擎就绪</Pill>}
              </div>
            )}

            <div className="grid max-h-[52vh] grid-cols-1 gap-3 overflow-hidden sm:grid-cols-2">
              <div className="overflow-y-auto rounded-lg border border-hairline-soft bg-surface/40 p-1.5">
                {!res ? (
                  <div className="py-12 text-center text-[13px] text-muted-soft">输入关键词开始检索整个笔记库</div>
                ) : res.hits.length === 0 ? (
                  <div className="py-12 text-center text-[13px] text-muted-soft">没有匹配的笔记</div>
                ) : (
                  res.hits.map((h) => (
                    <button
                      key={h.id}
                      type="button"
                      onClick={() => setSelectedId(h.id)}
                      onDoubleClick={() => {
                        onOpenNote(h.id)
                        onClose()
                      }}
                      className={`mb-1 flex w-full flex-col rounded-md px-2.5 py-2 text-left transition-colors ${
                        selectedId === h.id ? 'bg-primary-soft/60 text-ink' : 'hover:bg-surface-strong'
                      }`}
                    >
                      <div className="flex items-center justify-between gap-2">
                        <span className="flex min-w-0 items-center gap-1.5 truncate text-[13px] font-medium">
                          <FileText className="h-3.5 w-3.5 shrink-0 text-muted" />
                          <span className="truncate">{h.title || '无标题'}</span>
                        </span>
                        <span className="shrink-0 rounded bg-surface-strong px-1.5 py-0.5 text-[11px] text-muted">
                          {h.match_count} 处
                        </span>
                      </div>
                      {h.path && h.path.length > 0 && (
                        <div className="mt-0.5 truncate text-[11px] text-muted-soft">{h.path.join(' / ')}</div>
                      )}
                      {h.snippet && (
                        <div className="mt-1 line-clamp-2 text-[12px] text-muted">{h.locked ? '🔒 已加密' : h.snippet}</div>
                      )}
                    </button>
                  ))
                )}
              </div>

              <div className="overflow-y-auto rounded-lg border border-hairline-soft bg-canvas p-3">
                {!selectedHit ? (
                  <div className="py-12 text-center text-[13px] text-muted-soft">选择左侧命中笔记查看上下文</div>
                ) : (
                  <div className="space-y-3">
                    <div className="flex items-start justify-between gap-2 border-b border-hairline-soft pb-2">
                      <div className="min-w-0">
                        <div className="truncate text-[14px] font-semibold text-ink">{selectedHit.title || '无标题'}</div>
                        {selectedHit.tags && selectedHit.tags.length > 0 && (
                          <div className="mt-1 flex flex-wrap gap-1">
                            {selectedHit.tags.map((tg) => (
                              <Pill key={tg} tone="neutral">
                                #{tg}
                              </Pill>
                            ))}
                          </div>
                        )}
                      </div>
                      <button
                        type="button"
                        onClick={() => {
                          onOpenNote(selectedHit.id)
                          onClose()
                        }}
                        className="ui-btn ui-btn-primary ui-btn-sm shrink-0"
                      >
                        打开笔记
                      </button>
                    </div>
                    {selectedHit.locked ? (
                      <div className="text-[12.5px] text-muted">此笔记已加密，仅匹配标题，解锁后可查看正文。</div>
                    ) : selectedHit.matches && selectedHit.matches.length > 0 ? (
                      <div className="space-y-2">
                        {selectedHit.matches.map((m, idx) => (
                          <div key={idx} className="rounded-md border border-hairline-soft bg-surface/50 p-2 text-[12.5px] leading-relaxed text-body">
                            <div className="mb-0.5 text-[11px] text-muted-soft">第 {m.paragraph_index + 1} 段</div>
                            <div>{m.snippet}</div>
                          </div>
                        ))}
                      </div>
                    ) : (
                      <div className="text-[12.5px] text-muted">{selectedHit.snippet || '标题或标签命中'}</div>
                    )}
                  </div>
                )}
              </div>
            </div>
          </div>
        ) : (
          <div className="space-y-3">
            <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
              <input
                type="text"
                value={findText}
                onChange={(e) => setFindText(e.target.value)}
                placeholder="查找内容（自动跳过加密页、链接目标与系统标记）"
                className="ui-input"
              />
              <input
                type="text"
                value={replaceText}
                onChange={(e) => setReplaceText(e.target.value)}
                placeholder="替换为…"
                className="ui-input"
              />
            </div>
            <div className="flex flex-wrap items-center justify-between gap-2 text-[12px]">
              <div className="flex flex-wrap items-center gap-3 text-muted">
                <label className="inline-flex cursor-pointer items-center gap-1">
                  <input type="checkbox" checked={caseSensitive} onChange={(e) => setCaseSensitive(e.target.checked)} />
                  区分大小写
                </label>
                <label className="inline-flex cursor-pointer items-center gap-1">
                  <input type="checkbox" checked={wholeWord} onChange={(e) => setWholeWord(e.target.checked)} />
                  整词匹配
                </label>
                <label className="inline-flex cursor-pointer items-center gap-1">
                  <input type="checkbox" checked={useRegex} onChange={(e) => setUseRegex(e.target.checked)} />
                  正则表达式
                </label>
              </div>
              <div className="flex items-center gap-1.5">
                {lastBatch && (
                  <button type="button" disabled={applying} onClick={() => void runUndo()} className="ui-btn ui-btn-sm">
                    <RotateCcw className="h-3.5 w-3.5" /> 整批撤销
                  </button>
                )}
                <button type="button" disabled={previewing || !findText} onClick={() => void runPreview()} className="ui-btn ui-btn-sm">
                  {previewing ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Search className="h-3.5 w-3.5" />}
                  预览替换
                </button>
                <button
                  type="button"
                  disabled={applying || !preview || preview.items.filter((i) => checkedIds[i.note_id]).length === 0}
                  onClick={() => void runApply()}
                  className="ui-btn ui-btn-primary ui-btn-sm"
                >
                  {applying ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Replace className="h-3.5 w-3.5" />}
                  执行替换
                </button>
              </div>
            </div>

            {preview && (
              <div className="max-h-[45vh] space-y-2 overflow-y-auto rounded-lg border border-hairline-soft bg-surface/40 p-2.5">
                <div className="text-[12px] text-muted">
                  预计影响 <strong className="text-ink">{preview.items.length}</strong> 篇笔记（共 {preview.total_matches} 处）
                  {preview.skipped && preview.skipped.length > 0 ? `，已跳过 ${preview.skipped.length} 篇` : ''}
                </div>
                {preview.items.map((it) => {
                  const checked = !!checkedIds[it.note_id]
                  return (
                    <div key={it.note_id} className="rounded-md border border-hairline-soft bg-canvas p-2.5">
                      <button
                        type="button"
                        onClick={() => setCheckedIds((prev) => ({ ...prev, [it.note_id]: !checked }))}
                        className="flex w-full items-center justify-between gap-2 text-left"
                      >
                        <span className="flex min-w-0 items-center gap-1.5 text-[13px] font-medium text-ink">
                          {checked ? <CheckSquare className="h-4 w-4 text-primary" /> : <Square className="h-4 w-4 text-muted" />}
                          <span className="truncate">{it.title || '无标题'}</span>
                        </span>
                        <span className="shrink-0 text-[11px] text-muted">{it.match_count} 处</span>
                      </button>
                      <div className="mt-1.5 grid grid-cols-1 gap-1.5 text-[12px] sm:grid-cols-2">
                        <div className="rounded bg-surface/60 px-2 py-1 text-muted">原：{it.before_snippet}</div>
                        <div className="rounded bg-primary-soft/40 px-2 py-1 text-ink">新：{it.after_snippet}</div>
                      </div>
                    </div>
                  )
                })}
                {preview.skipped && preview.skipped.length > 0 && (
                  <div className="pt-1 text-[11.5px] text-muted-soft">
                    跳过列表：{preview.skipped.map((s) => `${s.title || s.note_id}（${s.reason}）`).join('；')}
                  </div>
                )}
              </div>
            )}
          </div>
        )}
      </div>
    </Dialog>
  )
}
