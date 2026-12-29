import { useEffect, useMemo, useState } from 'react'
import { Bookmark, Clock, Copy, History, Loader2, RefreshCw, RotateCcw, Sparkles } from 'lucide-react'
import { useShell } from './runtime'
import { Drawer } from './runtime'
import { computeLineDiff } from './runtime'
import { Pill, Segmented, type Tone } from './runtime'
import { formatLocalDateTime, revisionsApi, type Note, type NoteRevision, type NoteRevisionDetail } from './api'
import { copyText } from './runtime'

const KIND_META: Record<string, { label: string; tone: Tone }> = {
  session: { label: '会话', tone: 'neutral' },
  external: { label: '外部', tone: 'info' },
  sync: { label: '同步', tone: 'warn' },
  restore: { label: '恢复前', tone: 'neutral' },
  manual: { label: '手动', tone: 'info' },
}

export function HistoryDrawer({
  note,
  currentContent,
  initialRevId,
  onClose,
  onRestored,
}: {
  note: Note
  currentContent: string
  initialRevId?: string
  onClose: () => void
  onRestored: (updated: Note) => void
}) {
  const { notify, confirm } = useShell()

  const [list, setList] = useState<NoteRevision[] | null>(null)
  const [selectedId, setSelectedId] = useState<string>(initialRevId || '')
  const [detail, setDetail] = useState<NoteRevisionDetail | null>(null)
  const [loadingDetail, setLoadingDetail] = useState(false)
  const [viewMode, setViewMode] = useState<'diff' | 'full'>('diff')
  const [manualLabel, setManualLabel] = useState('')
  const [savingManual, setSavingManual] = useState(false)
  const [restoring, setRestoring] = useState(false)

  const loadList = async () => {
    try {
      const revs = await revisionsApi.list(note.id)
      setList(revs)
      if (!selectedId && revs.length > 0) setSelectedId(initialRevId || revs[0].id)
    } catch (e: any) {
      notify(`加载历史版本失败：${e.message}`, true)
      setList([])
    }
  }

  useEffect(() => {
    void loadList()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [note.id])

  useEffect(() => {
    if (!selectedId) {
      setDetail(null)
      return
    }
    setLoadingDetail(true)
    revisionsApi
      .get(note.id, selectedId)
      .then(setDetail)
      .catch((e) => {
        notify(`加载版本内容失败：${e.message}`, true)
        setDetail(null)
      })
      .finally(() => setLoadingDetail(false))
  }, [note.id, selectedId, notify])

  const diffLines = useMemo(() => {
    if (!detail || detail.content === undefined) return []
    return computeLineDiff(detail.content, currentContent)
  }, [detail, currentContent])

  const saveManual = async (e: React.FormEvent) => {
    e.preventDefault()
    setSavingManual(true)
    try {
      const rev = await revisionsApi.create(note.id, manualLabel.trim() || '手动保存')
      setManualLabel('')
      notify('已保存当前版本（永久保留）')
      await loadList()
      if (rev?.id) setSelectedId(rev.id)
    } catch (err: any) {
      notify(`保存版本失败：${err.message}`, true)
    } finally {
      setSavingManual(false)
    }
  }

  const doRestore = () => {
    if (!detail) return
    confirm({
      title: '恢复到此历史版本？',
      description: '恢复前会自动将当前内容保存为一个「恢复前」快照，随时可以撤回。',
      confirmLabel: '恢复此版本',
      danger: false,
      onConfirm: async () => {
        setRestoring(true)
        try {
          const updated = await revisionsApi.restore(note.id, detail.id)
          notify('已恢复到所选版本')
          onRestored(updated)
          onClose()
        } catch (err: any) {
          notify(`恢复失败：${err.message}`, true)
        } finally {
          setRestoring(false)
        }
      },
    })
  }

  const doRestoreAsNew = async () => {
    if (!detail) return
    setRestoring(true)
    try {
      const created = await revisionsApi.restoreAsNew(note.id, detail.id)
      notify(`已恢复为新笔记：${created.title}`)
      onRestored(created)
      onClose()
    } catch (err: any) {
      notify(`恢复为新笔记失败：${err.message}`, true)
    } finally {
      setRestoring(false)
    }
  }

  return (
    <Drawer
      width="xl"
      flush
      title={
        <span className="inline-flex items-center gap-2">
          <History className="h-4 w-4 text-primary" />
          <span>历史版本（仅本机）</span>
          {list && <span className="font-mono text-[12px] font-normal tabular-nums text-muted">{list.length} 个版本</span>}
        </span>
      }
      headerExtra={
        <form onSubmit={saveManual} className="hidden items-center gap-1.5 sm:flex">
          <input
            value={manualLabel}
            onChange={(e) => setManualLabel(e.target.value)}
            placeholder="给当前版本起个名字…"
            className="ui-input ui-input-sm h-7 w-44 text-[12px]"
          />
          <button type="submit" disabled={savingManual} className="ui-btn ui-btn-sm">
            {savingManual ? <Loader2 className="h-3 w-3 animate-spin" /> : <Bookmark className="h-3 w-3" />}
            保存版本
          </button>
        </form>
      }
      onClose={onClose}
    >
      <div className="flex min-h-0 flex-1 flex-col md:flex-row">
        {/* Mobile manual snapshot form */}
        <form onSubmit={saveManual} className="flex shrink-0 items-center gap-1.5 border-b border-hairline bg-surface px-3 py-2 sm:hidden">
          <input
            value={manualLabel}
            onChange={(e) => setManualLabel(e.target.value)}
            placeholder="给当前版本起个名字…"
            className="ui-input ui-input-sm min-w-0 flex-1 text-[12px]"
          />
          <button type="submit" disabled={savingManual} className="ui-btn ui-btn-sm shrink-0">
            {savingManual ? <Loader2 className="h-3 w-3 animate-spin" /> : <Bookmark className="h-3 w-3" />}
            保存版本
          </button>
        </form>
        {/* Left revision list */}
        <div className="max-h-[30dvh] w-full shrink-0 overflow-y-auto border-b border-hairline bg-surface p-2.5 md:max-h-none md:w-64 md:border-b-0 md:border-r">
          {list === null ? (
            <div className="space-y-2 p-1">
              <div className="ui-skeleton h-14 rounded-lg" />
              <div className="ui-skeleton h-14 rounded-lg" />
              <div className="ui-skeleton h-14 rounded-lg" />
            </div>
          ) : list.length === 0 ? (
            <div className="px-3 py-10 text-center text-[12px] leading-relaxed text-muted">
              暂无历史版本。编辑间隔超过 10 分钟、外部写入或同步覆盖前会自动记录，也可以在右上角手动保存。
            </div>
          ) : (
            <div className="space-y-1.5">
              {list.map((r, idx) => {
                const prev = list[idx + 1]
                const delta = prev ? r.size - prev.size : 0
                const km = KIND_META[r.kind] || { label: r.kind, tone: 'neutral' as Tone }
                const active = r.id === selectedId
                const doRestoreAsNew = async () => {
    if (!detail) return
    setRestoring(true)
    try {
      const created = await revisionsApi.restoreAsNew(note.id, detail.id)
      notify(`已恢复为新笔记：${created.title}`)
      onRestored(created)
      onClose()
    } catch (err: any) {
      notify(`恢复为新笔记失败：${err.message}`, true)
    } finally {
      setRestoring(false)
    }
  }

  return (
                  <button
                    key={r.id}
                    type="button"
                    onClick={() => setSelectedId(r.id)}
                    className={`w-full rounded-lg border p-2.5 text-left transition-colors ${
                      active ? 'border-primary/40 bg-primary-soft/55' : 'border-transparent hover:bg-surface-strong/60'
                    }`}
                  >
                    <div className="flex items-center justify-between gap-1.5">
                      <Pill tone={km.tone}>{km.label}</Pill>
                      <span className="font-mono text-[11px] tabular-nums text-muted-soft">
                        {prev ? (delta >= 0 ? `+${delta}` : `${delta}`) : `${r.size}`} 字
                      </span>
                    </div>
                    <div className="mt-1.5 flex items-center gap-1 text-[12px] text-ink">
                      <Clock className="h-3 w-3 shrink-0 text-muted-soft" />
                      <span className="truncate font-mono text-[11px]">{formatLocalDateTime(r.created_at)}</span>
                    </div>
                    {r.label && <div className="mt-0.5 truncate text-[11px] text-muted">{r.label}</div>}
                  </button>
                )
              })}
            </div>
          )}
        </div>

        {/* Right diff / full content viewer */}
        <div className="flex min-w-0 flex-1 flex-col bg-canvas">
          {detail && (
            <div className="flex flex-wrap items-center justify-between gap-2 border-b border-hairline-soft bg-surface/60 px-4 py-2">
              <Segmented
                value={viewMode}
                onChange={setViewMode}
                options={[
                  { value: 'diff', label: '与当前版本对比' },
                  { value: 'full', label: '只看该版本全文' },
                ]}
              />
              <div className="flex items-center gap-2">
                {detail.content !== undefined && (
                  <button
                    type="button"
                    onClick={() =>
                      copyText(detail.content || '').then((ok) => (ok ? notify('已复制该版本全文') : notify('复制失败', true)))
                    }
                    className="ui-btn ui-btn-sm"
                  >
                    <Copy className="h-3.5 w-3.5" /> 复制全文
                  </button>
                )}
                <button type="button" disabled={restoring} onClick={() => void doRestoreAsNew()} className="ui-btn ui-btn-sm">
                  恢复为新笔记
                </button>
                <button type="button" disabled={restoring} onClick={doRestore} className="ui-btn ui-btn-primary ui-btn-sm">
                  {restoring ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <RotateCcw className="h-3.5 w-3.5" />}
                  恢复此版本
                </button>
              </div>
            </div>
          )}

          <div className="min-h-0 flex-1 overflow-y-auto p-4 font-mono text-[13px] leading-relaxed">
            {loadingDetail ? (
              <div className="space-y-2 p-2">
                <div className="ui-skeleton h-5 w-2/3" />
                <div className="ui-skeleton h-5 w-full" />
                <div className="ui-skeleton h-5 w-4/5" />
              </div>
            ) : !detail ? (
              <div className="py-16 text-center font-sans text-[13px] text-muted">选择左侧的历史版本查看详情与差异</div>
            ) : detail.locked && detail.content === undefined ? (
              <div className="flex flex-col items-center justify-center gap-2 py-16 text-center font-sans text-[13px] text-muted">
                <Sparkles className="h-5 w-5 text-tone-warn" />
                <div>该版本以密文保存，请先解锁笔记后再查看历史差异。</div>
              </div>
            ) : viewMode === 'full' ? (
              <pre className="whitespace-pre-wrap break-words text-body">{detail.content || '（空内容）'}</pre>
            ) : (
              <div className="space-y-px">
                <div className="mb-3 flex items-center gap-4 font-sans text-[12px] text-muted">
                  <span className="inline-flex items-center gap-1.5">
                    <span className="inline-block h-2.5 w-2.5 rounded-sm bg-tone-error-soft ring-1 ring-tone-error-line" /> 历史版本中有（当前已删）
                  </span>
                  <span className="inline-flex items-center gap-1.5">
                    <span className="inline-block h-2.5 w-2.5 rounded-sm bg-tone-ok-soft ring-1 ring-tone-ok-line" /> 当前版本新增
                  </span>
                </div>
                {diffLines.map((l, i) => (
                  <div
                    key={i}
                    className={`whitespace-pre-wrap break-words px-2 py-0.5 ${
                      l.kind === 'add'
                        ? 'bg-tone-ok-soft/65 text-tone-ok'
                        : l.kind === 'del'
                          ? 'bg-tone-error-soft/65 text-tone-error line-through decoration-tone-error/40'
                          : 'text-body'
                    }`}
                  >
                    <span className="mr-2 inline-block w-3 select-none opacity-60">{l.kind === 'add' ? '+' : l.kind === 'del' ? '-' : ' '}</span>
                    {l.text || ' '}
                  </div>
                ))}
              </div>
            )}
          </div>
        </div>
      </div>
    </Drawer>
  )
}

export { RefreshCw }
