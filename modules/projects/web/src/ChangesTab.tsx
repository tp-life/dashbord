import { AIReviewButton, type AIApproval } from './AIReview'
/** 项目工作区变更、暂存与提交操作。 */
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import {
  Archive,
  Check,
  ChevronDown,
  ChevronRight,
  GitCommitHorizontal,
  Loader2,
  Minus,
  Plus,
  RefreshCw,
  RotateCcw,
  Sparkles,
  Trash2,
} from 'lucide-react'
import { useShell } from './runtime'
import { Card, EmptyState, Notice } from './runtime'
import { streamSSE } from './runtime'
import { FileHeader, PatchBody } from './DiffView'
import {
  gitOpsApi,
  projectAiApi,
  projectsApi,
  relTime,
  type FileChange,
  type FileDiff,
  type GitStatus,
  type HubProject,
  type StashEntry,
} from './api'

const KIND_MARK: Record<FileChange['kind'], { m: string; cls: string }> = {
  modified: { m: 'M', cls: 'text-tone-warn' },
  added: { m: 'A', cls: 'text-tone-ok' },
  deleted: { m: 'D', cls: 'text-tone-error' },
  renamed: { m: 'R', cls: 'text-tone-info' },
  typechange: { m: 'T', cls: 'text-tone-warn' },
  untracked: { m: 'U', cls: 'text-tone-ok' },
  conflict: { m: '!', cls: 'text-tone-error' },
}

/**
 * 展示项目工作区与提交编辑器。
 * @param props 包含 HubProject 项目、GitStatus 或空状态以及刷新、状态更新和版本变更回调。
 * @returns 变更面板的 React 元素，Git 操作失败时在面板中提示。
 */
export function ChangesTab({
  project,
  status,
  onReload,
  onStatusChanged,
  onBumped,
}: {
  project: HubProject
  status: GitStatus | null
  onReload: () => void
  onStatusChanged: (st: GitStatus, proj: HubProject) => void
  onBumped: () => void
}) {
  const { notify, confirm } = useShell()
  const [sel, setSel] = useState<{ path: string; staged: boolean } | null>(null)
  const [diff, setDiff] = useState<FileDiff | null>(null)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)

  // Commit composer state
  const [msg, setMsg] = useState('')
  const [amend, setAmend] = useState(false)
  const [aiReady, setAiReady] = useState(false)
  const [aiBusy, setAiBusy] = useState(false)
  const [aiStyle, setAiStyle] = useState<'conventional' | 'plain'>('conventional')
  const [aiLang, setAiLang] = useState<'zh' | 'en'>('zh')
  const aiAbort = useRef<AbortController | null>(null)

  // Stash panel state
  const [stashes, setStashes] = useState<StashEntry[]>([])
  const [stashOpen, setStashOpen] = useState(false)
  const [stashMsg, setStashMsg] = useState('')
  const [stashUntracked, setStashUntracked] = useState(true)

  const loadStashes = useCallback(() => {
    gitOpsApi.stashes(project.id).then(setStashes, () => setStashes([]))
  }, [project.id])

  useEffect(() => {
    loadStashes()
    projectAiApi.status().then((r) => setAiReady(r.configured), () => setAiReady(false))
  }, [loadStashes])

  useEffect(() => () => aiAbort.current?.abort(), [])

  const files = status?.files || []
  const groups = useMemo(() => {
    const staged = files.filter((f) => f.staged && f.kind !== 'untracked' && f.kind !== 'conflict')
    const unstaged = files.filter((f) => f.worktree !== '.' && f.kind !== 'untracked' && f.kind !== 'conflict')
    return [
      { key: 'conflict', title: '冲突', items: files.filter((f) => f.kind === 'conflict'), staged: false },
      { key: 'staged', title: '已暂存', items: staged, staged: true },
      { key: 'unstaged', title: '未暂存', items: unstaged, staged: false },
      { key: 'untracked', title: '未跟踪', items: files.filter((f) => f.kind === 'untracked'), staged: false },
    ].filter((gp) => gp.items.length > 0)
  }, [files])

  const stagedCount = useMemo(
    () => files.filter((f) => f.staged && f.kind !== 'untracked' && f.kind !== 'conflict').length,
    [files],
  )

  useEffect(() => {
    if (!sel) {
      setDiff(null)
      return
    }
    setDiff(null)
    setError('')
    projectsApi.workDiff(project.id, sel.path, sel.staged).then(setDiff, (e) => setError(e.message))
  }, [project.id, sel, status])

  const runStage = async (body: { paths?: string[]; all?: boolean }) => {
    setBusy(true)
    try {
      const r = await gitOpsApi.stage(project.id, body)
      onStatusChanged(r.status, r.project)
    } catch (e: any) {
      notify(e.message, true)
    } finally {
      setBusy(false)
    }
  }

  const runUnstage = async (body: { paths?: string[]; all?: boolean }) => {
    setBusy(true)
    try {
      const r = await gitOpsApi.unstage(project.id, body)
      onStatusChanged(r.status, r.project)
    } catch (e: any) {
      notify(e.message, true)
    } finally {
      setBusy(false)
    }
  }

  const runDiscard = (f: FileChange) => {
    const untracked = f.kind === 'untracked'
    confirm({
      title: untracked ? `删除未跟踪文件「${f.path}」？` : `丢弃「${f.path}」的未暂存改动？`,
      description: untracked ? '该文件尚未被 Git 跟踪，删除后无法恢复。' : '将恢复为暂存区或上次提交的版本，未保存的修改会丢失。',
      danger: true,
      confirmLabel: untracked ? '永久删除' : '丢弃改动',
      onConfirm: async () => {
        setBusy(true)
        try {
          const r = await gitOpsApi.discard(project.id, f.path, untracked)
          onStatusChanged(r.status, r.project)
          if (sel?.path === f.path) setSel(null)
          notify(untracked ? `已删除 ${f.path}` : `已丢弃 ${f.path} 的改动`)
        } catch (e: any) {
          notify(e.message, true)
        } finally {
          setBusy(false)
        }
      },
    })
  }

  const runCommit = async () => {
    if (!msg.trim()) {
      notify('请输入提交说明', true)
      return
    }
    setBusy(true)
    try {
      const r = await gitOpsApi.commit(project.id, msg.trim(), amend)
      onStatusChanged(r.status, r.project)
      setMsg('')
      setAmend(false)
      setSel(null)
      onBumped()
      notify(amend ? '已修补上次提交（--amend）' : '提交成功')
    } catch (e: any) {
      notify('提交失败：' + e.message, true)
    } finally {
      setBusy(false)
    }
  }

  /** 接收本次差异授权，返回 Promise<void>。只有确认后才清空草稿，模型失败时提示原因。 */
  const generateAI = async (approval: AIApproval) => {
    aiAbort.current?.abort()
    const ctrl = new AbortController()
    aiAbort.current = ctrl
    setAiBusy(true)
    setMsg('')
    let acc = ''
    try {
      await streamSSE(
        projectAiApi.commitMessageUrl(project.id),
        { style: aiStyle, lang: aiLang, ...approval },
        (delta) => {
          acc += delta
          setMsg(acc)
        },
        ctrl.signal,
      )
    } catch (e: any) {
      if (e.name !== 'AbortError') notify('AI 生成失败：' + e.message, true)
    } finally {
      setAiBusy(false)
    }
  }

  const runStash = async (action: 'push' | 'pop' | 'apply' | 'drop', ref?: string) => {
    const exec = async () => {
      setBusy(true)
      try {
        const r = await gitOpsApi.stash(project.id, {
          action,
          ref,
          message: action === 'push' ? stashMsg.trim() : undefined,
          include_untracked: action === 'push' ? stashUntracked : undefined,
        })
        if (r.status) onStatusChanged(r.status, r.project)
        setStashes(r.stashes || [])
        if (action === 'push') setStashMsg('')
        onBumped()
        notify(
          action === 'push'
            ? '已暂存改动到 Stash'
            : action === 'pop'
              ? '已弹出并恢复 Stash'
              : action === 'apply'
                ? '已应用 Stash'
                : '已删除 Stash',
        )
      } catch (e: any) {
        notify('Stash 操作失败：' + e.message, true)
      } finally {
        setBusy(false)
      }
    }
    if (action === 'drop') {
      confirm({
        title: `删除 ${ref || 'Stash'}？`,
        description: '删除后该暂存快照无法恢复。',
        danger: true,
        confirmLabel: '删除',
        onConfirm: exec,
      })
      return
    }
    await exec()
  }

  if (!status) return <div className="text-[13px] text-muted">加载中…</div>

  return (
    <div className="space-y-4">
      <div className="ui-card overflow-hidden">
        <div className="flex flex-wrap items-center gap-2 px-4 py-2.5">
          <button
            type="button"
            onClick={() => setStashOpen((v) => !v)}
            className="inline-flex items-center gap-1.5 text-[13px] font-medium text-ink"
          >
            {stashOpen ? <ChevronDown className="h-4 w-4 text-muted" /> : <ChevronRight className="h-4 w-4 text-muted" />}
            <Archive className="h-3.5 w-3.5 text-muted" />
            暂存区（Stash）
            <span className="rounded-full bg-surface-sunken px-2 font-mono text-[11px] text-muted">{stashes.length}</span>
          </button>
          {files.length > 0 && (
            <div className="ml-auto flex flex-wrap items-center gap-2">
              <input
                className="ui-input h-7 w-44 text-[12px]"
                placeholder="Stash 备注（可选）"
                value={stashMsg}
                onChange={(e) => setStashMsg(e.target.value)}
              />
              <label className="inline-flex items-center gap-1 text-[12px] text-muted">
                <input type="checkbox" checked={stashUntracked} onChange={(e) => setStashUntracked(e.target.checked)} />
                含未跟踪
              </label>
              <button type="button" className="ui-btn h-7 px-2.5 text-[12px]" disabled={busy} onClick={() => void runStash('push')}>
                暂存当前改动
              </button>
            </div>
          )}
        </div>
        {stashOpen && (
          <div className="border-t border-hairline-soft">
            {stashes.length === 0 ? (
              <div className="px-4 py-3 text-[12.5px] text-muted">暂无 Stash 记录</div>
            ) : (
              stashes.map((st) => (
                <div key={st.ref} className="flex flex-wrap items-center gap-2 border-b border-hairline-soft px-4 py-2 text-[12.5px] last:border-b-0">
                  <span className="font-mono text-[11.5px] text-tone-info">{st.ref}</span>
                  <span className="min-w-0 flex-1 truncate text-ink">{st.message}</span>
                  <span className="text-[11.5px] text-muted">{relTime(st.at)}</span>
                  <button type="button" className="ui-btn ui-btn-ghost h-6 px-2 text-[11.5px]" disabled={busy} onClick={() => void runStash('apply', st.ref)}>
                    应用
                  </button>
                  <button type="button" className="ui-btn h-6 px-2 text-[11.5px]" disabled={busy} onClick={() => void runStash('pop', st.ref)}>
                    弹出
                  </button>
                  <button type="button" className="ui-btn ui-btn-ghost h-6 px-1.5 text-tone-error" disabled={busy} onClick={() => void runStash('drop', st.ref)} title="删除">
                    <Trash2 className="h-3 w-3" />
                  </button>
                </div>
              ))
            )}
          </div>
        )}
      </div>

      {files.length === 0 ? (
        <EmptyState icon={GitCommitHorizontal} title="工作区是干净的" description="没有未提交的改动" />
      ) : (
        <div className="grid items-start gap-5 xl:grid-cols-[minmax(0,0.88fr)_minmax(0,1.32fr)]">
          <div className="space-y-4">
            <Card
              flush
              title={`${files.length} 个改动文件`}
              actions={
                <div className="flex items-center gap-1">
                  <button type="button" className="ui-btn ui-btn-ghost h-7 px-2 text-[12px]" disabled={busy} onClick={() => void runStage({ all: true })} title="暂存全部改动与新文件">
                    <Plus className="h-3.5 w-3.5" /> 全暂存
                  </button>
                  {stagedCount > 0 && (
                    <button type="button" className="ui-btn ui-btn-ghost h-7 px-2 text-[12px]" disabled={busy} onClick={() => void runUnstage({ all: true })} title="取消全部暂存">
                      <Minus className="h-3.5 w-3.5" /> 全取消
                    </button>
                  )}
                  <button type="button" className="ui-btn ui-btn-ghost h-7 px-2 text-[12px]" onClick={onReload}>
                    <RefreshCw className="h-3.5 w-3.5" />
                  </button>
                </div>
              }
            >
              <div className="max-h-[44vh] overflow-y-auto">
                {groups.map((gp) => (
                  <div key={gp.key}>
                    <div className="ui-eyebrow flex items-center justify-between bg-surface px-4 py-1.5">
                      <span>
                        {gp.title} · {gp.items.length}
                      </span>
                    </div>
                    {gp.items.map((f) => {
                      const mark = KIND_MARK[f.kind]
                      const slash = f.path.lastIndexOf('/')
                      const active = sel?.path === f.path && sel.staged === gp.staged
                      return (
                        <div
                          key={gp.key + f.path}
                          className={`group flex items-center gap-1.5 px-3 py-1.5 ${active ? 'bg-surface-sunken' : 'hover:bg-surface'}`}
                        >
                          <button
                            type="button"
                            onClick={() => setSel({ path: f.path, staged: gp.staged })}
                            className="flex min-w-0 flex-1 items-center gap-2 text-left"
                          >
                            <span className={`w-3 shrink-0 font-mono text-[12px] font-semibold ${mark.cls}`}>{mark.m}</span>
                            <span className="min-w-0 flex-1 truncate font-mono text-[12.5px]" title={f.orig_path ? `${f.orig_path} → ${f.path}` : f.path}>
                              <span className="text-ink">{f.path.slice(slash + 1)}</span>
                              {slash > 0 && <span className="ml-2 text-muted-soft">{f.path.slice(0, slash)}</span>}
                            </span>
                          </button>
                          <div className="flex shrink-0 items-center gap-0.5 opacity-100 sm:opacity-0 sm:group-hover:opacity-100">
                            {gp.staged ? (
                              <button
                                type="button"
                                className="rounded p-1 text-muted hover:bg-surface-strong hover:text-ink"
                                disabled={busy}
                                title="取消暂存"
                                onClick={() => void runUnstage({ paths: [f.path] })}
                              >
                                <Minus className="h-3.5 w-3.5" />
                              </button>
                            ) : (
                              <>
                                <button
                                  type="button"
                                  className="rounded p-1 text-muted hover:bg-surface-strong hover:text-tone-ok"
                                  disabled={busy}
                                  title="暂存此文件"
                                  onClick={() => void runStage({ paths: [f.path] })}
                                >
                                  <Plus className="h-3.5 w-3.5" />
                                </button>
                                {gp.key !== 'conflict' && (
                                  <button
                                    type="button"
                                    className="rounded p-1 text-muted hover:bg-surface-strong hover:text-tone-error"
                                    disabled={busy}
                                    title={f.kind === 'untracked' ? '删除未跟踪文件' : '丢弃改动'}
                                    onClick={() => runDiscard(f)}
                                  >
                                    <RotateCcw className="h-3.5 w-3.5" />
                                  </button>
                                )}
                              </>
                            )}
                          </div>
                        </div>
                      )
                    })}
                  </div>
                ))}
              </div>
            </Card>

            <Card
              title="提交"
              actions={
                aiReady ? (
                  <div className="flex items-center gap-1">
                    <select
                      className="ui-select h-7 w-auto py-0 text-[11.5px]"
                      value={`${aiStyle}:${aiLang}`}
                      onChange={(e) => {
                        const [st, lg] = e.target.value.split(':')
                        setAiStyle(st as 'conventional' | 'plain')
                        setAiLang(lg as 'zh' | 'en')
                      }}
                      title="AI 提交说明风格"
                    >
                      <option value="conventional:zh">规范 · 中文</option>
                      <option value="conventional:en">Conventional · EN</option>
                      <option value="plain:zh">简洁 · 中文</option>
                      <option value="plain:en">Plain · EN</option>
                    </select>
                    <AIReviewButton
                      type="button"
                      className="ui-btn h-7 px-2 text-[12px]"
                      disabled={aiBusy || busy}
                      url={projectAiApi.commitMessageUrl(project.id)}
                      input={{ style: aiStyle, lang: aiLang }}
                      onSend={generateAI}
                      title="预览改动范围并选择是否发送差异"
                    >
                      {aiBusy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Sparkles className="h-3.5 w-3.5 text-primary" />}
                      AI 生成
                    </AIReviewButton>
                  </div>
                ) : undefined
              }
            >
              <div className="space-y-2.5">
                <textarea
                  className="ui-textarea min-h-[84px] font-mono text-[12.5px] leading-relaxed"
                  placeholder="输入提交说明（用 task:12 关联任务，完成状态需手动更新）"
                  value={msg}
                  onChange={(e) => setMsg(e.target.value)}
                />
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <label className="inline-flex items-center gap-1.5 text-[12.5px] text-muted">
                    <input type="checkbox" checked={amend} onChange={(e) => setAmend(e.target.checked)} />
                    修补上次提交（--amend）
                  </label>
                  <button
                    type="button"
                    className="ui-btn ui-btn-primary h-8"
                    disabled={busy || aiBusy || !msg.trim() || (!amend && stagedCount === 0)}
                    title={!amend && stagedCount === 0 ? '请先暂存至少一个文件' : undefined}
                    onClick={() => void runCommit()}
                  >
                    {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Check className="h-3.5 w-3.5" />}
                    {amend ? '修补提交' : `提交 (${stagedCount})`}
                  </button>
                </div>
              </div>
            </Card>
          </div>

          <div className="xl:sticky xl:top-4">
            {error ? (
              <Notice tone="error">{error}</Notice>
            ) : !sel ? (
              <EmptyState icon={GitCommitHorizontal} title="选择一个文件" description="查看它与上次提交的差异" />
            ) : !diff ? (
              <div className="text-[13px] text-muted">加载中…</div>
            ) : (
              <div className="overflow-hidden rounded-md border border-hairline">
                <div className="bg-surface px-3 py-2">
                  <FileHeader diff={diff} />
                </div>
                <div className="max-h-[66vh] overflow-y-auto border-t border-hairline">
                  <PatchBody diff={diff} />
                </div>
              </div>
            )}
          </div>
        </div>
      )}
    </div>
  )
}
