/** 源码阅读仓库列表。本机项目是可选来源，远端导入不依赖其可用性。 */
import { useEffect, useState } from 'react'
import { AlertTriangle, Code2, Download, FolderGit2, GitBranch, Loader2, Plus, Settings, Trash2 } from 'lucide-react'
import { useShell } from './runtime'
import { Dialog, Field } from './runtime'
import { EmptyState, MeterBar, Notice, Page, PageHeader, Pill, Tag } from './runtime'
import { codelabApi, type CodelabRepo } from './api'

/** 接收 rev（数字版本）、addOpen（对话框状态）和导航、刷新回调，返回仓库页面，导入错误在表单内展示。 */
export function ReposOverview({
  rev,
  addOpen,
  onOpenAdd,
  onCloseAdd,
  onOpen,
  onOpenSettings,
  onReload,
}: {
  rev: number
  addOpen: boolean
  onOpenAdd: () => void
  onCloseAdd: () => void
  onOpen: (id: string) => void
  onOpenSettings: () => void
  onReload: () => void
}) {
  const { notify, confirm } = useShell()
  const [repos, setRepos] = useState<CodelabRepo[] | null>(null)
  const [projects, setProjects] = useState<{ id: string; name: string }[]>([])
  const [unavailable, setUnavailable] = useState(false)
  const [remoteUrl, setRemoteUrl] = useState('')
  const [refInput, setRefInput] = useState('')
  const [subdirInput, setSubdirInput] = useState('')
  const [busy, setBusy] = useState('')
  const [err, setErr] = useState('')

  useEffect(() => {
    codelabApi
      .listRepos()
      .then((r) => setRepos(r.items || []))
      .catch(() => setRepos([]))
  }, [rev])

  // 每次打开时重新确认能力，关闭后丢弃结果。失败时清空旧选项，避免误导用户继续导入已失效的目录。
  useEffect(() => {
    setProjects([])
    setUnavailable(false)
    if (!addOpen) return
    let active = true
    codelabApi.importableProjects().then(
      (r) => {
        if (!active) return
        setUnavailable(!!r.unavailable)
        setProjects(r.unavailable ? [] : r.items || [])
      },
      () => { if (active) setUnavailable(true) },
    )
    return () => { active = false }
  }, [rev, addOpen])

  const addByURL = async () => {
    if (!remoteUrl.trim()) return
    setBusy('add')
    setErr('')
    try {
      const r = await codelabApi.addRepo({
        remote_url: remoteUrl.trim(),
        ref: refInput.trim(),
        subdir: subdirInput.trim(),
        auto_clone: true,
      })
      setRemoteUrl('')
      setRefInput('')
      setSubdirInput('')
      onCloseAdd()
      onReload()
      if (r.existed) notify(`「${r.repo.display_name}」已经添加过，版本保持不变`)
      else notify('已添加，正在后台克隆')
    } catch (e: unknown) {
      setErr(e instanceof Error ? e.message : '添加失败')
    } finally {
      setBusy('')
    }
  }

  const clone = async (r: CodelabRepo, latest = false) => {
    try {
      await codelabApi.cloneRepo(r.id, latest)
      onReload()
    } catch (e: unknown) {
      notify(e instanceof Error ? e.message : '克隆失败', true)
    }
  }

  const importProject = async (pid: string) => {
    setBusy(pid)
    try {
      const r = await codelabApi.addRepo({ project_id: pid })
      onCloseAdd()
      onReload()
      if (r.repo?.id) onOpen(r.repo.id)
    } catch (e: unknown) {
      notify(e instanceof Error ? e.message : '导入失败', true)
    } finally {
      setBusy('')
    }
  }

  return (
    <Page>
      <PageHeader
        title="我的源码仓库"
        description="基于 Go AST 静态分析、调用图与 AI 导读，按目标路线系统拆解开源项目。"
        actions={
          <>
            <button type="button" onClick={onOpenSettings} className="ui-btn">
              <Settings className="h-3.5 w-3.5" /> 源码设置
            </button>
            <button type="button" onClick={onOpenAdd} className="ui-btn ui-btn-primary lg:hidden">
              <Plus className="h-3.5 w-3.5" /> 添加源码仓库
            </button>
          </>
        }
      />

      {repos === null ? (
        <div className="grid grid-cols-1 gap-4 md:grid-cols-2 lg:grid-cols-3">
          {Array.from({ length: 3 }, (_, i) => (
            <div key={i} className="ui-skeleton h-44 rounded-xl" />
          ))}
        </div>
      ) : repos.length === 0 ? (
        <EmptyState
          icon={FolderGit2}
          title="还没有源码仓库"
          description="点击「添加源码仓库」克隆任意 Go 项目，或从左侧「推荐清单」一键克隆经典开源仓库。"
          action={
            <button type="button" onClick={onOpenAdd} className="ui-btn ui-btn-primary">
              <Plus className="h-3.5 w-3.5" /> 添加源码仓库
            </button>
          }
        />
      ) : (
        <div className="grid grid-cols-1 gap-4 md:grid-cols-2 lg:grid-cols-3">
          {repos.map((r) => {
            const pct = r.steps_total ? Math.round(((r.steps_done || 0) / r.steps_total) * 100) : 0
            return (
              <div key={r.id} className="ui-card flex flex-col justify-between gap-4 p-5">
                <div className="space-y-2.5">
                  <div className="flex items-start justify-between gap-2">
                    <h3 className="truncate text-[15px] font-semibold text-ink">{r.display_name}</h3>
                    <Pill tone={r.cloned ? 'ok' : r.clone?.running ? 'info' : r.clone?.error ? 'error' : 'warn'} dot>
                      {r.cloned ? '已就绪' : r.clone?.running ? '克隆中' : r.clone?.error ? '克隆失败' : '未克隆'}
                    </Pill>
                  </div>
                  <div className="flex flex-wrap items-center gap-1.5 text-[12px] text-muted">
                    <Tag mono>
                      <GitBranch className="h-3 w-3" />
                      {r.ref || 'HEAD'}
                      {r.commit ? ` (${r.commit.slice(0, 7)})` : ''}
                    </Tag>
                    {r.subdir && <Tag mono>/{r.subdir}</Tag>}
                  </div>
                  <div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-[12px] text-muted">
                    <span>
                      路线 <strong className="font-mono tabular-nums text-ink">{r.routes_count || 0}</strong>
                    </span>
                    <span>
                      步骤{' '}
                      <strong className="font-mono tabular-nums text-ink">
                        {r.steps_done || 0}/{r.steps_total || 0}
                      </strong>
                    </span>
                    <span>
                      已读 <strong className="font-mono tabular-nums text-ink">{r.files_read || 0}</strong> 文件
                    </span>
                  </div>
                  {r.steps_total ? <MeterBar value={pct} progress /> : null}
                  {!r.cloned && r.clone?.error && <p className="break-words text-[12px] leading-relaxed text-tone-error">{r.clone.error}</p>}
                </div>

                <div className="flex items-center justify-between gap-2 border-t border-hairline-soft pt-3">
                  {!r.cloned ? (
                    <div className="flex flex-wrap items-center gap-1.5">
                      <button type="button" disabled={r.clone?.running} onClick={() => void clone(r)} className="ui-btn ui-btn-sm">
                        {r.clone?.running ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Download className="h-3.5 w-3.5" />}
                        {r.clone?.running ? '克隆中…' : r.clone?.error ? '重试克隆' : '克隆到本机'}
                      </button>
                      {r.clone?.pinned_missing && (
                        <button type="button" onClick={() => void clone(r, true)} className="ui-btn ui-btn-sm">
                          改用最新版本
                        </button>
                      )}
                    </div>
                  ) : (
                    <button type="button" onClick={() => onOpen(r.id)} className="ui-btn ui-btn-primary ui-btn-sm">
                      <Code2 className="h-3.5 w-3.5" /> 进入阅读
                    </button>
                  )}
                  <button
                    type="button"
                    aria-label="删除仓库"
                    title="删除仓库"
                    onClick={() =>
                      confirm({
                        title: `删除仓库「${r.display_name}」？`,
                        description: `将删除该仓库的阅读路线、行级标注与问答记录。磁盘上的代码会保留${r.local_dir ? `：${r.local_dir}` : ''}。`,
                        confirmLabel: '删除仓库',
                        danger: true,
                        onConfirm: async () => {
                          await codelabApi.deleteRepo(r.id)
                          notify('已删除仓库')
                          onReload()
                        },
                      })
                    }
                    className="ui-icon-btn h-7 w-7 hover:text-tone-error"
                  >
                    <Trash2 className="h-3.5 w-3.5" />
                  </button>
                </div>
              </div>
            )
          })}
        </div>
      )}

      <Dialog
        open={addOpen}
        wide
        title="添加 Go 源码仓库"
        description="输入 GitHub 仓库地址浅克隆到本机，或直接从已管理的本地项目导入。"
        onClose={onCloseAdd}
        footer={
          <>
            <button type="button" onClick={onCloseAdd} className="ui-btn">
              取消
            </button>
            <button type="button" disabled={busy === 'add' || !remoteUrl.trim()} onClick={addByURL} className="ui-btn ui-btn-primary">
              {busy === 'add' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Plus className="h-3.5 w-3.5" />}
              {busy === 'add' ? '添加中…' : '克隆并添加'}
            </button>
          </>
        }
      >
        <Field label="Git 仓库地址">
          <input
            autoFocus
            value={remoteUrl}
            onChange={(e) => setRemoteUrl(e.target.value)}
            placeholder="https://github.com/etcd-io/raft"
            className="ui-input font-mono"
          />
        </Field>
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <Field label="Tag / 分支（可选）">
            <input value={refInput} onChange={(e) => setRefInput(e.target.value)} placeholder="如 v3.5.0 或 main" className="ui-input font-mono" />
          </Field>
          <Field label="关注子目录（可选）">
            <input value={subdirInput} onChange={(e) => setSubdirInput(e.target.value)} placeholder="如 server/etcdserver" className="ui-input font-mono" />
          </Field>
        </div>
        {err && (
          <Notice tone="warn" icon={AlertTriangle}>
            {err}
          </Notice>
        )}
        {unavailable && <p className="text-xs text-muted">暂时无法读取本机项目，仍可通过仓库地址导入。</p>}
        {projects.length > 0 && (
          <div className="space-y-2 border-t border-hairline-soft pt-3">
            <div className="text-[12px] font-medium text-muted">或直接从本地项目导入（免克隆）：</div>
            <div className="flex flex-wrap gap-1.5">
              {projects.map((p) => (
                <button key={p.id} type="button" disabled={busy === p.id} onClick={() => importProject(p.id)} className="ui-btn ui-btn-sm">
                  {busy === p.id ? <Loader2 className="h-3 w-3 animate-spin" /> : <Plus className="h-3 w-3" />}
                  {p.name}
                </button>
              ))}
            </div>
          </div>
        )}
      </Dialog>
    </Page>
  )
}
