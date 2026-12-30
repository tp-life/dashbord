/** 项目导入对话框。路径预览只属于本次会话，确认后才提交到项目写入接口。 */
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { chooseDirectory } from './runtime'
import {
  Cloud,
  FolderOpen,
  GitBranch,
  Globe,
  KeyRound,
  Link2,
  Loader2,
  Lock,
  RefreshCw,
  Search,
  Settings2,
  Sparkles,
} from 'lucide-react'
import { api } from './runtime'
import type { ArtifactMapping, DockerConfig } from './runtime'
import { Dialog, Field, Switch } from './runtime'
import { useSettingsChanged, useShell } from './runtime'
import { Notice, Pill, Segmented, Tag } from './runtime'
import { FolderPickerModal } from './hostLinks'
import { SSHKeySelect, useSSHKeyChoices } from './SSHKeySelect'
import {
  BUILTIN_GITHUB_ACCOUNT_ID,
  parseGitUrlMeta,
  projectsApi,
  relTime,
  remoteApi,
  type Candidate,
  type CloneTask,
  type GitAccount,
  type HubProject,
  type RemoteImportItem,
  type RemoteRepo,
} from './api'
import { CloneProgressView } from './CloneProgressView'

const LAST_SCAN_ROOT = 'dashbord.projects.scanRoot'
const LAST_CLONE_ROOT = 'dashbord.projects.cloneRoot'

type ImportTab = 'local_path' | 'local' | 'url' | 'platform'

/** 项目扫描接口的单路径建议。缺少外部探测能力时仍有名称和基本的文件映射。 */
interface DetectedLocalPath {
  name: string
  slug: string
  service_type: 'binary' | 'frontend' | 'script' | 'docker'
  framework: string
  build_command: string
  artifact_mappings: ArtifactMapping[]
  default_exec_start: string
  post_extract_cmd: string
  default_remote_dir: string
  default_docker_config?: DockerConfig
  notes?: string
}

function getDefaultCloneRoot(): string {
  return localStorage.getItem(LAST_CLONE_ROOT) || localStorage.getItem(LAST_SCAN_ROOT) || '~/Work'
}

/** 接收 onClose（关闭回调）、onImported（已导入项目数组回调）和可选 onOpenProject（项目标识回调）。
 * 返回本地与远端导入面板，读取或提交失败时在面板中提示，不自动重新提交。 */
export function ImportDialog({
  onClose,
  onImported,
  onOpenProject,
}: {
  onClose: () => void
  onImported: (projects: HubProject[]) => void
  onOpenProject?: (projectId: string) => void
}) {
  const { openPanelSettings } = useShell()
  const [tab, setTab] = useState<ImportTab>('local_path')

  // ---------------- Tab 0: Direct Local Directory / File (Non-Git OK) ----------------
  const [localPath, setLocalPath] = useState('')
  const [localPathPicker, setLocalPathPicker] = useState(false)
  const [detectingLocal, setDetectingLocal] = useState(false)
  const preview = useRef<AbortController | null>(null)
  // 关闭弹窗后取消待处理的读取，防止上一次选择影响后续导入。
  useEffect(() => () => preview.current?.abort(), [])
  const [lastDetectedLocalPath, setLastDetectedLocalPath] = useState('')
  const [localDetected, setLocalDetected] = useState<DetectedLocalPath | null>(null)
  const [localName, setLocalName] = useState('')
  const [localServiceType, setLocalServiceType] = useState<'binary' | 'frontend' | 'script' | 'docker'>('binary')
  const [localSkipBuild, setLocalSkipBuild] = useState(true)
  const [localBuildCmd, setLocalBuildCmd] = useState('')
  const [localExecStart, setLocalExecStart] = useState('')
  const [localPostExtract, setLocalPostExtract] = useState('')
  const [localMappings, setLocalMappings] = useState<ArtifactMapping[]>([])
  const [localRemoteDir, setLocalRemoteDir] = useState('')

  // Shared remote resources
  const [accounts, setAccounts] = useState<GitAccount[]>([])

  // Shared clone destination & active background clone tasks
  const [cloneRoot, setCloneRoot] = useState(getDefaultCloneRoot)
  const [clonePicker, setClonePicker] = useState(false)
  const [activeTasks, setActiveTasks] = useState<CloneTask[] | null>(null)
  const [retryMap, setRetryMap] = useState<Record<string, { item: RemoteImportItem; target_root: string; protocol?: 'https' | 'ssh'; ssh_key_id?: string; via_proxy: boolean; depth?: number }>>({})
  const [cloneErrors, setCloneErrors] = useState<string[]>([])

  // ---------------- Tab 1: Local scan ----------------
  const [scanRoot, setScanRoot] = useState(() => localStorage.getItem(LAST_SCAN_ROOT) || '~/')
  const [scanDepth, setScanDepth] = useState(3)
  const [scanIncludeNonGit, setScanIncludeNonGit] = useState(true)
  const [scanPicker, setScanPicker] = useState(false)
  const [scanning, setScanning] = useState(false)
  const [found, setFound] = useState<{ candidates: Candidate[]; truncated: boolean } | null>(null)
  const [pickedDirs, setPickedDirs] = useState<Set<string>>(new Set())

  // ---------------- Tab 2: Git URL ----------------
  const [gitUrl, setGitUrl] = useState('')
  const [urlName, setUrlName] = useState('')
  const [urlNameTouched, setUrlNameTouched] = useState(false)
  const [urlBranch, setUrlBranch] = useState('')
  const [urlShallow, setUrlShallow] = useState(false)
  const [urlRefOnly, setUrlRefOnly] = useState(false)
  const [urlAccountId, setUrlAccountId] = useState('')
  const [urlSshKeyId, setUrlSshKeyId] = useState('')
  const [urlViaProxy, setUrlViaProxy] = useState(false)

  // ---------------- Tab 3: Platform browser ----------------
  const [selectedAcctId, setSelectedAcctId] = useState<string>(BUILTIN_GITHUB_ACCOUNT_ID)
  const [repoQuery, setRepoQuery] = useState('')
  const [repoOwner, setRepoOwner] = useState('')
  const [repoVisibility, setRepoVisibility] = useState<'' | 'private' | 'public'>('')
  const [repos, setRepos] = useState<RemoteRepo[]>([])
  const [knownOwners, setKnownOwners] = useState<string[]>([])
  const [reposPage, setReposPage] = useState(1)
  const [reposHasMore, setReposHasMore] = useState(false)
  const [loadingRepos, setLoadingRepos] = useState(false)
  const [reposError, setReposError] = useState('')
  const [pickedRepos, setPickedRepos] = useState<Set<string>>(new Set())
  const [protocol, setProtocol] = useState<'https' | 'ssh'>('https')
  const [platRefOnly, setPlatRefOnly] = useState(false)
  const [platShallow, setPlatShallow] = useState(false)
  const [platSshKeyId, setPlatSshKeyId] = useState('')
  const [platViaProxy, setPlatViaProxy] = useState(false)

  const [submitting, setSubmitting] = useState(false)
  const [error, setError] = useState('')

  /** 无参数，返回账号刷新任务。读取失败回到内置账号，密钥事件不重设用户手动选择的协议和密钥。 */
  const loadAccounts = useCallback(async () => {
    const accts = await remoteApi.accounts().catch(() => [])
    setAccounts(accts)
    setSelectedAcctId((cur) => (accts.some((a) => a.id === cur) ? cur : accts[0]?.id || BUILTIN_GITHUB_ACCOUNT_ID))
  }, [])

  useEffect(() => {
    loadAccounts()
  }, [loadAccounts])

  useSettingsChanged(['git'], () => {
    void loadAccounts()
  })

  const selectedAccount = useMemo(() => accounts.find((a) => a.id === selectedAcctId), [accounts, selectedAcctId])

  // 切换账号后使用新账号绑定，避免跨账号沿用前一把托管密钥。
  useEffect(() => {
    if (!selectedAccount) return
    setProtocol(selectedAccount.default_protocol || 'https')
    setPlatSshKeyId(selectedAccount.ssh_key_id || '')
    setPlatViaProxy(!!selectedAccount.via_proxy)
  }, [selectedAccount])

  const loadRepos = useCallback(
    async (page = 1, append = false) => {
      if (!selectedAcctId) return
      setLoadingRepos(true)
      setReposError('')
      try {
        const res = await remoteApi.listRepos(selectedAcctId, {
          q: repoQuery.trim() || undefined,
          page,
          per_page: 50,
          owner: repoOwner || undefined,
          visibility: repoVisibility || undefined,
          via_proxy: selectedAccount?.via_proxy,
        })
        setRepos((prev) => (append ? [...prev, ...res.repos] : res.repos))
        setKnownOwners((prev) => {
          const s = new Set(append || repoOwner ? prev : [])
          for (const r of res.repos) if (r.owner) s.add(r.owner)
          return Array.from(s).sort((a, b) => a.localeCompare(b))
        })
        setReposPage(res.page)
        setReposHasMore(res.has_more)
        if (!append) setPickedRepos(new Set())
      } catch (e: any) {
        setReposError(e.message)
        if (!append) setRepos([])
      } finally {
        setLoadingRepos(false)
      }
    },
    [selectedAcctId, selectedAccount?.via_proxy, repoQuery, repoOwner, repoVisibility],
  )

  useEffect(() => {
    if (tab !== 'platform') return
    if (!selectedAccount) return
    if (selectedAccount.builtin && !selectedAccount.has_token) {
      setRepos([])
      setReposError('')
      return
    }
    const timer = setTimeout(() => {
      void loadRepos(1, false)
    }, 220)
    return () => clearTimeout(timer)
  }, [tab, selectedAccount, repoQuery, repoOwner, repoVisibility, loadRepos])

  // Auto-fill URL project name when user types URL
  const urlMeta = useMemo(() => parseGitUrlMeta(gitUrl), [gitUrl])
  const urlSSH = tab === 'url' && !urlRefOnly && urlMeta.isSSH
  const platformSSH = tab === 'platform' && !platRefOnly && protocol === 'ssh'
  const keys = useSSHKeyChoices(urlSSH || platformSSH)
  useEffect(() => {
    if (!urlNameTouched) setUrlName(urlMeta.name)
  }, [urlMeta.name, urlNameTouched])

  const owners = useMemo(() => {
    const s = new Set(knownOwners)
    for (const r of repos) if (r.owner) s.add(r.owner)
    if (repoOwner) s.add(repoOwner)
    return Array.from(s).sort((a, b) => a.localeCompare(b))
  }, [knownOwners, repos, repoOwner])

  // ---------------- Actions ----------------

  /** 接收 raw（string，用户正在输入的路径），无返回值。路径改变即废弃旧建议，防止不同目标共用启动命令。 */
  function editLocalPath(raw: string) {
    preview.current?.abort()
    setDetectingLocal(false)
    setLocalPath(raw)
    setLocalDetected(null)
    setLastDetectedLocalPath('')
  }

  /** 接收 raw（string，候选路径），返回 Promise<void>。识别失败保留输入，只接受最后一次选择的回执。 */
  const detectLocalPath = async (raw: string) => {
    const p = raw.trim()
    editLocalPath(p)
    if (!p) return
    const control = new AbortController()
    preview.current = control
    setDetectingLocal(true)
    setError('')
    try {
      const res = await api<DetectedLocalPath>('/api/projects-hub/scan', {
        method: 'POST', signal: control.signal,
        body: JSON.stringify({ mode: 'preview', path: p }),
      })
      if (control.signal.aborted) return
      setLastDetectedLocalPath(p)
      setLocalDetected(res)
      setLocalName(res.name)
      setLocalServiceType(res.service_type)
      setLocalBuildCmd(res.build_command || '')
      setLocalSkipBuild(!res.build_command)
      setLocalExecStart(res.default_exec_start || '')
      setLocalPostExtract(res.post_extract_cmd || '')
      setLocalMappings(res.artifact_mappings || [{ source: '.', target: '.', executable: false }])
      setLocalRemoteDir(res.default_remote_dir || '')
    } catch (e: any) {
      if (!control.signal.aborted) setError('识别本地路径失败：' + e.message)
    } finally {
      if (!control.signal.aborted) setDetectingLocal(false)
    }
  }

  /** 无参数，返回 Promise<void>。只提交当前路径已显示的建议及手动编辑，失败保留表单并提示。 */
  const submitLocalPath = async () => {
    const p = localPath.trim()
    if (!p || p !== lastDetectedLocalPath || !localDetected || detectingLocal || submitting) return
    setSubmitting(true)
    setError('')
    try {
      const res = await projectsApi.importLocal({
        path: p,
        name: localName.trim() || undefined,
        service_type: localServiceType,
        description: localDetected?.framework || undefined,
        build_command: localSkipBuild || localServiceType === 'docker' ? '' : localBuildCmd,
        artifact_mappings: localMappings.length > 0 ? localMappings : undefined,
        default_remote_dir: localRemoteDir.trim() || undefined,
        default_exec_start: localServiceType === 'frontend' || localServiceType === 'docker' ? '' : localExecStart.trim(),
        post_extract_cmd: localPostExtract.trim(),
        default_docker_config: localServiceType === 'docker' ? localDetected?.default_docker_config : undefined,
        kind: 'deploy',
      })
      if (res.project) {
        onImported([res.project])
        if (onOpenProject) onOpenProject(res.project.id)
        else onClose()
      } else {
        onClose()
      }
    } catch (e: any) {
      setError(e.message)
    } finally {
      setSubmitting(false)
    }
  }

  const scanLocal = async (dir = scanRoot, includeNonGit = scanIncludeNonGit) => {
    setScanning(true)
    setError('')
    try {
      const res = await projectsApi.scan(dir, scanDepth, includeNonGit)
      localStorage.setItem(LAST_SCAN_ROOT, dir)
      setFound(res)
      setPickedDirs(new Set(res.candidates.filter((c) => !c.project_id).map((c) => c.dir)))
    } catch (e: any) {
      setError(e.message)
      setFound(null)
    } finally {
      setScanning(false)
    }
  }

  const submitLocal = async () => {
    setSubmitting(true)
    setError('')
    try {
      const res = await projectsApi.import([...pickedDirs])
      const failed = res.filter((r) => r.error)
      if (failed.length) setError(failed.map((f) => `${f.dir}：${f.error}`).join('\n'))
      onImported(res.flatMap((r) => (r.project ? [r.project] : [])))
      if (!failed.length) onClose()
    } catch (e: any) {
      setError(e.message)
    } finally {
      setSubmitting(false)
    }
  }

  /** 接收 items（引用数组）和 opts（导入选项），返回完成任务。提交前核对所选密钥，引用模式不发送本机凭据标识。 */
  const runRemoteImport = async (
    items: RemoteImportItem[],
    opts: { mode: 'clone' | 'reference'; target_root?: string; protocol?: 'https' | 'ssh'; ssh_key_id?: string; via_proxy: boolean; depth?: number },
  ) => {
    if (opts.mode === 'clone' && opts.protocol === 'ssh' && keys.blocked(opts.ssh_key_id || '')) {
      setError('请先核对 SSH 密钥选择。')
      return
    }
    setSubmitting(true)
    setError('')
    setCloneErrors([])
    try {
      if (opts.mode === 'clone' && opts.target_root) {
        localStorage.setItem(LAST_CLONE_ROOT, opts.target_root)
      }
      const res = await remoteApi.import({
        items,
        mode: opts.mode,
        target_root: opts.mode === 'clone' ? opts.target_root : undefined,
        protocol: opts.protocol,
        ssh_key_id: opts.mode === 'clone' ? opts.ssh_key_id || undefined : undefined,
        via_proxy: opts.via_proxy,
        depth: opts.depth || undefined,
      })
      if (res.mode === 'reference') {
        const list = res.results || []
        const failed = list.filter((r) => r.error)
        const imported = list.flatMap((r) => (r.project ? [r.project] : []))
        if (imported.length) onImported(imported)
        if (failed.length) {
          setError(failed.map((f) => `${f.repo_url}：${f.error}`).join('\n'))
        } else {
          onClose()
        }
        return
      }
      const tasks = res.tasks || []
      const errs = (res.errors || []).map((e) => `${e.name || e.repo_url}：${e.error}`)
      setCloneErrors(errs)
      if (tasks.length > 0) {
        const nextRetry: typeof retryMap = {}
        for (const t of tasks) {
          const matchedItem = items.find((it) => it.repo_url === t.repo_url || it.name === t.name) || { name: t.name, repo_url: t.repo_url, default_branch: t.branch, git_account_id: t.git_account_id }
          nextRetry[t.id] = {
            item: matchedItem,
            target_root: opts.target_root || cloneRoot,
            protocol: opts.protocol,
            ssh_key_id: opts.ssh_key_id,
            via_proxy: opts.via_proxy,
            depth: opts.depth,
          }
        }
        setRetryMap(nextRetry)
        setActiveTasks(tasks)
      } else if (errs.length > 0) {
        setError(errs.join('\n'))
      }
    } catch (e: any) {
      setError(e.message)
    } finally {
      setSubmitting(false)
    }
  }

  const submitUrl = () => {
    const item: RemoteImportItem = {
      name: urlName.trim() || urlMeta.name,
      repo_url: gitUrl.trim(),
      default_branch: urlBranch.trim() || undefined,
      github_repo: urlMeta.githubRepo || undefined,
      git_account_id: urlMeta.isHTTP ? urlAccountId || undefined : undefined,
    }
    return runRemoteImport([item], {
      mode: urlRefOnly ? 'reference' : 'clone',
      target_root: cloneRoot.trim(),
      protocol: urlMeta.isSSH ? 'ssh' : 'https',
      ssh_key_id: urlMeta.isSSH ? urlSshKeyId : undefined,
      via_proxy: urlViaProxy,
      depth: urlShallow ? 1 : undefined,
    })
  }

  const submitPlatform = () => {
    const chosen = repos.filter((r) => pickedRepos.has(r.full_name) && !r.project_id)
    const isPublicGitHub =
      selectedAccount?.provider === 'github' &&
      /^https?:\/\/(www\.|api\.)?github\.com(\/|$)/i.test(selectedAccount.base_url || 'https://github.com')
    const items: RemoteImportItem[] = chosen.map((r) => ({
      name: r.name,
      repo_url: protocol === 'ssh' ? r.clone_ssh || r.clone_http : r.clone_http || r.clone_ssh,
      default_branch: r.default_branch,
      github_repo: isPublicGitHub ? r.full_name : undefined,
      git_account_id: selectedAcctId,
      description: r.description,
    }))
    return runRemoteImport(items, {
      mode: platRefOnly ? 'reference' : 'clone',
      target_root: cloneRoot.trim(),
      protocol,
      ssh_key_id: protocol === 'ssh' ? platSshKeyId : undefined,
      via_proxy: platViaProxy,
      depth: platShallow ? 1 : undefined,
    })
  }

  /** 接收 task（克隆任务回执），返回更新 Promise。单项查询失败由实时通知重新加载目录。 */
  const handleCloneTaskUpdated = async (task: CloneTask) => {
    setActiveTasks((prev) => (prev ? prev.map((t) => (t.id === task.id ? task : t)) : prev))
    if (task.status === 'success' && task.project_id) {
      try {
        onImported([await projectsApi.detail(task.project_id)])
      } catch {
        // 不使用其他项目的回执替代，成功通知会触发目录回读。
      }
    }
  }

  /** 接收 failedTask（失败任务），返回新任务或空值。重试继续使用原密钥，引用失效时要求重新打开表单。 */
  const handleRetryClone = async (failedTask: CloneTask): Promise<CloneTask | null> => {
    const cfg = retryMap[failedTask.id]
    if (!cfg) return null
    if (cfg.protocol === 'ssh' && keys.blocked(cfg.ssh_key_id || '')) {
      setError('原 SSH 密钥尚未核实或已失效，请返回导入面板重新选择。')
      return null
    }
    try {
      const res = await remoteApi.import({
        items: [cfg.item],
        mode: 'clone',
        target_root: cfg.target_root,
        protocol: cfg.protocol,
        ssh_key_id: cfg.ssh_key_id || undefined,
        via_proxy: cfg.via_proxy,
        depth: cfg.depth || undefined,
      })
      const next = res.tasks?.[0] || null
      if (next) {
        setRetryMap((m) => ({ ...m, [next.id]: cfg }))
        setActiveTasks((prev) => (prev ? prev.map((t) => (t.id === failedTask.id ? next : t)) : prev))
      }
      return next
    } catch (e: any) {
      setError(e.message)
      return null
    }
  }

  const freshLocal = found?.candidates.filter((c) => !c.project_id) || []
  const allLocalPicked = freshLocal.length > 0 && freshLocal.every((c) => pickedDirs.has(c.dir))

  const freshRepos = repos.filter((r) => !r.project_id)
  const allReposPicked = freshRepos.length > 0 && freshRepos.every((r) => pickedRepos.has(r.full_name))

  const anyRunning = !!activeTasks?.some((t) => t.status === 'running')

  const renderFooter = () => {
    if (activeTasks) {
      return (
        <>
          <button type="button" className="ui-btn ui-btn-primary" onClick={onClose}>
            {anyRunning ? '最小化到任务托盘（后台继续）' : '完成'}
          </button>
        </>
      )
    }
    if (tab === 'local_path') {
      return (
        <>
          <button type="button" className="ui-btn" onClick={onClose}>
            取消
          </button>
          <button type="button" className="ui-btn ui-btn-primary" disabled={!localDetected || detectingLocal || submitting} onClick={submitLocalPath}>
            {submitting && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
            添加并配置部署
          </button>
        </>
      )
    }
    if (tab === 'local') {
      return (
        <>
          <button type="button" className="ui-btn" onClick={onClose}>
            取消
          </button>
          <button type="button" className="ui-btn ui-btn-primary" disabled={pickedDirs.size === 0 || submitting} onClick={submitLocal}>
            {submitting && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
            纳入 {pickedDirs.size || ''} 个项目
          </button>
        </>
      )
    }
    if (tab === 'url') {
      const canSubmit = (!urlSSH || !keys.blocked(urlSshKeyId)) && !!gitUrl.trim() && (urlRefOnly || (!!cloneRoot.trim() && !!(urlName.trim() || urlMeta.name)))
      return (
        <>
          <button type="button" className="ui-btn" onClick={onClose}>
            取消
          </button>
          <button type="button" className="ui-btn ui-btn-primary" disabled={!canSubmit || submitting} onClick={submitUrl}>
            {submitting && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
            {urlRefOnly ? '登记远程引用' : '克隆并纳管'}
          </button>
        </>
      )
    }
    const canSubmitPlat = (!platformSSH || !keys.blocked(platSshKeyId)) && pickedRepos.size > 0 && (platRefOnly || !!cloneRoot.trim())
    return (
      <>
        <button type="button" className="ui-btn" onClick={onClose}>
          取消
        </button>
        <button type="button" className="ui-btn ui-btn-primary" disabled={!canSubmitPlat || submitting} onClick={submitPlatform}>
          {submitting && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
          {platRefOnly ? `登记 ${pickedRepos.size || ''} 个远程引用` : `克隆并纳管 ${pickedRepos.size || ''} 个仓库`}
        </button>
      </>
    )
  }

  return (
    <>
      <Dialog
        title={activeTasks ? '正在克隆项目' : '导入项目'}
        description={
          activeTasks
            ? '克隆任务在后台执行，可实时查看 git 输出，也可关闭弹窗在任务托盘中继续跟踪。'
            : '支持直接添加本地文件或目录（二进制 / dist 目录，无需 Git）、扫描本机 Git 仓库，或从 Git URL / GitHub / 自建 Git 导入。'
        }
        onClose={onClose}
        wide="xl"
        footer={renderFooter()}
      >
        {!activeTasks && (
          <div className="flex flex-wrap items-center justify-between gap-2">
            <Segmented
              value={tab}
              onChange={(v) => {
                setTab(v)
                setError('')
              }}
              options={[
                { value: 'local_path' as ImportTab, label: '本地目录 / 文件' },
                { value: 'local' as ImportTab, label: '批量扫描目录' },
                { value: 'url' as ImportTab, label: 'Git URL' },
                { value: 'platform' as ImportTab, label: 'GitHub / 自建 Git' },
              ]}
            />
            {(tab === 'url' || tab === 'platform') && (
              <button type="button" className="ui-btn ui-btn-ghost h-8 px-2.5 text-[12.5px]" onClick={() => openPanelSettings('git')}>
                <Settings2 className="h-3.5 w-3.5" /> 管理平台账号
              </button>
            )}
          </div>
        )}

        {error && (
          <Notice tone="error">
            <span className="whitespace-pre-wrap">{error}</span>
          </Notice>
        )}

        {cloneErrors.length > 0 && (
          <Notice tone="warn">
            <div className="font-medium">部分仓库未能启动克隆：</div>
            <div className="mt-1 whitespace-pre-wrap text-[12px]">{cloneErrors.join('\n')}</div>
          </Notice>
        )}

        {activeTasks ? (
          <CloneProgressView
            initialTasks={activeTasks}
            onTaskUpdated={handleCloneTaskUpdated}
            onOpenProject={(pid) => {
              if (onOpenProject) onOpenProject(pid)
              else onClose()
            }}
            onRetry={handleRetryClone}
          />
        ) : tab === 'local_path' ? (
          /* ---------------- Tab 0: Direct Local Directory or File (Non-Git OK) ---------------- */
          <div className="space-y-4">
            <Field
              label="本地文件或文件夹路径（无需 Git 仓库）"
              hint="支持直接选择预编译二进制文件（如 ./server）、Node/前端编译后的 dist 目录，或任意本地项目目录；离开输入框或按回车预览配置，确认后导入。"
            >
              <div className="flex gap-2">
                <input
                  autoFocus
                  className="ui-input flex-1 font-mono"
                  value={localPath}
                  disabled={submitting} onChange={(e) => editLocalPath(e.target.value)}
                  onBlur={() => {
                    const p = localPath.trim()
                    if (p && !detectingLocal && p !== lastDetectedLocalPath) void detectLocalPath(p)
                  }}
                  onKeyDown={(e) => e.key === 'Enter' && localPath.trim() && void detectLocalPath(localPath)}
                  placeholder="/path/to/my-binary 或 /path/to/node-app/dist"
                />
                <button type="button" className="ui-btn shrink-0" disabled={submitting} onClick={() => setLocalPathPicker(true)}>
                  <FolderOpen className="h-3.5 w-3.5" /> 选择文件 / 目录
                </button>
              </div>
            </Field>

            {detectingLocal && (
              <div className="flex items-center gap-2 text-[12.5px] text-tone-info">
                <Loader2 className="h-3.5 w-3.5 animate-spin" /> 正在识别路径类型与启动方式…
              </div>
            )}

            {localDetected && (
              <div className="flex items-start gap-2 rounded-lg border border-hairline bg-tone-ok-soft px-3 py-2 text-[12.5px] text-tone-ok">
                <Sparkles className="mt-0.5 h-3.5 w-3.5 shrink-0" />
                <div>
                  <span className="font-semibold">{localDetected.framework ? '已识别：' + localDetected.framework : '已读取路径，请核对默认配置'}</span>
                  {localDetected.notes && <span className="ml-2">{localDetected.notes}</span>}
                </div>
              </div>
            )}

            {localDetected && (
              <div className="space-y-3 rounded-lg border border-hairline-soft bg-surface p-3.5">
                <div className="grid gap-3 sm:grid-cols-2">
                  <Field label="项目名称">
                    <input
                      className="ui-input"
                      value={localName}
                      onChange={(e) => setLocalName(e.target.value)}
                      placeholder="留空自动使用目录/文件名"
                    />
                  </Field>
                  <Field label="部署类型">
                    <select
                      className="ui-select"
                      value={localServiceType}
                      onChange={(e) => setLocalServiceType(e.target.value as any)}
                    >
                      <option value="binary">预编译二进制 / 单文件</option>
                      <option value="script">Node.js dist / Python / 脚本目录</option>
                      <option value="frontend">前端静态站点 (index.html + Caddy)</option>
                      <option value="docker">Docker / Compose 目录</option>
                    </select>
                  </Field>
                </div>

                {localServiceType !== 'frontend' && localServiceType !== 'docker' && (
                  <Field label="远端启动命令（上传到服务器后由 systemd / launchd 执行）">
                    <input
                      className="ui-input font-mono"
                      value={localExecStart}
                      onChange={(e) => setLocalExecStart(e.target.value)}
                      placeholder={localServiceType === 'binary' ? './my-server --port 8080' : 'node index.js'}
                    />
                  </Field>
                )}

                {localServiceType !== 'docker' && (
                  <div className="space-y-2">
                    <label className="flex cursor-pointer items-center gap-2 text-[12.5px] text-body">
                      <input type="checkbox" checked={localSkipBuild} onChange={(e) => setLocalSkipBuild(e.target.checked)} />
                      跳过本地构建（直接上传现有二进制或已编译的 dist 文件）
                    </label>
                    {!localSkipBuild && (
                      <Field label="本地构建命令">
                        <input
                          className="ui-input font-mono"
                          value={localBuildCmd}
                          onChange={(e) => setLocalBuildCmd(e.target.value)}
                          placeholder="留空则直接上传"
                        />
                      </Field>
                    )}
                  </div>
                )}

                {localServiceType === 'script' && (
                  <Field label="远端解压后钩子命令（可选，若 dist 已自包含依赖可留空）">
                    <input
                      className="ui-input font-mono"
                      value={localPostExtract}
                      onChange={(e) => setLocalPostExtract(e.target.value)}
                      placeholder="留空则直接运行；如需安装依赖可填 npm ci --omit=dev"
                    />
                  </Field>
                )}
              </div>
            )}
          </div>
        ) : tab === 'local' ? (
          /* ---------------- Tab 1: Local Scan ---------------- */
          <div className="space-y-4">
            <div className="flex items-end gap-2">
              <Field label="扫描目录" className="min-w-0 flex-1">
                <div className="flex gap-2">
                  <input
                    className="ui-input font-mono"
                    value={scanRoot}
                    onChange={(e) => setScanRoot(e.target.value)}
                    onKeyDown={(e) => e.key === 'Enter' && scanLocal()}
                    placeholder="~/Work"
                  />
                  <button type="button" className="ui-btn shrink-0" onClick={() => chooseDirectory({ current: scanRoot, onPick: setScanRoot, fallback: () => setScanPicker(true) })} title="选择目录">
                    <FolderOpen className="h-3.5 w-3.5" />
                  </button>
                </div>
              </Field>
              <Field label="深度">
                <select className="ui-select w-20" value={scanDepth} onChange={(e) => setScanDepth(Number(e.target.value))}>
                  {[1, 2, 3, 4].map((d) => (
                    <option key={d} value={d}>
                      {d} 层
                    </option>
                  ))}
                </select>
              </Field>
              <button type="button" className="ui-btn ui-btn-primary mb-px" disabled={scanning || !scanRoot.trim()} onClick={() => scanLocal()}>
                {scanning ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Search className="h-3.5 w-3.5" />}
                扫描
              </button>
            </div>

            <div className="flex flex-wrap items-center justify-between gap-2 text-[12.5px] text-body">
              <label className="flex cursor-pointer items-center gap-2">
                <input
                  type="checkbox"
                  checked={scanIncludeNonGit}
                  onChange={(e) => {
                    const next = e.target.checked
                    setScanIncludeNonGit(next)
                    if (found && scanRoot.trim()) void scanLocal(scanRoot, next)
                  }}
                />
                同时扫描非 Git 项目目录（Node / dist / Go / Python / Docker / 二进制）
              </label>
              <button
                type="button"
                className="text-[12px] text-tone-info hover:underline"
                onClick={() => {
                  setTab('local_path')
                  if (scanRoot.trim()) void detectLocalPath(scanRoot.trim())
                }}
              >
                直接导入此目录 / 单文件 →
              </button>
            </div>

            {found && (
              <div className="overflow-hidden rounded-md border border-hairline">
                <div className="flex items-center justify-between border-b border-hairline-soft bg-surface px-3 py-2 text-[12px] text-muted">
                  <label className="flex items-center gap-2">
                    <input
                      type="checkbox"
                      checked={allLocalPicked}
                      disabled={freshLocal.length === 0}
                      onChange={() => setPickedDirs(allLocalPicked ? new Set() : new Set(freshLocal.map((c) => c.dir)))}
                    />
                    找到 {found.candidates.length} 个项目{found.truncated && '（结果过多，只列出前 300 个）'}
                  </label>
                  <span>已纳管 {found.candidates.length - freshLocal.length}</span>
                </div>
                <div className="max-h-[42vh] overflow-y-auto">
                  {found.candidates.length === 0 && (
                    <div className="space-y-2 px-3 py-6 text-center text-[13px] text-muted">
                      <div>未扫描到匹配的项目目录，可以换个目录、加大深度，或直接作为本地目录导入</div>
                      <button
                        type="button"
                        className="ui-btn h-8 text-[12px]"
                        onClick={() => {
                          setTab('local_path')
                          if (scanRoot.trim()) void detectLocalPath(scanRoot.trim())
                        }}
                      >
                        直接导入该本地目录 / 二进制文件 →
                      </button>
                    </div>
                  )}
                  {found.candidates.map((c) => (
                    <label key={c.dir} className={`flex items-center gap-3 border-b border-hairline-soft px-3 py-2 last:border-b-0 ${c.project_id ? 'opacity-60' : 'hover:bg-surface'}`}>
                      <input
                        type="checkbox"
                        disabled={!!c.project_id}
                        checked={!!c.project_id || pickedDirs.has(c.dir)}
                        onChange={() =>
                          setPickedDirs((s) => {
                            const n = new Set(s)
                            if (n.has(c.dir)) n.delete(c.dir)
                            else n.add(c.dir)
                            return n
                          })
                        }
                      />
                      <span className="min-w-0 flex-1">
                        <span className="flex items-center gap-2 text-[13px] font-medium text-ink">
                          <span className="truncate">{c.name}</span>
                          {c.is_git ? (
                            <Tag>Git</Tag>
                          ) : (
                            <Tag>{c.kind_hint || '非 Git 本地目录'}</Tag>
                          )}
                        </span>
                        <span className="block truncate font-mono text-[11.5px] text-muted">{c.dir}</span>
                      </span>
                      {c.project_id && <span className="text-[12px] text-muted">已纳管</span>}
                    </label>
                  ))}
                </div>
              </div>
            )}
          </div>
        ) : tab === 'url' ? (
          /* ---------------- Tab 2: Git URL ---------------- */
          <div className="space-y-4">
            <Field
              label="Git 仓库地址"
              hint={
                urlMeta.githubRepo ? (
                  <span className="inline-flex items-center gap-1.5 text-tone-info">
                    已识别 GitHub 仓库：<code className="font-mono">{urlMeta.githubRepo}</code>
                  </span>
                ) : (
                  '支持任意 HTTPS / SSH 仓库地址（GitHub、GitLab、Gitea、Forgejo、Bitbucket、公司内网 Git 等）。'
                )
              }
            >
              <div className="relative">
                <Link2 className="pointer-events-none absolute left-2.5 top-2.5 h-4 w-4 text-muted-soft" />
                <input
                  autoFocus
                  className="ui-input pl-8 font-mono"
                  value={gitUrl}
                  onChange={(e) => setGitUrl(e.target.value)}
                  placeholder="https://github.com/owner/repo.git 或 git@git.example.com:team/app.git"
                />
              </div>
            </Field>

            <div className="grid gap-3 sm:grid-cols-2">
              <Field label="项目名称（同时作为克隆目录名）">
                <input
                  className="ui-input font-mono"
                  value={urlName}
                  onChange={(e) => {
                    setUrlNameTouched(true)
                    setUrlName(e.target.value)
                  }}
                  placeholder="根据 URL 自动识别"
                />
              </Field>
              <Field label="分支（可选）">
                <div className="relative">
                  <GitBranch className="pointer-events-none absolute left-2.5 top-2.5 h-3.5 w-3.5 text-muted-soft" />
                  <input
                    className="ui-input pl-8 font-mono"
                    value={urlBranch}
                    onChange={(e) => setUrlBranch(e.target.value)}
                    placeholder="留空使用默认分支"
                  />
                </div>
              </Field>
            </div>

            <label className="flex items-start gap-2.5 rounded-lg border border-hairline-soft bg-surface px-3.5 py-2.5">
              <input type="checkbox" className="mt-0.5" checked={urlRefOnly} onChange={(e) => setUrlRefOnly(e.target.checked)} />
              <span>
                <span className="flex items-center gap-1.5 text-[13px] font-medium text-ink">
                  <Cloud className="h-3.5 w-3.5 text-tone-info" /> 仅登记远程引用（暂不克隆到本地）
                </span>
                <span className="block text-[12px] text-muted">不下载代码，立即可用项目计划/任务与 GitHub CI；后续随时可在项目详情页一键克隆或绑定已有目录。</span>
              </span>
            </label>

            {!urlRefOnly && (
              <div className="space-y-4 rounded-lg border border-hairline p-4">
                <Field
                  label="目标父目录"
                  hint={
                    <span className="font-mono">
                      完整路径：{cloneRoot.replace(/\/+$/, '')}/{urlName.trim() || urlMeta.name || '<repo>'}
                    </span>
                  }
                >
                  <div className="flex gap-2">
                    <input
                      className="ui-input font-mono"
                      value={cloneRoot}
                      onChange={(e) => setCloneRoot(e.target.value)}
                      placeholder="~/Work"
                    />
                    <button type="button" className="ui-btn shrink-0" onClick={() => chooseDirectory({ current: cloneRoot, onPick: setCloneRoot, fallback: () => setClonePicker(true) })} title="选择目录">
                      <FolderOpen className="h-3.5 w-3.5" />
                    </button>
                  </div>
                </Field>

                <div className="grid gap-3 sm:grid-cols-2">
                  {urlMeta.isSSH ? (
                    <Field label="SSH 密钥">
                      <SSHKeySelect model={keys} value={urlSshKeyId} onChange={setUrlSshKeyId} />
                    </Field>
                  ) : (
                    <Field label="HTTPS 鉴权账号（私有库）">
                      <select className="ui-select" value={urlAccountId} onChange={(e) => setUrlAccountId(e.target.value)}>
                        <option value="">本机默认（公开库或系统凭据）</option>
                        {accounts.map((a) => (
                          <option key={a.id} value={a.id}>
                            {a.name}
                            {a.username ? ` (@${a.username})` : ''}
                          </option>
                        ))}
                      </select>
                    </Field>
                  )}

                  <div className="flex flex-col justify-end gap-2 pb-1">
                    <label className="flex items-center gap-2 text-[13px] text-body">
                      <input type="checkbox" checked={urlShallow} onChange={(e) => setUrlShallow(e.target.checked)} />
                      浅克隆（<code className="font-mono text-[11.5px]">--depth 1</code>）
                    </label>
                    <div className="flex items-center justify-between gap-2">
                      <span className="text-[13px] text-body">经本机代理（proxyd）克隆</span>
                      <Switch checked={urlViaProxy} onChange={setUrlViaProxy} label="经代理克隆" />
                    </div>
                  </div>
                </div>
              </div>
            )}
          </div>
        ) : (
          /* ---------------- Tab 3: GitHub / Self-hosted Git ---------------- */
          <div className="space-y-3.5">
            <div className="flex flex-wrap items-center gap-2">
              <div className="flex min-w-[220px] flex-1 items-center gap-2">
                <Globe className="h-4 w-4 shrink-0 text-muted" />
                <select
                  className="ui-select flex-1"
                  value={selectedAcctId}
                  onChange={(e) => {
                    setSelectedAcctId(e.target.value)
                    setRepoOwner('')
                    setKnownOwners([])
                    setPickedRepos(new Set())
                  }}
                >
                  {accounts.map((a) => (
                    <option key={a.id} value={a.id}>
                      {a.name}
                      {a.username ? ` (@${a.username})` : a.builtin && !a.has_token ? ' (未登录)' : ''}
                    </option>
                  ))}
                </select>
              </div>
              <div className="relative min-w-[180px] flex-1">
                <Search className="pointer-events-none absolute left-2.5 top-2.5 h-3.5 w-3.5 text-muted-soft" />
                <input
                  className="ui-input pl-8"
                  value={repoQuery}
                  onChange={(e) => setRepoQuery(e.target.value)}
                  placeholder="搜索仓库名称或简介…"
                />
              </div>
              {(owners.length > 1 || repoOwner !== '') && (
                <select className="ui-select w-36" value={repoOwner} onChange={(e) => setRepoOwner(e.target.value)}>
                  <option value="">全部归属</option>
                  {owners.map((o) => (
                    <option key={o} value={o}>
                      {o}
                    </option>
                  ))}
                </select>
              )}
              <select
                className="ui-select w-24"
                value={repoVisibility}
                onChange={(e) => setRepoVisibility(e.target.value as '' | 'private' | 'public')}
              >
                <option value="">全部</option>
                <option value="private">私有</option>
                <option value="public">公开</option>
              </select>
              <button type="button" className="ui-btn shrink-0" disabled={loadingRepos} onClick={() => loadRepos(1, false)} title="刷新仓库列表">
                <RefreshCw className={`h-3.5 w-3.5 ${loadingRepos ? 'animate-spin' : ''}`} />
              </button>
            </div>

            {selectedAccount?.builtin && !selectedAccount.has_token ? (
              <Notice
                tone="warn"
                action={
                  <button type="button" className="ui-btn h-7 px-2.5 text-[12px]" onClick={() => openPanelSettings('git')}>
                    <KeyRound className="h-3.5 w-3.5" /> 配置 GitHub 凭据
                  </button>
                }
              >
                未检测到 GitHub 登录态（<code className="font-mono">gh auth login</code> 或 Personal Access Token）。请先配置凭据，或添加自建 GitLab / Gitea 账号。
              </Notice>
            ) : reposError ? (
              <Notice tone="error">{reposError}</Notice>
            ) : (
              <div className="overflow-hidden rounded-lg border border-hairline">
                <div className="flex items-center justify-between border-b border-hairline-soft bg-surface px-3 py-2 text-[12px] text-muted">
                  <label className="flex items-center gap-2">
                    <input
                      type="checkbox"
                      checked={allReposPicked}
                      disabled={freshRepos.length === 0}
                      onChange={() => setPickedRepos(allReposPicked ? new Set() : new Set(freshRepos.map((r) => r.full_name)))}
                    />
                    已加载 {repos.length} 个仓库 · 已选 {pickedRepos.size} 个
                  </label>
                  <span>已纳管 {repos.length - freshRepos.length}</span>
                </div>
                <div className="max-h-[34vh] overflow-y-auto">
                  {loadingRepos && repos.length === 0 ? (
                    <div className="flex items-center justify-center gap-2 py-8 text-[13px] text-muted">
                      <Loader2 className="h-4 w-4 animate-spin" /> 正在拉取仓库列表…
                    </div>
                  ) : repos.length === 0 ? (
                    <div className="py-8 text-center text-[13px] text-muted">没有匹配的仓库</div>
                  ) : (
                    <>
                      {repos.map((r) => {
                        const managed = !!r.project_id
                        return (
                          <label
                            key={r.full_name}
                            className={`flex items-start gap-3 border-b border-hairline-soft px-3 py-2.5 last:border-b-0 ${
                              managed ? 'opacity-60' : 'cursor-pointer hover:bg-surface'
                            }`}
                          >
                            <input
                              type="checkbox"
                              className="mt-1"
                              disabled={managed}
                              checked={managed || pickedRepos.has(r.full_name)}
                              onChange={() =>
                                setPickedRepos((s) => {
                                  const n = new Set(s)
                                  if (n.has(r.full_name)) n.delete(r.full_name)
                                  else n.add(r.full_name)
                                  return n
                                })
                              }
                            />
                            <span className="min-w-0 flex-1">
                              <span className="flex flex-wrap items-center gap-1.5">
                                <span className="font-mono text-[13px] font-medium text-ink">{r.full_name}</span>
                                {r.private && (
                                  <Pill tone="warn">
                                    <Lock className="h-2.5 w-2.5" /> 私有
                                  </Pill>
                                )}
                                {r.archived && <Pill>已归档</Pill>}
                                {r.language && <Tag>{r.language}</Tag>}
                              </span>
                              {r.description && <span className="mt-0.5 block truncate text-[12px] text-muted">{r.description}</span>}
                            </span>
                            <span className="flex shrink-0 flex-col items-end gap-0.5 text-[11.5px] text-muted">
                              {managed ? <Pill tone="ok">已纳管</Pill> : <span>{relTime(r.updated_at)}</span>}
                            </span>
                          </label>
                        )
                      })}
                      {reposHasMore && (
                        <div className="p-2.5 text-center">
                          <button
                            type="button"
                            className="ui-btn ui-btn-ghost text-[12px]"
                            disabled={loadingRepos}
                            onClick={() => loadRepos(reposPage + 1, true)}
                          >
                            {loadingRepos && <Loader2 className="h-3.5 w-3.5 animate-spin" />} 加载更多
                          </button>
                        </div>
                      )}
                    </>
                  )}
                </div>
              </div>
            )}

            {/* Bottom clone / reference settings */}
            <div className="space-y-3 rounded-lg border border-hairline bg-surface/50 p-3.5">
              <div className="flex flex-wrap items-center justify-between gap-3">
                <div className="flex items-center gap-2.5">
                  <span className="text-[12.5px] font-medium text-muted">克隆协议</span>
                  <Segmented
                    value={protocol}
                    onChange={setProtocol}
                    options={[
                      { value: 'https' as const, label: 'HTTPS' },
                      { value: 'ssh' as const, label: 'SSH' },
                    ]}
                  />
                </div>
                <label className="flex items-center gap-2 text-[13px] text-ink">
                  <input type="checkbox" checked={platRefOnly} onChange={(e) => setPlatRefOnly(e.target.checked)} />
                  <Cloud className="h-3.5 w-3.5 text-tone-info" /> 仅登记远程引用（暂不克隆）
                </label>
              </div>

              {!platRefOnly && (
                <div className="grid gap-3 pt-1 sm:grid-cols-[minmax(0,1.4fr)_minmax(0,1fr)]">
                  <Field label="克隆目标父目录">
                    <div className="flex gap-2">
                      <input
                        className="ui-input font-mono"
                        value={cloneRoot}
                        onChange={(e) => setCloneRoot(e.target.value)}
                        placeholder="~/Work"
                      />
                      <button type="button" className="ui-btn shrink-0" onClick={() => chooseDirectory({ current: cloneRoot, onPick: setCloneRoot, fallback: () => setClonePicker(true) })} title="选择目录">
                        <FolderOpen className="h-3.5 w-3.5" />
                      </button>
                    </div>
                  </Field>
                  {protocol === 'ssh' ? (
                    <Field label="SSH 密钥">
                      <SSHKeySelect model={keys} value={platSshKeyId} onChange={setPlatSshKeyId} accountKey={selectedAccount?.ssh_key_id} />
                    </Field>
                  ) : (
                    <div className="flex flex-col justify-end gap-2 pb-1">
                      <label className="flex items-center gap-2 text-[12.5px] text-body">
                        <input type="checkbox" checked={platShallow} onChange={(e) => setPlatShallow(e.target.checked)} />
                        浅克隆（<code className="font-mono text-[11px]">--depth 1</code>）
                      </label>
                      <div className="flex items-center justify-between gap-2">
                        <span className="text-[12.5px] text-body">经本机代理（proxyd）</span>
                        <Switch checked={platViaProxy} onChange={setPlatViaProxy} label="经代理克隆" />
                      </div>
                    </div>
                  )}
                </div>
              )}

              {!platRefOnly && protocol === 'ssh' && (
                <div className="flex flex-wrap items-center justify-between gap-3 pt-0.5">
                  <label className="flex items-center gap-2 text-[12.5px] text-body">
                    <input type="checkbox" checked={platShallow} onChange={(e) => setPlatShallow(e.target.checked)} />
                    浅克隆（<code className="font-mono text-[11px]">--depth 1</code>）
                  </label>
                  <div className="flex items-center gap-2.5">
                    <span className="text-[12.5px] text-body">经本机代理（proxyd）</span>
                    <Switch checked={platViaProxy} onChange={setPlatViaProxy} label="经代理克隆" />
                  </div>
                </div>
              )}
            </div>
          </div>
        )}
      </Dialog>

      <FolderPickerModal
        open={localPathPicker}
        initialPath={localPath || '~/'}
        allowFile
        title="选择本地项目目录或单个文件（二进制 / dist）"
        onClose={() => setLocalPathPicker(false)}
        onSelect={(p) => {
          setLocalPathPicker(false)
          void detectLocalPath(p)
        }}
      />
      <FolderPickerModal
        open={scanPicker}
        initialPath={scanRoot}
        title="选择要扫描的目录"
        onClose={() => setScanPicker(false)}
        onSelect={(p) => {
          setScanPicker(false)
          setScanRoot(p)
          void scanLocal(p)
        }}
      />
      <FolderPickerModal
        open={clonePicker}
        initialPath={cloneRoot}
        title="选择克隆目标父目录"
        onClose={() => setClonePicker(false)}
        onSelect={(p) => {
          setClonePicker(false)
          setCloneRoot(p)
        }}
      />
    </>
  )
}
