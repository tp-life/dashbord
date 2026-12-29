import { useCallback, useEffect, useState } from 'react'
import { Clock, EyeOff, FileText, Flame, FolderKanban, Loader2, Plus, Trash2, X } from 'lucide-react'
import { Dialog, Segmented, useShell } from './runtime'
import { readingApi, viewsApi, type Note, type QuickAccessResponse, type SavedView } from './api'

/**
 * 快捷访问（继续阅读 / 最近访问 20 篇 / 常用 8 篇）与智能视图面板（内置视图 + 自定义视图）。
 */
export function QuickAccessViewsDialog({
  open,
  onClose,
  onOpenNote,
}: {
  open: boolean
  onClose: () => void
  onOpenNote: (noteId: string) => void
}) {
  const { notify } = useShell()
  const [tab, setTab] = useState<'quick' | 'views'>('quick')
  const [qa, setQa] = useState<QuickAccessResponse | null>(null)
  const [builtinViews, setBuiltinViews] = useState<SavedView[]>([])
  const [customViews, setCustomViews] = useState<SavedView[]>([])
  const [activeViewId, setActiveViewId] = useState('builtin:uncategorized')
  const [viewNotes, setViewNotes] = useState<Note[] | null>(null)
  const [loading, setLoading] = useState(false)
  const [newName, setNewName] = useState('')
  const [newQuery, setNewQuery] = useState('')

  const loadQuick = useCallback(async () => {
    setLoading(true)
    try {
      setQa(await readingApi.quickAccess())
    } catch (e: any) {
      notify('加载快捷访问失败：' + e.message, true)
    } finally {
      setLoading(false)
    }
  }, [notify])

  const loadViews = useCallback(async () => {
    try {
      const r = await viewsApi.list()
      setBuiltinViews(r.builtin || [])
      setCustomViews(r.custom || [])
    } catch (e: any) {
      notify('加载智能视图失败：' + e.message, true)
    }
  }, [notify])

  useEffect(() => {
    if (!open) return
    void loadQuick()
    void loadViews()
  }, [open, loadQuick, loadViews])

  useEffect(() => {
    if (!open || tab !== 'views' || !activeViewId) return
    setViewNotes(null)
    viewsApi
      .evalNotes(activeViewId)
      .then(setViewNotes)
      .catch(() => setViewNotes([]))
  }, [open, tab, activeViewId])

  const toggleTracking = async () => {
    if (!qa) return
    try {
      const r = await readingApi.setTracking(!qa.tracking_enabled)
      setQa({ ...qa, tracking_enabled: r.enabled })
      notify(r.enabled ? '已开启阅读访问记录' : '已关闭阅读访问记录')
    } catch (e: any) {
      notify('设置失败：' + e.message, true)
    }
  }

  const clearHistory = async () => {
    try {
      await readingApi.clearHistory()
      notify('已清空最近访问与常用记录（同步至其他设备）')
      await loadQuick()
    } catch (e: any) {
      notify('清空失败：' + e.message, true)
    }
  }

  const removeItem = async (noteId: string) => {
    try {
      await readingApi.removeHistoryItem(noteId)
      await loadQuick()
    } catch (e: any) {
      notify('移除失败：' + e.message, true)
    }
  }

  const createView = async (e: React.FormEvent) => {
    e.preventDefault()
    if (!newName.trim()) return
    try {
      const saved = await viewsApi.save({ name: newName.trim(), query: newQuery.trim(), icon: '🔎' })
      setNewName('')
      setNewQuery('')
      await loadViews()
      setActiveViewId(saved.id)
      notify(`已保存智能视图：${saved.name}`)
    } catch (err: any) {
      notify('保存视图失败：' + err.message, true)
    }
  }

  const deleteView = async (id: string) => {
    try {
      await viewsApi.remove(id)
      await loadViews()
      if (activeViewId === id) setActiveViewId('builtin:uncategorized')
      notify('已删除自定义视图')
    } catch (err: any) {
      notify('删除失败：' + err.message, true)
    }
  }

  return (
    <Dialog open={open} onClose={onClose} title="快捷访问与智能视图" wide>
      <div className="space-y-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <Segmented<'quick' | 'views'>
            value={tab}
            onChange={setTab}
            options={[
              { value: 'quick', label: '快捷访问' },
              { value: 'views', label: '智能视图' },
            ]}
          />
          {tab === 'quick' && qa && (
            <div className="flex items-center gap-2 text-[12px]">
              <button type="button" onClick={() => void toggleTracking()} className="ui-btn ui-btn-ghost ui-btn-sm">
                <EyeOff className="h-3.5 w-3.5" />
                {qa.tracking_enabled ? '关闭访问记录' : '开启访问记录'}
              </button>
              <button type="button" onClick={() => void clearHistory()} className="ui-btn ui-btn-ghost ui-btn-sm text-tone-error">
                <Trash2 className="h-3.5 w-3.5" /> 清空记录
              </button>
            </div>
          )}
        </div>

        {tab === 'quick' ? (
          loading && !qa ? (
            <div className="flex items-center justify-center py-12 text-muted">
              <Loader2 className="h-5 w-5 animate-spin" />
            </div>
          ) : (
            <div className="grid max-h-[55vh] grid-cols-1 gap-3 overflow-y-auto sm:grid-cols-2">
              <div className="rounded-lg border border-hairline-soft bg-surface/40 p-2.5">
                <div className="mb-2 flex items-center gap-1.5 text-[12.5px] font-medium text-ink">
                  <Clock className="h-3.5 w-3.5 text-muted" /> 最近访问（最多 20 篇）
                </div>
                {!qa?.recent.length ? (
                  <div className="py-8 text-center text-[12px] text-muted-soft">暂无最近访问记录</div>
                ) : (
                  qa.recent.map((it) => (
                    <div key={it.note_id} className="group flex items-center justify-between gap-1 rounded px-2 py-1.5 hover:bg-surface-strong">
                      <button
                        type="button"
                        onClick={() => {
                          onOpenNote(it.note_id)
                          onClose()
                        }}
                        className="flex min-w-0 flex-1 items-center gap-1.5 text-left text-[13px] text-ink"
                      >
                        <FileText className="h-3.5 w-3.5 shrink-0 text-muted" />
                        <span className="truncate">{it.title || '无标题'}</span>
                        {it.scroll_ratio > 0.05 && (
                          <span className="shrink-0 text-[11px] text-muted-soft">{Math.round(it.scroll_ratio * 100)}%</span>
                        )}
                      </button>
                      <button
                        type="button"
                        aria-label="移除"
                        onClick={() => void removeItem(it.note_id)}
                        className="ui-icon-btn h-6 w-6 opacity-0 group-hover:opacity-100"
                      >
                        <X className="h-3 w-3" />
                      </button>
                    </div>
                  ))
                )}
              </div>

              <div className="rounded-lg border border-hairline-soft bg-surface/40 p-2.5">
                <div className="mb-2 flex items-center gap-1.5 text-[12.5px] font-medium text-ink">
                  <Flame className="h-3.5 w-3.5 text-muted" /> 常用笔记（最多 8 篇）
                </div>
                {!qa?.frequent.length ? (
                  <div className="py-8 text-center text-[12px] text-muted-soft">暂无常用记录</div>
                ) : (
                  qa.frequent.map((it) => (
                    <button
                      key={it.note_id}
                      type="button"
                      onClick={() => {
                        onOpenNote(it.note_id)
                        onClose()
                      }}
                      className="flex w-full items-center justify-between gap-2 rounded px-2 py-1.5 text-left text-[13px] text-ink hover:bg-surface-strong"
                    >
                      <span className="flex min-w-0 items-center gap-1.5 truncate">
                        <FileText className="h-3.5 w-3.5 shrink-0 text-muted" />
                        <span className="truncate">{it.title || '无标题'}</span>
                      </span>
                      <span className="shrink-0 text-[11px] text-muted-soft">{it.visit_count} 次</span>
                    </button>
                  ))
                )}
              </div>
            </div>
          )
        ) : (
          <div className="space-y-3">
            <form onSubmit={createView} className="flex flex-wrap gap-2">
              <input
                type="text"
                value={newName}
                onChange={(e) => setNewName(e.target.value)}
                placeholder="新智能视图名称"
                className="ui-input min-w-[140px] flex-1"
              />
              <input
                type="text"
                value={newQuery}
                onChange={(e) => setNewQuery(e.target.value)}
                placeholder="查询条件（如 tag:技术 after:2026-12-01）"
                className="ui-input min-w-[200px] flex-[2]"
              />
              <button type="submit" disabled={!newName.trim()} className="ui-btn ui-btn-primary ui-btn-sm">
                <Plus className="h-3.5 w-3.5" /> 保存视图
              </button>
            </form>

            <div className="grid max-h-[48vh] grid-cols-1 gap-3 overflow-hidden sm:grid-cols-3">
              <div className="overflow-y-auto rounded-lg border border-hairline-soft bg-surface/40 p-1.5">
                <div className="px-2 py-1 text-[11px] font-medium text-muted-soft">内置视图</div>
                {builtinViews.map((v) => (
                  <button
                    key={v.id}
                    type="button"
                    onClick={() => setActiveViewId(v.id)}
                    className={`mb-0.5 flex w-full items-center gap-1.5 rounded px-2 py-1.5 text-left text-[13px] ${
                      activeViewId === v.id ? 'bg-primary-soft/60 font-medium text-ink' : 'text-body hover:bg-surface-strong'
                    }`}
                  >
                    <span>{v.icon || '📁'}</span>
                    <span className="truncate">{v.name}</span>
                  </button>
                ))}
                {customViews.length > 0 && (
                  <>
                    <div className="mt-2 px-2 py-1 text-[11px] font-medium text-muted-soft">自定义视图</div>
                    {customViews.map((v) => (
                      <div key={v.id} className="group flex items-center gap-1">
                        <button
                          type="button"
                          onClick={() => setActiveViewId(v.id)}
                          className={`flex min-w-0 flex-1 items-center gap-1.5 rounded px-2 py-1.5 text-left text-[13px] ${
                            activeViewId === v.id ? 'bg-primary-soft/60 font-medium text-ink' : 'text-body hover:bg-surface-strong'
                          }`}
                        >
                          <FolderKanban className="h-3.5 w-3.5 shrink-0 text-muted" />
                          <span className="truncate">{v.name}</span>
                        </button>
                        <button
                          type="button"
                          aria-label="删除视图"
                          onClick={() => void deleteView(v.id)}
                          className="ui-icon-btn h-6 w-6 opacity-0 group-hover:opacity-100"
                        >
                          <Trash2 className="h-3 w-3 text-tone-error" />
                        </button>
                      </div>
                    ))}
                  </>
                )}
              </div>

              <div className="overflow-y-auto rounded-lg border border-hairline-soft bg-canvas p-2 sm:col-span-2">
                {viewNotes === null ? (
                  <div className="flex items-center justify-center py-12 text-muted">
                    <Loader2 className="h-5 w-5 animate-spin" />
                  </div>
                ) : viewNotes.length === 0 ? (
                  <div className="py-12 text-center text-[13px] text-muted-soft">此视图下暂无匹配笔记</div>
                ) : (
                  viewNotes.map((n) => (
                    <button
                      key={n.id}
                      type="button"
                      onClick={() => {
                        onOpenNote(n.id)
                        onClose()
                      }}
                      className="mb-1 flex w-full flex-col rounded-md px-2.5 py-2 text-left hover:bg-surface-strong"
                    >
                      <div className="truncate text-[13px] font-medium text-ink">{n.title || '无标题'}</div>
                      {n.excerpt && <div className="mt-0.5 line-clamp-1 text-[12px] text-muted">{n.locked ? '🔒 已加密' : n.excerpt}</div>}
                    </button>
                  ))
                )}
              </div>
            </div>
          </div>
        )}
      </div>
    </Dialog>
  )
}
