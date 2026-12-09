/**
 * Web Push for schedule reminders: subscribe this browser to the server (internal/modules/push).
 * Needs HTTPS and the service worker; on iOS only an app added to the home screen may subscribe.
 */
import { api } from '../api'
import { isDesktop } from '../shell/desktop'

export type PushSupport = { ok: true } | { ok: false; reason: string }

function isIOS(): boolean {
  return /iPhone|iPad|iPod/.test(navigator.userAgent) || (navigator.platform === 'MacIntel' && navigator.maxTouchPoints > 1)
}

function isStandalone(): boolean {
  return window.matchMedia?.('(display-mode: standalone)').matches || (navigator as { standalone?: boolean }).standalone === true
}

export function pushSupport(): PushSupport {
  // The desktop app's own notifier delivers reminders as system notifications; WebKit has no Web Push.
  if (isDesktop()) return { ok: false, reason: '桌面端已通过系统通知提醒，无需开启推送' }
  if (!window.isSecureContext) return { ok: false, reason: '需要通过 HTTPS 访问才能开启推送' }
  if (isIOS() && !isStandalone()) return { ok: false, reason: 'iPhone / iPad 需先在 Safari 中「添加到主屏幕」，再从主屏幕图标打开后开启（iOS 16.4 及以上）' }
  if (!('serviceWorker' in navigator) || !('PushManager' in window) || !('Notification' in window)) {
    return { ok: false, reason: '当前浏览器不支持推送通知' }
  }
  return { ok: true }
}

function deviceLabel(): string {
  const ua = navigator.userAgent
  if (/iPhone/.test(ua)) return 'iPhone'
  if (/iPad/.test(ua) || isIOS()) return 'iPad'
  if (/Android/.test(ua)) return 'Android'
  if (/Mac OS X/.test(ua)) return 'Mac 浏览器'
  if (/Windows/.test(ua)) return 'Windows 浏览器'
  return '浏览器'
}

function keyBytes(b64url: string): Uint8Array<ArrayBuffer> {
  const pad = '='.repeat((4 - (b64url.length % 4)) % 4)
  const raw = atob((b64url + pad).replace(/-/g, '+').replace(/_/g, '/'))
  const out = new Uint8Array(new ArrayBuffer(raw.length))
  for (let i = 0; i < raw.length; i++) out[i] = raw.charCodeAt(i)
  return out
}

function sameKey(a: ArrayBuffer | null | undefined, b: Uint8Array): boolean {
  if (!a) return false
  const x = new Uint8Array(a)
  return x.length === b.length && x.every((v, i) => v === b[i])
}

async function registration(): Promise<ServiceWorkerRegistration | null> {
  const reg = await navigator.serviceWorker.getRegistration()
  return reg || null
}

async function current(): Promise<PushSubscription | null> {
  const reg = await registration()
  return reg ? reg.pushManager.getSubscription() : null
}

function register(sub: PushSubscription) {
  return api('/api/push/subscriptions', { method: 'POST', body: JSON.stringify({ ...sub.toJSON(), label: deviceLabel() }) })
}

export interface PushStatus {
  enabled: boolean
  permission: NotificationPermission
  lastError?: string
}

/** Whether this browser receives reminders; re-registers a subscription the server forgot. */
export async function pushStatus(): Promise<PushStatus> {
  const permission = Notification.permission
  const sub = await current()
  if (!sub || permission !== 'granted') return { enabled: false, permission }
  const st = await api<{ subscribed: boolean; last_error?: string }>('/api/push/subscriptions/status', {
    method: 'POST',
    body: JSON.stringify({ endpoint: sub.endpoint }),
  })
  if (!st.subscribed) await register(sub)
  return { enabled: true, permission, lastError: st.last_error || undefined }
}

/** Asks for permission (call from a tap) and subscribes this browser. */
export async function enablePush(): Promise<void> {
  const reg = await registration()
  if (!reg) throw new Error('应用离线组件尚未就绪，请刷新页面后再试')
  const permission = await Notification.requestPermission()
  if (permission !== 'granted') throw new Error(permission === 'denied' ? '通知权限已被拒绝，请在系统设置中允许本应用发送通知' : '未授予通知权限')
  const { public_key } = await api<{ public_key: string }>('/api/push/key')
  const key = keyBytes(public_key)
  let sub = await reg.pushManager.getSubscription()
  // A subscription made for another server key cannot receive our messages: replace it.
  if (sub && !sameKey(sub.options.applicationServerKey, key)) {
    await sub.unsubscribe()
    sub = null
  }
  if (!sub) sub = await reg.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: key })
  await register(sub)
}

export async function disablePush(): Promise<void> {
  const sub = await current()
  if (!sub) return
  await api('/api/push/subscriptions/remove', { method: 'POST', body: JSON.stringify({ endpoint: sub.endpoint }) }).catch(() => {})
  await sub.unsubscribe()
}

export async function testPush(): Promise<void> {
  const sub = await current()
  if (!sub) throw new Error('尚未开启推送')
  await api('/api/push/test', { method: 'POST', body: JSON.stringify({ endpoint: sub.endpoint }) })
}
