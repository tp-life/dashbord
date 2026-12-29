/** 笔记工作区和当前窗格共用的查找、替换与定位面板。 */
import { useEffect, useRef, useState } from 'react'
import { AlertTriangle, CheckSquare, FileText, Loader2, Replace, RotateCcw, Search, Square } from 'lucide-react'
import { Dialog, Notice, Pill, Segmented, useShell } from './runtime'
import {
  queryApi,
  viewsApi,
  notesApi,
  type Note,
  replaceApi,
  type BatchReplaceApplyRes,
  type BatchReplacePreviewRes,
  type NoteQueryHit,
  type NoteQueryRes,
} from './api'
import { openSearchHit } from './searchLocation'

export type SearchPanelScope = { tab?: 'search' | 'replace'; query?: string; noteId?: string; readOnly?: boolean }

/** 从查询表达式 query 中读取指定 key 的值，返回文本或空字符串，不处理带引号短语内部的词项。 */
function filterValue(query: string, key: string): string {
  return (query.match(/"[^"]*"|[^\s]+/g) || []).find((part) => part.toLowerCase().startsWith(key + ':'))?.slice(key.length + 1) || ''
}

/** 将字符串 key、value 写入查询 query，返回更新后的表达式。带引号的原始短语保留，无解析异常。 */
function changeFilter(query: string, key: string, value: string): string {
  const parts = (query.match(/"[^"]*"|[^\s]+/g) || []).filter((part) => !part.toLowerCase().startsWith(key + ':'))
  if (value) parts.push(key + ':' + value)
  return parts.join(' ')
}

/** 构建目录选择框路径。note 为当前节点，all 为可见目录映射，返回路径文本。遇到环立即终止。 */
function pathLabel(note: Note, all: Map<string, Note>): string {
  const parts = [note.title || '无标题']
  const seen = new Set([note.id])
  let parent = all.get(note.parent_id)
  while (parent && !seen.has(parent.id)) {
    seen.add(parent.id)
    parts.unshift(parent.title || '无标题')
    parent = all.get(parent.parent_id)
  }
  return parts.join(' / ')
}

/** 将 snippet 中首次匹配 needle 的内容高亮。返回安全的 React 文本节点，不解析 Markdown 或 HTML，无异常。 */
function highlight(snippet: string, needle = '') {
  const index = needle ? snippet.toLowerCase().indexOf(needle.toLowerCase()) : -1
  return index < 0 ? snippet : <>{snippet.slice(0, index)}<mark>{snippet.slice(index, index + needle.length)}</mark>{snippet.slice(index + needle.length)}</>
}


/**
 * 独立全文检索与批量替换面板（Phase 2）：
 * - 与侧栏快搜、全局搜索共用 /api/notes/query 解析与排序引擎；
 * - 严格通过请求序号防慢响应覆盖当前查询；
 * - 批量替换支持预览、逐篇勾选、跳过原因说明、版本冲突保护与整批撤销。
 */
export function SearchReplacePanel({
  open,
  initialQuery = '',
  scope = {},
  onClose,
  onOpenNote,
  onMutated,
}: {
  open: boolean
  initialQuery?: string
  scope?: SearchPanelScope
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
  const previewSeq = useRef(0)
  const [offset, setOffset] = useState(0)
  const [position, setPosition] = useState(0)
  const [rebuilding, setRebuilding] = useState(false)
  const [folderOptions, setFolderOptions] = useState<{ id: string; label: string }[]>([])
  const [viewName, setViewName] = useState('')
  const [revision, setRevision] = useState(0)
  const [failed, setFailed] = useState<string[]>([])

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
    if (!open) return
    setQ(scope.query || initialQuery)
    setTab(scope.readOnly ? 'search' : scope.tab || 'search')
    setFindText(scope.query || '')
    setViewName('')
    setOffset(0)
  }, [open, initialQuery, scope.noteId, scope.tab, scope.readOnly, scope.query])

  useEffect(() => {
    previewSeq.current++
    setPreviewing(false)
    setPreview(null)
    setCheckedIds({})
  }, [findText, replaceText, caseSensitive, wholeWord, useRegex, scope.noteId, q, open])

  useEffect(() => { setPosition(0) }, [selectedId, q])

  /** 统一修改搜索条件并重置游标。next 是新表达式，无返回值或异常。 */
  const changeQuery = (next: string) => { setOffset(0); setQ(next) }

  /** 在用户主动展开目录筛选时读取完整路径。无参数，返回 Promise，失败仅影响选择器。 */
  const loadFolders = async () => {
    if (folderOptions.length) return
    try {
      const all = await notesApi.list()
      const index = new Map(all.map((n) => [n.id, n]))
      setFolderOptions(all.map((n) => ({ id: n.id, label: pathLabel(n, index) })))
    } catch (error: any) { notify('目录读取失败：' + error.message, true) }
  }

  /** 以稳定 ID 保存当前智能视图。无参数，返回 Promise，保存失败保留输入。 */
  const saveView = async () => {
    try {
      const folder = filterValue(q, 'in')
      const folderID = folderOptions.some((item) => item.id === folder) ? folder : ''
      if (folder && !folderID) { await loadFolders(); notify('请选择目录完整路径后再保存'); return }
      await viewsApi.save({ name: viewName.trim(), query: changeFilter(q, 'in', ''), folder_id: folderID })
      setViewName('')
      notify('已保存智能视图')
    } catch (error: any) { notify('保存失败：' + error.message, true) }
  }

  /** 显式重建本地索引，成功后刷新结果。无参数，返回 Promise，失败时服务端保留原文检索。 */
  const rebuild = async () => {
    setRebuilding(true)
    try { await queryApi.rebuild(); setRevision((value) => value + 1); notify('全文索引已重建') }
    catch (error: any) { notify('重建失败：' + error.message, true) }
    finally { setRebuilding(false) }
  }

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
    const controller = new AbortController()
    setRes(null)
    setSearching(true)
    const timer = setTimeout(() => {
      queryApi
        .search({ query, note_id: scope.noteId, limit: 80, offset }, controller.signal)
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
    }, 100)
    return () => { seqRef.current++; controller.abort(); clearTimeout(timer) }
  }, [open, tab, q, notify, scope.noteId, offset, revision])

  const selectedHit: NoteQueryHit | null = res?.hits.find((h) => h.id === selectedId) || null

  /** 根据所选命中 h 和序号 index 跳转，secondary 为对照栏。无返回值，标题命中回到页面入口。 */
  const jump = (h: NoteQueryHit, index = 0, secondary = false) => {
    if (h.matches?.length || secondary) openSearchHit(h, index, secondary)
    else onOpenNote(h.id)
    onClose()
  }

  /** 运行当前条件的替换预览。无参数，返回 Promise，较早响应不能复用到新表达式。 */
  const runPreview = async () => {
    if (!findText) return
    const seq = ++previewSeq.current
    setPreviewing(true)
    try {
      const r = await replaceApi.preview({
        find: findText,
        replace: replaceText,
        query: q.trim() || undefined,
        note_ids: scope.noteId ? [scope.noteId] : undefined,
        case_sensitive: caseSensitive,
        whole_word: wholeWord,
        use_regex: useRegex,
      })
      if (seq !== previewSeq.current) return
      setPreview(r)
      const next: Record<string, boolean> = {}
      for (const it of r.items) next[it.note_id] = true
      setCheckedIds(next)
    } catch (e: any) {
      notify('生成替换预览失败：' + e.message, true)
    } finally {
      if (seq === previewSeq.current) setPreviewing(false)
    }
  }

  /** 提交逐篇复核过的预览版本。无参数，返回 Promise，显示部分失败清单。 */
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
      setFailed((r.failed || []).map((item) => (item.title || item.note_id) + '：' + item.reason))
      notify(`已完成批量替换：更新 ${r.applied_count} 篇，共替换 ${r.total_replaced} 处`)
      onMutated?.()
      await runPreview()
    } catch (e: any) {
      notify('批量替换失败：' + e.message, true)
    } finally {
      setApplying(false)
    }
  }

  /** 撤销当前批次。无参数，返回 Promise，跳过已被其他编辑改动的页面。 */
  const runUndo = async () => {
    if (!lastBatch) return
    setApplying(true)
    try {
      const r = await replaceApi.undo(lastBatch.batch_id)
      notify(`已撤销 ${r.restored_ids.length} 篇笔记${r.skipped?.length ? `（跳过 ${r.skipped.length} 篇已继续编辑的笔记）` : ''}`)
      setLastBatch(null)
      setFailed((r.skipped || []).map((item) => (item.title || item.note_id) + '：' + item.reason))
      onMutated?.()
    } catch (e: any) {
      notify('整批撤销失败：' + e.message, true)
    } finally {
      setApplying(false)
    }
  }

  return (
    <Dialog open={open} onClose={onClose} title={scope.noteId ? (scope.readOnly ? '篇内查找（只读）' : '篇内查找与替换') : '全库检索与批量替换'} wide>
      <div className="space-y-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <Segmented<'search' | 'replace'>
            value={tab}
            onChange={setTab}
            options={[
              { value: 'search', label: '全文检索' },
              ...(scope.readOnly ? [] : [{ value: 'replace' as const, label: scope.noteId ? '替换' : '批量替换' }]),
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
                onChange={(e) => changeQuery(e.target.value)}
                onKeyDown={(e) => {
                  if (e.nativeEvent.isComposing || !res?.hits.length) return
                  if (e.key === 'Enter' && selectedHit) { e.preventDefault(); jump(selectedHit, position); return }
                  if (e.key !== 'ArrowDown' && e.key !== 'ArrowUp') return
                  e.preventDefault()
                  const i = res.hits.findIndex((hit) => hit.id === selectedId)
                  const next = (i + (e.key === 'ArrowDown' ? 1 : -1) + res.hits.length) % res.hits.length
                  setSelectedId(res.hits[next].id)
                  document.getElementById('note-search-entry-' + next)?.scrollIntoView({ block: 'nearest' })
                }}
                placeholder='输入关键词或过滤语法，例如：tag:技术 "Go 并发" -测试'
                className="ui-input w-full pl-9 pr-8"
              />
              {searching && <Loader2 className="absolute right-3 top-2.5 h-4 w-4 animate-spin text-muted" />}
            </div>

            {!scope.noteId && <div className="flex flex-wrap items-center gap-1.5 text-xs">
              <select aria-label="目录筛选" className="ui-select max-w-40" onFocus={() => void loadFolders()} value={filterValue(q, 'in')} onChange={(e) => changeQuery(changeFilter(q, 'in', e.target.value))}>
                <option value="">所有目录</option>
                {folderOptions.map((item) => <option key={item.id} value={item.id}>{item.label}</option>)}
              </select>
              <input className="ui-input max-w-28" aria-label="标签筛选" placeholder="标签" value={filterValue(q, 'tag')} onChange={(e) => changeQuery(changeFilter(q, 'tag', e.target.value))} />
              <select aria-label="内容类型" className="ui-select max-w-32" value={filterValue(q, 'has')} onChange={(e) => changeQuery(changeFilter(q, 'has', e.target.value))}>
                <option value="">内容类型</option>
                {['image', 'file', 'audio', 'diagram', 'link', 'locked'].map((key, i) => <option key={key} value={key}>{['图片', '附件', '音频', '图表', '链接', '加密'][i]}</option>)}
              </select>
              <input aria-label="起始日期" type="date" className="ui-input max-w-40" value={filterValue(q, 'after')} onChange={(e) => changeQuery(changeFilter(q, 'after', e.target.value))} />
              <button className="ui-btn ui-btn-sm" type="button" disabled={rebuilding} onClick={() => void rebuild()}>{rebuilding ? '正在重建…' : '重建索引'}</button>
              {q && <>
                <input className="ui-input max-w-36" placeholder="智能视图名" value={viewName} onChange={(e) => setViewName(e.target.value)} />
                <button className="ui-btn ui-btn-sm" disabled={!viewName.trim()} type="button" onClick={() => void saveView()}>保存视图</button>
                <button className="ui-btn ui-btn-sm" type="button" onClick={() => { onClose(); window.dispatchEvent(new CustomEvent('notes:ask-search', { detail: { query: q } })) }}>用这些结果提问</button>
              </>}
            </div>}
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
                <div className="flex gap-1">
                  {!!offset && <button className="ui-btn ui-btn-sm" type="button" onClick={() => setOffset(Math.max(0, offset - 80))}>上一页</button>}
                  {res.has_more && <button className="ui-btn ui-btn-sm" type="button" onClick={() => setOffset(res.next_offset || 0)}>下一页</button>}
                </div>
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
                  res.hits.map((h, i) => (
                    <button
                      key={h.id}
                      id={'note-search-entry-' + i}
                      type="button"
                      onClick={() => setSelectedId(h.id)}
                      onDoubleClick={() => {
                        jump(h)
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
                          jump(selectedHit, position)
                        }}
                        className="ui-btn ui-btn-primary ui-btn-sm shrink-0"
                      >
                        打开笔记
                      </button>
                    </div>
                    <div className="flex flex-wrap items-center gap-1 text-xs">
                      {!!selectedHit.matches?.length && <>
                        <button type="button" className="ui-btn ui-btn-sm" disabled={!position} onClick={() => setPosition(position - 1)}>上一处</button>
                        {position + 1} / {selectedHit.matches.length}
                        <button type="button" className="ui-btn ui-btn-sm" disabled={position + 1 >= selectedHit.matches.length} onClick={() => setPosition(position + 1)}>下一处</button>
                      </>}
                      {!scope.noteId && <button type="button" className="ui-btn ui-btn-sm" onClick={() => jump(selectedHit, position, true)}>右栏打开</button>}
                    </div>
                    {selectedHit.locked ? (
                      <div className="text-[12.5px] text-muted">此笔记已加密，仅匹配标题，解锁后可查看正文。</div>
                    ) : selectedHit.matches && selectedHit.matches.length > 0 ? (
                      <div className="space-y-2">
                        {selectedHit.matches.map((m, idx) => (
                          <button key={idx} type="button" onClick={() => jump(selectedHit, idx)} className={`block w-full rounded-md border p-2 text-left text-[12.5px] leading-relaxed text-body ${position === idx ? 'border-primary bg-primary-soft' : 'border-hairline-soft bg-surface/50'}`}>
                            <div className="mb-0.5 text-[11px] text-muted-soft">第 {m.paragraph_index + 1} 段</div>
                            <div>{highlight(m.snippet, m.needle)}</div>
                          </button>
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

            <div className="text-xs text-muted">当前范围 · {scope.noteId ? '活动笔记' : q.trim() || '全部可写笔记'}</div>
            {failed.length > 0 && <Notice tone="warn" icon={AlertTriangle}>{failed.join('；')}</Notice>}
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
