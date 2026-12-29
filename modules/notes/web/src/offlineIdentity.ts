/**
 * 本机身份只记录已成功验证的面板所有者、库与浏览器实例。它不是访问令牌，不能绕过服务端鉴权。
 * 设备绑定信息随站点数据清理，不进入笔记同步、整机备份和迁移包。
 */
import { getReadingClientId } from './readingClient'

const key = 'dashbord:notes:active-workspace:v1'
export const identityChanged = 'dashbord:notes:identity-changed'
let generation = 0

/** 读取本机已验证的非敏感命名空间。无参数，返回字符串；禁用存储、登出或客户端标识改变时返回空串。 */
export function offlineScope(): string {
  try {
    const raw = localStorage.getItem(key)
    if (!raw) return ''
    const [site, workspace, owner, client] = JSON.parse(raw)
    return site === location.origin && workspace && owner && client === getReadingClientId() ? raw : ''
  } catch {
    return ''
  }
}

/** 锁住当前工作区。无参数、无返回值；保留原库队列，隐私模式中存储不可用时仍通知本页卸载。 */
export function lockOfflineScope(): void {
  generation++
  try {
    localStorage.removeItem(key)
  } finally {
    window.dispatchEvent(new Event(identityChanged))
  }
}

/** 校验 scope（字符串）仍属于当前配置，返回工作区标识；切换身份时抛错中止传输和持久化。 */
export function currentWorkspace(scope: string): string {
  if (!scope || scope !== offlineScope()) throw new Error('离线身份已锁定，请联网登录原工作区')
  return JSON.parse(scope)[1]
}

/**
 * 重新向宿主验证工作区。无参数，成功返回完整命名空间；断网抛出网络错误以便只读旧身份，
 * 权限不足直接关闭离线入口。并发登录期间发起的旧请求不可在登出后重新打开身份。
 */
export async function verifyOfflineScope(): Promise<string> {
  const started = generation
  const res = await fetch('/api/notes/offline/identity', { cache: 'no-store', signal: AbortSignal.timeout(6000) })
  if (!res.ok) {
    if ([401, 403, 404].includes(res.status) && started === generation) lockOfflineScope()
    throw new Error('无法验证当前笔记工作区，请检查登录状态及模块权限')
  }
  const { workspace, owner } = await res.json()
  if (!workspace || !owner || started !== generation) throw new Error('离线身份已变更，请重新打开笔记')
  const scope = JSON.stringify([location.origin, workspace, owner, getReadingClientId()])
  if (scope !== offlineScope()) {
    localStorage.setItem(key, scope)
    window.dispatchEvent(new Event(identityChanged))
  }
  // 旧站点缓存没有用户边界，不能迁入当前账号。旧队列及草稿不属于可重建内容，禁止删除。
  localStorage.removeItem('dashbord_notes_v2_offline_cache:' + location.origin)
  return scope
}

/** 挂接宿主鉴权及多窗口事件。无参数，无返回值；此模块由浏览器组合根加载一次，非浏览器测试环境跳过。 */
function observeIdentity(): void {
  if (typeof window === 'undefined') return
  window.addEventListener('dashbord:auth-lost', lockOfflineScope)
  window.addEventListener('dashbord:logout', lockOfflineScope)
  window.addEventListener('storage', event => {
    if (event.key === key || event.key === null) {
      generation++
      window.dispatchEvent(new Event(identityChanged))
    }
  })
}

observeIdentity()
