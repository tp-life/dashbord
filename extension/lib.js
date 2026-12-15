// Shared helpers for the popup, the options page and the service worker.

/** In-page feature defaults (docs/plans/clipper.md §2.6); all machine-local, never synced. */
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

/** Calls the Dashbord API with the extension's scoped token. */
export async function api(path, { method = 'GET', body, cfg } = {}) {
  cfg = cfg || (await getConfig())
  if (!cfg.base || !cfg.token) throw new ApiError('还没有设置 Dashbord 地址和接入令牌', 0)
  let res
  try {
    res = await fetch(cfg.base + path, {
      method,
      headers: { Authorization: 'Bearer ' + cfg.token, ...(body !== undefined ? { 'Content-Type': 'application/json' } : {}) },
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
