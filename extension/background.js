// Service worker: context menus, the quick-save shortcut and the "already collected" badge.
import { api, captureTab, excerptItem, getConfig, isWebURL, pageItem } from './lib.js'

const MENU = { page: 'save-page', selection: 'save-selection', link: 'save-link' }

chrome.runtime.onInstalled.addListener(async ({ reason }) => {
  chrome.contextMenus.removeAll(() => {
    chrome.contextMenus.create({ id: MENU.page, title: '收藏此页到 Dashbord', contexts: ['page'] })
    chrome.contextMenus.create({ id: MENU.selection, title: '收藏选中文字为摘抄', contexts: ['selection'] })
    chrome.contextMenus.create({ id: MENU.link, title: '收藏此链接到 Dashbord', contexts: ['link'] })
  })
  if (reason === 'install') chrome.runtime.openOptionsPage()
})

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

async function save(tabId, body) {
  try {
    const r = await api('/api/collect/items', { method: 'POST', body })
    flash(tabId, true, r.existed ? '已在收藏中' : '已收藏：' + (r.item.title || ''))
    lookupCache.clear()
  } catch (e) {
    if (e.status === 409) flash(tabId, true, '这个链接已经收藏过')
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

chrome.contextMenus.onClicked.addListener(async (info, tab) => {
  const tabId = tab && tab.id
  if (info.menuItemId === MENU.link) {
    if (!isWebURL(info.linkUrl)) return flash(tabId, false, '只能收藏 http(s) 链接')
    return save(tabId, { kind: 'link', url: info.linkUrl, title: (info.selectionText || '').trim(), source: 'extension', fetch_meta: true })
  }
  if (info.menuItemId === MENU.selection) {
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
  if (info.menuItemId === MENU.page) return savePageOrSelection(tab)
})

chrome.commands.onCommand.addListener(async (cmd, tab) => {
  if (cmd !== 'quick-save') return
  if (!tab) [tab] = await chrome.tabs.query({ active: true, currentWindow: true })
  savePageOrSelection(tab)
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

// The popup tells us after a save so the badge updates without reloading the page.
chrome.runtime.onMessage.addListener((msg) => {
  if (msg && msg.type === 'saved') {
    lookupCache.clear()
    if (msg.tabId != null) refreshBadge(msg.tabId)
  }
})
