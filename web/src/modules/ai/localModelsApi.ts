/** 设置页通过宿主公开接口读写模型配置，不依赖阅读模块的源码或类型。 */
import { api } from './runtime'

export interface LocalVoiceInfo {
  id: string
  name: string
  language: string
  description?: string
}

export interface LocalModelPlatform {
  supported: boolean
  os: string
  arch: string
  lib_name?: string
  wheel_tag?: string
  reason?: string
}

export interface LocalModelConfig {
  enabled: boolean
  voice: string
  idle_unload_minutes: number
  auto_start: boolean
  active_runtime?: string
  model_revision?: string
}

export interface LocalModelTask {
  active: boolean
  action?: string
  stage?: string
  message?: string
  percent: number
  downloaded_bytes?: number
  total_bytes?: number
  error?: string
  started_at?: string
  updated_at?: string
}

export interface LocalModelUpdateInfo {
  checked_at: string
  current_runtime?: string
  latest_runtime?: string
  has_runtime_update: boolean
  current_model_revision?: string
  latest_model_revision?: string
  has_model_update: boolean
  error?: string
}

export interface LocalModelStatus {
  id: string
  name: string
  kind: string
  summary: string
  repo: string
  license: string
  license_url: string
  access_url: string
  approx_size_mb: number
  platform: LocalModelPlatform
  can_install: boolean
  install_denied?: string
  installed: boolean
  runtime_ready: boolean
  weights_ready: boolean
  runtime_version?: string
  model_revision?: string
  installed_bytes?: number
  model_dir?: string
  runtime_dir?: string
  state: 'not_installed' | 'installing' | 'stopped' | 'starting' | 'running' | 'error'
  pid?: number
  memory_bytes?: number
  compute?: string
  last_error?: string
  last_used_at?: string
  idle_unload_at?: string
  detected_hf_cache?: string
  config: LocalModelConfig
  voices: LocalVoiceInfo[]
  task?: LocalModelTask
  update?: LocalModelUpdateInfo
}

/** 管理请求使用字符串模型标识和对应配置对象，返回异步状态快照，网络或授权失败时抛出错误。 */
export const localModelsApi = {
  /** 无参数，返回当前设备的模型列表。 */
  list: () => api<{ models: LocalModelStatus[] }>('/api/local-models'),
  /** 获取指定模型详情。 */
  get: (id: string) => api<LocalModelStatus>(`/api/local-models/${encodeURIComponent(id)}`),
  /** 按 cfg 的已提供字段保存设置。 */
  saveConfig: (id: string, cfg: Partial<LocalModelConfig>) =>
    api<LocalModelStatus>(`/api/local-models/${encodeURIComponent(id)}/config`, {
      method: 'PUT',
      body: JSON.stringify(cfg),
    }),
  /** 使用 req 中的临时凭据或缓存发起安装。 */
  install: (id: string, req: { hf_token?: string; use_local_cache?: boolean; enable_after_install?: boolean; voice?: string }) =>
    api<LocalModelStatus>(`/api/local-models/${encodeURIComponent(id)}/install`, {
      method: 'POST',
      body: JSON.stringify(req),
    }),
  /** 按 req 指定的本机路径导入。 */
  importLocal: (id: string, req: { model_dir: string; runtime_path?: string; enable_after_install?: boolean; voice?: string }) =>
    api<LocalModelStatus>(`/api/local-models/${encodeURIComponent(id)}/import`, {
      method: 'POST',
      body: JSON.stringify(req),
    }),
  /** 取消进行中的版本变更。 */
  cancel: (id: string) => api<LocalModelStatus>(`/api/local-models/${encodeURIComponent(id)}/cancel`, { method: 'POST' }),
  /** 等待推理进程就绪。 */
  start: (id: string) => api<LocalModelStatus>(`/api/local-models/${encodeURIComponent(id)}/start`, { method: 'POST' }),
  /** 停止正在运行或启动的进程。 */
  stop: (id: string) => api<LocalModelStatus>(`/api/local-models/${encodeURIComponent(id)}/stop`, { method: 'POST' }),
  /** 返回上游运行库及模型更新信息。 */
  checkUpdate: (id: string) => api<LocalModelUpdateInfo>(`/api/local-models/${encodeURIComponent(id)}/check-update`),
  /** 按 req 指定的组件发起更新。 */
  update: (id: string, req: { hf_token?: string; update_runtime?: boolean; update_model?: boolean }) =>
    api<LocalModelStatus>(`/api/local-models/${encodeURIComponent(id)}/update`, {
      method: 'POST',
      body: JSON.stringify(req),
    }),
  /** 释放进程并移除本机文件。 */
  uninstall: (id: string) => api<LocalModelStatus>(`/api/local-models/${encodeURIComponent(id)}`, { method: 'DELETE' }),
}

/** 按音色字符串 voice 和可选试听文本 text 返回音频。取消信号 signal 用于停用或离开页面，失败抛出取消或宿主错误。 */
export async function previewLocalVoice(voice: string, text?: string, signal?: AbortSignal): Promise<Blob> {
  const res = await fetch('/api/local-models/tts/preview', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ voice, text }),
    credentials: 'same-origin',
    signal,
  })
  if (!res.ok) {
    let msg = `HTTP ${res.status}`
    try {
      const j = await res.json()
      msg = j.error || msg
    } catch {
      // 错误体不是结构化数据时保留状态码。
    }
    throw new Error(msg)
  }
  return res.blob()
}
