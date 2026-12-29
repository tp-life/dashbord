import { api, openLink } from './runtime'
import {
  DEFAULT_DESKTOP_PREFS,
  DEFAULT_TERMINAL_PREFS,
  type AccessPolicy,
  type ConnectionProfile,
  type DesktopPreferences,
  type DeviceGroup,
  type DeviceView,
  type DriveEntry,
  type EnvironmentStatus,
  type GatewayConfig,
  type GatewayTaskState,
  type GroupMember,
  type HistoryEntry,
  type NativeLaunchDescriptor,
  type NetworkSnapshot,
  type PreparedConnection,
  type ProbeResult,
  type QuickCommand,
  type RemoteSession,
  type SFTPListResult,
  type SFTPReadResult,
  type TerminalPreferences,
  type TrustRecord,
} from './types'

export const RA_BASE = '/api/remote-access'

const TERM_PREFS_KEY = 'dashbord.ra.terminal_prefs.v1'
const DESK_PREFS_KEY = 'dashbord.ra.desktop_prefs.v1'

export interface RemoteAccessPreferencesPayload {
  terminal: TerminalPreferences
  desktop: DesktopPreferences
}

export function loadTerminalPrefs(): TerminalPreferences {
  try {
    const raw = localStorage.getItem(TERM_PREFS_KEY)
    if (raw) return { ...DEFAULT_TERMINAL_PREFS, ...JSON.parse(raw) }
  } catch {
    // ignore
  }
  return { ...DEFAULT_TERMINAL_PREFS }
}

export function saveTerminalPrefs(p: TerminalPreferences, syncRemote = true) {
  try {
    localStorage.setItem(TERM_PREFS_KEY, JSON.stringify(p))
  } catch {
    // ignore
  }
  if (syncRemote) {
    void raApi.savePreferences({ terminal: p, desktop: loadDesktopPrefs() }).catch(() => {})
  }
}

export function loadDesktopPrefs(): DesktopPreferences {
  try {
    const raw = localStorage.getItem(DESK_PREFS_KEY)
    if (raw) return { ...DEFAULT_DESKTOP_PREFS, ...JSON.parse(raw) }
  } catch {
    // ignore
  }
  return { ...DEFAULT_DESKTOP_PREFS }
}

export function saveDesktopPrefs(p: DesktopPreferences, syncRemote = true) {
  try {
    localStorage.setItem(DESK_PREFS_KEY, JSON.stringify(p))
  } catch {
    // ignore
  }
  if (syncRemote) {
    void raApi.savePreferences({ terminal: loadTerminalPrefs(), desktop: p }).catch(() => {})
  }
}

/** 工作区跨组件联动事件：用于从节点列表、搜索或首页直接打开连接向导或切换会话。 */
export const RA_OPEN_EVENT = 'dashbord:ra-open'

export interface RAOpenDetail {
  deviceId: string
  purpose: 'terminal' | 'desktop' | 'files'
  protocol?: string
  forceDialog?: boolean
  initialCwd?: string
  sessionId?: string
}

let pendingRAOpen: { detail: RAOpenDetail; at: number } | null = null

/** 将 detail（RAOpenDetail）交给目标工作区，冷启动时由首次激活消费。无返回值，不等待加载。 */
export function openWorkspace(detail: RAOpenDetail) {
  openLink({ module: 'network', tab: detail.purpose === 'desktop' ? 'desktop' : 'terminal' })
  emitRAOpen(detail)
}

/** 暂存并广播 detail（RAOpenDetail），无返回值，不依赖固定延迟。 */
export function emitRAOpen(detail: RAOpenDetail) {
  pendingRAOpen = { detail, at: Date.now() }
  window.dispatchEvent(new CustomEvent<RAOpenDetail>(RA_OPEN_EVENT, { detail }))
}

/**
 * 读取并消费尚未被目标工作区处理的冷启动打开意图（15 秒内有效）。
 * 用于在用户尚未访问「组网」页时通过 ⌘K 全局搜索或首页快捷入口直达终端/桌面/文件。
 */
export function consumePendingRAOpen(purposes: Array<'terminal' | 'desktop' | 'files'>): RAOpenDetail | null {
  if (!pendingRAOpen) return null
  if (Date.now() - pendingRAOpen.at > 15000) {
    pendingRAOpen = null
    return null
  }
  if (!purposes.includes(pendingRAOpen.detail.purpose)) return null
  const d = pendingRAOpen.detail
  pendingRAOpen = null
  return d
}

// React 严格模式会重新挂载组件。共享同一会话正在申请的票据，避免两个响应交错覆盖路径 Cookie。
type Attachment = { ok: boolean; stream_path: string; expires_at: string }
const attaching = new Map<string, Promise<Attachment>>()

/** 为会话 id（字符串）从 lastSeq（已显示序号）申请一次性接入票据，返回异步路径，失败时允许重试。 */
function attachSession(id: string, lastSeq = 0) {
  const key = id + '/' + lastSeq
  const pending = attaching.get(key)
  if (pending) return pending
  const request = api<Attachment>(`${RA_BASE}/sessions/${id}/attach`, {
    method: 'POST',
    body: JSON.stringify({ last_seq: lastSeq }),
  }).finally(() => attaching.delete(key))
  attaching.set(key, request)
  return request
}

export const raApi = {
  listDevices: () =>
    api<{ network: NetworkSnapshot; devices: DeviceView[]; groups: DeviceGroup[]; recent_ids: string[] }>(`${RA_BASE}/devices`),
  createDevice: (body: Record<string, unknown>) =>
    api<DeviceView>(`${RA_BASE}/devices`, { method: 'POST', body: JSON.stringify(body) }),
  updateDevice: (id: string, body: Record<string, unknown>) =>
    api<DeviceView>(`${RA_BASE}/devices/${id}`, { method: 'PUT', body: JSON.stringify(body) }),
  deleteDevice: (id: string) =>
    api<{ ok: boolean }>(`${RA_BASE}/devices/${id}`, { method: 'DELETE' }),
  probeDevice: (id: string, body: { protocol: string; port?: number; force?: boolean }) =>
    api<ProbeResult>(`${RA_BASE}/devices/${id}/probe`, { method: 'POST', body: JSON.stringify(body) }),

  listProfiles: (deviceId?: string) =>
    api<{ profiles: ConnectionProfile[] }>(`${RA_BASE}/profiles${deviceId ? `?device_id=${encodeURIComponent(deviceId)}` : ''}`),
  saveProfile: (id: string | null, body: Record<string, unknown>) =>
    api<ConnectionProfile>(id ? `${RA_BASE}/profiles/${id}` : `${RA_BASE}/profiles`, {
      method: id ? 'PUT' : 'POST',
      body: JSON.stringify(body),
    }),
  deleteProfile: (id: string) => api<{ ok: boolean }>(`${RA_BASE}/profiles/${id}`, { method: 'DELETE' }),
  clearProfileCredential: (id: string) => api<{ ok: boolean }>(`${RA_BASE}/profiles/${id}/credential`, { method: 'DELETE' }),
  unsealProfile: (id: string) => api<{ ok: boolean }>(`${RA_BASE}/profiles/${id}/unseal`, { method: 'POST' }),

  setDefaultProfile: (deviceId: string, purpose: string, profileId: string) =>
    api<{ ok: boolean }>(`${RA_BASE}/defaults`, {
      method: 'PUT',
      body: JSON.stringify({ device_id: deviceId, purpose, profile_id: profileId }),
    }),

  listGroups: (kind?: string) =>
    api<{ groups: DeviceGroup[] }>(`${RA_BASE}/groups${kind ? `?kind=${encodeURIComponent(kind)}` : ''}`),
  saveGroup: (id: string | null, body: Record<string, unknown>) =>
    api<DeviceGroup>(id ? `${RA_BASE}/groups/${id}` : `${RA_BASE}/groups`, {
      method: id ? 'PUT' : 'POST',
      body: JSON.stringify(body),
    }),
  deleteGroup: (id: string) => api<{ ok: boolean }>(`${RA_BASE}/groups/${id}`, { method: 'DELETE' }),
  listMembers: (groupId?: string) =>
    api<{ members: GroupMember[] }>(`${RA_BASE}/members${groupId ? `?group_id=${encodeURIComponent(groupId)}` : ''}`),
  upsertMember: (body: { group_id: string; item_type: 'device' | 'command'; item_id: string; sort_order?: number }) =>
    api<GroupMember>(`${RA_BASE}/members`, { method: 'POST', body: JSON.stringify(body) }),
  deleteMember: (id: string) => api<{ ok: boolean }>(`${RA_BASE}/members/${id}`, { method: 'DELETE' }),

  listCommands: () => api<{ commands: QuickCommand[] }>(`${RA_BASE}/commands`),
  saveCommand: (id: string | null, body: Record<string, unknown>) =>
    api<QuickCommand>(id ? `${RA_BASE}/commands/${id}` : `${RA_BASE}/commands`, {
      method: id ? 'PUT' : 'POST',
      body: JSON.stringify(body),
    }),
  deleteCommand: (id: string) => api<{ ok: boolean }>(`${RA_BASE}/commands/${id}`, { method: 'DELETE' }),

  prepareConnection: (body: Record<string, unknown>) =>
    api<PreparedConnection>(`${RA_BASE}/connections/prepare`, { method: 'POST', body: JSON.stringify(body) }),
  createSession: (body: Record<string, unknown>, signal?: AbortSignal) =>
    api<RemoteSession>(`${RA_BASE}/sessions`, { method: 'POST', body: JSON.stringify(body), signal }),
  listSessions: () => api<{ sessions: RemoteSession[] }>(`${RA_BASE}/sessions`),
  getSession: (id: string) => api<RemoteSession>(`${RA_BASE}/sessions/${id}`),
  updateSession: (id: string, body: { title?: string; read_only?: boolean }) =>
    api<RemoteSession>(`${RA_BASE}/sessions/${id}`, { method: 'PUT', body: JSON.stringify(body) }),
  closeSession: (id: string, killTmux = false) =>
    api<{ ok: boolean }>(`${RA_BASE}/sessions/${id}${killTmux ? '?kill_tmux=1' : ''}`, { method: 'DELETE' }),
  attachSession,
  launchNative: (id: string) =>
    api<NativeLaunchDescriptor>(`${RA_BASE}/sessions/${id}/launch`, { method: 'POST' }),

  filesList: (sessionId: string, dirPath = '') =>
    api<SFTPListResult>(`${RA_BASE}/sessions/${sessionId}/files/list${dirPath ? `?path=${encodeURIComponent(dirPath)}` : ''}`),
  filesSearch: (sessionId: string, dirPath: string, q: string) =>
    api<{ entries: SFTPListResult['entries']; truncated: boolean }>(
      `${RA_BASE}/sessions/${sessionId}/files/search?path=${encodeURIComponent(dirPath)}&q=${encodeURIComponent(q)}`,
    ),
  filesRead: (sessionId: string, filePath: string) =>
    api<SFTPReadResult>(`${RA_BASE}/sessions/${sessionId}/files/read?path=${encodeURIComponent(filePath)}`),
  filesWrite: (sessionId: string, body: { path: string; content: string; backup?: boolean; expected_version?: string }) =>
    api<{ ok: boolean; version: string; backed_up: boolean }>(`${RA_BASE}/sessions/${sessionId}/files/write`, {
      method: 'PUT',
      body: JSON.stringify(body),
    }),
  filesCreate: (sessionId: string, dir: string, name: string, content = '') =>
    api<{ ok: boolean; path: string; version: string }>(`${RA_BASE}/sessions/${sessionId}/files/create`, {
      method: 'POST',
      body: JSON.stringify({ dir, name, content }),
    }),
  filesMkdir: (sessionId: string, dir: string, name: string) =>
    api<{ ok: boolean; path: string }>(`${RA_BASE}/sessions/${sessionId}/files/mkdir`, {
      method: 'POST',
      body: JSON.stringify({ dir, name }),
    }),
  filesRename: (sessionId: string, from: string, to: string) =>
    api<{ ok: boolean }>(`${RA_BASE}/sessions/${sessionId}/files/rename`, {
      method: 'POST',
      body: JSON.stringify({ from, to }),
    }),
  filesDelete: (sessionId: string, targetPath: string, recursive = false) =>
    api<{ ok: boolean }>(`${RA_BASE}/sessions/${sessionId}/files/delete`, {
      method: 'POST',
      body: JSON.stringify({ path: targetPath, recursive }),
    }),
  driveList: (sessionId: string) =>
    api<{ entries: DriveEntry[]; drive_name: string }>(`${RA_BASE}/sessions/${sessionId}/drive/list`),
  driveDelete: (sessionId: string, name: string) =>
    api<{ ok: boolean }>(`${RA_BASE}/sessions/${sessionId}/drive/delete`, {
      method: 'POST',
      body: JSON.stringify({ name }),
    }),
  reorderDevices: (items: { id: string; sort_order: number }[]) =>
    api<{ ok: boolean }>(`${RA_BASE}/devices/reorder`, { method: 'POST', body: JSON.stringify({ items }) }),
  reorderGroups: (items: { id: string; sort_order: number }[]) =>
    api<{ ok: boolean }>(`${RA_BASE}/groups/reorder`, { method: 'POST', body: JSON.stringify({ items }) }),
  reorderMembers: (items: { id: string; sort_order: number }[]) =>
    api<{ ok: boolean }>(`${RA_BASE}/members/reorder`, { method: 'POST', body: JSON.stringify({ items }) }),
  reorderCommands: (items: { id: string; sort_order: number }[]) =>
    api<{ ok: boolean }>(`${RA_BASE}/commands/reorder`, { method: 'POST', body: JSON.stringify({ items }) }),
  cancelTransfer: (transferId: string) => api<{ ok: boolean }>(`${RA_BASE}/transfers/${transferId}`, { method: 'DELETE' }),

  listHistory: (params?: { device_id?: string; protocol?: string; result?: string; limit?: number; offset?: number }) => {
    const sp = new URLSearchParams()
    if (params?.device_id) sp.set('device_id', params.device_id)
    if (params?.protocol) sp.set('protocol', params.protocol)
    if (params?.result) sp.set('result', params.result)
    if (params?.limit) sp.set('limit', String(params.limit))
    if (params?.offset) sp.set('offset', String(params.offset))
    const q = sp.toString()
    return api<{ items: HistoryEntry[]; total: number }>(`${RA_BASE}/history${q ? `?${q}` : ''}`)
  },
  clearHistory: (params?: { device_id?: string; older_than_days?: number }) => {
    const sp = new URLSearchParams()
    if (params?.device_id) sp.set('device_id', params.device_id)
    if (params?.older_than_days) sp.set('older_than_days', String(params.older_than_days))
    const q = sp.toString()
    return api<{ ok: boolean; deleted: number }>(`${RA_BASE}/history${q ? `?${q}` : ''}`, { method: 'DELETE' })
  },

  getPolicy: () => api<AccessPolicy>(`${RA_BASE}/policy`),
  savePolicy: (pol: AccessPolicy) => api<AccessPolicy>(`${RA_BASE}/policy`, { method: 'PUT', body: JSON.stringify(pol) }),

  getPreferences: () => api<RemoteAccessPreferencesPayload>(`${RA_BASE}/preferences`),
  savePreferences: (prefs: RemoteAccessPreferencesPayload) =>
    api<RemoteAccessPreferencesPayload>(`${RA_BASE}/preferences`, { method: 'PUT', body: JSON.stringify(prefs) }),

  listTrust: () => api<{ records: TrustRecord[] }>(`${RA_BASE}/trust`),
  deleteTrust: (id: string) => api<{ ok: boolean }>(`${RA_BASE}/trust/${id}`, { method: 'DELETE' }),

  getEnvironment: () => api<EnvironmentStatus>(`${RA_BASE}/environment`),
  listGateways: () => api<{ gateways: GatewayConfig[] }>(`${RA_BASE}/gateways`),
  saveGateway: (id: string | null, gw: Partial<GatewayConfig>) =>
    api<GatewayConfig>(id ? `${RA_BASE}/gateways/${id}` : `${RA_BASE}/gateways`, {
      method: id ? 'PUT' : 'POST',
      body: JSON.stringify(gw),
    }),
  deleteGateway: (id: string) => api<{ ok: boolean }>(`${RA_BASE}/gateways/${id}`, { method: 'DELETE' }),
  gatewayAction: (id: string, action: string, confirmActive = false) =>
    api<{ ok: boolean; task_id: string }>(`${RA_BASE}/gateways/${id}/actions`, {
      method: 'POST',
      body: JSON.stringify({ action, confirm_active: confirmActive }),
    }),
  getGatewayTask: (taskId: string) => api<GatewayTaskState>(`${RA_BASE}/gateways/tasks/${taskId}`),
  cancelGatewayTask: (taskId: string) =>
    api<{ ok: boolean }>(`${RA_BASE}/gateways/tasks/${taskId}/cancel`, { method: 'POST' }),
}
