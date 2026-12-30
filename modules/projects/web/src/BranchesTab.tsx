/** 本机分支列表和切换操作。自动保存的储藏只显示在当前项目，不写入任务和项目同步数据。 */
import { useEffect, useState } from 'react'
import { ArrowDown, ArrowUp, GitBranch, Loader2, Plus, Tag as TagIcon, Trash2 } from 'lucide-react'
import { useShell } from './runtime'
import { useGitWriteAccess } from './useGitWriteAccess'
import { WorktreesPanel } from './WorktreesPanel'
import { Dialog, Field } from './runtime'
import { Card, Notice } from './runtime'
import { gitOpsApi, isDirty, projectsApi, relTime, type GitRef, type GitStatus, type HubProject } from './api'

/** 接收项目参数对象（HubProject、GitStatus、刷新序号和更新回调），返回分支视图。切换中断时保留恢复指引供用户核对。 */
export function BranchesTab({
  project,
  status,
  seq,
  onStatusChanged,
  onRun,
  onBumped,
}: {
  project: HubProject
  status: GitStatus | null
  seq: number
  onStatusChanged: (st: GitStatus, proj: HubProject) => void
  onRun: (id: string) => void
  onBumped: () => void
}) {
  const { notify, confirm } = useShell()
  const write = useGitWriteAccess(project)
  const [refs, setRefs] = useState<GitRef[] | null>(null)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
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

  /** 接收 name（本地分支名）和 withStash（是否先储藏），返回异步处理结果。失败后重新读取实际状态。 */
  const doSwitch = async (name: string, withStash = false) => {
    if (!write.isCurrent()) return
    setBusy(true)
    try {
      const r = await gitOpsApi.branch(project.id, { action: 'switch', name, auto_stash: withStash })
      setRefs(r.refs)
      if (r.status) onStatusChanged(r.status, r.project)
      onBumped()
      if (r.saved) setStashNote('原改动已保留，打开变更页的储藏列表，按对象号核对后恢复。' + r.saved.oid)
      notify(r.stashed ? `已自动 Stash 并切换到 ${name}` : `已切换到分支 ${name}`)
    } catch (e: any) {
      if (withStash) setStashNote(e.message + '。请在变更页核对储藏列表和当前文件。')
      onBumped()
      notify('切换分支失败：' + e.message, true)
    } finally {
      setBusy(false)
    }
  }

  /** 接收 name（字符串，本地分支名），无返回值。存在改动时先取得储藏确认，过期确认不执行。 */
  const handleSwitch = (name: string) => {
    if (dirty) {
      confirm({
        title: `切换到分支「${name}」？`,
        description: '当前工作区有未提交改动。确认将自动执行 git stash push -u 暂存当前改动后再切换分支。',
        confirmLabel: '先 Stash 并切换',
        onConfirm: () => doSwitch(name, true),
      })
      return
    }
    void doSwitch(name, false)
  }

  /** 无参数，按输入的新名称和起点创建并切换，返回异步处理结果。失败时不自动清理可能已经生成的储藏。 */
  const handleCreate = async () => {
    if (!write.isCurrent() || !newName.trim()) return
    setBusy(true)
    try {
      const r = await gitOpsApi.branch(project.id, {
        action: 'create',
        name: newName.trim(),
        base: baseRef || undefined,
        auto_stash: dirty && autoStash,
      })
      setRefs(r.refs)
      if (r.status) onStatusChanged(r.status, r.project)
      setCreating(false)
      setNewName('')
      setBaseRef('')
      onBumped()
      if (r.saved) setStashNote('原改动已保留，打开变更页的储藏列表，按对象号核对后恢复。' + r.saved.oid)
      notify(`已创建并切换到分支 ${newName.trim()}`)
    } catch (e: any) {
      if (dirty && autoStash) setStashNote(e.message + '。请在变更页核对储藏列表和当前文件。')
      onBumped()
      notify('创建分支失败：' + e.message, true)
    } finally {
      setBusy(false)
    }
  }

  /** 接收 name（字符串，待删除分支），无返回值。确认后再次核对工作树，Git 拒绝时保留分支并提示。 */
  const handleDelete = (name: string) => {
    confirm({
      title: `删除本地分支「${name}」？`,
      description: '仅执行安全删除（git branch -d），若分支存在未合并的提交会被 Git 自动拒绝。',
      danger: true,
      confirmLabel: '安全删除',
      /** 无参数，返回删除操作的完成信号。宿主保留的旧确认即使稍后被点击也不能写入新工作树。 */
      onConfirm: async () => {
        if (!write.isCurrent()) return
        setBusy(true)
        try {
          const r = await gitOpsApi.branch(project.id, { action: 'delete', name })
          setRefs(r.refs)
          if (r.status) onStatusChanged(r.status, r.project)
          onBumped()
          notify(`已删除本地分支 ${name}`)
        } catch (e: any) {
          notify('删除分支失败：' + e.message, true)
        } finally {
          setBusy(false)
        }
      },
    })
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
      {project.local_dir && !project.archived && <WorktreesPanel onRun={onRun} key={JSON.stringify([project.id, project.local_dir])} writable={write.available} id={project.id} seq={seq} onBumped={onBumped} />}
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
                      <button type="button" className="ui-btn h-6 px-2 text-[11.5px]" disabled={busy} onClick={() => handleSwitch(r.name)}>
                        切换
                      </button>
                      <button
                        type="button"
                        className="ui-btn ui-btn-ghost h-6 px-1.5 text-tone-error"
                        disabled={busy}
                        title="安全删除已合并分支 (-d)"
                        onClick={() => handleDelete(r.name)}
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
          onClose={() => setCreating(false)}
          footer={
            <>
              <button type="button" className="ui-btn" onClick={() => setCreating(false)}>
                取消
              </button>
              <button type="button" className="ui-btn ui-btn-primary" disabled={busy || !newName.trim()} onClick={() => void handleCreate()}>
                {busy && <Loader2 className="h-3.5 w-3.5 animate-spin" />} 创建并切换
              </button>
            </>
          }
        >
          <div className="space-y-3">
            <Field label="新分支名">
              <input
                className="ui-input font-mono"
                value={newName}
                onChange={(e) => setNewName(e.target.value)}
                onKeyDown={(e) => e.key === 'Enter' && !e.nativeEvent.isComposing && void handleCreate()}
                placeholder="feat/new-feature"
                autoFocus
              />
            </Field>
            <Field label="基于起点（可选）" hint="留空则从当前 HEAD 创建">
              <select className="ui-select font-mono text-[12.5px]" value={baseRef} onChange={(e) => setBaseRef(e.target.value)}>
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
                <input type="checkbox" checked={autoStash} onChange={(e) => setAutoStash(e.target.checked)} />
                当前工作区有未提交改动，切换前自动 Stash 暂存
              </label>
            )}
          </div>
        </Dialog>
      )}
    </div>
  )
}
