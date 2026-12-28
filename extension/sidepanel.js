// Side panel: AI 伴读 on the open page (text, selection, pictures),
// with one-click 摘抄 / 今日笔记 / 学习卡片; the page's highlights; and picking the page's images.
// 最近访问的页面仅在当前侧栏内存暂存文本会话，关闭即清空，不同步或备份。
// 视频: record time points (with a frame) of the page's video, send it to 视频学习.
import { ApiError, api, apiUpload, ensureInjected, getConfig, imageBlob, isWebURL, localStamp, olderVersion, openPanel, saveImageItem } from './lib.js'

const $ = (id) => document.getElementById(id)
const show = (el, on = true) => (el.hidden = !on)
const MAX_IMAGES = 3
const COLORS = { yellow: '#facc15', green: '#4ade80', blue: '#60a5fa', purple: '#c084fc' }

let cfg
let scopes = []
let tab = null // the active tab
let page = null // { title, url, site, content, selection } of tab
let pageError = ''
let thread = [] // [{ role, content, images, shown: { q, selection, thumbs } }]
let threadURL = ''
let pageVersion = 0
const conversations = new Map()
let attachments = [] // [{ media_type, base64_data, preview }]
let selection = ''
let busy = null // AbortController of the running answer
let images = []
let picked = new Set()
const emptyBox = $('chat-empty')

const can = (scope) => scopes.includes(scope)

function toast(msg, err) {
  const t = $('toast')
  t.textContent = msg
  t.className = 'toast' + (err ? ' err' : '')
  show(t)
  clearTimeout(toast.t)
  toast.t = setTimeout(() => show(t, false), 2600)
}

function el(tag, attrs = {}, ...kids) {
  const n = document.createElement(tag)
  for (const [k, v] of Object.entries(attrs)) {
    if (k === 'class') n.className = v
    else if (k.startsWith('on')) n.addEventListener(k.slice(2), v)
    else if (v !== undefined && v !== null && v !== false) n.setAttribute(k, v === true ? '' : v)
  }
  for (const k of kids) if (k !== null && k !== undefined && k !== false) n.append(k)
  return n
}

// ---------------------------------------------------------------- tiny Markdown (answers only)

const esc = (s) => s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;')

function inline(s) {
  const codes = []
  s = esc(s).replace(/`([^`]+)`/g, (_, c) => `\u0000${codes.push(c) - 1}\u0000`)
  s = s
    .replace(/\*\*([^*]+)\*\*/g, '<strong>$1</strong>')
    .replace(/(^|[^*])\*([^*\s][^*]*)\*/g, '$1<em>$2</em>')
    .replace(/\[([^\]]+)\]\((https?:\/\/[^\s)]+)\)/g, '<a href="$2" target="_blank" rel="noopener">$1</a>')
  return s.replace(/\u0000(\d+)\u0000/g, (_, i) => `<code>${codes[i]}</code>`)
}

function markdown(src) {
  const out = []
  const lines = src.replace(/\r/g, '').split('\n')
  for (let i = 0; i < lines.length; ) {
    const line = lines[i]
    if (/^```/.test(line)) {
      const buf = []
      for (i++; i < lines.length && !/^```/.test(lines[i]); i++) buf.push(lines[i])
      i++
      out.push(`<pre><code>${esc(buf.join('\n'))}</code></pre>`)
      continue
    }
    const h = line.match(/^(#{1,6})\s+(.*)$/)
    if (h) {
      out.push(`<h${Math.min(h[1].length + 1, 4)}>${inline(h[2])}</h${Math.min(h[1].length + 1, 4)}>`)
      i++
      continue
    }
    if (/^\s*\|.*\|\s*$/.test(line) && i + 1 < lines.length && /^\s*\|[\s:|-]+\|\s*$/.test(lines[i + 1])) {
      const cells = (l) => l.trim().replace(/^\||\|$/g, '').split('|').map((c) => inline(c.trim()))
      let t = '<table><tr>' + cells(line).map((c) => `<th>${c}</th>`).join('') + '</tr>'
      for (i += 2; i < lines.length && /^\s*\|.*\|\s*$/.test(lines[i]); i++) t += '<tr>' + cells(lines[i]).map((c) => `<td>${c}</td>`).join('') + '</tr>'
      out.push(t + '</table>')
      continue
    }
    if (/^\s*([-*+]|\d+[.)])\s+/.test(line)) {
      const ordered = /^\s*\d/.test(line)
      const items = []
      for (; i < lines.length && /^\s*([-*+]|\d+[.)])\s+/.test(lines[i]); i++) items.push(`<li>${inline(lines[i].replace(/^\s*([-*+]|\d+[.)])\s+/, ''))}</li>`)
      out.push(ordered ? `<ol>${items.join('')}</ol>` : `<ul>${items.join('')}</ul>`)
      continue
    }
    if (/^>\s?/.test(line)) {
      const buf = []
      for (; i < lines.length && /^>\s?/.test(lines[i]); i++) buf.push(inline(lines[i].replace(/^>\s?/, '')))
      out.push(`<blockquote>${buf.join('<br>')}</blockquote>`)
      continue
    }
    if (!line.trim()) {
      i++
      continue
    }
    const buf = []
    for (; i < lines.length && lines[i].trim() && !/^(```|#{1,6}\s|>|\s*([-*+]|\d+[.)])\s)/.test(lines[i]); i++) buf.push(inline(lines[i]))
    out.push(`<p>${buf.join('<br>')}</p>`)
  }
  return out.join('')
}

// ---------------------------------------------------------------- the page

async function activeTab() {
  const [t] = await chrome.tabs.query({ active: true, currentWindow: true })
  return t || null
}

/* 加载活动标签页，无参数，返回异步完成信号。较早的读取结果不允许覆盖新页，权限错误就地提示。 */
async function loadPage() {
  const version = ++pageVersion
  const current = await activeTab()
  if (version !== pageVersion) return
  tab = current
  show($('recall'), false)
  if (tab?.url) switchConversation(tab.url)
  page = null
  pageError = ''
  $('page-title').textContent = (tab && tab.title) || '—'
  $('page-site').textContent = ''
  $('favicon').src = (tab && tab.favIconUrl) || 'icons/icon-16.png'
  if (!tab || (tab.url && !isWebURL(tab.url))) {
    pageError = '这个页面不能使用伴读（只支持 http/https 网页）。'
  } else {
    try {
      await ensureInjected(tab.id)
      if (version !== pageVersion) return
      const context = await chrome.tabs.sendMessage(tab.id, { type: 'dbd:context' })
      if (version !== pageVersion) return
      page = context
      if (!page) throw new Error('页面没有响应')
      $('page-title').textContent = page.title || tab.title || ''
      $('page-site').textContent = page.site || ''
    } catch {
      if (version !== pageVersion) return
      pageError = '没有读取这个页面的权限：在页面上点一下扩展图标或右键「问 AI（伴读侧边栏）」，再点 ↻；开启扩展设置里的「页内常驻功能」后切换标签页会自动读取。'
    }
  }
  const box = $('page-error')
  box.textContent = pageError
  show(box, !!pageError)
  const url = page ? page.url : (tab && tab.url) || ''
  switchConversation(url)
  if (page && page.selection && !selection) setSelection(page.selection)
  loadMarks()
  if (!$('tab-images').hidden) loadImages()
  if (!$('tab-video').hidden) {
    pollVideo()
    loadVideoMarks()
  }
}

/** 读取页面快照。requireLive 为布尔值，提问时必须拿到新快照。返回页面或空值，切页或失去访问权限时停止外发。 */
async function freshContext(requireLive = false) {
  const version = pageVersion
  if (!tab) return null
  try {
    await ensureInjected(tab.id)
    const p = await chrome.tabs.sendMessage(tab.id, { type: 'dbd:context' })
    if (version !== pageVersion || (requireLive && !p?.url)) return null
    if (p) { switchConversation(p.url); page = p }
  } catch {
    if (requireLive) return null
  }
  return version === pageVersion ? page : null
}

// ---------------------------------------------------------------- conversation

/**
 * 按完整地址 url（字符串）切换伴读历史，无返回值。仅保留最近十页各六轮文本及草稿，图片不跨页复用。
 * 使用文本节点恢复提问，回答仍走已有的安全渲染器，缺失的历史按空会话处理。
 */
function switchConversation(url) {
  if (url === threadURL) return
  const draft = $('q').value
  if (threadURL && (thread.length || draft)) {
    conversations.set(threadURL, {
      draft,
      messages: thread.slice(-12).map(({ role, content }) => ({ role, content })),
    })
    if (conversations.size > 10) conversations.delete(conversations.keys().next().value)
  }
  resetThread()
  setSelection('')
  attachments = []
  renderAttachments()
  threadURL = url
  const saved = conversations.get(url)
  thread = saved?.messages || []
  $('q').value = saved?.draft || ''
  conversations.delete(url)
  for (const msg of thread) {
    show(emptyBox, false)
    if (msg.role === 'user') $('thread').append(el('div', { class: 'msg user' }, el('div', { class: 'bubble' }, msg.content)))
    else {
      const md = el('div', { class: 'md' })
      md.innerHTML = markdown(msg.content)
      $('thread').append(el('div', { class: 'msg ai' }, md))
    }
  }
}

/** 清空当前会话，note 为可选提示文字。无返回值，取消中的请求由发送端负责收尾。 */
function resetThread(note) {
  if (busy) busy.abort()
  thread = []
  const box = $('thread')
  box.replaceChildren(emptyBox)
  show(emptyBox, true)
  if (note) box.prepend(el('div', { class: 'muted', style: 'margin-bottom:8px' }, note))
}
function setSelection(text) {
  selection = (text || '').trim().slice(0, 8000)
  $('sel-text').textContent = selection
  show($('sel-box'), !!selection)
}

function renderAttachments() {
  const box = $('attach')
  box.replaceChildren(
    ...attachments.map((a, i) =>
      el(
        'div',
        { class: 'att' },
        el('img', { src: a.preview, alt: '' }),
        el('button', { type: 'button', class: 'x', title: '移除', onclick: () => (attachments.splice(i, 1), renderAttachments()) }, '×'),
      ),
    ),
  )
  show(box, attachments.length > 0)
}

/** Scales an image to ≤ 1568 px on the long side and ≤ 2 MB, as base64 JPEG (PNG kept when small). */
async function compressImage(blob) {
  const bmp = await createImageBitmap(blob)
  const scale = Math.min(1, 1568 / Math.max(bmp.width, bmp.height))
  const w = Math.max(1, Math.round(bmp.width * scale))
  const h = Math.max(1, Math.round(bmp.height * scale))
  let out
  if (scale === 1 && /^image\/(png|jpeg|webp|gif)$/.test(blob.type) && blob.size <= 1.5 * 1024 * 1024) {
    out = blob
  } else {
    const c = new OffscreenCanvas(w, h)
    const g = c.getContext('2d')
    g.fillStyle = '#fff'
    g.fillRect(0, 0, w, h)
    g.drawImage(bmp, 0, 0, w, h)
    for (const q of [0.88, 0.75, 0.6, 0.45]) {
      out = await c.convertToBlob({ type: 'image/jpeg', quality: q })
      if (out.size <= 2 * 1024 * 1024) break
    }
  }
  bmp.close()
  if (out.size > 2 * 1024 * 1024) throw new Error('图片压缩后仍超过 2 MB')
  const dataURL = await new Promise((resolve, reject) => {
    const fr = new FileReader()
    fr.onload = () => resolve(fr.result)
    fr.onerror = () => reject(fr.error)
    fr.readAsDataURL(out)
  })
  return { media_type: out.type, data: String(dataURL).split(',')[1], preview: dataURL }
}

/** 添加待发送图片。blobOrSrc 为图片 Blob 或网址，返回异步完成信号，切页后丢弃旧结果，读取错误在原页提示。 */
async function attachImage(blobOrSrc) {
  const owner = attachments
  if (attachments.length >= MAX_IMAGES) return toast(`一次最多附 ${MAX_IMAGES} 张图片`, true)
  try {
    const blob = typeof blobOrSrc === 'string' ? await imageBlob(tab && tab.id, blobOrSrc) : blobOrSrc
    const image = await compressImage(blob)
    // 切页、发送或清空会更换附件数组。即使切回同一网址，旧压缩任务也不能把图片插进新问题。
    if (owner !== attachments || owner.length >= MAX_IMAGES) return
    owner.push(image)
    renderAttachments()
    switchTab('chat')
  } catch (e) {
    if (owner === attachments) toast('附图失败：' + e.message, true)
  }
}

function threadImages() {
  return thread.reduce((n, m) => n + (m.images ? m.images.length : 0), 0)
}

/** 发送用户问题 q（字符串），返回异步完成信号。读取失败、切页或请求异常时在侧栏提示。 */
async function ask(q) {
  q = (q || '').trim()
  if (!q || busy) return
  if (!can('ai:companion')) return toast('令牌没有「AI 伴读」权限：在面板「接入令牌」里重新生成扩展令牌', true)
  if (threadImages() + attachments.length > MAX_IMAGES) return toast(`一次对话最多附 ${MAX_IMAGES} 张图片，点「新对话」后再附图`, true)
  // SPA 地址可能先于浏览器的路由通知改变。问题属于按下发送键时的页面，不能与另一页的正文一起提交。
  const requestedURL = threadURL
  const p = await freshContext(true)
  if (!p) return toast(pageError || '读不到当前页面', true)
  if (requestedURL !== p.url) return toast('页面已切换，请确认当前页面后重新提问', true)
  if (busy) return
  switchConversation(p.url)
  show(emptyBox, false)

  const sel = selection
  const imgs = attachments.map(({ media_type, data }) => ({ media_type, data }))
  const thumbs = attachments.map((a) => a.preview)
  // History keeps the selected passage inside the question so later turns still know about it.
  const content = sel ? `我选中了资料里的这段话：\n<selection>\n${sel}\n</selection>\n\n${q}` : q
  const userMsg = { role: 'user', content, images: imgs }
  const box = $('thread')
  box.append(
    el(
      'div',
      { class: 'msg user' },
      sel ? el('div', { class: 'quote' }, sel) : null,
      thumbs.length ? el('div', { class: 'thumbs' }, ...thumbs.map((src) => el('img', { src, alt: '' }))) : null,
      el('div', { class: 'bubble' }, q),
    ),
  )
  const md = el('div', { class: 'md' }, el('span', { class: 'muted' }, '思考中…'))
  const answerBox = el('div', { class: 'msg ai' }, md)
  box.append(answerBox)
  box.scrollTop = box.scrollHeight

  $('q').value = ''
  setSelection('')
  attachments = []
  renderAttachments()

  const msgs = [...thread.map(({ role, content, images }) => ({ role, content, ...(images && images.length ? { images } : {}) })), { role: 'user', content, ...(imgs.length ? { images: imgs } : {}) }]
  const currentThread = thread
  busy = new AbortController()
  $('send').textContent = '停止'
  let text = ''
  let failed = ''
  try {
    const res = await fetch(cfg.base + '/api/collect/ai/chat', {
      method: 'POST',
      headers: { Authorization: 'Bearer ' + cfg.token, 'Content-Type': 'application/json' },
      body: JSON.stringify({ page: { title: p.title, url: p.url, site: p.site, content: p.content }, messages: msgs }),
      credentials: 'omit',
      signal: busy.signal,
    })
    if (!res.ok) {
      let data = null
      try {
        data = await res.json()
      } catch {
        /* empty */
      }
      throw new ApiError((data && data.error) || 'HTTP ' + res.status, res.status)
    }
    const reader = res.body.getReader()
    const dec = new TextDecoder()
    let buf = ''
    for (;;) {
      const { value, done } = await reader.read()
      if (done) break
      buf += dec.decode(value, { stream: true })
      let i
      while ((i = buf.indexOf('\n\n')) >= 0) {
        const chunk = buf.slice(0, i)
        buf = buf.slice(i + 2)
        const line = chunk.split('\n').find((l) => l.startsWith('data: '))
        if (!line) continue
        const ev = JSON.parse(line.slice(6))
        if (ev.delta) {
          text += ev.delta
          md.innerHTML = markdown(text)
          if (box.scrollHeight - box.scrollTop - box.clientHeight < 120) box.scrollTop = box.scrollHeight
        }
        if (ev.error) failed = ev.error
      }
    }
  } catch (e) {
    if (e.name !== 'AbortError') failed = e.status === 403 ? '令牌没有「AI 伴读」权限' : e.message
  } finally {
    busy = null
    $('send').textContent = '发送'
  }
  if (thread !== currentThread) return
  if (failed) answerBox.append(el('div', { class: 'err' }, failed))
  if (!text.trim()) {
    if (!failed) md.replaceChildren(el('span', { class: 'muted' }, '（已停止）'))
    else md.remove()
    return
  }
  thread.push(userMsg, { role: 'assistant', content: text })
  answerBox.append(answerActions({ q, sel, answer: text, page: p }, answerBox))
}

// ---------------------------------------------------------------- turning answers into knowledge

function actionButton(label, scope, why, fn) {
  const ok = !scope || can(scope)
  const b = el('button', { type: 'button', title: ok ? '' : why }, label)
  b.disabled = !ok
  b.onclick = async () => {
    b.disabled = true
    try {
      await fn(b)
    } catch (e) {
      toast(e.message, true)
      b.disabled = false
    }
  }
  return b
}

function answerActions(a, answerBox) {
  return el(
    'div',
    { class: 'actions' },
    actionButton('复制', '', '', async (b) => {
      await navigator.clipboard.writeText(a.answer)
      toast('已复制')
      b.disabled = false
    }),
    actionButton('存为摘抄', 'collect:write', '令牌没有「写入收藏」权限', async (b) => {
      await api('/api/collect/items', {
        method: 'POST',
        cfg,
        body: {
          kind: 'text',
          url: a.page.url,
          title: a.q.slice(0, 120),
          content: a.answer,
          note: (a.sel ? '针对：' + a.sel.slice(0, 200) + '\n' : '') + 'AI 伴读：' + a.q,
          source: 'extension',
          source_label: a.page.title || a.page.site,
          meta: { site: a.page.site, ai: true },
        },
      })
      b.textContent = '已存为摘抄'
      chrome.runtime.sendMessage({ type: 'saved', tabId: tab && tab.id }).catch(() => {})
      loadMarks()
    }),
    actionButton('追加今日笔记', 'notes:append', '令牌没有「追加笔记」权限', async (b) => {
      const st = localStamp()
      const r = await api('/api/notes/daily/append', {
        method: 'POST',
        cfg,
        body: { ...st, title: a.page.title, url: a.page.url, site: a.page.site, quote: a.sel || '', note: `**问：**${a.q}\n\n${a.answer}` },
      })
      b.textContent = '已追加'
      toast(`已追加到「${r.folder_title || '每日笔记'} › ${r.date || st.date}」`)
    }),
    actionButton('生成学习卡片', 'practice:write', '令牌没有「生成学习卡片」权限', async (b) => {
      b.textContent = '生成中…'
      try {
        await cardsBox(a, answerBox)
      } finally {
        b.textContent = '生成学习卡片'
      }
    }),
  )
}

async function cardsBox(a, answerBox) {
  const [gen, decks] = await Promise.all([
    api('/api/practice/cards/generate', {
      method: 'POST',
      cfg,
      body: { title: a.page.title || a.q, text: `问题：${a.q}\n\n${a.sel ? '原文：' + a.sel + '\n\n' : ''}解答：\n${a.answer}`, source_kind: 'collect', source_url: a.page.url, max_cards: 4 },
    }),
    api('/api/practice/decks', { cfg }).catch(() => ({ items: [] })),
  ])
  const cands = gen.candidates || []
  if (!cands.length) throw new Error('没有生成卡片')
  const checks = []
  const rows = cands.map((c) => {
    const cb = el('input', { type: 'checkbox', checked: true })
    checks.push(cb)
    return el('label', { class: 'card-row' }, cb, el('div', {}, el('div', { class: 'front' }, c.front), el('div', { class: 'back' }, c.back || '')))
  })
  const deck = el('select', {}, ...(decks.items || []).map((d) => el('option', { value: d.id }, d.name)))
  if (!deck.options.length) deck.append(el('option', { value: 'default' }, '默认卡组'))
  const save = el('button', { type: 'button', class: 'btn small primary' }, '加入复习')
  const box = el('div', { class: 'cards' }, ...rows, el('div', { class: 'row' }, deck, save))
  save.onclick = async () => {
    save.disabled = true
    let n = 0
    try {
      for (let i = 0; i < cands.length; i++) {
        if (!checks[i].checked) continue
        const c = cands[i]
        await api('/api/practice/cards', {
          method: 'POST',
          cfg,
          body: { deck_id: deck.value, kind: c.kind, front: c.front, back: c.back, tags: c.tags || [], source_kind: 'collect', source_url: a.page.url, status: 'active' },
        })
        n++
      }
      box.replaceChildren(el('div', { class: 'muted' }, `已加入 ${n} 张卡片到复习队列`))
    } catch (e) {
      toast('保存卡片失败：' + e.message, true)
      save.disabled = false
    }
  }
  answerBox.append(box)
}

// ---------------------------------------------------------------- highlights on this page

/** 读取当前 URL 的收藏与关联计数。无参数，返回异步完成信号，展示读取错误并忽略过期响应。 */
async function loadMarks() {
  const version = pageVersion
  const list = $('marks')
  const url = page ? page.url : tab && tab.url
  if (!url || !isWebURL(url)) {
    list.replaceChildren(el('div', { class: 'muted' }, '这个页面没有划线。'))
    $('marks-count').textContent = ''
    show($('synthesize'), false)
    return
  }
  let items = []
  try {
    const result = await api('/api/collect/lookup?recall=1&url=' + encodeURIComponent(url), { cfg })
    if (version !== pageVersion) return
    const all = result.items || []
    const recall = $('recall')
    show(recall, all.length > 0)
    if (all.length) {
      const target = all.find(it => it.kind === 'link') || all[0]
      recall.textContent = '本页有 ' + all.length + ' 条收藏' + (result.linked_notes ? ' · ' + result.linked_notes + ' 条笔记关联' : '') + ' · 查看收藏 ↗'
      recall.onclick = () => openPanel(cfg, 'collect/item/' + encodeURIComponent(target.id))
    }
    items = all.filter(it => it.kind === 'text')
  } catch (e) {
    if (version !== pageVersion) return
    list.replaceChildren(el('div', { class: 'muted' }, '读取划线失败：' + e.message))
    return
  }
  items.sort((a, b) => String(a.created_at).localeCompare(String(b.created_at)))
  $('marks-count').textContent = items.length ? `(${items.length})` : ''
  show($('synthesize'), items.length > 0 && can('notes:append'))
  if (!items.length) {
    list.replaceChildren(el('div', { class: 'muted' }, '本页还没有划线或摘抄。选中文字后用浮条或右键「划线」。'))
    return
  }
  list.replaceChildren(
    ...items.map((it) => {
      const hl = (it.meta && it.meta.highlight) || null
      const del = el('button', { type: 'button', class: 'del', title: '删除' }, '×')
      const row = el(
        'div',
        { class: 'mark-item', title: hl ? '在页面中定位' : '' },
        del,
        el('div', { class: 'text' }, el('span', { class: 'dot', style: `background:${hl ? COLORS[hl.color] || COLORS.yellow : 'var(--line)'}` }), el('div', {}, it.content.slice(0, 400))),
        it.note ? el('div', { class: 'note' }, it.note) : null,
      )
      row.onclick = async () => {
        if (it.meta && it.meta.video && tab) {
          const r = await chrome.tabs.sendMessage(tab.id, { type: 'dbd:video-seek', t: it.meta.video.timestamp_s }).catch(() => null)
          if (!r || !r.ok) toast('没有找到视频', true)
          return
        }
        if (!hl || !tab) return
        const r = await chrome.tabs.sendMessage(tab.id, { type: 'dbd:scroll-to', id: it.id }).catch(() => null)
        if (!r || !r.ok) toast('没能在页面中找到这处划线（页面内容可能变了）', true)
      }
      del.onclick = async (e) => {
        e.stopPropagation()
        if (!confirm('删除这处划线 / 摘抄？')) return
        try {
          await api('/api/collect/items/' + encodeURIComponent(it.id), { method: 'DELETE', cfg })
          if (tab) chrome.tabs.sendMessage(tab.id, { type: 'dbd:unwrap', id: it.id }).catch(() => {})
          loadMarks()
        } catch (err) {
          toast('删除失败：' + err.message, true)
        }
      }
      return row
    }),
  )
}

async function synthesize() {
  const url = page ? page.url : tab && tab.url
  try {
    const r = await api('/api/collect/synthesize-note', { method: 'POST', cfg, body: { url } })
    toast(`已汇总 ${r.count} 处划线为读书笔记`)
    if (r.note && confirm('读书笔记已生成，现在去面板里查看？')) openPanel(cfg, 'notes/' + r.note.id)
  } catch (e) {
    toast('汇总失败：' + e.message, true)
  }
}

// ---------------------------------------------------------------- images on this page

async function loadImages() {
  const grid = $('images')
  images = []
  picked = new Set()
  if (!tab || pageError) {
    grid.replaceChildren(el('div', { class: 'muted' }, pageError || '没有页面'))
    updatePicked()
    return
  }
  try {
    images = (await chrome.tabs.sendMessage(tab.id, { type: 'dbd:images' })) || []
  } catch {
    images = []
  }
  if (!images.length) {
    grid.replaceChildren(el('div', { class: 'muted', style: 'grid-column:1/-1' }, '本页没有不小于 200×200 的图片。'))
    updatePicked()
    return
  }
  grid.replaceChildren(
    ...images.map((im, i) => {
      const cb = el('input', { type: 'checkbox' })
      const lab = el('label', { title: im.alt || im.src }, el('img', { src: im.src, alt: im.alt, loading: 'lazy', referrerpolicy: 'no-referrer' }), cb, el('span', { class: 'dim' }, `${im.w}×${im.h}`))
      cb.onchange = () => {
        cb.checked ? picked.add(i) : picked.delete(i)
        lab.classList.toggle('on', cb.checked)
        updatePicked()
      }
      return lab
    }),
  )
  updatePicked()
}

function updatePicked() {
  $('img-count').textContent = images.length ? `已选 ${picked.size} / ${images.length}` : ''
  $('img-all').checked = images.length > 0 && picked.size === images.length
  for (const id of ['img-collect', 'img-assets', 'img-attach']) $(id).disabled = picked.size === 0
}

async function saveImages(toAssets) {
  const list = [...picked].map((i) => images[i])
  let ok = 0
  let firstErr = ''
  for (const im of list) {
    try {
      const r = await saveImageItem(tab, im.src, toAssets)
      if (r.assetsError && !firstErr) firstErr = r.assetsError
      ok++
    } catch (e) {
      if (!firstErr) firstErr = e.message
    }
  }
  chrome.runtime.sendMessage({ type: 'saved', tabId: tab && tab.id }).catch(() => {})
  toast(`${toAssets ? '转存' : '收藏'}了 ${ok} / ${list.length} 张${firstErr ? '；' + firstErr : ''}`, ok < list.length || !!firstErr)
}

// ---------------------------------------------------------------- video on the page

let video = null // { found, t, duration, paused, platform, id } of the page's main video
let videoTimer = 0
let subs = null // { key, lang, segments, error } for the video in subsKey()
let subsLoading = false
let subCur = -1
let subUserScrollAt = 0
const SUB_SHOW = 400
const AUDIO_URL = /\.(mp3|m4a|aac|ogg|oga|opus|wav|flac|weba)(\?|$)/i

function fmtTime(sec) {
  sec = Math.max(0, Math.floor(sec || 0))
  const h = Math.floor(sec / 3600)
  const m = Math.floor((sec % 3600) / 60)
  const p = (n) => String(n).padStart(2, '0')
  return (h ? h + ':' + p(m) : p(m)) + ':' + p(sec % 60)
}

/** The page URL that opens the video at t (YouTube / B 站 understand ?t=). */
function timeURL(url, t, platform) {
  try {
    const u = new URL(url)
    if (platform === 'youtube') u.searchParams.set('t', Math.floor(t) + 's')
    else if (platform === 'bilibili') u.searchParams.set('t', String(Math.floor(t)))
    else return url
    return u.toString()
  } catch {
    return url
  }
}

async function pollVideo() {
  if (!tab || pageError) {
    video = null
  } else {
    try {
      await ensureInjected(tab.id)
      video = await chrome.tabs.sendMessage(tab.id, { type: 'dbd:video' })
    } catch {
      video = null
    }
  }
  const found = !!(video && video.found)
  show($('video-none'), !found)
  show($('video-box'), found)
  if (found) {
    $('video-time').textContent = fmtTime(video.t)
    $('video-dur').textContent = video.duration ? '/ ' + fmtTime(video.duration) + (video.paused ? ' · 已暂停' : '') : ''
    if (!subs || subs.key !== subsKey()) loadSubs()
    else markCurrentSub()
  }
  const url = (page && page.url) || (tab && tab.url) || ''
  // Any page with a video: YouTube / B 站 directly, other sites through yt-dlp on the server.
  show($('video-study-box'), !!((video && video.found) || AUDIO_URL.test(url)) && can('rss:subscribe'))
}

function startVideoPolling(on) {
  clearInterval(videoTimer)
  videoTimer = 0
  if (on) {
    pollVideo()
    videoTimer = setInterval(pollVideo, 1000)
  }
}

/** Uploads the current frame; null (with a toast) when the page does not allow it. */
async function captureFrame() {
  const r = await chrome.tabs.sendMessage(tab.id, { type: 'dbd:video-frame' }).catch(() => null)
  if (!r || r.error) {
    toast((r && r.error) || '截取画面失败', true)
    return null
  }
  const blob = await (await fetch(r.dataURL)).blob()
  const ext = blob.type === 'image/webp' ? 'webp' : 'jpg'
  const up = await apiUpload(blob, `frame-${fmtTime(r.t).replace(/:/g, '')}.${ext}`, { cfg })
  return up.blob.sha256
}

async function recordPoint() {
  if (!can('collect:write')) return toast('令牌没有「写入收藏」权限', true)
  await pollVideo()
  if (!video || !video.found) return toast('没有找到视频', true)
  const btn = $('video-mark')
  btn.disabled = true
  try {
    const t = video.t
    const p = (await freshContext()) || { url: tab.url, title: tab.title, site: '' }
    const note = $('video-note').value.trim()
    const sha = $('video-frame').checked ? await captureFrame() : null
    await api('/api/collect/items', {
      method: 'POST',
      cfg,
      body: {
        kind: 'text',
        url: p.url,
        title: `[${fmtTime(t)}] ${p.title || ''}`.slice(0, 200),
        content: `[${fmtTime(t)}] ${note || p.title || '视频时间点'}`,
        source: 'extension',
        source_label: p.title || p.site,
        file_sha256: sha || undefined,
        meta: { site: p.site, video: { timestamp_s: Math.round(t * 10) / 10, url: timeURL(p.url, t, video.platform), platform: video.platform || '', frame_sha256: sha || '' } },
      },
    })
    $('video-note').value = ''
    toast(sha ? '已记录时间点和画面' : '已记录时间点')
    chrome.runtime.sendMessage({ type: 'saved', tabId: tab.id }).catch(() => {})
    loadVideoMarks()
  } catch (e) {
    toast('记录失败：' + e.message, true)
  } finally {
    btn.disabled = false
  }
}

async function videoDaily() {
  if (!can('notes:append')) return toast('令牌没有「追加笔记」权限', true)
  await pollVideo()
  if (!video || !video.found) return toast('没有找到视频', true)
  const p = (await freshContext()) || { url: tab.url, title: tab.title, site: '' }
  const t = video.t
  const st = localStamp()
  try {
    const r = await api('/api/notes/daily/append', {
      method: 'POST',
      cfg,
      body: { ...st, title: p.title, url: p.url, site: p.site, quote: '', note: `[${fmtTime(t)}](${timeURL(p.url, t, video.platform)}) ${$('video-note').value.trim()}`.trim() },
    })
    $('video-note').value = ''
    toast(`已追加到「${r.folder_title || '每日笔记'} › ${r.date || st.date}」`)
  } catch (e) {
    toast('追加失败：' + e.message, true)
  }
}

async function loadVideoMarks() {
  const list = $('video-marks')
  const url = page ? page.url : tab && tab.url
  if (!url || !isWebURL(url) || !can('collect:write')) {
    list.replaceChildren()
    $('video-count').textContent = ''
    return
  }
  let items = []
  try {
    items = ((await api('/api/collect/lookup?url=' + encodeURIComponent(url), { cfg })).items || []).filter((it) => it.kind === 'text' && it.meta && it.meta.video)
  } catch {
    /* shown as empty */
  }
  items.sort((a, b) => (a.meta.video.timestamp_s || 0) - (b.meta.video.timestamp_s || 0))
  $('video-count').textContent = items.length ? `(${items.length})` : ''
  if (!items.length) {
    list.replaceChildren(el('div', { class: 'muted' }, '还没有记录。播放到想记住的地方，点「记录时间点」。'))
    return
  }
  list.replaceChildren(
    ...items.map((it) => {
      const v = it.meta.video
      const row = el(
        'div',
        { class: 'mark-item', title: '跳到这个时间点' },
        el('div', { class: 'text' }, el('span', { class: 'ts' }, fmtTime(v.timestamp_s)), el('div', {}, it.content.replace(/^\[[\d:]+\]\s*/, '').slice(0, 300))),
        v.frame_sha256 ? el('div', { class: 'note' }, '含画面') : null,
      )
      row.onclick = async () => {
        const r = await chrome.tabs.sendMessage(tab.id, { type: 'dbd:video-seek', t: v.timestamp_s }).catch(() => null)
        if (!r || !r.ok) toast('没有找到视频', true)
      }
      return row
    }),
  )
}

// Page subtitles: searched here; clicking a line seeks the page's own player.
function subsKey() {
  if (video && video.platform && video.id) return video.platform + ':' + video.id
  return (page && page.url) || (tab && tab.url) || ''
}

async function loadSubs(force) {
  if (!tab || subsLoading) return
  const key = subsKey()
  if (!force && subs && subs.key === key) return
  subsLoading = true
  $('sub-meta').textContent = '读取中…'
  let r = null
  try {
    await ensureInjected(tab.id)
    r = await chrome.tabs.sendMessage(tab.id, { type: 'dbd:video-subtitles' })
  } catch {
    /* reported below */
  }
  subsLoading = false
  subs = { key, lang: (r && r.lang) || '', segments: (r && r.segments) || [], error: r ? r.error || '' : '读取字幕失败' }
  renderSubs()
}

/** text with every case-insensitive occurrence of q wrapped in <mark>. */
function highlight(text, q) {
  if (!q) return [text]
  const out = []
  const low = text.toLowerCase()
  let i = 0
  for (let j = low.indexOf(q); j >= 0; j = low.indexOf(q, i)) {
    if (j > i) out.push(text.slice(i, j))
    out.push(el('mark', {}, text.slice(j, j + q.length)))
    i = j + q.length
  }
  if (i < text.length) out.push(text.slice(i))
  return out
}

function renderSubs() {
  const list = $('sub-list')
  const meta = $('sub-meta')
  subCur = -1
  if (!subs) {
    list.replaceChildren()
    meta.textContent = ''
    return
  }
  const segs = subs.segments
  if (!segs.length) {
    meta.textContent = ''
    list.replaceChildren(el('div', { class: 'muted' }, subs.error || '页面没有可读的字幕。可以送入视频学习，在面板里语音转写。'))
    return
  }
  const q = $('sub-q').value.trim().toLowerCase()
  const hits = []
  segs.forEach((x, i) => (!q || x.text.toLowerCase().includes(q)) && hits.push(i))
  meta.textContent = q ? `${hits.length} / ${segs.length} 句` : `${segs.length} 句${subs.lang ? ' · ' + subs.lang : ''}`
  const rows = hits.slice(0, SUB_SHOW).map((i) => {
    const row = el('div', { class: 'sub-line', 'data-i': String(i), title: '跳到这里' }, el('span', { class: 'ts' }, fmtTime(segs[i].start)), el('span', {}, ...highlight(segs[i].text, q)))
    row.onclick = async () => {
      const r = await chrome.tabs.sendMessage(tab.id, { type: 'dbd:video-seek', t: segs[i].start }).catch(() => null)
      if (!r || !r.ok) toast('没有找到视频', true)
      else pollVideo()
    }
    return row
  })
  if (q && !hits.length) rows.push(el('div', { class: 'muted' }, '没有找到'))
  if (hits.length > SUB_SHOW) rows.push(el('div', { class: 'muted' }, `还有 ${hits.length - SUB_SHOW} 句，换个更具体的词`))
  list.replaceChildren(...rows)
  markCurrentSub()
}

/** Highlights the line being played; follows it while not searching and not scrolled by hand. */
function markCurrentSub() {
  if (!subs || !subs.segments.length || !video || !video.found || subs.key !== subsKey()) return
  const segs = subs.segments
  let lo = 0
  let hi = segs.length - 1
  let cur = -1
  while (lo <= hi) {
    const mid = (lo + hi) >> 1
    if (segs[mid].start <= video.t + 0.05) {
      cur = mid
      lo = mid + 1
    } else hi = mid - 1
  }
  if (cur === subCur) return
  const list = $('sub-list')
  const old = list.querySelector('.sub-line.cur')
  if (old) old.classList.remove('cur')
  subCur = cur
  const row = cur >= 0 ? list.querySelector(`.sub-line[data-i="${cur}"]`) : null
  if (!row) return
  row.classList.add('cur')
  if (!$('sub-q').value.trim() && !video.paused && Date.now() - subUserScrollAt > 4000) {
    list.scrollTop = Math.max(0, row.offsetTop - list.clientHeight / 3)
  }
}

async function sendToStudy() {
  const btn = $('video-study')
  btn.disabled = true
  const hint = $('video-study-hint')
  try {
    const p = (await freshContext()) || { url: tab.url, title: tab.title }
    if (video && video.found && (!subs || subs.key !== subsKey())) {
      btn.textContent = '读取页面字幕…'
      await loadSubs(true)
    }
    const pageSubs = video && video.found && subs && subs.key === subsKey() ? subs : null
    btn.textContent = '发送中…'
    const body = { url: p.url, title: video && video.found ? '' : p.title || '' }
    if (pageSubs && pageSubs.segments.length) {
      body.subtitles = pageSubs.segments
      body.subtitle_lang = pageSubs.lang || ''
    }
    const r = await api('/api/rss/media/study', { method: 'POST', cfg, body })
    const n = body.subtitles ? body.subtitles.length : 0
    const open = el('button', { type: 'button', class: 'btn small primary' }, '在 Dashbord 打开')
    open.onclick = () => openPanel(cfg, 'rss/all/' + r.article.id)
    hint.replaceChildren(
      el('span', {}, `已送入视频学习${n ? `，带上了页面字幕 ${n} 段` : pageSubs && pageSubs.error ? `（${pageSubs.error}，面板会自己再试）` : '（页面没有可读的字幕，面板会自己再试，也可以在那里语音转写）'}。 `),
      open,
    )
  } catch (e) {
    toast('送入视频学习失败：' + (e.status === 403 ? '令牌没有「订阅 RSS / 视频学习」权限' : e.message), true)
  } finally {
    btn.disabled = false
    btn.textContent = '送入视频学习'
  }
}

// ---------------------------------------------------------------- wiring

function switchTab(name) {
  for (const b of document.querySelectorAll('.tabs button')) b.classList.toggle('on', b.dataset.tab === name)
  for (const t of ['chat', 'marks', 'images', 'video']) show($('tab-' + t), t === name)
  if (name === 'images') loadImages()
  if (name === 'marks') loadMarks()
  startVideoPolling(name === 'video')
  if (name === 'video') loadVideoMarks()
}

/** 读取右键菜单暂存的选区或图片。无参数，异步完成，跨标签页、跨网址或过期时不向当前输入框注入。 */
async function takePending() {
  const { sidePending } = await chrome.storage.session.get('sidePending').catch(() => ({}))
  if (!sidePending || Date.now() - sidePending.at > 60_000) return
  await chrome.storage.session.remove('sidePending').catch(() => {})
  if (sidePending.tabId !== tab?.id || !threadURL || sidePending.url !== threadURL) return
  if (sidePending.selection) setSelection(sidePending.selection)
  if (sidePending.image) attachImage(sidePending.image)
  $('q').focus()
}

async function checkAccess() {
  try {
    const me = await api('/api/token/self', { cfg })
    scopes = me.scopes || []
    if (me.extension_version && olderVersion(chrome.runtime.getManifest().version, me.extension_version)) {
      toast(`Dashbord 自带更新的扩展（${me.extension_version}），可在扩展设置页下载`)
    }
  } catch (e) {
    $('ai-off').textContent = '连不上 Dashbord：' + e.message
    show($('ai-off'))
    return
  }
  show($('img-assets'), can('assets:write'))
  if (!can('ai:companion')) {
    $('ai-off').textContent = '当前令牌没有「AI 伴读」权限。在面板「设置 → 接入令牌 → 浏览器扩展」重新生成令牌并勾选「AI 伴读」，填到扩展设置里。'
    return show($('ai-off'))
  }
  try {
    const st = await api('/api/collect/ai/status', { cfg })
    if (!st.configured) {
      $('ai-off').textContent = '面板还没有配置 AI 模型：在 Dashbord「面板设置 → AI 模型」里填写后再来提问。'
      show($('ai-off'))
    }
  } catch {
    /* reported on ask */
  }
}

async function main() {
  cfg = await getConfig()
  $('open-options').onclick = () => chrome.runtime.openOptionsPage()
  if (!cfg.base || !cfg.token) {
    show($('setup'))
    for (const t of ['chat', 'marks', 'images', 'video']) show($('tab-' + t), false)
    return
  }
  for (const b of document.querySelectorAll('.tabs button')) b.onclick = () => switchTab(b.dataset.tab)
  for (const c of document.querySelectorAll('.chip')) c.onclick = () => ask(c.dataset.q)
  $('refresh').onclick = () => loadPage()
  $('sel-clear').onclick = () => setSelection('')
  $('use-sel').onclick = async () => {
    const p = await freshContext()
    if (p && p.selection) setSelection(p.selection)
    else toast('页面里没有选中文字', true)
  }
  $('pick-img').onclick = () => switchTab('images')
  $('new-chat').onclick = () => resetThread()
  $('ask').onsubmit = (e) => {
    e.preventDefault()
    if (busy) return busy.abort()
    ask($('q').value)
  }
  $('q').onkeydown = (e) => {
    if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) {
      e.preventDefault()
      ask($('q').value)
    }
  }
  $('q').onpaste = (e) => {
    for (const it of e.clipboardData ? e.clipboardData.items : []) {
      if (it.kind === 'file' && /^image\//.test(it.type)) {
        e.preventDefault()
        attachImage(it.getAsFile())
      }
    }
  }
  $('marks-reload').onclick = loadMarks
  $('synthesize').onclick = synthesize
  $('img-all').onchange = (e) => {
    picked = e.target.checked ? new Set(images.map((_, i) => i)) : new Set()
    for (const [i, lab] of [...$('images').querySelectorAll('label')].entries()) {
      lab.classList.toggle('on', picked.has(i))
      lab.querySelector('input').checked = picked.has(i)
    }
    updatePicked()
  }
  $('video-mark').onclick = recordPoint
  $('video-daily').onclick = videoDaily
  $('video-study').onclick = sendToStudy
  $('sub-q').oninput = renderSubs
  $('sub-load').onclick = () => loadSubs(true)
  for (const ev of ['wheel', 'touchmove']) $('sub-list').addEventListener(ev, () => (subUserScrollAt = Date.now()), { passive: true })
  $('video-back').onclick = () => video && tab && chrome.tabs.sendMessage(tab.id, { type: 'dbd:video-seek', t: Math.max(0, video.t - 5) }).then(pollVideo, () => {})
  $('img-collect').onclick = () => saveImages(false)
  $('img-assets').onclick = () => saveImages(true)
  $('img-attach').onclick = async () => {
    for (const i of [...picked].slice(0, MAX_IMAGES - attachments.length)) await attachImage(images[i].src)
  }

  chrome.tabs.onActivated.addListener(() => loadPage())
  chrome.tabs.onUpdated.addListener((id, ch) => {
    if (tab && id === tab.id && (ch.url || ch.status === 'complete')) loadPage()
  })
  chrome.storage.session.onChanged.addListener((ch) => {
    if (ch.sidePending && ch.sidePending.newValue) takePending()
  })

  await checkAccess()
  await loadPage()
  await takePending()
}

main()
