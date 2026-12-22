import { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import {
  AlertTriangle,
  Archive,
  CheckCircle2,
  ChevronDown,
  ChevronUp,
  Cloud,
  ExternalLink,
  HardDrive,
  History,
  KeyRound,
  Loader2,
  RefreshCw,
  RotateCcw,
  Shield,
  Trash2,
} from 'lucide-react'
import { api } from '../api'
import { useLiveEvent } from '../shell/live'
import { Dialog, Field, SettingRow, Switch } from '../ui/forms'
import { MeterBar, Notice, Pill, Segmented } from '../ui/kit'
import { SyncConflictDialog } from './SyncConflictDialog'
import type {
  SyncBackupInfo,
  SyncConflict,
  SyncModuleMeta,
  SyncSettings,
  SyncSnapshotInfo,
  SyncStatus,
} from '../types'

const BookFilesOverviewPanel = lazy(() => import('@workbench-modules/rss/books/Settings').then((m) => ({ default: m.BookFilesOverviewPanel })))

interface Props {
  open: boolean
  focusAction?: string
  onFocusHandled?: () => void
  onNotify: (msg: string, isError?: boolean) => void
  onCloseModal?: () => void
}

interface ProxydPreviewData {
  digest?: string
  restart_required?: boolean
  counts?: Record<string, { before: number; after: number }> | null
  changed_fields?: string[] | null
  warnings?: string[] | null
  [key: string]: unknown
}

interface ProxydPendingResp {
  pending: boolean
  summary?: string
  count?: number
  updated_at?: string
  items?: { entity_type: string; entity_id: string; action: string; device_name?: string }[]
  preview?: ProxydPreviewData
  preview_error?: string
}

const PROVIDERS = [
  { id: 'r2', label: 'Cloudflare R2（推荐）', region: 'auto', pathStyle: true, hint: 'https://<account_id>.r2.cloudflarestorage.com（免费 10 GB，私有桶）' },
  { id: 's3', label: 'AWS S3', region: 'us-east-1', pathStyle: false, hint: 'https://s3.us-east-1.amazonaws.com' },
  { id: 'cos', label: '腾讯云 COS', region: 'ap-shanghai', pathStyle: false, hint: 'https://cos.ap-shanghai.myqcloud.com' },
  { id: 'oss', label: '阿里云 OSS', region: 'cn-hangzhou', pathStyle: false, hint: 'https://oss-cn-hangzhou.aliyuncs.com' },
  { id: 'minio', label: '自建 MinIO', region: 'us-east-1', pathStyle: true, hint: 'https://minio.example.com' },
  { id: 'custom', label: '自定义 S3 兼容', region: 'auto', pathStyle: true, hint: '任何支持 S3 Signature V4 的私有对象存储' },
]

const MODULE_META: {
  key: string
  title: string
  include: string
  exclude: string
}[] = [
  { key: 'notes', title: '笔记', include: '笔记树与页面顺序、标题、标签、正文（分别合并：一端排序或改标签、另一端改正文不会产生冲突副本）、流程图/架构图/关系图画板（含加密画板密文与内置贴图）、锁定笔记密文、AI 排除标记、单篇笔记增量摘要、排版外观、每日笔记目录名与闪记模板（每日笔记按日期固定 ID，多端同日追加合并为同一篇）、回收站（30 天）', exclude: '本地图片/语音/附件文件（配置 S3/OSS 存储后通过正文链接跨端共享）、发布目标、双链索引（由正文重建）、附件清理的隔离区与引用登记、历史版本（只保存在本机，整机备份也不包含）' },
  { key: 'schedule', title: '日程与待办', include: '日程事件、待办事项与子任务（含目标关联）、清单分组、远期/短期目标、每日规划、重复规则与单次改动、提醒配置、逻辑关联', exclude: '本机提醒弹窗流水、稍后提醒、节假日数据缓存' },
  { key: 'projects', title: '项目与计划', include: '项目元信息（含置顶、标签、常用链接与关联笔记）、构建/部署模板、自定义脚本（含子目录与置顶）、远端主机部署实例（配置、当前版本与最近部署/回滚时间）、里程碑、项目任务看板（开凭据含默认环境变量、脚本环境变量及部署实例的环境变量/配置文件/Caddy BasicAuth 密码）', exclude: '本机路径 local_dir（目录或单文件）、本机（__local__）部署实例及其 local_service_id、所有部署实例的运行态（runtime_status/last_status_msg）与发布日志 releases、Git 状态/工作区/Stash、本地构建产物、提交关联缓存、CI 与 PR/Issue 实时缓存（Git 平台账号已归入全局偏好）' },
  { key: 'collect', title: '收藏', include: '收藏条目（链接/文字/视频/音频/文件元数据）、页内划线锚点与批注、视频时间点、标签、网页快照、回收站、收藏转笔记与划线汇总笔记的关联', exclude: '文件内容与视频截帧图片（在收藏设置中单独开启，加密上传）、全文索引、本机的链接检查结果、本机文件下载状态、视图偏好与快捷键、快照的 AI 摘要与译文缓存（可重新生成）、浏览器扩展的本机设置与接入令牌' },
  { key: 'assets', title: '素材中心', include: 'OSS 存储源配置（开凭据含 SecretKey）、本地逻辑卷定义、素材元数据、分组标签、素材集/项目包、版权信息、时间码打点与智能筛选视图', exclude: '图片/音视频原始文件（保留在各自 OSS 桶或本机目录）、本机目录路径绑定、缩略图/雪碧图/音频波形缓存、全文索引与界面偏好' },
  { key: 'books', title: '书架', include: '阅读 · 书架的书籍信息（标题、作者、小封面、状态、标签、评分）、各设备分别记录的阅读进度、划线 / 高亮 / 划词笔记与书签、每日阅读时长；书籍原文件加密上传到同步存储的独立目录（blobs/books），其他设备在下方「书籍文件」中手动下载', exclude: '本机书库目录路径与本机文件下载状态、书内搜索与目录缓存（可重新生成）、阅读器排版偏好、AI 伴读对话；不会自动下载任何书籍文件' },
  { key: 'rss', title: '阅读', include: '订阅源（含 YouTube 视频订阅、粘贴的单条视频（YouTube / B 站）、转写学习条目（音频链接、播客单集、收藏音视频文件、经 yt-dlp 识别的其他站点视频）与推送源）、推送源文章（含正文）、收藏文章（已迁移到收藏模块，旧字段兼容同步）、稍后查看队列（文章/播客/视频）、近 30 天已读状态、文章划线与批注、订阅规则、阅读设置（含字幕显示方式、翻译目标语言与听书语速）', exclude: '普通文章 HTML 正文与正文搜索索引、AI 翻译缓存、未读简报、AI 伴读对话（体积大且两端同时追加难以合并，需要跨设备时存为笔记）、文章阅读位置（按设备记忆）、听书语音片段缓存、本机选用的浏览器朗读声音、视频字幕 / 语音转写文字稿、字幕译文与视频摘要缓存（可重新生成）、本机 yt-dlp 路径、推送接入令牌（每台设备单独生成）' },
  { key: 'market', title: '行情', include: '自选股与分组排序、标的笔记关联、价格提醒、行情设置', exclude: '内存实时行情与 K 线缓存' },
  { key: 'hosts', title: '机器与脚本', include: '主机静态配置、分组、跳板机、主机指纹、初始化与快捷脚本（含钉选/执行方式）、机器快捷操作偏好', exclude: '虚拟本机目标（__local__）及其本地部署实例、CPU/内存探活态、已装组件探测、本机 ~/.ssh/ 磁盘私钥（托管 SSH 密钥库已归入全局偏好）' },
  { key: 'proxyd', title: 'proxyd 代理', include: '订阅源、手动节点、策略组、规则、规则集、去广告、兼容域名', exclude: 'api-secret、TUN、端口、远程隧道 keyfile；服务器节点建议不勾选，以免桌面的代理配置写入服务器上的 proxyd' },
  { key: 'tailscale', title: 'Tailscale / Headscale 控制面', include: '按控制面 URL 合并的共享目录（名称、控制服务器地址、远端 Headscale 主机、默认用户；开凭据含 Headscale API Key）', exclude: '连接器开关、命令路径、sudo 权限、执行位置、本机 headscale_host=local 覆盖、当前激活控制面、节点登录态、出口节点、子网宣告与私钥' },
  { key: 'frp', title: 'FRP 服务端目录', include: '托管、接管与外部 frps 服务端目录与连接配置（开凭据含 Token、管理 API 密码与自定义扩展配置）', exclude: '本机与远端 frpc 客户端及隧道配置（防多机共享同一 frps 时发生远端端口、子域名与客户端名冲突）' },
  {
    key: 'plugins',
    title: '前端插件',
    include: '已安装插件（来源、版本、启用状态、权限授权）与插件存储数据、插件设置（开凭据含插件密钥）；其他设备需在扩展中心「下载到本机」',
    exclude: '插件安装包文件、开发目录链接的插件、标记为仅本机的数据、本机内网访问开关、插件写入日历的条目',
  },
  {
    key: 'module_data',
    title: '结构化模块数据底座',
    include: '已编译模块（ctx.collection() / ctx.blobs）与已授权扩展（ctx.db.collection()）写入的 Tier 2 结构化 JSON 文档（支持顶层字段级 HLC 离线并发无损合并；开启凭据开关时同步加密字段）及内容寻址加密 Blob（blobs/module_data）',
    exclude: '标记为 localOnly 的本机专属集合、本机 FTS5 全文检索索引（各端自动重建）及仅缓存于本机的临时 Blob',
  },
  {
    key: 'connectors',
    title: '外部连接器',
    include: '外部连接器登记：名称、地址（共享实例）或默认地址（每机一份）、清单路径、认证方式、已批准的权限、安装提示（开凭据含 Token / 密码）；其他设备需在本机确认启用后才会加载界面',
    exclude: '每台设备的启用状态与信任确认、本机地址、启动方式与服务绑定、缓存的清单与界面、待批权限、外部程序本身及其数据',
  },
  { key: 'preferences', title: '全局偏好与集成', include: 'AI 模型、语音转写与听书朗读声音接口、GitHub 与 Git 平台账号、SSH 密钥库、Cloudflare DNS、笔记图床、首页工作台布局与侧栏固定/排序、每周回顾设置、日程设置（全天提醒时刻、农历与节假日显示）、每日规划偏好与个人日常画像（开凭据含 API Key / Token / 托管私钥 / 加密笔记解锁密码）', exclude: '面板登录密码、本机 sudo 密码、同步自身配置、功能模块开关（按设备独立）、每周回顾与每日规划的本机自动生成开关' },
  { key: 'warnings', title: '自我警示', include: '警示内容、级别、场景绑定、再犯与解除记录及反思', exclude: '笔记引用索引（本机自动重建）' },
  { key: 'hot', title: '热点雷达', include: '数据源启用、排序与间隔，盯梢词/屏蔽词，默认视图与分类等设置', exclude: '热榜与历史、数据源抓取状态、AI 解读、简报与合并结果、已读状态' },
  { key: 'practice', title: '学习', include: '做题记录、代码草稿、参考答案、自建题单、模拟面试、知识卡片与复习记录、学习偏好（含推荐来源）', exclude: '内置题单与题库（随程序提供或可重新拉取）、每日一题与题面缓存、社区题解、本机运行结果与本机 Go 路径' },
  { key: 'codelab', title: '源码阅读', include: '阅读仓库（远程地址与版本）、架构地图、阅读路线、进度与心得、代码笔记、问答、读后检验的题目与回答', exclude: '本机路径、克隆的代码与克隆进度、静态分析缓存、跳转索引、搜索结果、下载的 TypeScript 程序' },
  { key: 'devtools', title: '开发', include: 'HTTP 与 WebSocket 请求、集合、文件夹、环境与变量（密钥与敏感变量受凭据开关控制）', exclude: '本机请求历史、未保存的标签页草稿与 WebSocket 消息记录' },
  { key: 'github', title: 'GitHub', include: 'Star 仓库的标签、备注与「关注新版本」，以及跟踪的仓库设置', exclude: 'Star 列表与动态缓存（各设备从 GitHub 拉取）、GitHub 令牌（随「全局偏好」同步）' },
]

const MODULE_META_MAP: Record<string, { title: string; include: string; exclude: string }> = Object.fromEntries(
  MODULE_META.map((m) => [m.key, { title: m.title, include: m.include, exclude: m.exclude }]),
)

function formatBytes(n: number): string {
  if (!n || n <= 0) return '0 B'
  if (n < 1024) return `${n} B`
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`
  if (n < 1024 * 1024 * 1024) return `${(n / (1024 * 1024)).toFixed(2)} MB`
  return `${(n / (1024 * 1024 * 1024)).toFixed(2)} GB`
}

function formatTime(iso?: string): string {
  if (!iso) return '尚未同步'
  try {
    return new Date(iso).toLocaleString('zh-CN', { hour12: false })
  } catch {
    return iso
  }
}

export function SyncSettingsPanel({ open, focusAction, onFocusHandled, onNotify, onCloseModal }: Props) {
  const alertsRef = useRef<HTMLDivElement | null>(null)
  const [cfg, setCfg] = useState<SyncSettings | null>(null)
  const [serverModules, setServerModules] = useState<SyncModuleMeta[]>([])
  const [status, setStatus] = useState<SyncStatus | null>(null)
  const [conflicts, setConflicts] = useState<SyncConflict[]>([])
  const [proxydPending, setProxydPending] = useState<ProxydPendingResp | null>(null)

  const [secretInput, setSecretInput] = useState('')
  const [passInput, setPassInput] = useState('')
  const [loading, setLoading] = useState(false)
  const [saving, setSaving] = useState(false)
  const [testing, setTesting] = useState(false)
  const [syncing, setSyncing] = useState(false)
  const [backingUp, setBackingUp] = useState(false)
  const [gcing, setGcing] = useState(false)
  const [usageOpen, setUsageOpen] = useState(false)

  // Restore center state
  const [restoreTab, setRestoreTab] = useState<'snapshots' | 'backups'>('snapshots')
  const [snapModule, setSnapModule] = useState<string>('notes')
  const [snapshots, setSnapshots] = useState<SyncSnapshotInfo[]>([])
  const [backups, setBackups] = useState<SyncBackupInfo[]>([])
  const [loadingRestore, setLoadingRestore] = useState(false)
  const [confirmSnap, setConfirmSnap] = useState<SyncSnapshotInfo | null>(null)
  const [restoreBackup, setRestoreBackup] = useState<SyncBackupInfo | null>(null)
  const [restoreMods, setRestoreMods] = useState<Record<string, boolean>>({})
  const [restoring, setRestoring] = useState(false)
  const [proxydDialogOpen, setProxydDialogOpen] = useState(false)
  const [applyingProxyd, setApplyingProxyd] = useState(false)
  const [showAllConflicts, setShowAllConflicts] = useState(false)
  const [activeConflict, setActiveConflict] = useState<SyncConflict | null>(null)

  const effectiveModules = useMemo(() => {
    if (serverModules.length === 0) {
      return MODULE_META.map((m) => ({
        key: String(m.key),
        title: m.title,
        include: m.include,
        exclude: m.exclude,
        perMachine: false,
      }))
    }
    return serverModules.map((sm) => {
      const copy = MODULE_META_MAP[sm.id]
      return {
        key: sm.id,
        title: copy?.title || sm.title || sm.id,
        include: copy?.include || '',
        exclude: copy?.exclude || '',
        perMachine: !!sm.per_machine,
      }
    })
  }, [serverModules])

  const moduleLabels = useMemo(() => {
    const labels: Record<string, string> = Object.fromEntries(MODULE_META.map((m) => [m.key, m.title]))
    for (const m of effectiveModules) {
      labels[m.key] = m.title
    }
    return labels
  }, [effectiveModules])

  const loadAll = useCallback(async (refreshUsage = false) => {
    setLoading(true)
    try {
      const [modsRes, s, st, cf, px] = await Promise.all([
        api<{ modules: SyncModuleMeta[] }>('/api/sync/modules').catch(() => ({ modules: [] })),
        api<SyncSettings>('/api/sync/settings'),
        api<SyncStatus>(`/api/sync/status${refreshUsage ? '?refresh=1' : ''}`),
        api<{ conflicts: SyncConflict[] }>(`/api/sync/conflicts${showAllConflicts ? '?all=1' : ''}`).catch(() => ({ conflicts: [] })),
        api<ProxydPendingResp>('/api/sync/proxyd/pending').catch(() => ({ pending: false })),
      ])
      const modList = modsRes.modules || []
      setServerModules(modList)
      if (modList.length > 0) {
        setSnapModule((prev) => (modList.some((m) => m.id === prev) ? prev : modList[0].id))
      }
      setCfg(s)
      setStatus(st)
      setConflicts(cf.conflicts || [])
      setProxydPending(px)
    } catch (e: any) {
      onNotify(e.message || '读取同步配置失败', true)
    } finally {
      setLoading(false)
    }
  }, [onNotify, showAllConflicts])

  useEffect(() => {
    if (!open) return
    setSecretInput('')
    setPassInput('')
    loadAll(false)
  }, [open, loadAll])

  useEffect(() => {
    if (!open || !focusAction || loading) return
    if (focusAction === 'proxyd-preview' && proxydPending !== null) {
      if (proxydPending.pending) setProxydDialogOpen(true)
      onFocusHandled?.()
    } else if (focusAction === 'conflicts' && cfg !== null) {
      alertsRef.current?.scrollIntoView({ behavior: 'smooth', block: 'nearest' })
      onFocusHandled?.()
    }
  }, [open, focusAction, loading, proxydPending, cfg, onFocusHandled])

  useLiveEvent((m) => {
    if (!open) return
    if (m.type === 'sync.status' || m.type === 'sync.conflict' || m.type === 'sync.proxyd_pending') {
      loadAll(false)
    }
  })

  const loadRestoreList = useCallback(async () => {
    if (!status?.configured) return
    setLoadingRestore(true)
    try {
      if (restoreTab === 'snapshots') {
        const r = await api<{ snapshots: SyncSnapshotInfo[] }>(`/api/sync/snapshots?module=${encodeURIComponent(snapModule)}`)
        setSnapshots(r.snapshots || [])
      } else {
        const r = await api<{ backups: SyncBackupInfo[] }>('/api/sync/backups')
        setBackups(r.backups || [])
      }
    } catch (e: any) {
      onNotify(e.message || '加载云端列表失败', true)
    } finally {
      setLoadingRestore(false)
    }
  }, [restoreTab, snapModule, status?.configured, onNotify])

  useEffect(() => {
    if (open && status?.configured) {
      loadRestoreList()
    }
  }, [open, status?.configured, restoreTab, snapModule, loadRestoreList])

  const saveSettings = async (override?: Partial<SyncSettings>) => {
    if (!cfg) return
    setSaving(true)
    try {
      const payload: SyncSettings = {
        ...cfg,
        ...override,
        secret_key: secretInput.trim() || undefined,
        passphrase: passInput.trim() || undefined,
      }
      const saved = await api<SyncSettings>('/api/sync/settings', {
        method: 'PUT',
        body: JSON.stringify(payload),
      })
      setCfg(saved)
      setSecretInput('')
      setPassInput('')
      onNotify('同步与备份配置已保存')
      await loadAll(false)
    } catch (e: any) {
      onNotify(e.message, true)
    } finally {
      setSaving(false)
    }
  }

  const testConnection = async () => {
    if (!cfg) return
    setTesting(true)
    try {
      const res = await api<{ ok: boolean; objects: number; meta_exists: boolean; passphrase: string }>('/api/sync/test', {
        method: 'POST',
        body: JSON.stringify({
          ...cfg,
          secret_key: secretInput.trim() || undefined,
          passphrase: passInput.trim() || undefined,
        }),
      })
      onNotify(
        res.meta_exists
          ? `连接成功（桶内 ${res.objects} 个对象，加密口令${res.passphrase === 'verified' ? '已验证通过' : '待验证'}）`
          : `连接成功（新桶，共 ${res.objects} 个对象，可点击初始化口令）`,
      )
    } catch (e: any) {
      onNotify(e.message, true)
    } finally {
      setTesting(false)
    }
  }

  const initPassphrase = async (rotate = false) => {
    if (!cfg) return
    setTesting(true)
    try {
      await saveSettings()
      const res = await api<{ created?: boolean; rotated?: boolean; key_epoch: number }>('/api/sync/init-passphrase', {
        method: 'POST',
        body: JSON.stringify({ passphrase: passInput.trim() || '', rotate }),
      })
      onNotify(
        res.rotated
          ? `已轮换同步口令（Epoch ${res.key_epoch}），其他设备需输入新口令`
          : res.created
          ? `已初始化云端加密校验头（Epoch ${res.key_epoch}）`
          : `口令校验通过，已绑定该同步桶（Epoch ${res.key_epoch}）`,
      )
      await loadAll(true)
    } catch (e: any) {
      onNotify(e.message, true)
    } finally {
      setTesting(false)
    }
  }

  const runSync = async () => {
    setSyncing(true)
    try {
      const res = await api<{ modules: Record<string, { pulled: number; pushed: number; conflicts: number }>; warnings?: string[] }>('/api/sync/run', {
        method: 'POST',
        body: JSON.stringify({}),
      })
      let pulled = 0
      let pushed = 0
      let conf = 0
      for (const m of Object.values(res.modules || {})) {
        pulled += m.pulled || 0
        pushed += m.pushed || 0
        conf += m.conflicts || 0
      }
      onNotify(`同步完成：拉取 ${pulled} 项，推送 ${pushed} 项${conf > 0 ? `，发现 ${conf} 项冲突` : ''}`)
      if (res.warnings?.length) onNotify(res.warnings[0], true)
      await loadAll(false)
    } catch (e: any) {
      onNotify(e.message, true)
    } finally {
      setSyncing(false)
    }
  }

  const createBackup = async () => {
    setBackingUp(true)
    try {
      const res = await api<{ skipped?: boolean; reason?: string; size?: number }>('/api/sync/backups', {
        method: 'POST',
        body: JSON.stringify({ force: false }),
      })
      if (res.skipped) {
        onNotify(res.reason || '数据无变化，跳过重复备份')
      } else {
        onNotify(`整机加密备份已上传（${formatBytes(res.size || 0)}）`)
      }
      await loadAll(true)
      if (restoreTab === 'backups') loadRestoreList()
    } catch (e: any) {
      onNotify(e.message, true)
    } finally {
      setBackingUp(false)
    }
  }

  const runGC = async () => {
    setGcing(true)
    try {
      const res = await api<{ deleted_logs: number; deleted_snapshots: number; deleted_backups: number; freed_bytes: number }>('/api/sync/gc', {
        method: 'POST',
      })
      onNotify(
        `空间清理完成：删除 ${res.deleted_logs} 份旧日志、${res.deleted_snapshots} 份旧快照、${res.deleted_backups} 份旧备份，释放 ${formatBytes(res.freed_bytes)}`,
      )
      await loadAll(false)
    } catch (e: any) {
      onNotify(e.message, true)
    } finally {
      setGcing(false)
    }
  }

  const resolveConflict = async (id: string) => {
    try {
      await api(`/api/sync/conflicts/${id}/resolve`, { method: 'POST' })
      onNotify('已标记冲突处理完成')
      await loadAll(false)
    } catch (e: any) {
      onNotify(e.message, true)
    }
  }

  const applyProxyd = async () => {
    setApplyingProxyd(true)
    try {
      const expectedDigest = typeof proxydPending?.preview?.digest === 'string' ? proxydPending.preview.digest : ''
      await api('/api/sync/proxyd/apply', {
        method: 'POST',
        body: JSON.stringify(expectedDigest ? { expected_digest: expectedDigest } : {}),
      })
      onNotify('远端 proxyd 代理配置已安全应用到本机')
      setProxydDialogOpen(false)
      await loadAll(false)
    } catch (e: any) {
      onNotify(e.message, true)
      await loadAll(false)
    } finally {
      setApplyingProxyd(false)
    }
  }

  const dismissProxyd = async () => {
    try {
      await api('/api/sync/proxyd/dismiss', { method: 'POST' })
      onNotify('已忽略待应用的 proxyd 变更')
      setProxydDialogOpen(false)
      await loadAll(false)
    } catch (e: any) {
      onNotify(e.message, true)
    }
  }

  const doRestoreSnapshot = async () => {
    if (!confirmSnap) return
    setRestoring(true)
    try {
      const res = await api<{ restored: number; warnings?: string[] }>('/api/sync/snapshots/restore', {
        method: 'POST',
        body: JSON.stringify({ module: confirmSnap.module, key: confirmSnap.key }),
      })
      onNotify(`已回滚「${moduleLabels[confirmSnap.module] || confirmSnap.module}」（恢复 ${res.restored} 项，已在本地留存预备份）`)
      setConfirmSnap(null)
      await loadAll(false)
    } catch (e: any) {
      onNotify(e.message, true)
    } finally {
      setRestoring(false)
    }
  }

  const openBackupRestore = (b: SyncBackupInfo) => {
    setRestoreBackup(b)
    const init: Record<string, boolean> = {}
    for (const m of b.modules || effectiveModules.map((x) => x.key)) {
      init[m] = true
    }
    setRestoreMods(init)
  }

  const doRestoreBackup = async () => {
    if (!restoreBackup) return
    const selected = Object.entries(restoreMods)
      .filter(([, on]) => on)
      .map(([k]) => k)
    if (selected.length === 0) {
      onNotify('请至少勾选一个要恢复的模块', true)
      return
    }
    setRestoring(true)
    try {
      await api('/api/sync/backups/restore', {
        method: 'POST',
        body: JSON.stringify({ key: restoreBackup.key, modules: selected }),
      })
      onNotify(`已从设备备份按模块恢复 ${selected.length} 个模块（已在本地自动预备份）`)
      setRestoreBackup(null)
      await loadAll(false)
    } catch (e: any) {
      onNotify(e.message, true)
    } finally {
      setRestoring(false)
    }
  }

  if (loading && !cfg) {
    return (
      <div className="flex items-center justify-center gap-2 py-12 text-[13px] text-muted">
        <Loader2 className="h-4 w-4 animate-spin" /> 正在加载同步与备份配置…
      </div>
    )
  }
  if (!cfg) return null

  const usage = status?.usage
  const pct = usage?.percent ?? 0
  const modStatusMap = Object.fromEntries((status?.modules || []).map((m) => [m.module, m]))
  const providerMeta = PROVIDERS.find((p) => p.id === cfg.provider) || PROVIDERS[0]
  const noteConflicts = conflicts.filter((c) => c.entity_type !== 'proxyd_pending')

  return (
    <div className="space-y-4 text-xs">
      {/* 1. Status & R2 Quota Card */}
      <div className="rounded-xl border border-hairline-soft bg-surface p-4 space-y-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-2">
            <Cloud className="h-4 w-4 text-primary" />
            <span className="text-[13px] font-semibold text-ink">多端同步与灾备状态</span>
            <Pill
              dot
              tone={
                status?.running
                  ? 'info'
                  : status?.last_error
                  ? 'error'
                  : status?.configured
                  ? 'ok'
                  : 'neutral'
              }
            >
              {status?.running ? '同步中' : status?.last_error ? '同步异常' : status?.configured ? '已就绪' : '未配置'}
            </Pill>
          </div>
          <div className="flex flex-wrap items-center gap-1.5">
            <button
              type="button"
              disabled={!status?.configured || syncing}
              onClick={runSync}
              className="ui-btn ui-btn-primary"
            >
              {syncing ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <RefreshCw className="h-3.5 w-3.5" />}
              立即同步
            </button>
            <button
              type="button"
              disabled={!status?.configured || backingUp}
              onClick={createBackup}
              className="ui-btn"
            >
              {backingUp ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Archive className="h-3.5 w-3.5" />}
              立即备份
            </button>
            <button
              type="button"
              disabled={!status?.configured || gcing}
              onClick={runGC}
              className="ui-btn"
            >
              {gcing ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Trash2 className="h-3.5 w-3.5" />}
              清理旧版本
            </button>
            <button
              type="button"
              onClick={() => setShowAllConflicts((v) => !v)}
              className="ui-btn"
            >
              <AlertTriangle className="h-3.5 w-3.5" />
              {showAllConflicts ? '收起冲突记录' : `冲突记录${status?.open_conflicts ? ` (${status.open_conflicts})` : ''}`}
            </button>
          </div>
        </div>

        <div className="flex flex-wrap items-center justify-between gap-2 text-[12px] text-muted">
          <span>
            本机：<span className="font-medium text-ink">{cfg.device_name}</span> · 上次同步：{formatTime(status?.last_sync_at)}
          </span>
          <button
            type="button"
            onClick={() => {
              setUsageOpen((v) => !v)
              if (!usageOpen && status?.configured) loadAll(true)
            }}
            className="inline-flex items-center gap-1 text-primary hover:underline"
          >
            <HardDrive className="h-3.5 w-3.5" />
            R2 空间：{formatBytes(usage?.total_bytes || 0)} / {cfg.quota_mb} MB ({pct.toFixed(1)}%)
            {usageOpen ? <ChevronUp className="h-3 w-3" /> : <ChevronDown className="h-3 w-3" />}
          </button>
        </div>

        <MeterBar value={pct} muted={!status?.configured} />

        {status?.last_error && (
          <Notice tone="error" icon={AlertTriangle}>
            {status.last_error}
          </Notice>
        )}

        {usage?.warning && (
          <Notice tone={usage.quota_blocked ? 'error' : 'warn'} icon={AlertTriangle}>
            {usage.quota_blocked
              ? `云端同步空间已触达配额上限 (${cfg.quota_mb} MB) 并触发熔断暂停上传，请点击「清理旧版本」或调高配额。`
              : `云端空间占用已达 ${pct.toFixed(1)}%，建议点击「清理旧版本」释放旧快照与增量日志，避免触及 R2 10 GB 免费上限。`}
          </Notice>
        )}

        {usageOpen && usage && (
          <div className="grid grid-cols-1 gap-2 rounded-lg border border-hairline-soft bg-canvas p-3 sm:grid-cols-2">
            <div>
              <div className="mb-1.5 font-medium text-ink">同步区按模块占用</div>
              {Object.keys(usage.by_module || {}).length === 0 ? (
                <div className="text-muted">暂无对象</div>
              ) : (
                Object.entries(usage.by_module).map(([k, v]) => (
                  <div key={k} className="flex justify-between py-0.5 text-[12px]">
                    <span className="text-muted">{moduleLabels[k] || k}</span>
                    <span className="font-mono text-ink">{formatBytes(v)}</span>
                  </div>
                ))
              )}
            </div>
            <div>
              <div className="mb-1.5 font-medium text-ink">整机备份区按设备占用</div>
              {Object.keys(usage.by_backup || {}).length === 0 ? (
                <div className="text-muted">暂无整机备份</div>
              ) : (
                Object.entries(usage.by_backup).map(([k, v]) => (
                  <div key={k} className="flex justify-between py-0.5 text-[12px]">
                    <span className="truncate font-mono text-muted">{k.slice(0, 8)}</span>
                    <span className="font-mono text-ink">{formatBytes(v)}</span>
                  </div>
                ))
              )}
            </div>
          </div>
        )}
      </div>

      {/* Pending conflicts / proxyd preview alerts & Conflict Center */}
      {(proxydPending?.pending || noteConflicts.length > 0 || showAllConflicts) && (
        <div ref={alertsRef} className="space-y-2">
          {proxydPending?.pending && (
            <Notice
              tone="info"
              icon={AlertTriangle}
              action={
                <button type="button" onClick={() => setProxydDialogOpen(true)} className="ui-btn ui-btn-primary shrink-0">
                  预览并应用
                </button>
              }
            >
              {proxydPending.summary || '收到远端 proxyd 代理配置变更，等待预览确认'}
            </Notice>
          )}
          {(noteConflicts.length > 0 || showAllConflicts) && (
            <div className="rounded-xl border border-hairline-soft bg-surface p-4 space-y-2.5">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="flex items-center gap-2">
                  <AlertTriangle className="h-4 w-4 text-tone-warn" />
                  <span className="text-[13px] font-semibold text-ink">同步冲突中心</span>
                  {(status?.open_conflicts || 0) > 0 && (
                    <Pill tone="warn">{status?.open_conflicts} 项待处理</Pill>
                  )}
                </div>
                <Segmented<'open' | 'all'>
                  value={showAllConflicts ? 'all' : 'open'}
                  onChange={(v) => setShowAllConflicts(v === 'all')}
                  options={[
                    { value: 'open', label: '待处理' },
                    { value: 'all', label: '全部历史' },
                  ]}
                />
              </div>
              {noteConflicts.length === 0 ? (
                <div className="rounded-lg border border-hairline-soft bg-canvas py-5 text-center text-[12px] text-muted">
                  暂无冲突记录
                </div>
              ) : (
                <div className="divide-y divide-hairline-soft rounded-lg border border-hairline-soft bg-canvas">
                  {noteConflicts.map((c) => (
                    <div key={c.id} className="flex flex-wrap items-center justify-between gap-2 px-3.5 py-2.5">
                      <div className="min-w-0 flex-1 space-y-0.5">
                        <div className="flex flex-wrap items-center gap-1.5">
                          <Pill tone="neutral">{moduleLabels[c.module] || c.module}</Pill>
                          {c.kind === 'delete_vs_edit' && <Pill tone="warn">删除 vs 编辑</Pill>}
                          {c.kind === 'note_copy' && <Pill tone="warn">正文副本</Pill>}
                          {c.kind === 'field_conflict' && <Pill tone="info">字段合并</Pill>}
                          {c.resolved ? (
                            <Pill tone="ok">已处理</Pill>
                          ) : (
                            <Pill tone={c.winner === 'local' ? 'info' : 'neutral'}>
                              当前生效：{c.winner === 'local' ? '本机' : c.winner === 'remote' ? '远端' : '合并'}
                            </Pill>
                          )}
                          <span className="text-[11px] text-muted">{formatTime(c.created_at)}</span>
                        </div>
                        <div className="text-[12px] text-ink">{c.summary}</div>
                      </div>
                      <div className="flex shrink-0 items-center gap-1.5">
                        <button type="button" onClick={() => setActiveConflict(c)} className="ui-btn ui-btn-primary">
                          {c.resolved ? '查看详情' : '对比并处理'}
                        </button>
                        {c.copy_id && (
                          <button
                            type="button"
                            onClick={() => {
                              window.location.hash = `#notes/${c.copy_id}`
                              onCloseModal?.()
                            }}
                            className="ui-btn"
                          >
                            <ExternalLink className="h-3 w-3" /> 副本
                          </button>
                        )}
                        {!c.resolved && (
                          <button type="button" onClick={() => resolveConflict(c.id)} className="ui-btn ui-btn-ghost">
                            忽略
                          </button>
                        )}
                      </div>
                    </div>
                  ))}
                </div>
              )}
            </div>
          )}
        </div>
      )}

      {/* 2. Independent R2 / S3 Storage + E2EE Passphrase */}
      <div className="rounded-xl border border-hairline-soft bg-surface p-4 space-y-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div>
            <div className="flex items-center gap-1.5 text-[13px] font-semibold text-ink">
              <Shield className="h-4 w-4 text-tone-ok" />
              独立私有云端存储与端到端加密
            </div>
            <div className="mt-0.5 text-[12px] text-muted">
              与「笔记图床」彻底分离，强制私有桶与独立 API Token，所有同步与备份载荷在本地加密后上传。
            </div>
          </div>
          <button type="button" disabled={testing} onClick={testConnection} className="ui-btn">
            {testing && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
            测试连接
          </button>
        </div>

        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <Field label="存储预设" hint={providerMeta.hint}>
            <select
              value={cfg.provider}
              onChange={(e) => {
                const p = PROVIDERS.find((x) => x.id === e.target.value)
                setCfg({
                  ...cfg,
                  provider: e.target.value,
                  region: p?.region || cfg.region,
                  path_style: p ? p.pathStyle : cfg.path_style,
                })
              }}
              className="ui-select"
            >
              {PROVIDERS.map((p) => (
                <option key={p.id} value={p.id}>
                  {p.label}
                </option>
              ))}
            </select>
          </Field>
          <Field label="Endpoint 地址">
            <input
              value={cfg.endpoint}
              onChange={(e) => setCfg({ ...cfg, endpoint: e.target.value })}
              placeholder="https://<account_id>.r2.cloudflarestorage.com"
              className="ui-input font-mono"
            />
          </Field>
          <Field label="私有桶名称 (Bucket)">
            <input
              value={cfg.bucket}
              onChange={(e) => setCfg({ ...cfg, bucket: e.target.value })}
              placeholder="dashbord-private-sync"
              className="ui-input font-mono"
            />
          </Field>
          <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
            <Field label="Region">
              <input
                value={cfg.region}
                onChange={(e) => setCfg({ ...cfg, region: e.target.value })}
                placeholder="auto"
                className="ui-input font-mono"
              />
            </Field>
            <Field label="目录前缀 (Prefix)">
              <input
                value={cfg.prefix}
                onChange={(e) => setCfg({ ...cfg, prefix: e.target.value })}
                placeholder="dashbord-sync"
                className="ui-input font-mono"
              />
            </Field>
          </div>
          <Field label="Access Key ID">
            <input
              value={cfg.access_key}
              onChange={(e) => setCfg({ ...cfg, access_key: e.target.value })}
              className="ui-input font-mono"
            />
          </Field>
          <Field
            label="Secret Access Key"
            hint={cfg.has_secret ? '已加密保存在本机，留空保持不变' : '请填写私有桶 API Secret'}
          >
            <input
              type="password"
              value={secretInput}
              onChange={(e) => setSecretInput(e.target.value)}
              placeholder={cfg.has_secret ? '••••••••（留空不变）' : ''}
              className="ui-input font-mono"
            />
          </Field>
        </div>

        <div className="rounded-lg border border-hairline-soft bg-canvas p-3 space-y-2.5">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex items-center gap-1.5 font-medium text-ink">
              <KeyRound className="h-3.5 w-3.5 text-tone-info" />
              端到端同步口令（PBKDF2-SHA256 + AES-256-GCM）
            </div>
            <Pill tone={cfg.has_passphrase && cfg.key_epoch > 0 ? 'ok' : cfg.has_passphrase ? 'info' : 'warn'}>
              {cfg.has_passphrase && cfg.key_epoch > 0
                ? `已绑定 · Epoch ${cfg.key_epoch}`
                : cfg.has_passphrase
                ? '已保存本地，待校验桶头'
                : '未设置'}
            </Pill>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <input
              type="password"
              value={passInput}
              onChange={(e) => setPassInput(e.target.value)}
              placeholder={cfg.has_passphrase ? '输入新口令以修改或轮换（留空保持不变）' : '请设置至少 6 位同步口令'}
              className="ui-input min-w-[220px] flex-1"
            />
            <button type="button" disabled={testing} onClick={() => initPassphrase(false)} className="ui-btn">
              <CheckCircle2 className="h-3.5 w-3.5" /> 初始化 / 校验口令
            </button>
            {cfg.key_epoch > 0 && passInput.trim().length >= 6 && (
              <button type="button" disabled={testing} onClick={() => initPassphrase(true)} className="ui-btn text-tone-warn">
                轮换口令
              </button>
            )}
          </div>
          <div className="text-[11px] text-muted">
            同步口令绝不上传云端，仅用本机 master.key 加密存放；所有设备必须输入相同口令，遗忘将无法恢复云端密文。
          </div>
        </div>

        <div className="grid grid-cols-1 gap-3 pt-1 sm:grid-cols-3">
          <Field label="本机设备名">
            <input
              value={cfg.device_name}
              onChange={(e) => setCfg({ ...cfg, device_name: e.target.value })}
              placeholder="MacBook-公司"
              className="ui-input"
            />
          </Field>
          <Field label="定时拉取间隔（分钟）">
            <input
              type="number"
              min={1}
              max={1440}
              value={cfg.interval_minutes}
              onChange={(e) => setCfg({ ...cfg, interval_minutes: Number(e.target.value) || 5 })}
              className="ui-input font-mono"
            />
          </Field>
          <div className="flex items-end justify-between rounded-lg border border-hairline-soft bg-canvas px-3 py-2">
            <div>
              <div className="text-[12px] font-medium text-ink">自动后台同步</div>
              <div className="text-[11px] text-muted">本地改动 5 秒防抖推送</div>
            </div>
            <Switch
              label="自动后台同步"
              checked={cfg.enabled}
              onChange={(v) => setCfg({ ...cfg, enabled: v })}
            />
          </div>
        </div>
      </div>

      {/* 3. Manual Module Selection & Credentials Switch */}
      <div className="rounded-xl border border-hairline-soft bg-surface p-4">
        <div className="mb-1 flex items-center justify-between">
          <div>
            <div className="text-[13px] font-semibold text-ink">手动选择要同步的模块</div>
            <div className="text-[12px] text-muted">
              取消勾选任一模块仅停止同步，绝不删除本机已有数据或云端历史快照。
            </div>
          </div>
        </div>

        <div className="divide-y divide-hairline-soft">
          {effectiveModules.map((m) => {
            const ms = modStatusMap[m.key]
            const checked = !!cfg.modules[m.key]
            return (
              <SettingRow
                key={m.key}
                title={
                  <div className="flex flex-wrap items-center gap-2">
                    <span>{m.title}</span>
                    {ms?.pending_count ? <Pill tone="info">待推送 {ms.pending_count}</Pill> : null}
                    {ms?.last_error ? <Pill tone="error">异常</Pill> : null}
                  </div>
                }
                description={
                  <div className="space-y-0.5">
                    {m.include ? (
                      <>
                        <div>同步：{m.include}</div>
                        {m.exclude && <div className="text-[11px] text-muted-soft">排除：{m.exclude}</div>}
                      </>
                    ) : (
                      <div>{m.perMachine ? '本机相关配置模块，按需启用' : '按服务端同步适配器增量加密同步'}</div>
                    )}
                    {m.key === 'proxyd' && checked && (
                      <div className="mt-1.5 flex items-center gap-2">
                        <span className="text-[11px] text-muted">收到远端代理变更时：</span>
                        <Segmented<'preview' | 'auto'>
                          value={cfg.apply_modes?.proxyd === 'auto' ? 'auto' : 'preview'}
                          onChange={(v) => setCfg({ ...cfg, apply_modes: { ...cfg.apply_modes, proxyd: v } })}
                          options={[
                            { value: 'preview', label: '预览确认（推荐）' },
                            { value: 'auto', label: '自动应用' },
                          ]}
                        />
                      </div>
                    )}
                    {m.key === 'books' && checked && (
                      <Suspense fallback={null}>
                        <BookFilesOverviewPanel />
                      </Suspense>
                    )}
                  </div>
                }
              >
                <Switch
                  label={`同步${m.title}`}
                  checked={checked}
                  onChange={(v) => setCfg({ ...cfg, modules: { ...cfg.modules, [m.key]: v } })}
                />
              </SettingRow>
            )
          })}

          <SettingRow
            title={
              <div className="flex items-center gap-1.5 text-ink">
                <KeyRound className="h-3.5 w-3.5 text-tone-warn" />
                <span>凭据加密同步</span>
                <Pill tone={cfg.sync_credentials ? 'warn' : 'neutral'}>
                  {cfg.sync_credentials ? '已开启 E2EE 凭据同步' : '仅同步非敏感结构'}
                </Pill>
              </div>
            }
            description="开启后，机器 SSH 密码、Sudo 密码、粘贴私钥、「SSH 密钥库」托管私钥、Git 账号 PAT、项目默认环境变量，以及 Cloudflare / AI / GitHub / 图床密钥将经同步口令本地加密后上传；关闭时绝不上传任何密码、私钥或令牌。"
          >
            <Switch
              label="凭据加密同步"
              checked={cfg.sync_credentials}
              onChange={(v) => setCfg({ ...cfg, sync_credentials: v })}
            />
          </SettingRow>
        </div>
      </div>

      {/* 4. Space Control & Restore Center */}
      <div className="rounded-xl border border-hairline-soft bg-surface p-4 space-y-4">
        <div className="text-[13px] font-semibold text-ink">R2 空间配额与保留策略</div>
        <div className="grid grid-cols-2 gap-3 sm:grid-cols-5">
          <Field label="空间配额 (MB)" hint="80% 告警 / 100% 熔断">
            <input
              type="number"
              min={128}
              max={8192}
              value={cfg.quota_mb}
              onChange={(e) => setCfg({ ...cfg, quota_mb: Number(e.target.value) || 512 })}
              className="ui-input font-mono"
            />
          </Field>
          <Field label="日志保留 (天)">
            <input
              type="number"
              min={1}
              max={365}
              value={cfg.log_retention_days}
              onChange={(e) => setCfg({ ...cfg, log_retention_days: Number(e.target.value) || 14 })}
              className="ui-input font-mono"
            />
          </Field>
          <Field label="每日快照保留">
            <input
              type="number"
              min={1}
              max={90}
              value={cfg.snapshot_daily_keep}
              onChange={(e) => setCfg({ ...cfg, snapshot_daily_keep: Number(e.target.value) || 7 })}
              className="ui-input font-mono"
            />
          </Field>
          <Field label="每周快照保留">
            <input
              type="number"
              min={0}
              max={52}
              value={cfg.snapshot_weekly_keep}
              onChange={(e) => setCfg({ ...cfg, snapshot_weekly_keep: Number(e.target.value) || 4 })}
              className="ui-input font-mono"
            />
          </Field>
          <Field label="每设备备份上限">
            <input
              type="number"
              min={1}
              max={30}
              value={cfg.max_device_backups}
              onChange={(e) => setCfg({ ...cfg, max_device_backups: Number(e.target.value) || 5 })}
              className="ui-input font-mono"
            />
          </Field>
        </div>

        <div className="flex justify-end border-t border-hairline-soft pt-3">
          <button type="button" disabled={saving} onClick={() => saveSettings()} className="ui-btn ui-btn-primary">
            {saving && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
            保存同步与空间配置
          </button>
        </div>
      </div>

      {/* Restore Center */}
      <div className="rounded-xl border border-hairline-soft bg-surface p-4 space-y-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-1.5 text-[13px] font-semibold text-ink">
            <History className="h-4 w-4 text-primary" />
            恢复中心
          </div>
          <div className="flex max-w-full flex-wrap items-center gap-2">
            <Segmented<'snapshots' | 'backups'>
              value={restoreTab}
              onChange={setRestoreTab}
              options={[
                { value: 'snapshots', label: '模块时间点回滚' },
                { value: 'backups', label: '整机备份恢复' },
              ]}
            />
            <button type="button" disabled={!status?.configured || loadingRestore} onClick={loadRestoreList} className="ui-btn">
              {loadingRestore ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <RefreshCw className="h-3.5 w-3.5" />}
            </button>
          </div>
        </div>

        {!status?.configured ? (
          <div className="py-4 text-center text-[12px] text-muted">请先完成上方独立 R2 存储与同步口令配置。</div>
        ) : restoreTab === 'snapshots' ? (
          <div className="space-y-2.5">
            <div className="flex flex-wrap items-center gap-2">
              <span className="text-[12px] text-muted">选择模块：</span>
              <select value={snapModule} onChange={(e) => setSnapModule(e.target.value)} className="ui-select w-full sm:w-48">
                {effectiveModules.map((m) => (
                  <option key={m.key} value={m.key}>
                    {m.title}
                  </option>
                ))}
              </select>
            </div>
            {snapshots.length === 0 ? (
              <div className="rounded-lg border border-hairline-soft bg-canvas py-6 text-center text-[12px] text-muted">
                该模块暂无云端历史快照
              </div>
            ) : (
              <div className="divide-y divide-hairline-soft rounded-lg border border-hairline-soft bg-canvas">
                {snapshots.map((sn) => (
                  <div key={sn.key} className="flex flex-wrap items-center justify-between gap-2.5 px-3.5 py-2.5">
                    <div className="min-w-0">
                      <div className="font-medium text-ink">{formatTime(sn.created_at)}</div>
                      <div className="truncate font-mono text-[11px] text-muted">
                        来源设备 {sn.device_id} · {formatBytes(sn.size)}
                      </div>
                    </div>
                    <button type="button" onClick={() => setConfirmSnap(sn)} className="ui-btn shrink-0">
                      <RotateCcw className="h-3.5 w-3.5" /> 回滚至此版本
                    </button>
                  </div>
                ))}
              </div>
            )}
          </div>
        ) : (
          <div className="space-y-2.5">
            {backups.length === 0 ? (
              <div className="rounded-lg border border-hairline-soft bg-canvas py-6 text-center text-[12px] text-muted">
                云端暂无设备整机备份，可点击顶部「立即备份」创建首份加密备份
              </div>
            ) : (
              <div className="divide-y divide-hairline-soft rounded-lg border border-hairline-soft bg-canvas">
                {backups.map((b) => (
                  <div key={b.key} className="flex flex-wrap items-center justify-between gap-2.5 px-3.5 py-2.5">
                    <div className="min-w-0">
                      <div className="flex flex-wrap items-center gap-2 font-medium text-ink">
                        <span>{b.device_name || b.device_id.slice(0, 8)}</span>
                        <span className="text-[11px] font-normal text-muted">{formatTime(b.created_at)}</span>
                        {b.include_credentials && <Pill tone="warn">含加密凭据</Pill>}
                      </div>
                      <div className="mt-0.5 text-[11px] text-muted">
                        包含模块：{(b.modules || []).map((m) => moduleLabels[m] || m).join('、') || '全部'} · {formatBytes(b.size)}
                      </div>
                    </div>
                    <button type="button" onClick={() => openBackupRestore(b)} className="ui-btn shrink-0">
                      <RotateCcw className="h-3.5 w-3.5" /> 按模块恢复
                    </button>
                  </div>
                ))}
              </div>
            )}
          </div>
        )}
      </div>

      {/* Snapshot Rollback Confirm Dialog */}
      <Dialog
        open={!!confirmSnap}
        title={`回滚「${confirmSnap ? moduleLabels[confirmSnap.module] || confirmSnap.module : ''}」到历史快照`}
        description="执行回滚前，Dashbord 会自动在本地目录保存一份当前状态的预备份，防止误操作。"
        onClose={() => setConfirmSnap(null)}
        footer={
          <>
            <button type="button" onClick={() => setConfirmSnap(null)} className="ui-btn ui-btn-ghost">
              取消
            </button>
            <button type="button" disabled={restoring} onClick={doRestoreSnapshot} className="ui-btn ui-btn-primary">
              {restoring && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
              确认回滚
            </button>
          </>
        }
      >
        {confirmSnap && (
          <div className="space-y-2 text-[13px] text-body">
            <div>快照时间：{formatTime(confirmSnap.created_at)}</div>
            <div className="font-mono text-[12px] text-muted">对象路径：{confirmSnap.key}</div>
            <div>大小：{formatBytes(confirmSnap.size)}</div>
          </div>
        )}
      </Dialog>

      {/* Selective Backup Restore Dialog */}
      <Dialog
        open={!!restoreBackup}
        title="从整机加密备份按模块恢复"
        description="勾选需要恢复到本机的模块；未勾选的模块保持本机现状不变。恢复前会自动留存一份本地预备份。"
        onClose={() => setRestoreBackup(null)}
        footer={
          <>
            <button type="button" onClick={() => setRestoreBackup(null)} className="ui-btn ui-btn-ghost">
              取消
            </button>
            <button type="button" disabled={restoring} onClick={doRestoreBackup} className="ui-btn ui-btn-primary">
              {restoring && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
              开始恢复所选模块
            </button>
          </>
        }
      >
        {restoreBackup && (
          <div className="space-y-3 text-[13px]">
            <div className="rounded-lg border border-hairline-soft bg-surface p-3 text-[12px] text-muted">
              来源设备：<span className="font-medium text-ink">{restoreBackup.device_name || restoreBackup.device_id}</span> · 备份时间：{formatTime(restoreBackup.created_at)}
            </div>
            <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
              {(restoreBackup.modules || effectiveModules.map((x) => x.key)).map((m) => (
                <label
                  key={m}
                  className="flex cursor-pointer items-center gap-2.5 rounded-lg border border-hairline-soft bg-surface px-3 py-2 text-[13px] text-ink"
                >
                  <input
                    type="checkbox"
                    checked={!!restoreMods[m]}
                    onChange={(e) => setRestoreMods({ ...restoreMods, [m]: e.target.checked })}
                  />
                  <span>{moduleLabels[m] || m}</span>
                </label>
              ))}
            </div>
          </div>
        )}
      </Dialog>

      {/* Proxyd Pending Preview & Apply Dialog */}
      <Dialog
        open={proxydDialogOpen}
        wide
        title="预览并应用远端 proxyd 代理变更"
        description="仅合并代理子集（订阅、手动节点、策略组、规则、规则集、去广告、兼容域名），本机 api-secret、TUN、端口与远程隧道配置保持不变。"
        onClose={() => setProxydDialogOpen(false)}
        footer={
          <>
            <button type="button" onClick={dismissProxyd} className="ui-btn text-muted">
              忽略本次变更
            </button>
            <button type="button" onClick={() => setProxydDialogOpen(false)} className="ui-btn ui-btn-ghost">
              稍后决定
            </button>
            <button type="button" disabled={applyingProxyd} onClick={applyProxyd} className="ui-btn ui-btn-primary">
              {applyingProxyd && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
              确认应用到本机 proxyd
            </button>
          </>
        }
      >
        {proxydPending?.items && (
          <div className="space-y-3 text-[12px]">
            <div className="divide-y divide-hairline-soft rounded-lg border border-hairline-soft bg-surface">
              {proxydPending.items.map((it, idx) => (
                <div key={idx} className="flex items-center justify-between px-3 py-2">
                  <span className="font-mono text-ink">{it.entity_id}</span>
                  <div className="flex items-center gap-2">
                    {it.device_name && <span className="text-muted">来自 {it.device_name}</span>}
                    <Pill tone={it.action === '删除' ? 'warn' : 'info'}>{it.action}</Pill>
                  </div>
                </div>
              ))}
            </div>
            {proxydPending.preview && (
              <div className="space-y-2.5">
                {proxydPending.preview.counts && (
                  <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
                    {Object.entries(proxydPending.preview.counts).map(([k, c]) => (
                      <div key={k} className="flex items-center justify-between rounded-lg border border-hairline-soft bg-surface px-2.5 py-1.5">
                        <span className="text-muted">{k}</span>
                        <span className={`font-mono tabular-nums ${c.before !== c.after ? 'font-medium text-tone-warn' : 'text-body'}`}>
                          {c.before} → {c.after}
                        </span>
                      </div>
                    ))}
                  </div>
                )}
                {proxydPending.preview.changed_fields && proxydPending.preview.changed_fields.length > 0 && (
                  <div className="text-body">
                    变更字段：<span className="font-mono">{proxydPending.preview.changed_fields.join('、')}</span>
                  </div>
                )}
                {proxydPending.preview.warnings && proxydPending.preview.warnings.length > 0 && (
                  <div className="space-y-1 text-tone-warn">
                    {proxydPending.preview.warnings.map((w, i) => (
                      <div key={i}>· {w}</div>
                    ))}
                  </div>
                )}
                {proxydPending.preview.restart_required && (
                  <div className="text-[12px] text-muted">应用后需要重启本机 proxyd 生效（当前配置会自动存入配置历史）。</div>
                )}
                <details className="rounded-lg border border-hairline-soft bg-surface">
                  <summary className="cursor-pointer select-none px-3 py-1.5 text-[11px] text-muted hover:text-ink">查看完整预检 JSON</summary>
                  <pre className="max-h-48 overflow-auto border-t border-hairline-soft p-3 font-mono text-[11px] text-body">
                    {JSON.stringify(proxydPending.preview, null, 2)}
                  </pre>
                </details>
              </div>
            )}
            {proxydPending.preview_error && (
              <Notice tone="warn" icon={AlertTriangle}>
                proxyd 预览返回提示：{proxydPending.preview_error}
              </Notice>
            )}
          </div>
        )}
      </Dialog>
      <SyncConflictDialog
        conflict={activeConflict}
        moduleLabel={activeConflict ? moduleLabels[activeConflict.module] || activeConflict.module : ''}
        onClose={() => setActiveConflict(null)}
        onResolved={(msg) => {
          onNotify(msg)
          void loadAll(false)
        }}
        onError={(msg) => onNotify(msg, true)}
        onJumpNote={(noteId) => {
          setActiveConflict(null)
          window.location.hash = `#notes/${noteId}`
          onCloseModal?.()
        }}
      />
    </div>
  )
}
