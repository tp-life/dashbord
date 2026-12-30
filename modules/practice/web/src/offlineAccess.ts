/** 学习工作区在此浏览器上的离线解锁。一次仅允许一个身份，只有主动开启时才保存口令加密的设备密钥。
 * 密钥封装、随机盐和有效期只用于本机恢复，排除在同步、快照和整机备份之外。口令与工作台登录凭据不落盘。
 */
import { authLostEvent } from '@workbench/shell'
import type { ReviewAccess } from './api'
import { localKey, seal, unseal } from './localCopy'
import { api } from './runtime'
import type { StudyIdentity } from './studyWorkspace'

export const unlockSlot = 'practice.unlock.v1'
const endpoint = '/api/practice/offline-access'
const lifetime = 7 * 86400_000
type Grant = { scope: string; salt: string; until: number; cipher: string }
let generation = 0

/** grant 无参数，返回未过期的本机授权或空值。无存储权限、旧格式和损坏记录一律关闭入口，不影响在线页面。 */
export function grant(): Grant | undefined {
  try {
    const raw = localStorage.getItem(unlockSlot)
    if (!raw) return
    const value: Grant = JSON.parse(raw)
    // 过期后仅清理当前这一版授权。保留各队列密文供原工作区联网恢复，不让旧标签误删刚续期的授权。
    if (Number.isSafeInteger(value.until) && value.until <= Date.now()) {
      if (localStorage.getItem(unlockSlot) === raw) localStorage.removeItem(unlockSlot)
      return
    }
    if (!/^[a-f0-9]{64}$/.test(value.scope) || typeof value.cipher !== 'string' || typeof value.salt !== 'string' ||
      !Number.isSafeInteger(value.until) || value.until > Date.now() + lifetime) return
    return value
  } catch { return }
}

/** revokeOffline 接收可选的旧授权，只撤销匹配版本。保留全部下载和待提交数据，避免注销时误删离线操作。 */
export function revokeOffline(old?: Grant) {
  generation++
  if (!old || grant()?.cipher === old.cipher) localStorage.removeItem(unlockSlot)
}

/** installOfflineRevocation 无参数，工作台启动时监听宿主注销和凭据失效。即使未挂载学习模块也清理入口，存储受限时不阻塞宿主登出。 */
export function installOfflineRevocation() {
  /** revoke 无参数，废止异步准备任务及离线入口。不处理其他模块的退出状态。 */
  function revoke() {
    try { revokeOffline() } catch { /* 受限浏览器不可读取该入口，当前页另由身份事件清空。 */ }
  }
  window.addEventListener('dashbord:logout', revoke)
  window.addEventListener(authLostEvent(), revoke)
}

/** alignOffline 接收在线确认的身份标识，无返回值。切换工作区时不允许继续保留旧入口，存储不可用不影响在线操作。 */
export function alignOffline(scope: string) {
  const old = grant()
  if (old && old.scope !== scope) {
    try { revokeOffline(old) } catch { /* 无法使用站点存储时只提供在线功能。 */ }
  }
}

/** wrappingKey 接收独立离线口令和随机盐，使用浏览器标准密钥派生接口，返回不可导出加密密钥。浏览器不支持时拒绝开启。 */
async function wrappingKey(password: string, salt: string) {
  const secret = await crypto.subtle.importKey('raw', new TextEncoder().encode(password), 'PBKDF2', false, ['deriveKey'])
  return crypto.subtle.deriveKey({ name: 'PBKDF2', hash: 'SHA-256', iterations: 600000,
    salt: Uint8Array.from(atob(salt), c => c.charCodeAt(0)) }, secret, { name: 'AES-GCM', length: 256 }, false, ['encrypt', 'decrypt'])
}

/** prepareOffline 接收当前工作区、用户口令和页面有效性检查，返回生效的授权。未准备静态入口、身份过期或写入失败时保留旧版。 */
export async function prepareOffline(scope: string, password: string, active: () => boolean) {
  if (password.trim().length < 12) throw new Error('离线口令至少需要 12 个字符')
  if (!navigator.serviceWorker?.controller || !window.isSecureContext) throw new Error('请先在 HTTPS 或本机正式版中联网刷新，等待离线页面就绪')
  const token = generation
  const before = localStorage.getItem(unlockSlot)
  const access = await api<ReviewAccess>(endpoint + '?prepare=1', { headers: { 'X-Practice-Scope': scope }, timeoutMs: 8000, cache: 'no-store' })
  if (access.scope !== scope || !access.key) throw new Error('请重新进入原工作区')
  const salt = btoa(String.fromCharCode(...crypto.getRandomValues(new Uint8Array(16))))
  const until = Date.now() + lifetime
  // 将有效期、身份和用途绑定到密文。只改外层日期或范围不能复用之前发放的材料。
  const key = await wrappingKey(password, salt)
  const cipher = await seal(key, unlockSlot + scope + until, access)
  if (!active() || token !== generation || localStorage.getItem(unlockSlot) !== before) throw new Error('工作区或离线授权已变化，请重新核对')
  const next = { scope, salt, until, cipher }
  localStorage.setItem(unlockSlot, JSON.stringify(next))
  return next
}

/** unlockOffline 接收锁屏时的授权与用户口令，返回只在内存持有的身份。改密、撤权、过期或密码不匹配时拒绝展示任何本机内容。 */
export async function unlockOffline(old: Grant, password: string): Promise<StudyIdentity> {
  const key = await wrappingKey(password, old.salt)
  const access = await unseal<ReviewAccess>(key, unlockSlot + old.scope + old.until, old.cipher)
  const local = await localKey(access.key)
  if (access.scope !== old.scope || grant()?.cipher !== old.cipher) throw new Error('授权已失效')
  return { scope: old.scope, key: local }
}

/** checkOffline 接收锁屏时的授权，异步返回身份核对状态。仅网络不可达时允许独立解锁，拒绝、模块停用或换号后关闭入口。 */
export async function checkOffline(old: Grant): Promise<'verified' | 'offline' | 'denied'> {
  if (grant()?.cipher !== old.cipher) return 'denied'
  if (!navigator.onLine) return 'offline'
  try {
    const result = await api<{ scope: string }>(endpoint, { headers: { 'X-Practice-Scope': old.scope }, timeoutMs: 3500, cache: 'no-store' })
    if (result?.scope === old.scope && grant()?.cipher === old.cipher) return 'verified'
  } catch (error) {
    const status = (error as { status?: number }).status
    if (!status || status >= 500 || status === 408 || status === 429) return 'offline'
  }
  try { revokeOffline(old) } catch { /* 存储受限仍须锁屏，不能将已知拒绝当作断网。 */ }
  return 'denied'
}

/** shouldOpenOfflinePractice 无参数，只在学习路由和已有离线授权时探测原工作区，异步返回是否挂载独立页。异常由工作台正常接管。 */
export async function shouldOpenOfflinePractice() {
  if (!/^#practice(?:[/:?]|$)/.test(location.hash)) return false
  const old = grant()
  if (!old) return false
  try { return await checkOffline(old) === 'offline' } catch { return false }
}
