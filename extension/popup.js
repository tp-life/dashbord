import { api, captureTab, excerptItem, getConfig, isWebURL, openPanel, pageItem, setConfig } from './lib.js'

const $ = (id) => document.getElementById(id)
const show = (el, on = true) => (el.hidden = !on)

let cfg
let tab
let page
let kind = 'page' // page | text
let existing = null // an already-collected (non-excerpt) item of this URL
let tagNames = new Map() // id → name

function setError(msg) {
  $('error').textContent = msg || ''
  show($('error'), !!msg)
}

function parseTags(v) {
  return [...new Set(v.split(/[,，\s]+/).map((t) => t.trim()).filter(Boolean))]
}

function setKind(k) {
  kind = k
  for (const b of $('kind-seg').querySelectorAll('button')) b.classList.toggle('on', b.dataset.kind === k)
  const text = k === 'text'
  show($('excerpt'), text)
  show($('snapshot-row'), !text && !(existing && existing.has_snapshot))
  $('title').closest('.field').hidden = text
  renderExisting()
}

function renderExisting() {
  const box = $('existing')
  const editing = existing && kind === 'page'
  show(box, !!editing)
  $('save').textContent = editing ? '更新备注和标签' : kind === 'text' ? '收藏摘抄' : '收藏'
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
  $('note-count').textContent = n ? `${n}/500` : ''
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
    if (existing && kind === 'page' && !allowDup) {
      await api('/api/collect/items/' + existing.id, { method: 'PATCH', body: { note, tags }, cfg })
      if ($('snapshot').checked && !existing.has_snapshot) {
        const p = await captureTab(tab.id, true).catch(() => null)
        await api(`/api/collect/items/${existing.id}/snapshot`, { method: 'POST', body: { page_html: (p && p.html) || '' }, cfg }).catch(() => {})
      }
      return done('已更新 ✓')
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
    const r = await api('/api/collect/items', { method: 'POST', body, cfg })
    done(r.existed ? '已在收藏中 ✓' : '已收藏 ✓')
  } catch (e) {
    btn.disabled = false
    if (e.status === 409) {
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
    setError('收藏失败：' + e.message)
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
    show($('kind-seg'))
    kind = 'text'
  }
  for (const b of $('kind-seg').querySelectorAll('button')) b.onclick = () => setKind(b.dataset.kind)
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
