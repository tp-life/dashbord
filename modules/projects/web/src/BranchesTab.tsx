/** 本机分支列表和切换操作。自动保存的储藏只显示在当前项目，不写入任务和项目同步数据。 */
import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { ArrowDown, ArrowUp, GitBranch, Loader2, Plus, Tag as TagIcon, Trash2 } from 'lucide-react'
import { useShell } from './runtime'
import { useGitReceipts, type GitInterruption } from './useGitReceipts'
import { useGitWriteAccess } from './useGitWriteAccess'
import { WorktreesPanel } from './WorktreesPanel'
import { Dialog, Field } from './runtime'
import { Card, Notice } from './runtime'
import { gitOpsApi, isDirty, projectsApi, relTime, type BranchChoice, type BranchPlan, type GitRef, type GitStatus, type HubProject } from './api'

/** 接收项目参数对象（HubProject、GitStatus、刷新序号、中断提示和更新回调），返回分支视图。切换中断时保留恢复指引供用户核对。 */
export function BranchesTab({
  project,
  status,
  seq,
  onInterrupted,
  onStatusChanged,
  onRun,
  onBumped,
}: {
  project: HubProject
  status: GitStatus | null
  seq: number
  onInterrupted: GitInterruption
  onStatusChanged: (st: GitStatus, proj: HubProject) => void
  onRun: (id: string) => void
  onBumped: () => void
}) {
  const { notify, confirm } = useShell()
  const write = useGitWriteAccess(project)
  const begin = useGitReceipts(JSON.stringify([project.id, project.local_dir]), write.available, onInterrupted)
  const [refs, setRefs] = useState<GitRef[] | null>(null)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const attempt = useRef(0)
  const sending = useRef(false)
  const [creating, setCreating] = useState(false)
  const [newName, setNewName] = useState('')
  const [baseRef, setBaseRef] = useState('')
  const [stashNote, setStashNote] = useState('')
  useEffect(() => { setStashNote('') }, [project.id, project.local_dir])
  const [autoStash, setAutoStash] = useState(true)

  // 切换目录或撤权后废弃起点和新分支名，恢复权限时必须由用户重新发起。
  useEffect(() => {
    setCreating(false)
    setNewName('')
    setBaseRef('')
  }, [project.id, project.local_dir, write.available])

  // 宿主确认框可能跨刷新存活。新列表生效前作废旧序号，避免按已经消失的选项执行。
  useLayoutEffect(() => { attempt.current++ }, [project.id, project.local_dir, seq, write.available])

  // 只读模式仍可查看分支和标签。重新绑定、切换项目或收到刷新序号后，旧分支响应不能覆盖新列表。
  useEffect(() => {
    const controller = new AbortController()
    projectsApi.refs(project.id, controller.signal).then(
      (r) => {
        if (controller.signal.aborted) return
        setRefs(r)
        setError('')
      },
      (e) => { if (!controller.signal.aborted) setError(e.message) },
    )
    return () => controller.abort()
  }, [project.id, project.local_dir, seq])

  const dirty = isDirty(status || project.git)
  const localBranches = (refs || []).filter((r) => r.kind === 'local')

  /** 接收 choice（BranchChoice）、plan（BranchPlan）和 generation（number，当前确认序号）。
   * 返回执行的异步结果。每次批准只能发一次，若已经储藏但切换失败，保留服务器给出的对象号。 */
  async function apply(choice: BranchChoice, plan: BranchPlan, generation: number) {
    if (!write.isCurrent() || generation !== attempt.current || sending.current) return
    attempt.current++
    sending.current = true
    setBusy(true)
    const finish = begin('branch')
    let verified = false
    try {
      const reply = await gitOpsApi.branch(project.id, choice, plan.token)
      if (!write.isCurrent()) return
      const deleting = choice.action === 'delete'
      const branch = deleting ? plan.from_branch : choice.name
      const head = deleting ? plan.from_head : plan.target
      if (reply.ok !== true || reply.project?.local_dir !== project.local_dir || reply.token !== plan.token || reply.project?.id !== project.id ||
        reply.status?.branch !== branch || reply.status.head_sha !== head || !Array.isArray(reply.refs) ||
        (!!choice.auto_stash && plan.changes > 0 && !reply.saved?.oid)) {
        throw new Error('未收到匹配的分支回执，请刷新仓库并核对储藏列表')
      }
      verified = true
      setRefs(reply.refs)
      onStatusChanged(reply.status, reply.project)
      if (choice.action === 'create') { setNewName(''); setBaseRef('') }
      if (reply.saved) setStashNote('原改动已保留，打开变更页按对象号核对后恢复。' + reply.saved.oid)
      notify(deleting ? '已删除本地分支 ' + choice.name : '已切换到分支 ' + choice.name)
    } catch (reason) {
      if (!write.isCurrent()) return
      const message = reason instanceof Error ? reason.message : '请先核对本机分支和工作树'
      if (choice.auto_stash) setStashNote(message + '。请在变更页核对储藏列表和当前文件。')
      notify(message, true)
    } finally {
      finish(verified)
      sending.current = false
      setBusy(false)
      if (write.isCurrent()) onBumped()
    }
  }

  /** 接收 choice（BranchChoice，用户刚选择的动作），返回预览请求的完成通知。
   * 列表中的分支若已移动，先刷新再选。确认框展示真实起点与改动数量，取消不会触发自动储藏。 */
  async function preview(choice: BranchChoice) {
    if (!write.isCurrent() || !choice.name || sending.current) return
    const generation = ++attempt.current
    sending.current = true
    setBusy(true)
    try {
      const plan = await gitOpsApi.branchPreview(project.id, choice)
      if (!write.isCurrent() || generation !== attempt.current) return
      const start = choice.action === 'create' ? choice.base : choice.name
      const expected = start ? localBranches.find(row => row.name === start)?.sha : plan.from_head
      if (plan.project_id !== project.id || !expected || plan.target !== expected || !plan.from_head ||
        plan.choice?.name !== choice.name || plan.choice.action !== choice.action ||
        (plan.choice.base || '') !== (choice.base || '') || !!plan.choice.auto_stash !== !!choice.auto_stash ||
        !Number.isSafeInteger(plan.changes) || plan.changes < 0 || !/^[a-f0-9]{64}$/.test(plan.token)) {
        onBumped()
        throw new Error('分支或预览已变化，请刷新后重新选择')
      }
      const deleting = choice.action === 'delete'
      const action = deleting ? '安全删除' : choice.action === 'create' ? '创建并切换到' : '切换到'
      const effect = deleting ? '仅删除已合入当前提交的本地分支。'
        : !plan.changes ? '工作树干净，不执行储藏。'
        : choice.auto_stash ? '将先储藏 ' + plan.changes + ' 项改动，包含未跟踪文件，切换后保留储藏。'
        : '将携带 ' + plan.changes + ' 项改动切换，若发生冲突则停止。'
      if (choice.action === 'create') setCreating(false)
      confirm({
        title: action + '「' + choice.name + '」？',
        description: '当前 ' + (plan.from_branch || '游离提交') + ' ' + plan.from_head.slice(0, 12) +
          '，目标 ' + plan.target.slice(0, 12) + '。' + effect,
        danger: deleting, confirmLabel: deleting ? '安全删除' : '确认切换',
        onConfirm: () => apply(choice, plan, generation),
      })
    } catch (reason) {
      if (write.isCurrent()) notify(reason instanceof Error ? reason.message : '无法核对分支，请刷新列表', true)
    } finally {
      sending.current = false
      setBusy(false)
    }
  }

  /** 无参数，返回新分支只读核对结果。起点缺省为当次实际 HEAD，改名或重新选择后必须再次确认。 */
  function handleCreate() {
    return preview({ action: 'create', name: newName.trim(), base: baseRef || undefined, auto_stash: dirty && autoStash })
  }

  if (error) return <Notice tone="error">{error}</Notice>
  if (!refs) return <div className="text-[13px] text-muted">加载中…</div>

  const sections: { kind: GitRef['kind']; title: string }[] = [
    { kind: 'local', title: '本地分支' },
    { kind: 'remote', title: '远程分支' },
    { kind: 'tag', title: '标签' },
  ]

  return (
    <div className="space-y-5">
      {!write.available && <Notice tone="info">当前环境只能查看分支与工作树，无法切换或修改。</Notice>}
      {project.local_dir && !project.archived && <WorktreesPanel onInterrupted={onInterrupted} isCurrent={write.isCurrent} onRun={onRun} key={JSON.stringify([project.id, project.local_dir])} writable={write.available} id={project.id} seq={seq} onBumped={onBumped} />}
      {stashNote && <div role="status" className="ui-card flex flex-wrap items-center gap-3 p-3 text-xs">
        <p className="min-w-0 flex-1 break-all select-text">{stashNote}</p>
        <button type="button" className="ui-btn ui-btn-ghost" onClick={() => setStashNote('')}>关闭</button>
      </div>}
      {sections.map((s) => {
        const items = refs.filter((r) => r.kind === s.kind)
        if (items.length === 0 && s.kind !== 'local') return null
        return (
          <Card
            key={s.kind}
            title={`${s.title} · ${items.length}`}
            flush
            actions={
              write.available && s.kind === 'local' ? (
                <button type="button" className="ui-btn h-8" disabled={busy} onClick={() => setCreating(true)}>
                  <Plus className="h-3.5 w-3.5" /> 新建分支
                </button>
              ) : undefined
            }
          >
            {items.length === 0 ? (
              <div className="px-5 py-4 text-[13px] text-muted">暂无本地分支</div>
            ) : (
              items.slice(0, 200).map((r) => (
                <div key={r.kind + r.name} className="group flex flex-wrap items-center gap-x-3 gap-y-1 border-b border-hairline-soft px-3.5 py-2 last:border-b-0 sm:flex-nowrap sm:px-5">
                  {s.kind === 'tag' ? <TagIcon className="h-3.5 w-3.5 shrink-0 text-muted-soft" /> : <GitBranch className="h-3.5 w-3.5 shrink-0 text-muted-soft" />}
                  <span className={`min-w-0 flex-1 truncate font-mono text-[12.5px] sm:w-56 sm:flex-none sm:shrink-0 ${r.current ? 'font-semibold text-tone-info' : 'text-ink'}`}>
                    {r.name}
                    {r.current && ' ●'}
                  </span>
                  {r.track && (
                    <span className="shrink-0 font-mono text-[11px] text-muted">
                      {r.track.replace('[', '').replace(']', '').replace('ahead ', '↑').replace('behind ', '↓').replace('gone', '上游已删除')}
                    </span>
                  )}
                  <span className="hidden min-w-0 flex-1 truncate text-[12.5px] text-muted sm:inline">{r.subject}</span>
                  <span className="shrink-0 text-right text-[12px] text-muted sm:w-20">{relTime(r.at)}</span>
                  {write.available && s.kind === 'local' && !r.current && (
                    <div className="flex shrink-0 items-center gap-1 opacity-100 sm:opacity-0 sm:group-hover:opacity-100">
                      <button type="button" className="ui-btn h-6 px-2 text-[11.5px]" disabled={busy} onClick={() => void preview({ action: 'switch', name: r.name, auto_stash: dirty })}>
                        切换
                      </button>
                      <button
                        type="button"
                        className="ui-btn ui-btn-ghost h-6 px-1.5 text-tone-error"
                        disabled={busy}
                        title="安全删除已合并分支 (-d)"
                        onClick={() => void preview({ action: 'delete', name: r.name })}
                      >
                        <Trash2 className="h-3 w-3" />
                      </button>
                    </div>
                  )}
                </div>
              ))
            )}
          </Card>
        )
      })}
      <p className="text-[12px] text-muted">
        <ArrowUp className="inline h-3 w-3" /> 领先 / <ArrowDown className="inline h-3 w-3" /> 落后于上游分支；安全边界下仅支持普通切换、创建与已合并删除（-d）。
      </p>

      {write.available && creating && (
        <Dialog
          title="新建本地分支"
          description="创建后自动切换到新分支。"
          onClose={() => { if (!busy) setCreating(false) }}
          footer={
            <>
              <button type="button" className="ui-btn" disabled={busy} onClick={() => setCreating(false)}>
                取消
              </button>
              <button type="button" className="ui-btn ui-btn-primary" disabled={busy || !newName.trim()} onClick={() => void handleCreate()}>
                {busy && <Loader2 className="h-3.5 w-3.5 animate-spin" />} 预览切换
              </button>
            </>
          }
        >
          <div className="space-y-3">
            <Field label="新分支名">
              <input
                className="ui-input font-mono"
                disabled={busy} value={newName}
                onChange={(e) => setNewName(e.target.value)}
                onKeyDown={(e) => e.key === 'Enter' && !e.nativeEvent.isComposing && void handleCreate()}
                placeholder="feat/new-feature"
                autoFocus
              />
            </Field>
            <Field label="基于起点（可选）" hint="留空则从当前 HEAD 创建">
              <select className="ui-select font-mono text-[12.5px]" disabled={busy} value={baseRef} onChange={(e) => setBaseRef(e.target.value)}>
                <option value="">当前 HEAD</option>
                {localBranches.map((b) => (
                  <option key={b.name} value={b.name}>
                    {b.name}
                  </option>
                ))}
              </select>
            </Field>
            {dirty && (
              <label className="flex items-center gap-2 text-[12.5px] text-muted">
                <input type="checkbox" disabled={busy} checked={autoStash} onChange={(e) => setAutoStash(e.target.checked)} />
                当前工作区有未提交改动，切换前自动 Stash 暂存
              </label>
            )}
          </div>
        </Dialog>
      )}
    </div>
  )
}
