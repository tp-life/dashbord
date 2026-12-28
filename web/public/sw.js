/*
 * Dashbord service worker: makes the panel installable and lets the app shell open without a
 * network. API calls are never cached here (they carry private data and must stay live); offline
 * writes are kept by the page itself (IndexedDB outbox) and sent when the connection returns.
 * It also shows Web Push notifications (schedule reminders) and opens the app when one is tapped.
 */
const SHELL_CACHE = 'dashbord-shell-v3'
const ASSET_CACHE = 'dashbord-assets-v1'
const SHARE_CACHE = 'dashbord-share-v1'
const SHELL_URLS = ['/', '/manifest.webmanifest', '/icon-192.png', '/icon-512.png', '/favicon.svg']

self.addEventListener('install', (event) => {
  event.waitUntil(
    caches
      .open(SHELL_CACHE)
      .then((c) => c.addAll(SHELL_URLS))
      // 首次访问在工作线程接管前已经加载了脚本。主动缓存构建入口及其预加载依赖，
      // 避免用户只打开过一次工作台，断网后 PWA 快捷方式只有 HTML 没有表单。
      .then(async () => {
        const shell = await caches.open(SHELL_CACHE)
        const html = await (await shell.match('/')).text()
        const files = [...html.matchAll(/(?:src|href)="(\/assets\/[^"]+\.(?:css|js))"/g)].map(match => match[1])
        const assets = await caches.open(ASSET_CACHE)
        await assets.addAll([...new Set(files)])
      })
      .then(() => self.skipWaiting()),
  )
})

self.addEventListener('activate', (event) => {
  event.waitUntil(
    caches
      .keys()
      .then((keys) => Promise.all(keys.filter((k) => k !== SHELL_CACHE && k !== ASSET_CACHE && k !== SHARE_CACHE).map((k) => caches.delete(k))))
      .then(() => self.clients.claim()),
  )
})

/*
 * Web Share Target (manifest "share_target"): the system share sheet posts the shared
 * url/title/text (and files) to /share-target. Files are parked in SHARE_CACHE for the page to
 * pick up; the app then opens its quick-collect dialog via "#collect/new?…".
 */
async function handleShare(req) {
  let form
  try {
    form = await req.formData()
  } catch {
    return Response.redirect('/#collect', 303)
  }
  const p = new URLSearchParams({ source: 'share' })
  for (const k of ['url', 'title', 'text']) {
    const v = form.get(k)
    if (typeof v === 'string' && v.trim()) p.set(k, v.trim())
  }
  const files = form.getAll('files').filter((f) => f && typeof f === 'object' && f.size > 0)
  if (files.length) {
    const cache = await caches.open(SHARE_CACHE)
    const stamp = Date.now()
    await Promise.all(
      files.slice(0, 10).map((f, i) =>
        cache.put(
          `/__share/${stamp}/${i}`,
          new Response(f, { headers: { 'Content-Type': f.type || 'application/octet-stream', 'X-File-Name': encodeURIComponent(f.name || 'file') } }),
        ),
      ),
    )
    p.set('files', String(stamp))
  }
  return Response.redirect('/#collect/new?' + p.toString(), 303)
}

self.addEventListener('fetch', (event) => {
  const req = event.request
  if (req.method === 'POST' && new URL(req.url).pathname === '/share-target') {
    event.respondWith(handleShare(req))
    return
  }
  if (req.method !== 'GET') return
  const url = new URL(req.url)
  if (url.origin !== self.location.origin) return
  // Private, live data, streams, plugin packages and external connectors' UI / embedded pages:
  // network only (an embedded page opened in a tab must never be cached as the panel shell).
  if (['/api/', '/featured/', '/plugins/', '/x/', '/connectors-ui/', '/connectors-embed/'].some((p) => url.pathname.startsWith(p))) return

  // Pages: network first so a new release shows up at once; the cached shell when offline.
  if (req.mode === 'navigate') {
    event.respondWith(
      fetch(req)
        .then((res) => {
          if (res.ok) {
            const copy = res.clone()
            caches.open(SHELL_CACHE).then((c) => c.put('/', copy))
          }
          return res
        })
        .catch(() => caches.match('/').then((r) => r || Response.error())),
    )
    return
  }

  // Hashed build assets never change: cache first.
  if (url.pathname.startsWith('/assets/')) {
    event.respondWith(
      caches.match(req).then(
        (hit) =>
          hit ||
          fetch(req).then((res) => {
            if (res.ok) {
              const copy = res.clone()
              caches.open(ASSET_CACHE).then((c) => c.put(req, copy))
            }
            return res
          }),
      ),
    )
    return
  }

  // Icons, manifest and other static files: cached copy at once, refreshed in the background.
  event.respondWith(
    caches.match(req).then((hit) => {
      const net = fetch(req)
        .then((res) => {
          if (res.ok) {
            const copy = res.clone()
            caches.open(SHELL_CACHE).then((c) => c.put(req, copy))
          }
          return res
        })
        .catch(() => hit || Response.error())
      return hit || net
    }),
  )
})

// ---------------------------------------------------------------- Web Push (schedule reminders)

const SNOOZE_ACTIONS = [
  { action: '10m', title: '10 分钟后提醒' },
  { action: '1h', title: '1 小时后提醒' },
]

/** Puts a reminder off from its notification; the session cookie authenticates the request. */
async function snooze(ref, choice) {
  let error = '网络不可用'
  try {
    const res = await fetch('/api/schedule/reminders/snooze', {
      method: 'POST',
      credentials: 'same-origin',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ ...ref, for: choice }),
    })
    if (res.ok) return
    error = (await res.json().catch(() => null))?.error || `HTTP ${res.status}`
  } catch {
    // offline
  }
  await self.registration.showNotification('稍后提醒未生效', { body: `${ref.title} · ${error}`, icon: '/icon-192.png', badge: '/icon-192.png', data: { url: '/#schedule' } })
}

self.addEventListener('push', (event) => {
  let msg = {}
  try {
    msg = event.data ? event.data.json() : {}
  } catch {
    msg = { title: event.data ? event.data.text() : '' }
  }
  const title = msg.title || 'Dashbord'
  event.waitUntil(
    self.registration.showNotification(title, {
      body: msg.body || '',
      tag: msg.tag || undefined,
      renotify: Boolean(msg.tag),
      icon: '/icon-192.png',
      badge: '/icon-192.png',
      // Ignored where notification buttons are unsupported (iOS): the notification center has them too.
      actions: msg.snooze ? SNOOZE_ACTIONS : [],
      data: { snooze: msg.snooze, url: typeof msg.url === 'string' && msg.url.startsWith('/') ? msg.url : '/#schedule' },
    }),
  )
})

self.addEventListener('notificationclick', (event) => {
  event.notification.close()
  if (event.action && event.notification.data?.snooze) {
    event.waitUntil(snooze(event.notification.data.snooze, event.action))
    return
  }
  const target = new URL(event.notification.data?.url || '/#schedule', self.location.origin)
  event.waitUntil(
    self.clients.matchAll({ type: 'window', includeUncontrolled: true }).then((wins) => {
      const same = wins.find((w) => new URL(w.url).origin === self.location.origin && 'focus' in w)
      if (same) {
        if (same.url === target.href) return same.focus()
        return same.navigate(target.href).then((c) => (c || same).focus()).catch(() => same.focus())
      }
      return self.clients.openWindow(target.href)
    }),
  )
})
