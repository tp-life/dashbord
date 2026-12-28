// Service worker: context menus, keyboard commands, the "already collected" badge, the API proxy
// for content scripts and the registration of resident page scripts.
import { saveClip, retryClips, duplicateClip, PAGE_SCRIPTS, api, captureTab, ensureInjected, excerptItem, getConfig, isWebURL, pageItem, saveImageItem } from './lib.js'

const MENU = {
  page: 'save-page',
  selection: 'save-selection',
  link: 'save-link',
  highlight: 'highlight',
  flash: 'flash-note',
  reader: 'reader',
  image: 'save-image',
  imageAsset: 'save-image-asset',
  ask: 'ask-ai',
}

chrome.runtime.onInstalled.addListener(async ({ reason }) => {
  chrome.contextMenus.removeAll(() => {
    chrome.contextMenus.create({ id: MENU.page, title: '收藏此页到 Dashbord', contexts: ['page'] })
    chrome.contextMenus.create({ id: MENU.reader, title: '沉浸阅读此页', contexts: ['page'] })
    chrome.contextMenus.create({ id: MENU.highlight, title: '划线（保存到收藏）', contexts: ['selection'] })
    chrome.contextMenus.create({ id: MENU.selection, title: '收藏选中文字为摘抄', contexts: ['selection'] })
    chrome.contextMenus.create({ id: MENU.flash, title: '闪记到今日笔记', contexts: ['page', 'selection'] })
    chrome.contextMenus.create({ id: MENU.link, title: '收藏此链接到 Dashbord', contexts: ['link'] })
    chrome.contextMenus.create({ id: MENU.image, title: '收藏此图片到 Dashbord', contexts: ['image'] })
    chrome.contextMenus.create({ id: MENU.imageAsset, title: '转存此图片到素材中心', contexts: ['image'] })
    chrome.contextMenus.create({ id: MENU.ask, title: '问 AI（伴读侧边栏）', contexts: ['page', 'selection', 'image'] })
  })
  await syncResidentScripts()
  if (reason === 'install') chrome.runtime.openOptionsPage()
})
chrome.runtime.onStartup.addListener(() => syncResidentScripts())

/** Shows a short-lived badge on the tab: ✓ saved, ! failed. */
function flash(tabId, ok, title) {
  if (tabId == null) return
  chrome.action.setBadgeBackgroundColor({ tabId, color: ok ? '#16a34a' : '#dc2626' })
  chrome.action.setBadgeText({ tabId, text: ok ? '✓' : '!' })
  chrome.action.setTitle({ tabId, title: title })
  setTimeout(() => {
    chrome.action.setBadgeText({ tabId, text: '' })
    chrome.action.setTitle({ tabId, title: '收藏到 Dashbord' })
    refreshBadge(tabId)
  }, 4000)
}

/** Tells the page (when our script runs there) or falls back to the badge. */
async function notify(tabId, ok, text) {
  try {
    await chrome.tabs.sendMessage(tabId, { type: 'dbd:toast', text, error: !ok })
  } catch {
    flash(tabId, ok, text)
  }
}

/** 为标签页 tabId 保存剪藏 body。返回收藏或空值，排队和错误均在原标签页反馈。 */
async function save(tabId, body) {
  try {
    const r = await saveClip(body)
    if (r.queued) return notify(tabId, true, '暂存于本机，连接恢复后自动剪藏')
    flash(tabId, true, r.existed ? '已在收藏中' : r.snapshot_error ? '已收藏，但正文保存失败' : '已收藏：' + (r.item.title || ''))
    lookupCache.clear()
    return r.item
  } catch (e) {
    if (duplicateClip(e)) flash(tabId, true, '这个链接已经收藏过')
    else flash(tabId, false, '收藏失败：' + e.message)
  }
}

async function savePageOrSelection(tab) {
  if (!tab || !isWebURL(tab.url)) return flash(tab && tab.id, false, '这个页面不能收藏')
  const cfg = await getConfig()
  try {
    const p = await captureTab(tab.id, cfg.snapshot)
    await save(tab.id, p.selection ? excerptItem(p, p.selection) : pageItem(p, { snapshot: cfg.snapshot }))
  } catch (e) {
    flash(tab.id, false, '无法读取页面：' + e.message)
  }
}

/** Injects the page scripts (on demand) and sends them a command. */
async function pageCommand(tab, type, extra = {}) {
  if (!tab || !isWebURL(tab.url)) return flash(tab && tab.id, false, '这个页面不能使用页内功能')
  try {
    await ensureInjected(tab.id)
    await chrome.tabs.sendMessage(tab.id, { type, ...extra }).catch(() => {})
  } catch (e) {
    flash(tab.id, false, '无法在这个页面运行：' + e.message)
  }
}

async function saveImage(tab, src, toAssets) {
  const tabId = tab && tab.id
  if (!src) return flash(tabId, false, '没有找到图片地址')
  try {
    const r = await saveImageItem(tab, src, toAssets)
    lookupCache.clear()
    if (!toAssets) return notify(tabId, true, '图片已收藏')
    if (r.assetsError) return notify(tabId, false, r.assetsError + '（图片已保存在收藏）')
    notify(tabId, true, '图片已转存到素材中心')
  } catch (e) {
    notify(tabId, false, '保存图片失败：' + e.message)
  }
}

// ---------------------------------------------------------------- side panel (AI 伴读)

/** Opens the side panel for tab's window. Must be called synchronously inside the user gesture;
 * pending (selection text / image) is handed over through session storage. */
function openSidePanel(tab, pending) {
  if (!tab || tab.windowId == null) return
  chrome.sidePanel.open({ windowId: tab.windowId }).catch(() => {})
  chrome.storage.session.set({ sidePending: { tabId: tab.id, url: tab.url || '', at: Date.now(), ...(pending || {}) } }).catch(() => {})
}

// ---------------------------------------------------------------- menus and commands

chrome.contextMenus.onClicked.addListener(async (info, tab) => {
  const tabId = tab && tab.id
  switch (info.menuItemId) {
    case MENU.ask:
      return openSidePanel(tab, { selection: (info.selectionText || '').trim(), image: info.mediaType === 'image' ? info.srcUrl || '' : '' })
    case MENU.link:
      if (!isWebURL(info.linkUrl)) return flash(tabId, false, '只能收藏 http(s) 链接')
      return save(tabId, { kind: 'link', url: info.linkUrl, title: (info.selectionText || '').trim(), source: 'extension', fetch_meta: true })
    case MENU.selection: {
      if (!tab || !isWebURL(tab.url)) return flash(tabId, false, '这个页面不能收藏')
      let p
      try {
        p = await captureTab(tab.id, false)
      } catch {
        p = { url: tab.url, title: tab.title, site: '' }
      }
      // The page selection keeps line breaks; info.selectionText is a flattened fallback.
      return save(tabId, excerptItem(p, p.selection || info.selectionText || ''))
    }
    case MENU.page:
      return savePageOrSelection(tab)
    case MENU.highlight:
      return pageCommand(tab, 'dbd:highlight')
    case MENU.flash:
      return pageCommand(tab, 'dbd:flash')
    case MENU.reader:
      return pageCommand(tab, 'dbd:reader')
    case MENU.image:
      return saveImage(tab, info.srcUrl, false)
    case MENU.imageAsset:
      return saveImage(tab, info.srcUrl, true)
  }
})

chrome.commands.onCommand.addListener(async (cmd, tab) => {
  if (cmd === 'side-panel') return openSidePanel(tab)
  if (!tab) [tab] = await chrome.tabs.query({ active: true, currentWindow: true })
  if (cmd === 'quick-save') return savePageOrSelection(tab)
  if (cmd === 'reader') return pageCommand(tab, 'dbd:reader')
  if (cmd === 'flash-note') return pageCommand(tab, 'dbd:flash')
  if (cmd === 'highlight') return pageCommand(tab, 'dbd:highlight')
})

// ---------------------------------------------------------------- badge (optional "tabs" permission)

const lookupCache = new Map() // url → boolean

async function collected(url) {
  if (lookupCache.has(url)) return lookupCache.get(url)
  const r = await api('/api/collect/lookup?url=' + encodeURIComponent(url))
  const yes = (r.items || []).some((it) => it.kind !== 'text')
  if (lookupCache.size > 500) lookupCache.clear()
  lookupCache.set(url, yes)
  return yes
}

async function refreshBadge(tabId) {
  const cfg = await getConfig()
  if (!cfg.badge || !cfg.token) return
  let tab
  try {
    tab = await chrome.tabs.get(tabId)
  } catch {
    return
  }
  if (!tab.url || !isWebURL(tab.url)) return
  try {
    const yes = await collected(tab.url)
    chrome.action.setBadgeBackgroundColor({ tabId, color: '#6366f1' })
    chrome.action.setBadgeText({ tabId, text: yes ? '★' : '' })
  } catch {
    /* offline or token revoked: no badge */
  }
}

chrome.tabs.onUpdated.addListener((tabId, change) => {
  if (change.status === 'complete') refreshBadge(tabId)
})
chrome.tabs.onActivated.addListener(({ tabId }) => refreshBadge(tabId))

// ---------------------------------------------------------------- messages

chrome.runtime.onMessage.addListener((msg, sender, reply) => {
  if (!msg) return
  // The popup tells us after a save so the badge updates without reloading the page.
  if (msg.type === 'saved') {
    lookupCache.clear()
    const tabId = msg.tabId != null ? msg.tabId : sender.tab && sender.tab.id
    if (tabId != null) refreshBadge(tabId)
    return
  }
  // Content scripts call the API through us: we hold the token and are not bound by page CORS.
  if (msg.type === 'dbd:api') {
    if (!sender.tab || typeof msg.path !== 'string' || !msg.path.startsWith('/api/')) return
    api(msg.path, { method: msg.method || 'GET', body: msg.body }).then(
      (data) => reply({ ok: true, data }),
      (e) => reply({ ok: false, error: e.message, status: e.status }),
    )
    return true
  }
  if (msg.type === 'dbd:quick-save' && sender.tab) {
    savePageOrSelection(sender.tab)
  }
})

// ---------------------------------------------------------------- resident page scripts

const RESIDENT_ID = 'dashbord-page'

/** Host match patterns excluded from resident scripts (from disabledHosts). */
function excludeMatches(hosts) {
  const out = []
  for (const h of hosts || []) {
    const host = String(h).trim().toLowerCase().replace(/^\*\./, '')
    if (!/^[a-z0-9.-]+$/.test(host)) continue
    out.push(`*://${host}/*`, `*://*.${host}/*`)
  }
  return out
}

/** Registers the page scripts on every page when 页内常驻功能 is on and host access is granted;
 * unregisters them otherwise. */
async function syncResidentScripts() {
  const cfg = await getConfig()
  const granted = await chrome.permissions.contains({ origins: ['<all_urls>'] })
  const existing = await chrome.scripting.getRegisteredContentScripts({ ids: [RESIDENT_ID] }).catch(() => [])
  if (existing.length) await chrome.scripting.unregisterContentScripts({ ids: [RESIDENT_ID] }).catch(() => {})
  if (!cfg.alwaysOn || !granted) return
  await chrome.scripting.registerContentScripts([
    { id: RESIDENT_ID, matches: ['http://*/*', 'https://*/*'], excludeMatches: excludeMatches(cfg.disabledHosts), js: PAGE_SCRIPTS, runAt: 'document_idle', allFrames: false },
  ])
}

chrome.storage.onChanged.addListener((ch, area) => {
  if (area === 'local' && (ch.alwaysOn || ch.disabledHosts)) syncResidentScripts()
})
chrome.permissions.onRemoved.addListener(async (p) => {
  if ((p.origins || []).length) {
    await chrome.storage.local.set({ alwaysOn: false })
    syncResidentScripts()
  }
})

// 定时器由浏览器唤醒，扩展后台休眠不影响补发。未配置连接时不创建网络请求。
chrome.alarms.get('retry-clips').then(alarm => {
  if (!alarm) chrome.alarms.create('retry-clips', { periodInMinutes: 5 })
})
chrome.alarms.onAlarm.addListener(alarm => {
  if (alarm.name === 'retry-clips') retryClips().then(() => lookupCache.clear()).catch(() => {})
})
