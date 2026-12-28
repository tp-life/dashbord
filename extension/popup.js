import { saveClip, retryClips, duplicateClip, api, ApiError, captureTab, downloadExtensionZip, ensureInjected, excerptItem, getConfig, isWebURL, localStamp, olderVersion, openPanel, pageItem, setConfig } from './lib.js'

const $ = (id) => document.getElementById(id)
const show = (el, on = true) => (el.hidden = !on)

let cfg
let tab
let page
let kind = 'page' // page | text | flash
let scopes = null // token scopes (null until known)
let highlightCount = 0
let existing = null // an already-collected (non-excerpt) item of this URL
let tagNames = new Map() // id → name

function setError(msg) {
  $('error').textContent = msg || ''
  show($('error'), !!msg)
}

function parseTags(v) {
  return [...new Set(v.split(/[,，\s]+/).map((t) => t.trim()).filter(Boolean))]
}

let pageNote = '' // the 备注 draft while the 闪记 tab is open, and vice versa
let flashNote = ''

function setKind(k) {
  if ((kind === 'flash') !== (k === 'flash')) {
    if (kind === 'flash') flashNote = $('note').value
    else pageNote = $('note').value
    $('note').value = k === 'flash' ? flashNote : pageNote
  }
  kind = k
  for (const b of $('kind-seg').querySelectorAll('button')) b.classList.toggle('on', b.dataset.kind === k)
  const text = k === 'text'
  const fl = k === 'flash'
  show($('excerpt'), (text || fl) && !!page.selection)
  show($('snapshot-row'), k === 'page' && !(existing && existing.has_snapshot))
  $('title').closest('.field').hidden = text || fl
  show($('tags-field'), !fl)
  $('note-label').textContent = fl ? '你的理解' : '备注'
  $('note').maxLength = fl ? 5000 : 500
  $('note').placeholder = fl ? '追加到今日笔记；选中的文字会作为引用一起记下' : '为什么收藏它（可选）'
  if (fl && scopes && !scopes.includes('notes:append')) setError('令牌没有「追加笔记」权限：请在 Dashbord 重新生成扩展令牌')
  else setError('')
  updateCount()
  renderExisting()
}

function renderExisting() {
  const box = $('existing')
  const editing = existing && kind === 'page'
  show(box, !!editing)
  $('save').textContent = kind === 'flash' ? '追加到今日笔记' : editing ? '更新备注和标签' : kind === 'text' ? '收藏摘抄' : '收藏'
  if (!editing) return
  box.textContent = ''
  const when = new Date(existing.created_at).toLocaleDateString()
  box.append(`已收藏于 ${when}${existing.has_snapshot ? '，有网页快照' : ''}。`)
  const a = document.createElement('a')
  a.href = '#'
  a.className = 'link'
  a.textContent = '在 Dashbord 中打开'
  a.onclick = (e) => {
    e.preventDefault()
    openPanel(cfg, 'collect/item/' + existing.id)
  }
  box.append(a)
}

async function loadTags() {
  try {
    const tags = await api('/api/collect/tags', { cfg })
    tagNames = new Map(tags.map((t) => [t.id, t.name]))
    const dl = $('tag-list')
    dl.textContent = ''
    for (const t of tags) {
      const o = document.createElement('option')
      o.value = t.name
      dl.append(o)
    }
  } catch {
    /* tags are optional */
  }
}

async function lookup() {
  try {
    const r = await api('/api/collect/lookup?url=' + encodeURIComponent(page.url), { cfg })
    existing = (r.items || []).find((it) => it.kind !== 'text') || null
    highlightCount = (r.items || []).filter((it) => it.kind === 'text' && it.meta && it.meta.highlight).length
    if (highlightCount) {
      $('restore').textContent = `显示本页划线（${highlightCount}）`
      show($('restore'))
    }
  } catch (e) {
    if (e.status === 401 || e.status === 403) setError(e.message + '，请在扩展设置里检查令牌')
  }
  if (existing) {
    $('note').value = existing.note || ''
    $('tags').value = (existing.tag_ids || []).map((id) => tagNames.get(id)).filter(Boolean).join(', ')
    updateCount()
  }
  setKind(kind)
}

function renderFeeds() {
  const list = $('feed-list')
  list.textContent = ''
  for (const f of page.feeds || []) {
    const li = document.createElement('li')
    const name = document.createElement('span')
    name.className = 'grow ellipsis'
    name.textContent = f.title || f.url
    name.title = f.url
    const btn = document.createElement('button')
    btn.type = 'button'
    btn.className = 'btn small'
    btn.textContent = '订阅到阅读'
    btn.onclick = async () => {
      btn.disabled = true
      btn.textContent = '订阅中…'
      try {
        await api('/api/rss/feeds', { method: 'POST', body: { url: f.url }, cfg })
        btn.textContent = '已订阅'
      } catch (e) {
        if (e.status === 409) btn.textContent = '已订阅'
        else {
          btn.disabled = false
          btn.textContent = '订阅到阅读'
          setError(e.status === 403 ? '令牌没有订阅权限：请在 Dashbord 重新生成扩展令牌' : '订阅失败：' + e.message)
        }
      }
    }
    li.append(name, btn)
    list.append(li)
  }
  show($('feeds'), (page.feeds || []).length > 0)
}

function updateCount() {
  const n = $('note').value.length
  $('note-count').textContent = n && kind !== 'flash' ? `${n}/500` : ''
}

function done(msg) {
  $('save').textContent = msg
  chrome.runtime.sendMessage({ type: 'saved', tabId: tab.id }).catch(() => {})
  setTimeout(() => window.close(), 900)
}

async function submit(allowDup = false) {
  setError('')
  const btn = $('save')
  btn.disabled = true
  const note = $('note').value.trim()
  const tags = parseTags($('tags').value)
  try {
    if (kind === 'flash') {
      if (!page.selection && !note) {
        btn.disabled = false
        return setError('写点什么，或先在页面上选中文字')
      }
      const v = await api('/api/notes/daily/append', {
        method: 'POST',
        body: { ...localStamp(), title: page.title, url: page.url, site: page.site, quote: page.selection || '', note },
        cfg,
      })
      return done(`已追加到 ${v.date} ✓`)
    }
    if (existing && kind === 'page' && !allowDup) {
      await api('/api/collect/items/' + existing.id, { method: 'PATCH', body: { note, tags }, cfg })
      let snapFailed = false
      if ($('snapshot').checked && !existing.has_snapshot) {
        const p = await captureTab(tab.id, true).catch(() => null)
        try {
          await api(`/api/collect/items/${existing.id}/snapshot`, {
            method: 'POST',
            body: { page_html: (p && p.html) || '', extracted_html: (p && p.extracted_html) || '' },
            cfg,
          })
        } catch {
          snapFailed = true
        }
      }
      return done(snapFailed ? '已更新，但正文保存失败' : '已更新 ✓')
    }
    let body
    if (kind === 'text') {
      body = excerptItem(page, page.selection, { note, tags })
    } else {
      const snapshot = $('snapshot').checked
      await setConfig({ snapshot })
      const p = snapshot ? { ...page, ...(await captureTab(tab.id, true)) } : page
      body = pageItem({ ...p, title: $('title').value.trim() || p.title }, { note, tags, snapshot })
    }
    if (allowDup) body.allow_dup = true
    const r = await saveClip(body, cfg)
    if (r.queued) return done('已暂存本机，连接恢复后自动剪藏')
    done(r.existed ? '已在收藏中 ✓' : r.snapshot_error ? '已收藏，但正文保存失败' : '已收藏 ✓')
  } catch (e) {
    btn.disabled = false
    if (duplicateClip(e)) {
      setError('这个链接已经收藏过。')
      const again = document.createElement('a')
      again.href = '#'
      again.className = 'link'
      again.textContent = '仍然新建一条'
      again.onclick = (ev) => {
        ev.preventDefault()
        submit(true)
      }
      $('error').append(' ', again)
      return
    }
    setError((kind === 'flash' ? '追加失败：' : '收藏失败：') + e.message)
  }
}

/** Runs a page feature (content.js) in the tab, then closes the popup. */
async function pageCommand(type) {
  try {
    await ensureInjected(tab.id)
    await chrome.tabs.sendMessage(tab.id, { type })
  } catch (e) {
    return setError('无法在这个页面运行：' + e.message)
  }
  window.close()
}

async function checkToken() {
  try {
    const me = await api('/api/token/self', { cfg })
    scopes = me.scopes || []
    if (me.extension_version && olderVersion(chrome.runtime.getManifest().version, me.extension_version)) {
      const box = $('update')
      box.textContent = `Dashbord 自带更新的扩展（${me.extension_version}）。`
      const a = document.createElement('a')
      a.className = 'link'
      a.textContent = '下载新版'
      a.href = '#'
      a.onclick = async (ev) => {
        ev.preventDefault()
        try {
          await downloadExtensionZip(cfg)
        } catch (e) {
          setError('下载新版扩展失败：' + e.message)
        }
      }
      box.append(a, '，解压覆盖原文件夹后在扩展页点「重新加载」。')
      show(box)
    }
    if (kind === 'flash') setKind('flash')
  } catch {
    /* lookup() reports token problems */
  }
}

const BOOK_URL = /\.(pdf|epub)(?:[?#]|$)/i

/** Whether the tab shows a PDF / EPUB (by URL, else by a HEAD request with the popup's activeTab grant). */
async function looksLikeBook(url) {
  try {
    if (BOOK_URL.test(new URL(url).pathname)) return true
    const r = await fetch(url, { method: 'HEAD', credentials: 'include' })
    return /application\/(pdf|epub\+zip)/i.test(r.headers.get('content-type') || '')
  } catch {
    return false
  }
}

/** 发送到书架: fetch the file in the browser (keeps the user's login), upload it; if the browser
 *  cannot read it, let Dashbord download the link itself. */
async function sendToBooks() {
  const btn = $('to-books')
  btn.disabled = true
  btn.textContent = '发送中…'
  setError('')
  const name = decodeURIComponent(new URL(tab.url).pathname.split('/').pop() || '') || (tab.title || 'book') + '.pdf'
  try {
    let book = null
    try {
      const res = await fetch(tab.url, { credentials: 'include' })
      if (!res.ok) throw new Error('HTTP ' + res.status)
      const blob = await res.blob()
      const fd = new FormData()
      fd.append('file', blob, /\.(pdf|epub)$/i.test(name) ? name : name + (blob.type.includes('epub') ? '.epub' : '.pdf'))
      const up = await fetch(cfg.base + '/api/books/import', { method: 'POST', headers: { Authorization: 'Bearer ' + cfg.token }, body: fd, credentials: 'omit' })
      const data = await up.json().catch(() => null)
      if (!up.ok) throw new ApiError((data && data.error) || 'HTTP ' + up.status, up.status, data)
      const r = data.results && data.results[0]
      if (!r || r.error || !r.book) throw new ApiError((r && r.error) || '导入失败', 400, data)
      book = r.book
    } catch (e) {
      if (e instanceof ApiError) throw e
      const r = await api('/api/books/import-url', { method: 'POST', body: { url: tab.url, name }, cfg })
      book = r.book
    }
    btn.textContent = '已加入书架'
    const a = document.createElement('a')
    a.className = 'link'
    a.href = cfg.base + '/#rss/books/' + book.id
    a.target = '_blank'
    a.textContent = '打开阅读'
    btn.after(a)
  } catch (e) {
    btn.disabled = false
    btn.textContent = '发送到书架'
    setError('发送到书架失败：' + (e.message || e))
  }
}

async function main() {
  cfg = await getConfig()
  $('open-options').onclick = () => chrome.runtime.openOptionsPage()
  if (!cfg.base || !cfg.token) return show($('setup'))
  show($('form'))
  $('open-panel').onclick = (e) => {
    e.preventDefault()
    openPanel(cfg)
  }
  ;[tab] = await chrome.tabs.query({ active: true, currentWindow: true })
  if (!tab || !isWebURL(tab.url)) {
    setError('这个页面不能收藏（只支持 http/https 网页）')
    $('save').disabled = true
    return
  }
  try {
    page = await captureTab(tab.id, false)
  } catch {
    // Pages the extension may not script (web store, PDF viewer…): save the bare link.
    page = { url: tab.url, title: tab.title || '', selection: '', site: new URL(tab.url).hostname, feeds: [], favicon: tab.favIconUrl || '' }
  }
  $('title').value = page.title
  $('site').textContent = page.site || new URL(page.url).hostname
  if (page.favicon) $('favicon').src = page.favicon
  else show($('favicon'), false)
  $('excerpt').textContent = page.selection
  $('snapshot').checked = cfg.snapshot
  if (page.selection) {
    show($('kind-text'))
    show($('highlight'))
    kind = 'text'
  }
  for (const b of $('kind-seg').querySelectorAll('button')) b.onclick = () => setKind(b.dataset.kind)
  $('reader').onclick = () => pageCommand('dbd:reader')
  $('side').onclick = () => {
    // Opened inside the click (user gesture); the popup grant (activeTab) lets the panel read the page.
    chrome.sidePanel.open({ windowId: tab.windowId }).catch(() => {})
    window.close()
  }
  $('highlight').onclick = () => pageCommand('dbd:highlight')
  $('restore').onclick = () => pageCommand('dbd:restore')
  $('to-books').onclick = sendToBooks
  retryClips().then(n => { if (n) setError('本机仍有 ' + n + ' 条待发剪藏，可在扩展设置里查看原因或重试。') }).catch(() => {})
  checkToken().then(async () => {
    if (scopes && !scopes.includes('books:write')) return
    if (await looksLikeBook(tab.url)) show($('to-books'))
  })
  $('note').oninput = updateCount
  $('form').onsubmit = (e) => {
    e.preventDefault()
    submit()
  }
  setKind(kind)
  renderFeeds()
  await loadTags()
  await lookup()
  $('note').focus()
}

main()
