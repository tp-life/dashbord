/** 从已有关联启动本机克隆，表单固定原项目版本，执行和登记分别在宿主核对。 */
import { useEffect, useState } from 'react'
import { chooseDirectory } from './runtime'
import { FolderOpen, GitBranch, Loader2 } from 'lucide-react'
import { Dialog, Field, Switch } from './runtime'
import { Notice } from './runtime'
import { FolderPickerModal } from './hostLinks'
import {
  parseGitUrlMeta,
  projectsApi,
  remoteApi,
  type CloneTask,
  type GitAccount,
  type HubProject,
  type ManagedSSHKey,
} from './api'
import { CloneProgressView } from './CloneProgressView'

const CLONE_ROOT_KEY = 'dashbord.projects.cloneRoot'
const LAST_SCAN_ROOT_KEY = 'dashbord.projects.scanRoot'

/** 无参数，返回上次选取的本机目录或默认建议。浏览器禁用存储时仍可手工选择。 */
function defaultCloneRoot(): string {
  try {
    return localStorage.getItem(CLONE_ROOT_KEY) || localStorage.getItem(LAST_SCAN_ROOT_KEY) || '~/Work'
  } catch {
    return '~/Work'
  }
}

/** 接收项目快照、克隆意图及关闭、完成、进入部署回调，返回克隆弹窗。失败显示可核对的任务结果。 */
export function CloneProjectDialog({
  project,
  intent = 'clone',
  onClose,
  onCloned,
  onDeployAfterClone,
}: {
  project: HubProject
  intent?: 'clone' | 'deploy'
  onClose: () => void
  onCloned: (p: HubProject) => void
  onDeployAfterClone?: (p: HubProject) => void
}) {
  const isDeployIntent = intent === 'deploy'
  const initialUrl = project.repo_remote || (project.github_repo ? `https://github.com/${project.github_repo}.git` : '')
  const [expectedVersion] = useState(project.updated_at)
  const [repoUrl, setRepoUrl] = useState(initialUrl)
  const [targetRoot, setTargetRoot] = useState(defaultCloneRoot)
  const [dirName, setDirName] = useState(() => parseGitUrlMeta(initialUrl).name || project.slug || project.name)
  const [branch, setBranch] = useState(project.default_branch || '')
  const [shallow, setShallow] = useState(false)
  const [accountId, setAccountId] = useState(project.git_account_id || '')
  const [sshKeyId, setSshKeyId] = useState('')
  const [viaProxy, setViaProxy] = useState(false)

  const [accounts, setAccounts] = useState<GitAccount[]>([])
  const [sshKeys, setSshKeys] = useState<ManagedSSHKey[]>([])
  const [picker, setPicker] = useState(false)
  const [submitting, setSubmitting] = useState(false)
  const [error, setError] = useState('')
  const [task, setTask] = useState<CloneTask | null>(null)

  useEffect(() => {
    Promise.all([remoteApi.accounts().catch(() => []), remoteApi.sshKeys().catch(() => [])]).then(([accts, keys]) => {
      setAccounts(accts)
      setSshKeys(keys)
      if (project.git_account_id) {
        const matched = accts.find((a) => a.id === project.git_account_id)
        if (matched) {
          setViaProxy(matched.via_proxy)
          if (matched.ssh_key_id) setSshKeyId(matched.ssh_key_id)
        }
      }
    })
  }, [project.git_account_id])

  const meta = parseGitUrlMeta(repoUrl)

  /** 无参数，返回克隆任务或失败时的空值。重试仍使用原始版本，禁止旧窗口关联新的仓库。 */
  const startClone = async (): Promise<CloneTask | null> => {
    setSubmitting(true)
    setError('')
    try {
      try {
        localStorage.setItem(CLONE_ROOT_KEY, targetRoot)
      } catch {
        // 目录只是本机建议值，持久化被拒绝不影响用户明确提交的请求。
      }
      const created = await remoteApi.cloneProject(project.id, {
        target_root: targetRoot.trim(),
        expected_updated_at: expectedVersion,
        dir_name: dirName.trim() || undefined,
        repo_url: repoUrl.trim(),
        branch: branch.trim() || undefined,
        depth: shallow ? 1 : undefined,
        git_account_id: meta.isHTTP ? accountId : undefined,
        ssh_key_id: meta.isSSH ? sshKeyId || undefined : undefined,
        via_proxy: viaProxy,
      })
      setTask(created)
      return created
    } catch (e: any) {
      setError(e.message)
      return null
    } finally {
      setSubmitting(false)
    }
  }

  /** 接收 t（CloneTask，结束的克隆任务），返回 Promise<void>。未读到成功结果时不进入部署配置。 */
  const handleTaskDone = async (t: CloneTask) => {
    setTask(t)
    if (t.status === 'success') {
      let resolved: HubProject | undefined
      try {
        resolved = await projectsApi.refresh(project.id)
      } catch {
        // 克隆后的核对只读取本项目，避免另一项目的损坏配置阻断部署入口。
        resolved = await projectsApi.detail(project.id).catch(() => undefined)
      }
      if (resolved) {
        onCloned(resolved)
        if (isDeployIntent) {
          onDeployAfterClone?.(resolved)
          onClose()
        }
      }
    }
  }

  const targetPreview = `${targetRoot.replace(/\/+$/, '')}/${dirName.trim() || project.slug}`

  return (
    <>
      <Dialog
        title={isDeployIntent ? `选择本地目录克隆并部署 · ${project.name}` : `克隆到本地 · ${project.name}`}
        description={
          isDeployIntent
            ? '该项目尚未克隆到本机。请先选择或确认本地克隆目录，完成 git clone 后将自动识别项目结构并进入本地部署配置。'
            : '执行后台 git clone，完成后自动关联本地目录并启用 Git 状态、提交历史、脚本与部署能力。'
        }
        onClose={onClose}
        wide
        footer={
          task ? (
            <button type="button" className="ui-btn ui-btn-primary" onClick={onClose}>
              {task.status === 'running' ? '转到后台继续' : '完成'}
            </button>
          ) : (
            <>
              <button type="button" className="ui-btn" onClick={onClose}>
                取消
              </button>
              <button
                type="button"
                className="ui-btn ui-btn-primary"
                disabled={submitting || !repoUrl.trim() || !targetRoot.trim() || !dirName.trim()}
                onClick={startClone}
              >
                {submitting && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
                {isDeployIntent ? '克隆到所选目录并继续部署' : '开始克隆'}
              </button>
            </>
          )
        }
      >
        {error && <Notice tone="error">{error}</Notice>}

        {task ? (
          <CloneProgressView
            initialTasks={[task]}
            onTaskUpdated={handleTaskDone}
            onRetry={() => startClone()}
          />
        ) : (
          <div className="space-y-4">
            {isDeployIntent && (
              <Notice tone="info">
                请确认下方「目标父目录」与「目录名称」（点击右侧文件夹按钮可浏览选择本机目录），克隆完成后将自动跳转至部署向导。
              </Notice>
            )}
            <Field label="远端仓库地址">
              <input
                className="ui-input font-mono"
                value={repoUrl}
                onChange={(e) => setRepoUrl(e.target.value)}
                placeholder="https://github.com/owner/repo.git 或 git@host:owner/repo.git"
              />
            </Field>

            <div className="grid gap-3 sm:grid-cols-[minmax(0,1.4fr)_minmax(0,1fr)]">
              <Field label="目标父目录" hint={<span className="font-mono">将克隆到：{targetPreview}</span>}>
                <div className="flex gap-2">
                  <input
                    className="ui-input font-mono"
                    value={targetRoot}
                    onChange={(e) => setTargetRoot(e.target.value)}
                    placeholder="~/Work"
                  />
                  <button type="button" className="ui-btn shrink-0" onClick={() => chooseDirectory({ current: targetRoot, onPick: setTargetRoot, fallback: () => setPicker(true) })} title="选择目录">
                    <FolderOpen className="h-3.5 w-3.5" />
                  </button>
                </div>
              </Field>
              <Field label="目录名称">
                <input
                  className="ui-input font-mono"
                  value={dirName}
                  onChange={(e) => setDirName(e.target.value)}
                  placeholder={project.slug}
                />
              </Field>
            </div>

            <div className="grid gap-3 sm:grid-cols-2">
              <Field label="分支（可选）">
                <div className="relative">
                  <GitBranch className="pointer-events-none absolute left-2.5 top-2.5 h-3.5 w-3.5 text-muted-soft" />
                  <input
                    className="ui-input pl-8 font-mono"
                    value={branch}
                    onChange={(e) => setBranch(e.target.value)}
                    placeholder="默认分支"
                  />
                </div>
              </Field>
              {meta.isSSH ? (
                <Field label="SSH 鉴权密钥">
                  <select className="ui-select" value={sshKeyId} onChange={(e) => setSshKeyId(e.target.value)}>
                    <option value="">本机默认 ~/.ssh</option>
                    {sshKeys.map((k) => (
                      <option key={k.id} value={k.id}>
                        托管密钥：{k.name}
                      </option>
                    ))}
                  </select>
                </Field>
              ) : (
                <Field label="HTTPS 鉴权账号（私有库）">
                  <select className="ui-select" value={accountId} onChange={(e) => setAccountId(e.target.value)}>
                    <option value="">本机默认（无需额外 Token）</option>
                    {accounts.map((a) => (
                      <option key={a.id} value={a.id}>
                        {a.name}
                        {a.username ? ` (@${a.username})` : ''}
                      </option>
                    ))}
                  </select>
                </Field>
              )}
            </div>

            <div className="flex flex-wrap items-center justify-between gap-4 rounded-lg border border-hairline-soft bg-surface px-3.5 py-2.5">
              <label className="flex items-center gap-2 text-[13px] text-body">
                <input type="checkbox" checked={shallow} onChange={(e) => setShallow(e.target.checked)} />
                浅克隆（仅拉取最近一次提交 <code className="font-mono text-[11.5px]">--depth 1</code>）
              </label>
              <div className="flex items-center gap-2.5">
                <span className="text-[13px] text-body">经本机代理（proxyd）</span>
                <Switch checked={viaProxy} onChange={setViaProxy} label="经本机代理克隆" />
              </div>
            </div>
          </div>
        )}
      </Dialog>
      <FolderPickerModal
        open={picker}
        initialPath={targetRoot}
        title="选择克隆目标父目录"
        onClose={() => setPicker(false)}
        onSelect={(p) => {
          setPicker(false)
          setTargetRoot(p)
        }}
      />
    </>
  )
}
