/** 项目工作区变更、暂存与提交操作。 */
import { AIReviewButton, streamProjectAI, useAIInvalidation, type AIApproval } from './AIReview'
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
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
import { useGitReceipts, type GitInterruption } from './useGitReceipts'
import { useGitWriteAccess } from './useGitWriteAccess'
import { useShell } from './runtime'
import { Card, EmptyState, Notice } from './runtime'
import { useResourceSuspension } from './useResourceVisibility'
import { FileHeader, PatchBody } from './DiffView'
import { SequencePanel } from './SequencePanel'
import { HistoryReview } from './HistoryReview'
import { StashReview } from './StashReview'
import { PartialStage } from './PartialStage'
import {
  gitOpsApi,
  projectAiApi,
  projectsApi,
  relTime,
  type FileChange,
  type FileDiff,
  type GitStatus,
  type GitRecovery,
  type HubProject,
  type StashEntry,
  type StashSelection,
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
 * @param props 包含 HubProject 项目、GitStatus 或空状态以及中断核对、刷新、状态更新和版本变更回调。
 * @returns 变更面板的 React 元素，Git 操作失败时在面板中提示。
 */
export function ChangesTab({
  project,
  status,
  onReload,
  onInterrupted,
  onStatusChanged,
  onBumped,
}: {
  project: HubProject
  status: GitStatus | null
  onReload: () => void
  onInterrupted: GitInterruption
  onStatusChanged: (st: GitStatus, proj: HubProject) => void
  onBumped: () => void
}) {
  const { notify, confirm } = useShell()
  const write = useGitWriteAccess(project)
  const begin = useGitReceipts(JSON.stringify([project.id, project.local_dir]), write.available, onInterrupted)
  const [sel, setSel] = useState<{ path: string; staged: boolean } | null>(null)
  const recoveryRequest = useRef(0)
  // 项目变更或组件卸载后，使仍在飞行中的本机路径查询失效。
  useEffect(() => {
    setRecovery(undefined)
    return () => { recoveryRequest.current++ }
  }, [project.id, project.local_dir])
  const [recovery, setRecovery] = useState<{ project: string; rows: GitRecovery[] }>()
  const [partial, setPartial] = useState<{ project: string; path: string; staged: boolean; isCurrent: () => boolean }>()
  const [diff, setDiff] = useState<FileDiff | null>(null)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)

  // 手写的说明仅保留在当前工作树内。清空确认意图不应连带丢失手写内容。
  const [msg, setMsg] = useState('')
  const [history, setHistory] = useState<{ project: string; root?: string; draft?: { message: string; amend: boolean } }>()
  const [savedRefs, setSavedRefs] = useState<string[]>([])
  useEffect(() => { setHistory(undefined); setSavedRefs([]) }, [project.id, project.local_dir])
  const [amend, setAmend] = useState(false)
  const [aiReady, setAiReady] = useState(false)
  const [aiPreview, setAiPreview] = useState('')
  const [aiBusy, setAiBusy] = useState(false)
  const [aiStyle, setAiStyle] = useState<'conventional' | 'plain'>('conventional')
  const [aiLang, setAiLang] = useState<'zh' | 'en'>('zh')
  const aiAbort = useRef<AbortController | null>(null)

  // 储藏序号会变化，确认时保留初次选择的完整对象标识。
  const [stashes, setStashes] = useState<StashEntry[]>([])
  const [stashOpen, setStashOpen] = useState(false)
  const [stashMsg, setStashMsg] = useState('')
  const [stashUntracked, setStashUntracked] = useState(true)

  const [review, setReview] = useState<{ entry: StashEntry; action: StashSelection['action'] }>()
  const [stashError, setStashError] = useState('')
  const [stashOutcome, setStashOutcome] = useState('')
  const requestId = useRef(0)

  /** 无参数，启动当前工作树的储藏读取，无返回值。仅接受最新回包，读取失败不误报列表为空。 */
  const loadStashes = useCallback(() => {
    const id = ++requestId.current
    gitOpsApi.stashes(project.id).then(rows => {
      if (id !== requestId.current) return
      setStashes(rows)
      setStashError('')
    }, () => {
      if (id === requestId.current) setStashError('无法读取储藏列表，请刷新重试')
    })
  }, [project.id, project.local_dir])

  useEffect(() => {
    setReview(undefined)
    setStashOutcome('')
    setStashes([])
    loadStashes()
    return () => { requestId.current++ }
  }, [loadStashes])

  useEffect(() => {
    // 没有提交入口时无需探测生成能力。旧项目的响应不能开启当前项目的提交助手。
    setAiReady(false)
    if (!write.available) return
    let active = true
    projectAiApi.status().then(r => { if (active) setAiReady(r.configured) }, () => {
      // 状态读取失败时保持关闭，仍可手动编辑提交说明。
    })
    return () => { active = false }
  }, [project.id, project.local_dir, write.available])

  /** 无参数及返回值。丢弃仍在生成的临时内容，保留已编辑的提交说明。多次撤权无需重复请求。 */
  const discardAI = () => {
    aiAbort.current?.abort()
    aiAbort.current = null
    setAiPreview('')
    setAiBusy(false)
  }
  // 只清除依赖写权限的预览、批准和生成内容，保留当前文件选择和同一工作树内手写的说明。
  useLayoutEffect(() => {
    if (write.available) return
    discardAI()
    setHistory(undefined)
    setPartial(undefined)
    setReview(undefined)
    setAmend(false)
  }, [write.available])
  useAIInvalidation(discardAI)
  // 单独收到恢复联网事件时也会更换可见周期。检查打开时保存的授权，不能用重新渲染后的授权接续旧选行。
  useLayoutEffect(() => {
    if (partial && !partial.isCurrent()) setPartial(undefined)
  }, [partial, write.isCurrent])
  // 不再使用切到后台之前授权的补丁、储藏或生成结果。手写提交说明由历史弹窗自行保留。
  useResourceSuspension(() => {
    discardAI()
    setPartial(undefined)
    setReview(undefined)
  })
  // 在新项目首次绘制前清除上个项目的说明。迟到的回调不能再写入新的编辑框。
  useLayoutEffect(() => {
    discardAI()
    setPartial(undefined)
    setSel(null)
    setDiff(null)
    setReview(undefined)
    setMsg('')
    return () => { aiAbort.current?.abort() }
  }, [project.id, project.local_dir])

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
    // 切换文件或暂存方向后丢弃上次读取的晚到结果，避免文件标题与选行目标错位。
    let active = true
    projectsApi.workDiff(project.id, sel.path, sel.staged).then(
      data => { if (active) setDiff(data) },
      reason => { if (active) setError(reason.message) },
    )
    return () => { active = false }
  }, [project.id, project.local_dir, sel, status])

  /** 接收 action（暂存方向字符串）和 body（路径或全部标志对象），返回异步完成信号。断线时保留核对提示，不重试。 */
  async function updateIndex(action: 'stage' | 'unstage', body: { paths?: string[]; all?: boolean }) {
    if (!write.isCurrent()) return
    const finish = begin('index')
    let verified = false
    setBusy(true)
    try {
      const r = await gitOpsApi[action](project.id, body)
      if (!write.isCurrent()) return
      if (!r.status || r.project?.id !== project.id || r.project.local_dir !== project.local_dir) {
        throw new Error('未收到匹配的索引回执')
      }
      verified = true
      onStatusChanged(r.status, r.project)
    } catch (reason) {
      if (write.isCurrent()) notify(reason instanceof Error ? reason.message : '请刷新仓库核对索引', true)
    } finally {
      finish(verified)
      setBusy(false)
    }
  }

  /** 无参数，返回当前工作树恢复位置的读取结果。读取失败保留当前页已取得的回执。 */
  async function readRecoveries() {
    const request = ++recoveryRequest.current
    try {
      const result = await gitOpsApi.recoveries(project.id)
      if (request !== recoveryRequest.current) return
      setRecovery({ project: project.id, rows: result.files })
    } catch (reason) {
      if (request === recoveryRequest.current) notify(reason instanceof Error ? reason.message : '无法读取恢复列表', true)
    }
  }

  /** 接收 f（列表项），返回异步核对结果。弹窗只批准服务端重新获取的精确版本，失败不隐式重试。 */
  async function runDiscard(f: FileChange) {
    if (!write.isCurrent()) return
    const untracked = f.kind === 'untracked'
    setBusy(true)
    try {
      const view = await gitOpsApi.discardPreview(project.id, f.path, untracked)
      // 摘要缺失时不能打开确认框，尤其不能把已删除文件误报为有原件可恢复。
      if (typeof view.token !== 'string' || !/^[a-f0-9]{64}$/.test(view.token) || view.untracked !== untracked || typeof view.missing !== 'boolean' ||
        !Number.isSafeInteger(view.size) || view.size < 0) throw new Error('丢弃预览不完整，请重新核对文件')
      // 预览读取和宿主确认都跨越异步边界。切换目录、撤权或离开面板后旧确认不能再提示或提交。
      if (!write.isCurrent()) return
      const details = view.missing ? '该文件已从工作区删除，将从索引还原。'
        : (untracked ? '从工作区移出当前文件。' : '将工作区文件还原为当前索引内容。') +
          '原件（' + view.size.toLocaleString() + ' 字节）保留在此工作树的 Git 私有目录。原件可能含敏感内容，需手动清理，移除工作树前请另存。'
      confirm({
        title: untracked ? '移出未跟踪文件「' + f.path + '」？' : '丢弃「' + f.path + '」的未暂存改动？',
        description: details,
        danger: true,
        confirmLabel: untracked ? '保留原件并移出' : '还原工作区文件',
        /** 无参数，返回本次确认的执行结果。失去回执时重新列出本机原件，避免重复丢弃新内容。 */
        onConfirm: async () => {
          if (!write.isCurrent()) return
          setBusy(true)
          const finish = begin('discard')
          let verified = false
          try {
            const r = await gitOpsApi.discard(project.id, f.path, untracked, view.token)
            if (!write.isCurrent()) return
            if (r.project?.id !== project.id || r.project.local_dir !== project.local_dir ||
              (!view.missing && (r.recovery?.path !== f.path || !r.recovery.original))) {
              throw new Error('未收到匹配的丢弃回执，请核对本机恢复列表')
            }
            verified = true
            if (r.status) onStatusChanged(r.status, r.project)
            else onReload()
            if (sel?.path === f.path) setSel(null)
            if (r.recovery) {
              setRecovery({ project: project.id, rows: [r.recovery] })
              void readRecoveries()
            }
            notify(untracked ? '已移出文件并保留本机原件' : '已还原工作区文件')
          } catch (reason) {
            if (!write.isCurrent()) return
            notify(reason instanceof Error ? reason.message : '请核对变更和恢复列表', true)
            onReload()
            void readRecoveries()
          } finally { finish(verified); setBusy(false) }
        },
      })
    } catch (reason) {
      if (write.isCurrent()) notify(reason instanceof Error ? reason.message : '无法核对当前文件', true)
    } finally { setBusy(false) }
  }

  /** 接收 approval（AIApproval，已核对的授权），返回 Promise<void>。只在收到完整回答后替换草稿，失败保留原文。 */
  const generateAI = async (approval: AIApproval) => {
    if (!write.isCurrent()) return
    aiAbort.current?.abort()
    const ctrl = new AbortController()
    aiAbort.current = ctrl
    setAiBusy(true)
    setAiPreview('')
    try {
      const result = await streamProjectAI(
        projectAiApi.commitMessageUrl(project.id),
        { style: aiStyle, lang: aiLang, ...approval },
        setAiPreview,
        ctrl.signal,
      )
      if (!ctrl.signal.aborted && aiAbort.current === ctrl) setMsg(result)
    } catch (e: any) {
      if (!ctrl.signal.aborted && e.name !== 'AbortError') notify('AI 生成失败：' + e.message, true)
    } finally {
      if (aiAbort.current === ctrl) {
        aiAbort.current = null
        setAiPreview('')
        setAiBusy(false)
      }
    }
  }

  /** 接收可选的已批准操作，缺省时保存当前改动。返回异步执行结果，部分成功时也刷新，禁止自动重发。 */
  async function runStash(selection?: StashSelection & { token: string }) {
    if (!write.isCurrent()) return
    setBusy(true)
    setStashError('')
    setStashOutcome('')
    const finish = begin('stash')
    let verified = false
    try {
      const r = await gitOpsApi.stash(project.id, selection ?? {
        action: 'push', message: stashMsg.trim(), include_untracked: stashUntracked,
      })
      if (!write.isCurrent()) return
      if (r.ok !== true || r.project?.id !== project.id || r.project.local_dir !== project.local_dir) {
        throw new Error('未收到匹配的储藏回执')
      }
      verified = true
      if (r.status) onStatusChanged(r.status, r.project)
      else onReload()
      if (r.stashes) {
        requestId.current++
        setStashes(r.stashes)
      } else loadStashes()
      if (!selection) setStashMsg('')
      setStashOpen(true)
      notify(selection ? { apply: '已应用，保留原储藏', pop: '已应用并移除原储藏', drop: '已删除储藏', branch: '已在新分支恢复，保留原储藏' }[selection.action] : '已储藏当前改动')
    } catch (reason) {
      if (!write.isCurrent()) return
      const message = reason instanceof Error ? reason.message : '未收到操作回执，请重新核对工作树'
      setStashOpen(true)
      notify(message, true)
      onReload()
      loadStashes()
      setStashOutcome(message)
    } finally {
      finish(verified)
      if (write.isCurrent()) {
        setReview(undefined)
        onBumped()
      }
      setBusy(false)
    }
  }

  if (!status) return <div className="text-[13px] text-muted">加载中…</div>

  return (
    <div className="space-y-4">
      {/* 同一文件切换到冲突视图后滚动到差异。序列中断和成功均刷新本机仓库，不自动提交已暂存文件。 */}
      {!write.available && <Notice tone="info">当前工作树为只读。仍可查看文件差异、储藏和操作进度。</Notice>}
      <SequencePanel key={JSON.stringify([project.id, project.local_dir, write.available])} writable={write.available} project={project} status={status}
        disabled={busy || aiBusy} select={path => {
          setSel({ path, staged: false })
          document.getElementById('project-work-diff')?.scrollIntoView({ block: 'nearest' })
        }} changed={reply => {
          if (reply?.status) onStatusChanged(reply.status, reply.project)
          else onReload()
          setSel(null)
          setSavedRefs(reply?.recovery || [])
          if (reply?.backups) void readRecoveries()
          onBumped()
        }} />
      {/* 仅接受当前项目与工作树的回执。失败时重新加载状态并保留原始提交草稿。 */}
      {write.available && history?.project === project.id && history.root === project.local_dir &&
        <HistoryReview project={project} initial={history.draft} close={() => setHistory(undefined)}
          changed={reply => {
            if (reply?.status) onStatusChanged(reply.status, reply.project)
            else onReload()
            onBumped()
            if (!reply) return
            if (history.draft) { setMsg(''); setAmend(false) }
            setSel(null)
            setHistory(undefined)
            setSavedRefs(reply.recovery)
            notify(history.draft ? '提交完成' : '历史操作已完成')
          }} />}
      {savedRefs.length > 0 && <div role="status" className="ui-card space-y-1 p-3 text-xs">
        <div className="flex items-center justify-between">
          <strong>已保留本机恢复点，可从「历史与恢复」新建分支</strong>
          <button type="button" className="ui-btn ui-btn-ghost" onClick={() => setSavedRefs([])}>关闭</button>
        </div>
        {savedRefs.map(ref => <code className="block select-all break-all" key={ref}>{ref}</code>)}
      </div>}
      {write.available && review && <StashReview project={project.id} entry={review.entry} action={review.action}
        close={() => setReview(undefined)} submit={runStash} />}
      {recovery?.project === project.id && <section className="ui-card space-y-2 p-3 text-xs">
        <div className="flex items-center justify-between">
          <strong>本工作树保留的原件</strong>
          <button type="button" className="ui-btn ui-btn-ghost" onClick={() => { recoveryRequest.current++; setRecovery(undefined) }}>收起</button>
        </div>
        {!recovery.rows.length ? <p>暂无可恢复文件。</p> : <>
          <p className="text-muted">请从下方位置复制原件到新文件，比较后再决定是否覆盖。副本可能包含敏感内容，不同步、不备份。请手动清理不需要的副本，移除工作树前另存需要的内容。</p>
          <ul className="max-h-52 space-y-2 overflow-auto">{recovery.rows.map(row =>
            <li key={row.original} className="break-all border-t border-hairline pt-2">
              <p>{row.path} · {row.source === 'index' ? '暂存版本' : row.source === 'worktree' ? '工作区版本' : '移出原件'} · {new Date(row.at).toLocaleString()}</p>
              <code className="select-all">{row.original}</code>
            </li>)}</ul>
        </>}
      </section>}
      <div className="ui-card overflow-hidden">
        <div className="flex flex-wrap items-center gap-2 px-4 py-2.5">
          <button
            type="button"
            onClick={() => setStashOpen((v) => !v)}
            className="inline-flex items-center gap-1.5 text-[13px] font-medium text-ink"
          >
            {stashOpen ? <ChevronDown className="h-4 w-4 text-muted" /> : <ChevronRight className="h-4 w-4 text-muted" />}
            <Archive className="h-3.5 w-3.5 text-muted" />
            储藏（Stash）
            <span className="rounded-full bg-surface-sunken px-2 font-mono text-[11px] text-muted">{stashes.length}</span>
          </button>
          <button type="button" className="ui-btn ui-btn-ghost text-xs" onClick={() => void readRecoveries()}>本机恢复列表</button>
          {write.available && <button type="button" className="ui-btn ui-btn-ghost text-xs" disabled={busy || aiBusy}
            onClick={() => setHistory({ project: project.id, root: project.local_dir })}>历史与恢复</button>}
          {write.available && files.length > 0 && (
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
              <button type="button" className="ui-btn h-7 px-2.5 text-[12px]" disabled={busy} onClick={() => void runStash()}>
                储藏当前改动
              </button>
            </div>
          )}
        </div>
        {stashOpen && (
          <div className="border-t border-hairline-soft">
            <div className="flex items-center justify-between gap-2 px-4 py-2 text-xs">
              <span className="text-muted">{write.available ? '应用和新分支恢复都会保留原储藏' : '本机储藏记录'}</span>
              <button type="button" className="ui-btn ui-btn-ghost" disabled={busy} onClick={loadStashes}>刷新储藏</button>
            </div>
            {stashOutcome && <Notice tone="error">{stashOutcome}</Notice>}
            {stashError && <Notice tone="error">{stashError}</Notice>}
            {stashes.length === 0 ? (
              <div className="px-4 py-3 text-[12.5px] text-muted">{stashError ? '' : '暂无 Stash 记录'}</div>
            ) : (
              stashes.map((st) => (
                <div key={st.ref + st.oid} className="flex flex-wrap items-center gap-2 border-b border-hairline-soft px-4 py-2 text-[12.5px] last:border-b-0">
                  <span className="font-mono text-[11.5px] text-tone-info" title={st.oid}>{st.ref} · {st.oid.slice(0, 10)}</span>
                  <span className="min-w-0 flex-1 truncate text-ink">{st.message}</span>
                  <span className="text-[11.5px] text-muted">{relTime(st.at)}</span>
                  {write.available && <>
                    <button type="button" className="ui-btn ui-btn-ghost h-6 px-2 text-[11.5px]" disabled={busy} onClick={() => setReview({ entry: st, action: 'apply' })}>
                      应用
                    </button>
                    <button type="button" className="ui-btn h-6 px-2 text-[11.5px]" disabled={busy} onClick={() => setReview({ entry: st, action: 'pop' })}>
                      弹出
                    </button>
                    <button type="button" className="ui-btn h-6 px-2 text-xs" disabled={busy} onClick={() => setReview({ entry: st, action: 'branch' })}>
                      恢复到新分支
                    </button>
                    <button type="button" className="ui-btn ui-btn-ghost h-6 px-1.5 text-tone-error" disabled={busy} onClick={() => setReview({ entry: st, action: 'drop' })} title="删除">
                      <Trash2 className="h-3 w-3" />
                    </button>
                  </>}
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
                  {write.available && <button type="button" className="ui-btn ui-btn-ghost h-7 px-2 text-[12px]" disabled={busy} onClick={() => void updateIndex('stage', { all: true })} title="暂存全部改动与新文件">
                    <Plus className="h-3.5 w-3.5" /> 全暂存
                  </button>}
                  {write.available && stagedCount > 0 && (
                    <button type="button" className="ui-btn ui-btn-ghost h-7 px-2 text-[12px]" disabled={busy} onClick={() => void updateIndex('unstage', { all: true })} title="取消全部暂存">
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
                          {write.available && <div className="flex shrink-0 items-center gap-0.5 opacity-100 sm:opacity-0 sm:group-hover:opacity-100">
                            {gp.staged ? (
                              <button
                                type="button"
                                className="rounded p-1 text-muted hover:bg-surface-strong hover:text-ink"
                                disabled={busy}
                                title="取消暂存"
                                onClick={() => void updateIndex('unstage', { paths: [f.path] })}
                              >
                                <Minus className="h-3.5 w-3.5" />
                              </button>
                            ) : (
                              <>
                                <button
                                  type="button"
                                  className="rounded p-1 text-muted hover:bg-surface-strong hover:text-tone-ok"
                                  disabled={busy}
                                  title={gp.key === 'conflict' ? '已在本机解决冲突，暂存处理结果' : '暂存此文件'}
                                  onClick={() => void updateIndex('stage', { paths: [f.path] })}
                                >
                                  <Plus className="h-3.5 w-3.5" />
                                </button>
                                {gp.key !== 'conflict' && (
                                  <button
                                    type="button"
                                    className="rounded p-1 text-muted hover:bg-surface-strong hover:text-tone-error"
                                    disabled={busy}
                                    title={f.kind === 'untracked' ? '保留原件并移出工作区' : '丢弃改动'}
                                    onClick={() => void runDiscard(f)}
                                  >
                                    <RotateCcw className="h-3.5 w-3.5" />
                                  </button>
                                )}
                              </>
                            )}
                          </div>}
                        </div>
                      )
                    })}
                  </div>
                ))}
              </div>
            </Card>

            {write.available && <Card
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
                  value={aiBusy ? aiPreview : msg}
                  readOnly={aiBusy}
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
                    onClick={() => setHistory({ project: project.id, root: project.local_dir, draft: { message: msg.trim(), amend } })}
                  >
                    {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Check className="h-3.5 w-3.5" />}
                    {amend ? '核对修补范围' : `核对提交 (${stagedCount})`}
                  </button>
                </div>
              </div>
            </Card>}
          </div>

          <div id="project-work-diff" className="xl:sticky xl:top-4">
            {write.available && project.local_dir && partial?.project === project.id && <PartialStage key={JSON.stringify(partial)} {...partial}
              root={project.local_dir} begin={begin}
              close={() => setPartial(undefined)} refreshed={reply => {
                if (!write.isCurrent()) return
                setPartial(undefined)
                setSel(null)
                if (reply.status && reply.project) onStatusChanged(reply.status, reply.project)
                else onReload()
              }} />}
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
                  {write.available && (diff.status === 'M' && !diff.binary && !diff.truncated && (diff.additions > 0 || diff.deletions > 0) ? (
                    <button type="button" className="ui-btn mt-2 text-xs" disabled={busy}
                      onClick={() => {
                        if (write.isCurrent()) setPartial({ project: project.id, path: sel.path, staged: sel.staged, isCurrent: write.isCurrent })
                      }}>
                      {sel.staged ? '按块或行取消暂存' : '按块或行暂存'}
                    </button>
                  ) : <p className="mt-1 text-xs text-muted">此差异请按文件操作。</p>)}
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
