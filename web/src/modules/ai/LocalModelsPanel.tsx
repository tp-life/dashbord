/** 宿主管理的本机模型设置页。运行库和凭据只用于当前设备，音色由偏好同步。 */
import { useCallback, useEffect, useRef, useState } from 'react'
import {
  AlertTriangle,
  ArrowUpCircle,
  CheckCircle2,
  Download,
  ExternalLink,
  FolderInput,
  Loader2,
  Play,
  RefreshCw,
  Square,
  Trash2,
  Volume2,
  X,
} from 'lucide-react'
import { emitSettingsChanged, useLive, useShell } from './runtime'
import { localModelsApi, previewLocalVoice, type LocalModelStatus } from './localModelsApi'

const MODEL_ID = 'neutts-mini-1'
const IDLE_OPTIONS = [
  { value: 0, label: '常驻（不自动卸载）' },
  { value: 3, label: '空闲 3 分钟释放内存' },
  { value: 5, label: '空闲 5 分钟释放内存（推荐）' },
  { value: 15, label: '空闲 15 分钟释放内存' },
  { value: 30, label: '空闲 30 分钟释放内存' },
]

/** 按可选字节数 n 返回容量文本，无数据时使用占位文本，无异常。 */
function fmtBytes(n?: number): string {
  if (!n || n <= 0) return '—'
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(0)} KB`
  if (n < 1024 * 1024 * 1024) return `${(n / (1024 * 1024)).toFixed(1)} MB`
  return `${(n / (1024 * 1024 * 1024)).toFixed(2)} GB`
}

/** 缩短可选提交字符串 rev，返回展示文本，无异常。 */
function shortRev(rev?: string): string {
  if (!rev) return '—'
  return rev.length > 10 ? rev.slice(0, 7) : rev
}

/** 根据模型状态对象 m 返回状态标签和样式，未知状态使用默认显示。 */
function statusMeta(m: LocalModelStatus): { label: string; cls: string } {
  if (!m.platform.supported) return { label: '平台不支持', cls: 'bg-surface-strong text-muted' }
  if (m.task?.active || m.state === 'installing') return { label: `处理中 ${m.task?.percent ?? 0}%`, cls: 'bg-primary/10 text-primary' }
  if (!m.installed) return { label: '未安装', cls: 'bg-surface-strong text-muted' }
  if (m.state === 'running') return { label: '运行中', cls: 'bg-tone-ok-soft text-tone-ok' }
  if (m.state === 'starting') return { label: '启动中…', cls: 'bg-primary/10 text-primary' }
  if (m.state === 'error') return { label: '启动异常', cls: 'bg-tone-danger-soft text-tone-danger' }
  return { label: '已安装 · 空闲已释放内存', cls: 'bg-surface-strong text-ink-soft' }
}

/** 布尔值 visible 表示当前是否展开本机分组。返回模型管理视图，状态读取失败时提供重试入口。 */
export function LocalModelsPanel({ visible }: { visible: boolean }) {
  const { notify, confirm } = useShell()
  const { subscribe } = useLive()
  const [model, setModel] = useState<LocalModelStatus | null>(null)
  const [loading, setLoading] = useState(true)
  const [busy, setBusy] = useState<string>('')
  const [installMode, setInstallMode] = useState<'online' | 'offline'>('online')
  const [hfToken, setHfToken] = useState('')
  const [modelDir, setModelDir] = useState('')
  const [runtimePath, setRuntimePath] = useState('')
  const [updateToken, setUpdateToken] = useState('')
  const [previewState, setPreviewState] = useState<'idle' | 'loading' | 'playing'>('idle')
  const audioRef = useRef<HTMLAudioElement | null>(null)
  const audioUrlRef = useRef<string>('')
  const previewRequest = useRef<AbortController | null>(null)
  const actionID = useRef(0)
  const refreshID = useRef(0)

  /** 无参数，异步读取设备状态，失败提示，最后结束首次加载。 */
  const refresh = useCallback(async () => {
    const request = ++refreshID.current
    try {
      const st = await localModelsApi.get(MODEL_ID)
      if (request === refreshID.current) setModel(st)
    } catch (e: any) {
      notify(e?.message || '加载本地模型状态失败', true)
    } finally {
      setLoading(false)
    }
  }, [notify])

  useEffect(() => {
    void refresh()
  }, [refresh])

  // 同时监听本机任务和跨设备音色偏好，避免设置页展示过期状态。
  useEffect(() => {
    return subscribe((msg: any) => {
      if (msg?.type === 'local_models.changed' || msg?.type === 'preferences.changed') {
        void refresh()
      }
    })
  }, [subscribe, refresh])

  // 仅在任务进行期间轮询，避免断线导致进度永久停留。
  useEffect(() => {
    if (!model?.task?.active && model?.state !== 'starting' && busy !== 'start') return
    const t = window.setInterval(() => void refresh(), 1200)
    return () => window.clearInterval(t)
  }, [model?.task?.active, model?.state, busy, refresh])

  /** 无参数，停止音频并释放临时地址，无返回值，可重复调用。 */
  const stopPreview = useCallback(() => {
    previewRequest.current?.abort()
    previewRequest.current = null
    if (audioRef.current) {
      audioRef.current.onended = audioRef.current.onerror = null
      audioRef.current.pause()
      audioRef.current = null
    }
    if (audioUrlRef.current) {
      URL.revokeObjectURL(audioUrlRef.current)
      audioUrlRef.current = ''
    }
    setPreviewState('idle')
  }, [])

  useEffect(() => () => stopPreview(), [stopPreview])
  // 分组隐藏或其他页面禁用模型时只取消试听，避免旧音频与云端重叠，后台安装仍继续。
  useEffect(() => {
    if (!visible || !model?.config.enabled || !model.can_install || !model.installed) stopPreview()
  }, [visible, model?.config.enabled, model?.can_install, model?.installed, stopPreview])

  /** 使用操作标识字符串 key 和异步函数 fn 更新忙碌状态，返回完成信号，错误由界面统一提示。 */
  const runAction = async (key: string, fn: () => Promise<void>) => {
    // 允许停止正在启动的进程。被取消的启动请求不得清空后续操作的忙碌状态或显示错误提示。
    const id = ++actionID.current
    setBusy(key)
    try {
      await fn()
    } catch (e: any) {
      if (id === actionID.current) notify(e?.message || '操作失败', true)
    } finally {
      if (id === actionID.current) setBusy('')
    }
  }

  /** 布尔参数 useLocalCache 决定权重来源，返回安装提交结果，失败由操作入口提示。 */
  const handleInstall = (useLocalCache: boolean) =>
    runAction('install', async () => {
      const st = await localModelsApi.install(MODEL_ID, {
        hf_token: useLocalCache ? undefined : hfToken.trim() || undefined,
        use_local_cache: useLocalCache,
        enable_after_install: true,
      })
      setModel(st)
      setHfToken('')
      notify(useLocalCache ? '已开始复用本机缓存并安装运行库…' : '已开始下载并安装 NeuTTS Mini 1…')
    })

  /** 无参数，异步提交本机路径，缺少目录时提示并终止。 */
  const handleImport = () =>
    runAction('import', async () => {
      if (!modelDir.trim()) {
        notify('请先填写已下载的本地模型目录路径', true)
        return
      }
      const st = await localModelsApi.importLocal(MODEL_ID, {
        model_dir: modelDir.trim(),
        runtime_path: runtimePath.trim() || undefined,
        enable_after_install: true,
      })
      setModel(st)
      notify('已开始离线导入 NeuTTS Mini 1…')
    })

  /** 按局部配置对象 patch 更新对应字段，返回完成信号，保存失败保留原值。 */
  const handleSaveConfig = async (patch: Partial<LocalModelStatus['config']>) => {
    if (!model) return
    await runAction('config', async () => {
      const next = await localModelsApi.saveConfig(MODEL_ID, patch)
      setModel(next)
      emitSettingsChanged('ai')
    })
  }

  /** 无参数，异步试听当前音色，失败释放音频资源并提示。 */
  const handlePreview = async () => {
    if (!model) return
    if (previewState === 'playing') {
      stopPreview()
      return
    }
    stopPreview()
    const request = new AbortController()
    previewRequest.current = request
    setPreviewState('loading')
    try {
      const blob = await previewLocalVoice(model.config.voice || 'mei', undefined, request.signal)
      if (request.signal.aborted) return
      const url = URL.createObjectURL(blob)
      audioUrlRef.current = url
      const a = new Audio(url)
      audioRef.current = a
      a.onended = () => stopPreview()
      a.onerror = () => stopPreview()
      await a.play()
      if (request.signal.aborted) return
      setPreviewState('playing')
      void refresh()
    } catch (e: any) {
      if (request.signal.aborted) return
      stopPreview()
      notify(e?.message || '试听失败', true)
    }
  }

  /** 根据布尔值 start 启停本机进程。返回异步完成信号，被后续停止取代的启动结果直接丢弃。 */
  const changeWorker = (start: boolean) =>
    runAction(start ? 'start' : 'stop', async () => {
      const id = actionID.current
      if (!start) stopPreview()
      const next = await (start ? localModelsApi.start(MODEL_ID) : localModelsApi.stop(MODEL_ID))
      if (id !== actionID.current) return
      refreshID.current++
      setModel(next)
    })

  /** 无参数，异步检查两类更新，部分查询失败时保留可用结果。 */
  const handleCheckUpdate = () =>
    runAction('check-update', async () => {
      const info = await localModelsApi.checkUpdate(MODEL_ID)
      await refresh()
      if (info.error) {
        notify(`检查更新未完全成功：${info.error}`, true)
      } else if (info.has_runtime_update || info.has_model_update) {
        notify('发现可用更新，可点击「立即更新」升级')
      } else {
        notify('当前运行库与模型权重均已是最新版本')
      }
    })

  /** 两个布尔参数分别指定更新运行库和权重，异步提交，失败不影响当前版本。 */
  const handleUpdate = (updateRuntime: boolean, updateModel: boolean) =>
    runAction('update', async () => {
      const st = await localModelsApi.update(MODEL_ID, {
        hf_token: updateModel ? updateToken.trim() || undefined : undefined,
        update_runtime: updateRuntime,
        update_model: updateModel,
      })
      setModel(st)
      setUpdateToken('')
      notify('已开始更新 NeuTTS Mini 1…')
    })

  /** 无参数，确认后异步卸载本机文件，无返回值，取消时保留现有安装。 */
  const handleUninstall = () => {
    confirm({
      title: '卸载本地模型 NeuTTS Mini 1？',
      description: '将停止本地语音推理进程，并删除本机已下载的模型权重与原生运行库（约 100 MB），释放磁盘空间。不影响云端朗读配置与书籍数据。',
      confirmLabel: '确认卸载',
      danger: true,
      onConfirm: () => {
        void runAction('uninstall', async () => {
          stopPreview()
          const st = await localModelsApi.uninstall(MODEL_ID)
          setModel(st)
          emitSettingsChanged('ai')
          notify('已卸载 NeuTTS Mini 1')
        })
      },
    })
  }

  if (loading) {
    return (
      <div className="mt-3 text-xs text-muted">
        <Loader2 className="mr-1.5 inline h-3.5 w-3.5 animate-spin" />
        正在检测本机托管模型状态…
      </div>
    )
  }
  if (!model) {
    return (
      <div className="mt-3 flex items-center gap-2 text-xs text-muted">
        无法读取本机模型状态
        <button type="button" className="ui-btn ui-btn-sm" onClick={() => void refresh()}>重试</button>
      </div>
    )
  }

  const badge = statusMeta(model)
  const taskActive = !!model.task?.active
  const canOperate = model.platform.supported && model.can_install
  const hasUpdate = !!(model.update?.has_runtime_update || model.update?.has_model_update)

  return (
    <section className="mt-3 space-y-3">
      <div className="flex flex-wrap items-start justify-between gap-2">
        <div className="min-w-0 flex-1 basis-60 space-y-1">
          <div className="flex flex-wrap items-center gap-2">
            <h4 className="text-[13px] font-medium text-ink">{model.name}</h4>
            <span className={`rounded-full px-2 py-0.5 text-[11px] font-medium ${badge.cls}`}>{badge.label}</span>
          </div>
          <p className="text-[12px] text-muted">
            {model.summary}。设置即时生效。朗读失败时暂停，不会自动将正文发送到云端。
          </p>
        </div>

        {model.installed && (
          <label className="flex cursor-pointer items-center gap-2 rounded-lg border border-hairline-soft bg-surface-sunken px-2.5 py-1.5 text-[12px] font-medium text-ink">
            <input
              type="checkbox"
              checked={model.config.enabled}
              disabled={!canOperate || busy === 'config' || taskActive}
              onChange={(e) => void handleSaveConfig({ enabled: e.target.checked })}
            />
            启用为本机听书引擎
          </label>
        )}
      </div>

      {/* 平台兼容性与本机执行权限 */}
      {!model.platform.supported && (
        <div className="flex items-start gap-2 rounded-lg border border-hairline-soft bg-surface-sunken p-3 text-[12px] text-muted">
          <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0 text-tone-warn" />
          <div>{model.platform.reason}</div>
        </div>
      )}
      {model.platform.supported && !model.can_install && (
        <div className="flex items-start gap-2 rounded-lg border border-hairline-soft bg-surface-sunken p-3 text-[12px] text-muted">
          <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0 text-tone-warn" />
          <div>
            当前服务器安全模式禁止在面板内下载或托管本机进程：{model.install_denied || '请通过服务器部署流程预装，或设置 DASHBORD_ALLOW_EXEC=1'}
          </div>
        </div>
      )}

      {/* 当前任务进度与取消入口 */}
      {model.task && (model.task.active || model.task.stage === 'error' || model.task.stage === 'canceled') && (
        <div className="space-y-2 rounded-lg border border-hairline-soft bg-surface-sunken p-3">
          <div className="flex items-center justify-between gap-2 text-[12px]">
            <span className={model.task.stage === 'error' ? 'font-medium text-tone-danger' : 'font-medium text-ink'}>
              {model.task.active && <Loader2 className="mr-1.5 inline h-3.5 w-3.5 animate-spin text-primary" />}
              {model.task.message || '处理中…'}
            </span>
            <div className="flex items-center gap-2">
              {model.task.total_bytes ? (
                <span className="font-mono text-[11px] text-muted">
                  {fmtBytes(model.task.downloaded_bytes)} / {fmtBytes(model.task.total_bytes)}
                </span>
              ) : null}
              {model.task.active && (
                <button
                  type="button"
                  onClick={() => void runAction('cancel', async () => setModel(await localModelsApi.cancel(MODEL_ID)))}
                  className="inline-flex items-center gap-1 rounded border border-hairline px-2 py-0.5 text-[11px] text-muted hover:text-ink"
                >
                  <X className="h-3 w-3" /> 取消
                </button>
              )}
            </div>
          </div>
          {model.task.active && (
            <div className="h-1.5 w-full overflow-hidden rounded-full bg-surface-strong">
              <div
                className="h-full rounded-full bg-primary transition-[width] duration-300"
                style={{ width: `${Math.max(3, Math.min(100, model.task.percent || 0))}%` }}
              />
            </div>
          )}
        </div>
      )}

      {model.last_error && !model.task?.active && model.task?.error !== model.last_error && (
        <div className="rounded-lg border border-tone-danger/30 bg-tone-danger-soft/40 p-2.5 text-[12px] text-tone-danger">
          {model.last_error}
        </div>
      )}

      {/* 首次安装与离线导入 */}
      {!model.installed && canOperate && !taskActive && (
        <div className="space-y-3 rounded-lg border border-hairline-soft bg-surface-sunken p-3.5">
          {model.detected_hf_cache && (
            <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-tone-ok/30 bg-tone-ok-soft/40 px-3 py-2 text-[12px]">
              <div className="min-w-0 flex-1">
                <div className="font-medium text-ink">
                  <CheckCircle2 className="mr-1 inline h-3.5 w-3.5 text-tone-ok" />
                  检测到本机已缓存 NeuTTS Mini 1 权重
                </div>
                <div className="truncate font-mono text-[11px] text-muted">{model.detected_hf_cache}</div>
              </div>
              <button
                type="button"
                disabled={busy !== ''}
                onClick={() => void handleInstall(true)}
                className="ui-btn ui-btn-primary shrink-0"
              >
                {busy === 'install' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Download className="h-3.5 w-3.5" />}
                一键导入并启用
              </button>
            </div>
          )}

          <div className="flex items-center gap-2 border-b border-hairline-soft pb-2 text-[12px]">
            <button
              type="button"
              onClick={() => setInstallMode('online')}
              className={`rounded-md px-2.5 py-1 font-medium transition-colors ${installMode === 'online' ? 'bg-primary text-white' : 'text-muted hover:text-ink'}`}
            >
              在线下载安装（推荐）
            </button>
            <button
              type="button"
              onClick={() => setInstallMode('offline')}
              className={`rounded-md px-2.5 py-1 font-medium transition-colors ${installMode === 'offline' ? 'bg-primary text-white' : 'text-muted hover:text-ink'}`}
            >
              <FolderInput className="mr-1 inline h-3.5 w-3.5" />
              离线目录导入
            </button>
            <span className="ml-auto text-[11px] text-muted">权重约 {model.approx_size_mb} MB · 运行库约 10 MB</span>
          </div>

          {installMode === 'online' ? (
            <div className="space-y-2.5 text-[12px]">
              <div className="space-y-1 text-muted">
                <div>
                  1. 前往 Hugging Face 接受模型协议：
                  <a
                    href={model.access_url}
                    target="_blank"
                    rel="noreferrer"
                    className="ml-1 inline-flex items-center gap-0.5 font-medium text-primary underline underline-offset-2"
                  >
                    neuphonic/neutts-mini-1 <ExternalLink className="h-3 w-3" />
                  </a>
                </div>
                <div>
                  2. 在{' '}
                  <a
                    href="https://huggingface.co/settings/tokens"
                    target="_blank"
                    rel="noreferrer"
                    className="font-medium text-primary underline underline-offset-2"
                  >
                    Hugging Face Tokens
                  </a>{' '}
                  创建一个 Read 权限令牌粘贴到下方（仅用于本次下载，Dashbord 不会保存此令牌；若本机已执行过 <code>hf auth login</code> 可留空）。
                </div>
              </div>
              <div className="flex flex-wrap items-center gap-2">
                <input
                  type="password"
                  className="ui-input min-w-0 flex-1 basis-60 font-mono text-[12px]"
                  value={hfToken}
                  onChange={(e) => setHfToken(e.target.value)}
                  placeholder="hf_...（只读 Token，下载完成后自动清除）"
                  autoComplete="off"
                />
                <button type="button" disabled={busy !== ''} onClick={() => void handleInstall(false)} className="ui-btn ui-btn-primary">
                  {busy === 'install' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Download className="h-3.5 w-3.5" />}
                  下载并启用
                </button>
              </div>
            </div>
          ) : (
            <div className="space-y-2.5 text-[12px]">
              <div className="text-muted">
                仅支持内置校验摘要对应的固定版本。请选择包含 <code>config.json</code>、<code>neutts-backbone-q8_0.gguf</code> 和 <code>neutts-decoder-q8_0.gguf</code> 的目录。
              </div>
              <div className="grid gap-2 sm:grid-cols-2">
                <input
                  type="text"
                  className="ui-input font-mono text-[12px]"
                  value={modelDir}
                  onChange={(e) => setModelDir(e.target.value)}
                  placeholder="模型目录路径（必填，如 ~/models/neutts-mini-1）"
                />
                <input
                  type="text"
                  className="ui-input font-mono text-[12px]"
                  value={runtimePath}
                  onChange={(e) => setRuntimePath(e.target.value)}
                  placeholder="可信的运行库 .whl 或目录（留空且未安装时联网下载）"
                />
              </div>
              <button type="button" disabled={busy !== ''} onClick={() => void handleImport()} className="ui-btn ui-btn-primary">
                {busy === 'import' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <FolderInput className="h-3.5 w-3.5" />}
                导入并启用
              </button>
            </div>
          )}
        </div>
      )}

      {/* 已安装设备的音色、进程和更新管理 */}
      {model.installed && (
        <div className="space-y-3">
          <div className="grid gap-2 rounded-lg border border-hairline-soft bg-surface-sunken p-3 text-[12px] sm:grid-cols-4">
            <div>
              <div className="text-[11px] text-muted">运行库版本</div>
              <div className="font-mono font-medium text-ink">{model.runtime_version || '—'}</div>
            </div>
            <div>
              <div className="text-[11px] text-muted">模型权重版本</div>
              <div className="font-mono font-medium text-ink" title={model.model_revision}>
                {shortRev(model.model_revision)} · {fmtBytes(model.installed_bytes)}
              </div>
            </div>
            <div>
              <div className="text-[11px] text-muted">进程与内存</div>
              <div className="font-medium text-ink">
                {model.state === 'running'
                  ? `PID ${model.pid} · ${fmtBytes(model.memory_bytes)}`
                  : model.state === 'starting'
                    ? '启动中…'
                    : '空闲（已释放内存）'}
              </div>
            </div>
            <div>
              <div className="text-[11px] text-muted">推理后端</div>
              <div className="font-medium text-ink uppercase">{model.compute || 'CPU'}</div>
            </div>
          </div>

          <div className="grid gap-3 sm:grid-cols-2">
            <div className="space-y-1">
              <label className="block text-[12px] font-medium text-ink">默认音色（随偏好同步）</label>
              <div className="flex items-center gap-2">
                <select
                  className="ui-input flex-1 text-[12px]"
                  value={model.config.voice || 'mei'}
                  disabled={!canOperate || taskActive || busy === 'config'}
                  onChange={(e) => void handleSaveConfig({ voice: e.target.value })}
                >
                  {model.voices.map((v) => (
                    <option key={v.id} value={v.id}>
                      {v.name} {v.description ? `· ${v.description}` : `(${v.language})`}
                    </option>
                  ))}
                </select>
                <button
                  type="button"
                  disabled={!canOperate || !model.config.enabled || previewState === 'loading' || taskActive}
                  onClick={() => void handlePreview()}
                  className="ui-btn shrink-0"
                >
                  {previewState === 'loading' ? (
                    <Loader2 className="h-3.5 w-3.5 animate-spin" />
                  ) : previewState === 'playing' ? (
                    <Square className="h-3.5 w-3.5" />
                  ) : (
                    <Volume2 className="h-3.5 w-3.5" />
                  )}
                  {previewState === 'playing' ? '停止' : '试听'}
                </button>
              </div>
            </div>

            <div className="space-y-1">
              <label className="block text-[12px] font-medium text-ink">内存释放策略</label>
              <select
                className="ui-input w-full text-[12px]"
                value={model.config.idle_unload_minutes}
                disabled={!canOperate || taskActive || busy === 'config'}
                onChange={(e) => void handleSaveConfig({ idle_unload_minutes: Number(e.target.value) })}
              >
                {IDLE_OPTIONS.map((opt) => (
                  <option key={opt.value} value={opt.value}>
                    {opt.label}
                  </option>
                ))}
              </select>
            </div>
          </div>

          <label className="flex cursor-pointer items-center gap-2 text-[12px] text-ink-soft">
            <input
              type="checkbox"
              checked={model.config.auto_start}
              disabled={!canOperate || taskActive || busy === 'config'}
              onChange={(e) => void handleSaveConfig({ auto_start: e.target.checked })}
            />
            听书时按需自动启动（启动 Dashbord 时不预加载模型，零常驻内存开销）
          </label>

          {/* 显示可用的更新组件 */}
          {hasUpdate && model.update && (
            <div className="space-y-2 rounded-lg border border-primary/30 bg-primary/5 p-3 text-[12px]">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="font-medium text-ink">
                  <ArrowUpCircle className="mr-1.5 inline h-4 w-4 text-primary" />
                  发现新版本：
                  {model.update.has_runtime_update && ` 运行库 ${model.update.current_runtime} → ${model.update.latest_runtime}`}
                  {model.update.has_model_update && ` 权重 ${shortRev(model.update.current_model_revision)} → ${shortRev(model.update.latest_model_revision)}`}
                </div>
                <button
                  type="button"
                  disabled={busy !== '' || taskActive || !canOperate}
                  onClick={() => void handleUpdate(model.update!.has_runtime_update, model.update!.has_model_update)}
                  className="ui-btn ui-btn-primary"
                >
                  立即更新
                </button>
              </div>
              {model.update.has_model_update && (
                <input
                  type="password"
                  className="ui-input w-full font-mono text-[12px]"
                  value={updateToken}
                  onChange={(e) => setUpdateToken(e.target.value)}
                  placeholder="更新权重时如需要 Hugging Face Read Token 可在此填写（留空尝试使用本机令牌）"
                  autoComplete="off"
                />
              )}
            </div>
          )}

          {/* 管理当前进程及已安装文件 */}
          <div className="flex flex-wrap items-center gap-2 border-t border-hairline-soft pt-3">
            {model.state === 'running' || model.state === 'starting' ? (
              <button
                type="button"
                disabled={(busy !== '' && busy !== 'start') || taskActive || !canOperate}
                onClick={() => void changeWorker(false)}
                className="ui-btn"
              >
                {busy === 'stop' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Square className="h-3.5 w-3.5" />}
                {model.state === 'starting' ? '取消启动' : '停止并释放内存'}
              </button>
            ) : (
              <button
                type="button"
                disabled={busy !== '' || taskActive || !canOperate || !model.config.enabled}
                onClick={() => void changeWorker(true)}
                className="ui-btn"
              >
                {busy === 'start' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Play className="h-3.5 w-3.5" />}
                立即启动
              </button>
            )}

            <button
              type="button"
              disabled={!canOperate || busy !== '' || taskActive}
              onClick={() => void handleCheckUpdate()}
              className="ui-btn"
            >
              {busy === 'check-update' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <RefreshCw className="h-3.5 w-3.5" />}
              检查更新
            </button>

            <button
              type="button"
              disabled={busy !== '' || taskActive || !canOperate}
              onClick={handleUninstall}
              className="ui-btn ml-auto text-tone-danger hover:border-tone-danger/40"
            >
              {busy === 'uninstall' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Trash2 className="h-3.5 w-3.5" />}
              卸载模型
            </button>
          </div>
        </div>
      )}

      <div className="flex flex-wrap items-center justify-between gap-2 text-[11px] text-muted">
        <span>
          许可协议：
          <a href={model.license_url} target="_blank" rel="noreferrer" className="underline underline-offset-2 hover:text-ink">
            {model.license}
          </a>
        </span>
        {model.model_dir && <span className="truncate font-mono">存储目录：{model.model_dir}</span>}
      </div>
    </section>
  )
}
