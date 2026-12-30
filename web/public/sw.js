/** 工作台服务工作线程。仅缓存可再生的本机静态资源，不参与同步、快照或备份。
 * 通用接口不能落入页面缓存，工作线程不保存身份、解密草稿或补发业务操作。 */
const SHELL_CACHE = 'dashbord-shell-v3'
const ASSET_CACHE = 'dashbord-assets-v1'
const SHARE_CACHE = 'dashbord-share-v1'
const SHELL_URLS = ['/', '/manifest.webmanifest', '/icon-192.png', '/icon-512.png', '/favicon.svg']

/** 接收 html（入口文档字符串），返回同源构建脚本与样式的去重路径数组。
 * 安装和断网检查使用同一份清单，避免升级后混用两版资源。未识别到构建资源时返回空数组。 */
function shellFiles(html) {
  const files = [...html.matchAll(/(?:src|href)="(\/assets\/[^"]+\.(?:css|js))"/g)]
  return [...new Set(files.map(match => match[1]))]
}

/** 接收 event（安装事件），无返回值。下载失败时拒绝安装，避免新线程接管不完整的页面。 */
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
        const files = shellFiles(html)
        const assets = await caches.open(ASSET_CACHE)
        await assets.addAll(files)
      })
      .then(() => self.skipWaiting()),
  )
})

/** 接收 event（激活事件），无返回值。清理旧缓存后再接管页面，存储异常通过事件报告。 */
self.addEventListener('activate', (event) => {
  event.waitUntil(
    caches
      .keys()
      .then((keys) => Promise.all(keys.filter((k) => k !== SHELL_CACHE && k !== ASSET_CACHE && k !== SHARE_CACHE).map((k) => caches.delete(k))))
      .then(() => self.clients.claim()),
  )
})

/** 接收 req（系统分享请求），临时保存文件并返回收藏入口的重定向响应。
 * 表单无法解析时回到收藏页，写入临时文件失败时向浏览器报告错误。 */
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

/** 无参数，返回独立的 503 页面响应，无需网络、页面脚本包或站点存储。
 * 只允许重新加载当前 GET 地址，保留查询参数和深链。文档不插入地址、缓存正文或错误详情。 */
function unavailablePage() {
  return new Response(`<!doctype html>
<html lang="zh-CN">
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>无法连接工作台 · Dashbord</title>
<style>
  :root { color-scheme: light dark; font: 16px/1.65 system-ui,sans-serif }
  body { margin: 0; display: grid; min-height: 100svh; place-items: center }
  main { max-width: 25rem; padding: 2rem }
  h1 { font-size: 1.5rem; margin: .5rem 0 }
  p { margin: 0 0 1.5rem }
  button { font: inherit; font-weight: 600; color: white; background: #2458bd; border: 0;
    border-radius: .6rem; padding: .65rem 1.4rem; cursor: pointer; min-height: 44px }
  button:focus-visible { outline: 2px solid CanvasText; outline-offset: 4px }
</style>
<main>
  <strong>Dashbord</strong>
  <h1>无法连接工作台</h1>
  <p>本机缺少打开此页面所需的离线文件。请确认工作台服务已启动，检查网络后重试。</p>
  <button type="button" onclick="location.reload()">重新连接</button>
</main>
</html>`, {
    status: 503,
    headers: { 'Content-Type': 'text/html; charset=utf-8', 'Cache-Control': 'no-store' },
  })
}

/** 无参数，异步返回可启动的缓存页面。没有入口、构建依赖被回收或浏览器禁用存储时返回独立提示。
 * 仅在导航请求失联后检查。只读取入口文本和缓存键，避免启动前把全部脚本包读入内存。 */
async function offlinePage() {
  try {
    const page = await caches.match('/', { cacheName: SHELL_CACHE })
    if (!page?.ok) return unavailablePage()
    const files = shellFiles(await page.clone().text())
    if (!files.some(path => path.endsWith('.js'))) return unavailablePage()
    const assets = await caches.open(ASSET_CACHE)
    const urls = new Set((await assets.keys()).map(request => request.url))
    if (files.every(path => urls.has(new URL(path, self.location.origin).href))) return page
  } catch {
    // 存储异常时沿用同一条无状态恢复路径，不能让浏览器把缓存读取失败显示为空页面。
  }
  return unavailablePage()
}

/** 接收 event（请求事件），按请求类型选择响应，无返回值。接口和写入不兜底，保留真实的失败状态。 */
self.addEventListener('fetch', (event) => {
  const req = event.request
  if (req.method === 'POST' && new URL(req.url).pathname === '/share-target') {
    event.respondWith(handleShare(req))
    return
  }
  if (req.method !== 'GET') return
  const url = new URL(req.url)
  if (url.origin !== self.location.origin) return
  // 即使用户在新标签页直接打开接口、插件或外部连接器，也不能用它们替换工作台入口。
  if (['/api/', '/featured/', '/plugins/', '/x/', '/connectors-ui/', '/connectors-embed/'].some((p) => url.pathname.startsWith(p))) return

  // 先请求新版页面。只有网络异常才回退，真实的拒绝访问、服务错误和登录重定向直接交给浏览器。
  if (req.mode === 'navigate') {
    event.respondWith(
      fetch(req)
        .then((res) => {
          if (res.ok && !res.redirected && url.pathname === '/' && !url.search &&
              res.headers.get('Content-Type')?.startsWith('text/html')) {
            const copy = res.clone()
            // 缓存写入失败不影响已取得的在线页面。离线时重新检查资源是否完整。
            event.waitUntil(caches.open(SHELL_CACHE).then(c => c.put('/', copy)).catch(() => {}))
          }
          return res
        })
        .catch(offlinePage),
    )
    return
  }

  // 带内容摘要的资源可以直接复用，不为每次导航请求重新下载。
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

  // 图标和清单等公共文件先复用缓存，再后台更新。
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

// 系统通知使用固定的稍后提醒选项，便于离开页面后操作。

const SNOOZE_ACTIONS = [
  { action: '10m', title: '10 分钟后提醒' },
  { action: '1h', title: '1 小时后提醒' },
]

/** 接收 ref（提醒引用对象）和 choice（推迟时长字符串），异步完成后无返回值。
 * 使用当前会话提交，网络或鉴权失败时通知用户，通知失败向事件传播。 */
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
    // 连接中断时保留初始提示，不把未确认的操作排入后台队列。
  }
  await self.registration.showNotification('稍后提醒未生效', { body: `${ref.title} · ${error}`, icon: '/icon-192.png', badge: '/icon-192.png', data: { url: '/#schedule' } })
}

/** 接收 event（推送事件），无返回值。消息损坏时仅展示默认标题，通知异常由事件报告。 */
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
      // 系统不支持通知按钮时仍可在通知中心操作。
      actions: msg.snooze ? SNOOZE_ACTIONS : [],
      data: { snooze: msg.snooze, url: typeof msg.url === 'string' && msg.url.startsWith('/') ? msg.url : '/#schedule' },
    }),
  )
})

/** 接收 event（通知点击事件），无返回值。已有窗口跳转失败时尝试聚焦，开窗错误交由浏览器处理。 */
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
