// Shared helpers for the popup, the options page and the service worker.

/** In-page feature defaults; all machine-local, never synced. */
export const PAGE_DEFAULTS = {
  alwaysOn: false, // page features resident on every page (needs the optional <all_urls> permission)
  selectionBar: true,
  restoreHighlights: true,
  tripleKeyEnabled: true,
  tripleKeys: { reader: 'a', clip: 'q', highlight: 'h', flashNote: 'i' },
  disabledHosts: [],
}

export async function getConfig() {
  const c = await chrome.storage.local.get(['base', 'token', 'snapshot', 'badge', ...Object.keys(PAGE_DEFAULTS)])
  const out = { base: (c.base || '').replace(/\/+$/, ''), token: c.token || '', snapshot: c.snapshot !== false, badge: !!c.badge }
  for (const [k, v] of Object.entries(PAGE_DEFAULTS)) out[k] = c[k] === undefined ? v : c[k]
  out.tripleKeys = { ...PAGE_DEFAULTS.tripleKeys, ...(c.tripleKeys || {}) }
  return out
}

export async function setConfig(patch) {
  await chrome.storage.local.set(patch)
}

export class ApiError extends Error {
  constructor(message, status, data) {
    super(message)
    this.status = status
    this.data = data
  }
}

// 同一扩展页面内仅保存未获确认的闪记，标签关闭时释放，不落本机磁盘也不额外同步。
// 用户重试且正文未变时复用首次采集日期和身份，避免越过午夜后写入错误日期或重复生成段落。
const pendingFlash = new Map()

/** 接收包含日期、来源和正文的对象，返回未确认请求及索引。随机源不可用时抛错，不发送无身份请求。 */
function prepareFlash(body) {
  const { date, time, ...input } = body
  const key = JSON.stringify(input)
  if (!pendingFlash.has(key)) pendingFlash.set(key, { ...input, date, time, source: 'browser', capture_id: body.capture_id || crypto.randomUUID() })
  return { key, body: pendingFlash.get(key) }
}

/** 请求面板接口。path 为站内路径，选项含方法、请求体、连接配置及可选幂等键。返回解析结果，失败抛出 ApiError。 */
export async function api(path, { method = 'GET', body, cfg, requestId } = {}) {
  cfg = cfg || (await getConfig())
  if (!cfg.base || !cfg.token) throw new ApiError('还没有设置 Dashbord 地址和接入令牌', 0)
  const flash = path === '/api/notes/daily/append' && method === 'POST' && body ? prepareFlash(body) : null
  if (flash) body = flash.body
  let res
  try {
    res = await fetch(cfg.base + path, {
      method,
      ...(requestId ? { signal: AbortSignal.timeout(20000), redirect: 'error' } : {}),
      headers: { Authorization: 'Bearer ' + cfg.token, ...(requestId ? { 'Idempotency-Key': requestId } : {}), ...(body !== undefined ? { 'Content-Type': 'application/json' } : {}) },
      body: body !== undefined ? JSON.stringify(body) : undefined,
      credentials: 'omit',
    })
  } catch (e) {
    throw new ApiError('连不上 Dashbord（' + cfg.base + '）', 0)
  }
  let data = null
  try {
    data = await res.json()
  } catch {
    /* empty body */
  }
  // 只在业务层明确确认后清除，以兼容响应丢失或代理将请求重定向到登录页面的情况。
  if (flash && res.ok) {
    if (!data?.note_id) throw new ApiError('未收到闪记确认', 0)
    pendingFlash.delete(flash.key)
  }
  if (requestId && res.ok && !data?.item?.id) throw new ApiError('未收到收藏确认', 0)
  if (res.status === 409 && data?.error === 'module_disabled' && data.module === 'collect')
    throw new ApiError('请先在工作台启用「收藏」模块', res.status, data)
  if (!res.ok) throw new ApiError((data && data.error) || 'HTTP ' + res.status, res.status, data)
  return data
}

/** Uploads a file (Blob) to 收藏's content store; returns { blob: { sha256, name, mime, size }, kind }. */
export async function apiUpload(blob, filename, { cfg } = {}) {
  cfg = cfg || (await getConfig())
  if (!cfg.base || !cfg.token) throw new ApiError('还没有设置 Dashbord 地址和接入令牌', 0)
  const fd = new FormData()
  fd.append('file', blob, filename || 'file')
  let res
  try {
    res = await fetch(cfg.base + '/api/collect/blobs', { method: 'POST', headers: { Authorization: 'Bearer ' + cfg.token }, body: fd, credentials: 'omit' })
  } catch {
    throw new ApiError('连不上 Dashbord（' + cfg.base + '）', 0)
  }
  const data = await res.json().catch(() => null)
  if (!res.ok) throw new ApiError((data && data.error) || 'HTTP ' + res.status, res.status, data)
  return data
}

/** Scripts injected on demand (order matters: extractors first, content.js last). */
export const PAGE_SCRIPTS = ['extractors/index.js', 'extractors/twitter.js', 'extractors/wechat.js', 'extractors/zhihu.js', 'extractors/github.js', 'media.js', 'content.js']

/** Makes sure the extractors and content.js run in the tab (no-op when already there). */
export async function ensureInjected(tabId) {
  const [r] = await chrome.scripting.executeScript({ target: { tabId }, func: () => !!(globalThis.__dashbord && globalThis.__dashbord.contentLoaded && globalThis.__dashbord.mediaLoaded) })
  if (r && r.result) return
  await chrome.scripting.executeScript({ target: { tabId }, files: PAGE_SCRIPTS })
}

/**
 * Runs in the page (via chrome.scripting): what the extension needs to save it. withHTML adds the
 * full document for a snapshot (dropped above ~5 MB; the server then downloads the page itself).
 */
export function capturePage(withHTML) {
  const meta = (sel) => {
    const el = document.querySelector(sel)
    return el ? (el.getAttribute('content') || el.getAttribute('href') || '').trim() : ''
  }
  const abs = (u) => {
    try {
      return u ? new URL(u, location.href).href : ''
    } catch {
      return ''
    }
  }
  const selObj = window.getSelection ? window.getSelection() : null
  const sel = String(selObj || '').trim()
  // The selection as HTML (links, emphasis, lists, code, images), with absolute URLs; the server
  // sanitizes it and stores Markdown.
  let selectionHTML = ''
  if (sel && selObj && selObj.rangeCount) {
    const box = document.createElement('div')
    for (let i = 0; i < selObj.rangeCount; i++) {
      const r = selObj.getRangeAt(i)
      // A selection inside one <pre>/<code> loses its wrapper: keep it a code block.
      const anc = r.commonAncestorContainer.nodeType === 1 ? r.commonAncestorContainer : r.commonAncestorContainer.parentElement
      const pre = anc && anc.closest && anc.closest('pre')
      const frag = r.cloneContents()
      if (pre && !frag.querySelector('pre')) {
        const p = document.createElement('pre')
        const c = document.createElement('code')
        c.textContent = frag.textContent
        p.append(c)
        box.append(p)
      } else box.append(frag)
    }
    for (const el of box.querySelectorAll('[href]')) el.setAttribute('href', abs(el.getAttribute('href')))
    for (const el of box.querySelectorAll('img')) {
      const real = el.currentSrc || el.getAttribute('data-src') || el.getAttribute('data-original') || el.getAttribute('src')
      el.setAttribute('src', abs(real))
      el.removeAttribute('srcset')
    }
    for (const el of box.querySelectorAll('script,style,noscript,button,svg')) el.remove()
    selectionHTML = box.innerHTML.length <= 400000 ? box.innerHTML : ''
  }
  const feeds = [...document.querySelectorAll('link[rel~="alternate"][href]')]
    .filter((l) => /(rss|atom)\+xml|application\/feed\+json/i.test(l.type || ''))
    .map((l) => ({ url: abs(l.getAttribute('href')), title: (l.title || '').trim() }))
    .filter((f) => f.url)
  const html = withHTML ? document.documentElement.outerHTML : ''
  // A site extractor (when injected) gives a clean body plus better title / author.
  let ext = null
  if (withHTML && globalThis.__dashbord && globalThis.__dashbord.runSiteExtractor) ext = globalThis.__dashbord.runSiteExtractor(document, location.href)
  const extracted = ext && ext.extracted_html.length <= 5 * 1024 * 1024 ? ext : null
  return {
    url: location.href,
    title: (meta('meta[property="og:title"]') || document.title || '').trim(),
    selection: sel.slice(0, 20000),
    selection_html: selectionHTML,
    description: meta('meta[property="og:description"]') || meta('meta[name="description"]'),
    cover: abs(meta('meta[property="og:image"]') || meta('meta[name="twitter:image"]')),
    site: meta('meta[property="og:site_name"]') || location.hostname.replace(/^www\./, ''),
    favicon: abs(meta('link[rel~="icon"]')) || location.origin + '/favicon.ico',
    author: meta('meta[name="author"]') || meta('meta[property="article:author"]'),
    published_at: meta('meta[property="article:published_time"]'),
    feeds: [...new Map(feeds.map((f) => [f.url, f])).values()].slice(0, 5),
    html: html.length <= 5 * 1024 * 1024 ? html : '',
    extracted_html: extracted ? extracted.extracted_html : '',
    extractor: extracted ? { adapter: extracted.adapter, title: extracted.title || '', author: extracted.author || '', published_at: extracted.published_at || '', cover: extracted.cover || '', description: extracted.description || '' } : null,
  }
}

/** Captures the active tab (needs activeTab, granted by the click / shortcut / menu). With HTML
 * (a snapshot) the site extractors are injected first. */
export async function captureTab(tabId, withHTML) {
  if (withHTML) await ensureInjected(tabId).catch(() => {})
  const [r] = await chrome.scripting.executeScript({ target: { tabId }, func: capturePage, args: [!!withHTML] })
  if (!r || !r.result) throw new Error('无法读取这个页面')
  return r.result
}

export const isWebURL = (u) => /^https?:\/\//i.test(u || '')

const VIDEO_RE = /^https?:\/\/((www|m)\.)?(youtube\.com\/watch|youtu\.be\/|bilibili\.com\/video\/)/i

/** The 收藏 create body for a whole page. */
export function pageItem(p, { note = '', tags = [], snapshot = false } = {}) {
  const meta = {}
  const x = p.extractor || {}
  for (const k of ['site', 'description', 'cover', 'favicon', 'author', 'published_at']) if (x[k] || p[k]) meta[k] = x[k] || p[k]
  const video = VIDEO_RE.test(p.url)
  return {
    kind: video ? 'video' : 'link',
    title: p.title || x.title,
    url: p.url,
    content: (p.description || '').slice(0, 600),
    note,
    tags,
    source: 'extension',
    meta,
    fetch_meta: video, // video id / duration come from the server's parser
    snapshot: snapshot && !video,
    page_html: snapshot && !video ? p.html : '',
    extracted_html: snapshot && !video ? p.extracted_html || '' : '',
  }
}

/** The 收藏 create body for a text excerpt with its page as the source. */
export function excerptItem(p, text, { note = '', tags = [] } = {}) {
  return {
    kind: 'text',
    url: p.url,
    content: text, // plain-text fallback; the server prefers content_html (stored as Markdown)
    content_html: text === p.selection ? p.selection_html || '' : '',
    note,
    tags,
    source: 'extension',
    source_label: p.title || p.site,
    meta: p.site ? { site: p.site } : {},
  }
}

export function openPanel(cfg, hash = 'collect') {
  if (cfg.base) chrome.tabs.create({ url: cfg.base + '/#' + hash })
}

/** Local date / time for flash notes (the panel may run in another time zone). */
export function localStamp(d = new Date()) {
  const p = (n) => String(n).padStart(2, '0')
  return { date: `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}`, time: `${p(d.getHours())}:${p(d.getMinutes())}` }
}

/** The scopes each feature needs, for the options page self-check. */
export const FEATURE_SCOPES = [
  { scope: 'collect:write', label: '收藏网页、摘抄、划线与图片' },
  { scope: 'rss:subscribe', label: '订阅网页提供的 RSS、把视频送入视频学习' },
  { scope: 'notes:append', label: '闪记到今日笔记、汇总划线为读书笔记' },
  { scope: 'assets:write', label: '图片转存到素材中心' },
  { scope: 'books:write', label: '把 PDF / EPUB 发送到阅读 · 书架' },
  { scope: 'ai:companion', label: '侧边栏 AI 伴读（使用面板里配置的模型）' },
  { scope: 'practice:write', label: '从伴读回答生成学习卡片' },
]

/** Downloads the bundled extension zip with the configured API token so auth-protected panels work. */
export async function downloadExtensionZip(cfg) {
  const url = cfg.base + '/api/collect/extension.zip'
  const headers = cfg.token ? { Authorization: 'Bearer ' + cfg.token } : {}
  const res = await fetch(url, { headers, credentials: 'omit' })
  if (!res.ok) throw new Error(`HTTP ${res.status}`)
  const blob = await res.blob()
  const objURL = URL.createObjectURL(blob)
  try {
    const a = document.createElement('a')
    a.href = objURL
    a.download = 'dashbord-extension.zip'
    document.body.appendChild(a)
    a.click()
    a.remove()
  } finally {
    setTimeout(() => URL.revokeObjectURL(objURL), 10_000)
  }
}

/** a < b for dotted versions. */
export function olderVersion(a, b) {
  const pa = String(a || '0').split('.').map(Number)
  const pb = String(b || '0').split('.').map(Number)
  for (let i = 0; i < Math.max(pa.length, pb.length); i++) {
    const x = pa[i] || 0
    const y = pb[i] || 0
    if (x !== y) return x < y
  }
  return false
}

// ---------------------------------------------------------------- images (anti-hotlinking aware)

/** Runs in the page: fetches an image with the page's cookies and referrer, as a data URL. */
async function fetchInPage(src) {
  const res = await fetch(src, { credentials: 'include' })
  if (!res.ok) throw new Error('HTTP ' + res.status)
  const blob = await res.blob()
  if (blob.size > 30 * 1024 * 1024) throw new Error('图片超过 30 MB')
  return await new Promise((resolve, reject) => {
    const fr = new FileReader()
    fr.onload = () => resolve({ dataURL: fr.result, type: blob.type })
    fr.onerror = () => reject(fr.error)
    fr.readAsDataURL(blob)
  })
}

/** Gets the image bytes: from the worker (works across origins once host access is granted), else
 * from the page itself (same-origin or CORS-enabled images, with the page's cookies). */
export async function imageBlob(tabId, src) {
  if (src.startsWith('data:')) return await (await fetch(src)).blob()
  try {
    const res = await fetch(src, { credentials: 'include' })
    if (res.ok) {
      const b = await res.blob()
      if (b.size && /^image\//.test(b.type)) return b
    }
  } catch {
    /* no host access: try in the page */
  }
  const [r] = await chrome.scripting.executeScript({ target: { tabId }, func: fetchInPage, args: [src] })
  if (!r || !r.result) throw new Error('页面不允许读取这张图片；在扩展设置里开启「页内常驻功能」后可以抓取跨域图片')
  return await (await fetch(r.result.dataURL)).blob()
}

export function imageName(src, type) {
  let name = ''
  try {
    name = decodeURIComponent(new URL(src).pathname.split('/').pop() || '')
  } catch {
    /* data: URL */
  }
  name = name.replace(/[^\w.\-一-鿿]+/g, '_').slice(-80) || 'image'
  if (!/\.\w{2,5}$/.test(name)) name += '.' + ((type || 'image/jpeg').split('/')[1] || 'jpg').replace('jpeg', 'jpg').replace('+xml', '')
  return name
}


/** Saves an image to 收藏 as a file item (optionally also to 素材中心). Returns { item, assetsError }. */
export async function saveImageItem(tab, src, toAssets) {
  const blob = await imageBlob(tab && tab.id, src)
  if (blob.size > 30 * 1024 * 1024) throw new Error('图片超过 30 MB')
  const up = await apiUpload(blob, imageName(src, blob.type))
  const site = tab && isWebURL(tab.url) ? new URL(tab.url).hostname.replace(/^www\./, '') : ''
  const r = await api('/api/collect/items', {
    method: 'POST',
    body: {
      kind: 'file',
      title: up.blob.name || (tab && tab.title) || '',
      url: tab && isWebURL(tab.url) ? tab.url : '',
      file_sha256: up.blob.sha256,
      source: 'extension',
      source_label: (tab && tab.title) || site,
      meta: { site, image_url: src.startsWith('data:') ? '' : src },
    },
  })
  let assetsError = ''
  if (toAssets) {
    try {
      await api('/api/assets/from-collect/' + encodeURIComponent(r.item.id), { method: 'POST', body: {} })
    } catch (e) {
      assetsError = e.status === 403 ? '令牌没有「转存素材中心」权限' : '转存素材中心失败：' + e.message
    }
  }
  return { item: r.item, assetsError }
}

/**
 * 根据地址和令牌生成待发命名空间。cfg 为连接配置，返回本机键前缀，未配置时抛错。
 * 待发内容只留在扩展本地，不进入同步、备份。换服或更换令牌后禁止自动转发旧记录。
 */
async function clipPrefix(cfg) {
  if (!cfg.base || !cfg.token) throw new Error('请先设置面板地址与令牌')
  const hash = await crypto.subtle.digest('SHA-256', new TextEncoder().encode(cfg.base + '\n' + cfg.token))
  return 'pending.clip.' + Array.from(new Uint8Array(hash), n => n.toString(16).padStart(2, '0')).join('') + '.'
}

/**
 * 新建剪藏。body 为收藏请求，cfg 为当前连接，返回服务端结果或本机待发标记。
 * 仅连接失败和服务异常允许暂存。单条独立写入防止并发覆盖，配额不足时保留表单并告知用户。
 */
export async function saveClip(body, cfg) {
  cfg ||= await getConfig()
  const prefix = await clipPrefix(cfg)
  const requestId = crypto.randomUUID()
  try {
    return await api('/api/collect/items', { method: 'POST', body, cfg, requestId })
  } catch (err) {
    if (!(err instanceof ApiError) || (err.status && err.status < 500)) throw err
    await chrome.storage.local.set({ [prefix + requestId]: { body, createdAt: Date.now() } })
    return { queued: true }
  }
}

/** 判断 err（接口异常）是否带有明确的重复链接记录。返回布尔值，不把模块停用或幂等冲突视为成功。 */
export function duplicateClip(err) {
  return err?.status === 409 && Array.isArray(err.data?.duplicates) && err.data.duplicates.length > 0
}

/** 根据异常 err 返回适合本机保存的固定原因。仅保存分类文案，防止把服务端原始响应或凭据留在队列中。 */
function clipFailure(err) {
  if (duplicateClip(err)) return '链接已存在，请核对原收藏和本次备注'
  if (err.data?.error === 'module_disabled') return '请先启用收藏模块'
  if (err.status === 401 || err.status === 403) return '请检查接入令牌和收藏权限'
  return err.status ? '提交失败（HTTP ' + err.status + '）' : '尚未收到保存确认'
}

/** 获取连接 cfg 对应的本机记录，返回按采集时间排序的数组。配置缺失或存储不可用时拒绝。 */
async function clipRows(cfg) {
  const prefix = await clipPrefix(cfg)
  const stored = await chrome.storage.local.get(null)
  return Object.keys(stored).filter(key => key.startsWith(prefix))
    .map(key => ({ key, requestId: key.slice(prefix.length), entry: stored[key] }))
    .sort((a, b) => a.entry.createdAt - b.entry.createdAt)
}

/** 返回当前连接的待发摘要。无参数，未配置时返回空数组，存储失败时拒绝。不会将快照正文放入设置页。 */
export async function pendingClips() {
  const cfg = await getConfig()
  if (!cfg.base || !cfg.token) return []
  return (await clipRows(cfg)).map(({ key, entry }) => ({
    key, createdAt: entry.createdAt, reason: entry.reason || '等待重试',
    title: String(entry.body.title || entry.body.content || entry.body.url || '未命名剪藏').slice(0, 100),
    note: String(entry.body.note || '').slice(0, 160),
  }))
}

/** 丢弃用户确认的单条记录。key 为原存储键，异步返回完成信号。与重放互斥，切换连接后拒绝过期操作。 */
export async function discardClip(key) {
  return navigator.locks.request('dashbord-clip', async () => {
    const prefix = await clipPrefix(await getConfig())
    if (!key.startsWith(prefix)) throw new Error('连接已切换，请重新核对待发剪藏')
    await chrome.storage.local.remove(key)
  })
}

/**
 * 仅补发当前连接的待发记录。无参数，返回剩余数量，连接或存储未配置时拒绝。
 * 弹窗与后台定时任务共享浏览器互斥锁。单条内容冲突不阻塞后续记录，连接级失败终止本轮。
 */
export async function retryClips() {
  return navigator.locks.request('dashbord-clip', async () => {
    const cfg = await getConfig()
    const rows = await clipRows(cfg)
    let remaining = rows.length
    for (const { key, entry, requestId } of rows) {
      // 网络请求期间用户可能更换令牌，旧批次不能在连接已变更后继续投递。
      const current = await getConfig()
      if (current.base !== cfg.base || current.token !== cfg.token) break
      try {
        await api('/api/collect/items', { method: 'POST', body: entry.body, cfg, requestId })
      } catch (err) {
        const reason = clipFailure(err)
        if (entry.reason !== reason) await chrome.storage.local.set({ [key]: { ...entry, reason } })
        if (!err.status || [401, 403, 429].includes(err.status) || err.status >= 500 || err.data?.error === 'module_disabled') break
        continue
      }
      await chrome.storage.local.remove(key)
      remaining--
    }
    return remaining
  })
}
