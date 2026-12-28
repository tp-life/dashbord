// In-page features: highlights with portable anchors and
// their restoration on revisit, the selection pill, triple-press shortcuts, the flash-note card and
// the immersive reader. Classic script, injected on demand (activeTab) or registered for every page
// when the user turns on "页内常驻功能". All UI lives in one shadow root so page CSS cannot reach it.
// API calls go through the service worker (it holds the token; content scripts are bound by the
// page's CORS).
;(() => {
  const D = (globalThis.__dashbord = globalThis.__dashbord || {})
  if (D.contentLoaded) return
  D.contentLoaded = true

  const COLORS = { yellow: 'rgba(250, 204, 21, 0.42)', green: 'rgba(74, 222, 128, 0.38)', blue: 'rgba(96, 165, 250, 0.38)', purple: 'rgba(192, 132, 252, 0.38)' }
  const COLOR_NAMES = { yellow: '黄', green: '绿', blue: '蓝', purple: '紫' }
  const CONTEXT = 32

  let cfg = { alwaysOn: false, selectionBar: true, restoreHighlights: true, tripleKeyEnabled: true, tripleKeys: { reader: 'a', clip: 'q', highlight: 'h', flashNote: 'i' }, disabledHosts: [] }
  const hostDisabled = () => (cfg.disabledHosts || []).some((h) => h && (location.hostname === h || location.hostname.endsWith('.' + h)))

  // ------------------------------------------------------------ messaging

  function api(path, { method = 'GET', body } = {}) {
    return new Promise((resolve, reject) => {
      chrome.runtime.sendMessage({ type: 'dbd:api', path, method, body }, (r) => {
        if (chrome.runtime.lastError) return reject(new Error('扩展已更新，请刷新页面后再试'))
        if (!r || !r.ok) {
          const e = new Error((r && r.error) || '请求失败')
          e.status = r && r.status
          return reject(e)
        }
        resolve(r.data)
      })
    })
  }

  // ------------------------------------------------------------ shadow UI root

  let root = null
  function ui() {
    if (root) return root
    const host = document.createElement('dashbord-ext')
    host.style.cssText = 'all: initial; position: fixed; top: 0; left: 0; width: 0; height: 0; z-index: 2147483647;'
    document.documentElement.append(host)
    root = host.attachShadow({ mode: 'open' })
    const style = document.createElement('style')
    style.textContent = UI_CSS
    root.append(style)
    return root
  }
  const isOurs = (node) => {
    const el = node && (node.nodeType === 1 ? node : node.parentElement)
    return !!(el && el.closest && el.closest('dashbord-ext'))
  }

  function el(tag, attrs = {}, ...kids) {
    const e = document.createElement(tag)
    for (const [k, v] of Object.entries(attrs)) {
      if (k === 'class') e.className = v
      else if (k === 'text') e.textContent = v
      else if (k.startsWith('on')) e.addEventListener(k.slice(2), v)
      else if (v !== false && v != null) e.setAttribute(k, v === true ? '' : v)
    }
    for (const k of kids) if (k != null) e.append(k)
    return e
  }

  let toastTimer = 0
  function toast(msg, isErr) {
    const r = ui()
    r.querySelector('.toast')?.remove()
    const t = el('div', { class: 'toast' + (isErr ? ' err' : ''), text: msg })
    r.append(t)
    clearTimeout(toastTimer)
    toastTimer = setTimeout(() => t.remove(), isErr ? 5000 : 2600)
  }

  // ------------------------------------------------------------ page highlight styles

  function ensurePageStyle() {
    if (document.getElementById('dashbord-hl-style')) return
    const s = document.createElement('style')
    s.id = 'dashbord-hl-style'
    s.textContent =
      Object.entries(COLORS)
        .map(([k, v]) => `mark[data-dashbord-hl][data-color="${k}"]{background:${v}!important;color:inherit!important;}`)
        .join('') + 'mark[data-dashbord-hl]{padding:0!important;border-radius:2px!important;cursor:pointer!important;box-decoration-break:clone;-webkit-box-decoration-break:clone;}'
    ;(document.head || document.documentElement).append(s)
  }

  // ------------------------------------------------------------ text index (whitespace-insensitive)

  const SKIP = new Set(['SCRIPT', 'STYLE', 'NOSCRIPT', 'TEXTAREA', 'INPUT', 'SELECT', 'DASHBORD-EXT'])

  /** Concatenated page text with runs of whitespace collapsed, and a map back to text nodes. */
  function buildIndex(scope) {
    const nodes = []
    let text = ''
    const map = [] // map[i] = [nodeIndex, offsetInNode] for each char of text
    let lastSpace = true
    const walker = document.createTreeWalker(scope, NodeFilter.SHOW_TEXT, {
      acceptNode(n) {
        for (let p = n.parentElement; p && p !== scope; p = p.parentElement) if (SKIP.has(p.tagName)) return NodeFilter.FILTER_REJECT
        return NodeFilter.FILTER_ACCEPT
      },
    })
    for (let n = walker.nextNode(); n; n = walker.nextNode()) {
      const ni = nodes.push(n) - 1
      const v = n.nodeValue
      for (let i = 0; i < v.length; i++) {
        const space = /\s/.test(v[i])
        if (space) {
          if (lastSpace) continue
          text += ' '
        } else text += v[i]
        map.push([ni, i])
        lastSpace = space
      }
    }
    return { text, map, nodes }
  }
  const norm = (s) => String(s || '').replace(/\s+/g, ' ').trim()

  function similarity(a, b) {
    // Common suffix (for prefixes) or prefix (for suffixes) length, normalized.
    if (!a || !b) return 0
    let n = 0
    while (n < a.length && n < b.length && a[n] === b[n]) n++
    return n / Math.max(a.length, b.length)
  }

  /** Finds the range of a highlight anchor in scope, disambiguating repeats with prefix / suffix. */
  function locate(index, h) {
    const exact = norm(h.exact)
    if (!exact) return null
    const hits = []
    for (let i = index.text.indexOf(exact); i >= 0 && hits.length < 50; i = index.text.indexOf(exact, i + 1)) hits.push(i)
    if (!hits.length) return null
    let best = hits[0]
    if (hits.length > 1) {
      const pre = [...norm(h.prefix)].reverse().join('')
      const suf = norm(h.suffix)
      let score = -1
      for (const i of hits) {
        const before = [...index.text.slice(Math.max(0, i - CONTEXT), i).trim()].reverse().join('')
        const after = index.text.slice(i + exact.length, i + exact.length + CONTEXT).trim()
        const s = similarity(pre, before) + similarity(suf, after)
        if (s > score) {
          score = s
          best = i
        }
      }
    }
    const [sn, so] = index.map[best]
    const [en, eo] = index.map[best + exact.length - 1]
    const r = document.createRange()
    r.setStart(index.nodes[sn], so)
    r.setEnd(index.nodes[en], eo + 1)
    return r
  }

  /** Wraps every text node part inside range in <mark data-dashbord-hl>. */
  function wrapRange(range, id, color) {
    ensurePageStyle()
    const scope = range.commonAncestorContainer.nodeType === 1 ? range.commonAncestorContainer : range.commonAncestorContainer.parentNode
    const walker = document.createTreeWalker(scope, NodeFilter.SHOW_TEXT)
    const parts = []
    for (let n = walker.currentNode.nodeType === 3 ? walker.currentNode : walker.nextNode(); n; n = walker.nextNode()) {
      if (!range.intersectsNode(n) || !n.nodeValue.trim()) continue
      parts.push(n)
    }
    if (scope.nodeType === 3 && !parts.includes(scope)) parts.push(scope)
    const marks = []
    for (let n of parts) {
      let start = n === range.startContainer ? range.startOffset : 0
      let end = n === range.endContainer ? range.endOffset : n.nodeValue.length
      if (start >= end) continue
      if (end < n.nodeValue.length) n.splitText(end)
      if (start > 0) n = n.splitText(start)
      const m = document.createElement('mark')
      m.dataset.dashbordHl = id
      m.dataset.color = color || 'yellow'
      n.parentNode.insertBefore(m, n)
      m.append(n)
      marks.push(m)
    }
    return marks
  }

  function unwrap(id) {
    for (const m of document.querySelectorAll(`mark[data-dashbord-hl="${CSS.escape(id)}"]`)) {
      const p = m.parentNode
      while (m.firstChild) p.insertBefore(m.firstChild, m)
      m.remove()
      p.normalize()
    }
  }

  // ------------------------------------------------------------ selection anchors

  function currentSelection() {
    const sel = readerRoot && readerRoot.getSelection ? readerRoot.getSelection() : null
    if (sel && sel.rangeCount && String(sel).trim()) return sel
    const s = window.getSelection()
    return s && s.rangeCount && String(s).trim() ? s : null
  }

  function anchorOf(range) {
    const exact = String(range).trim().slice(0, 2000)
    const scope = range.startContainer.getRootNode() instanceof ShadowRoot ? range.startContainer.getRootNode() : document.body
    const pre = document.createRange()
    pre.selectNodeContents(scope)
    pre.setEnd(range.startContainer, range.startOffset)
    const post = document.createRange()
    post.selectNodeContents(scope)
    post.setStart(range.endContainer, range.endOffset)
    return { exact, prefix: norm(String(pre).slice(-CONTEXT * 3)).slice(-CONTEXT), suffix: norm(String(post).slice(0, CONTEXT * 3)).slice(0, CONTEXT) }
  }

  /** The selection as sanitized-later HTML (links absolute), like the popup's capture. */
  function selectionHTML(range) {
    const box = document.createElement('div')
    box.append(range.cloneContents())
    const safeAbs = (v) => {
      if (!v) return ''
      try {
        return new URL(v, location.href).href
      } catch {
        return v
      }
    }
    for (const n of box.querySelectorAll('[href]')) n.setAttribute('href', safeAbs(n.getAttribute('href')))
    for (const n of box.querySelectorAll('img')) n.setAttribute('src', safeAbs(n.currentSrc || n.getAttribute('data-src') || n.getAttribute('src') || ''))
    for (const n of box.querySelectorAll('script,style,noscript,button,svg,mark[data-dashbord-hl]')) {
      if (n.tagName === 'MARK') n.replaceWith(...n.childNodes)
      else n.remove()
    }
    return box.innerHTML.length <= 400000 ? box.innerHTML : ''
  }

  const pageTitle = () => (document.querySelector('meta[property="og:title"]')?.getAttribute('content') || document.title || '').trim()
  const pageSite = () => (document.querySelector('meta[property="og:site_name"]')?.getAttribute('content') || location.hostname.replace(/^www\./, '')).trim()

  // ------------------------------------------------------------ highlights

  const highlights = new Map() // id → item

  async function highlightSelection(color = 'yellow') {
    const sel = currentSelection()
    if (!sel) return toast('先选中要划线的文字', true)
    const range = sel.getRangeAt(0).cloneRange()
    const anchor = anchorOf(range)
    if (!anchor.exact) return toast('先选中要划线的文字', true)
    const body = {
      kind: 'text',
      url: location.href,
      content: anchor.exact,
      content_html: selectionHTML(range),
      source: 'extension',
      source_label: pageTitle() || pageSite(),
      meta: { site: pageSite(), highlight: { ...anchor, color } },
    }
    let item
    try {
      item = (await api('/api/collect/items', { method: 'POST', body })).item
    } catch (e) {
      return toast('划线失败：' + e.message, true)
    }
    highlights.set(item.id, item)
    sel.removeAllRanges()
    let marks = []
    if (readerRoot && range.startContainer.getRootNode() === readerRoot) {
      marks = wrapRange(range, item.id, color)
      // Mirror onto the original page too, so it shows after the reader closes.
      const r = locate(buildIndex(document.body), item.meta.highlight)
      if (r) wrapRange(r, item.id, color)
    } else marks = wrapRange(range, item.id, color)
    hidePill()
    if (marks[0]) openBubble(item, marks[0])
    chrome.runtime.sendMessage({ type: 'saved' }).catch(() => {})
  }

  let restoreObserver = null
  let routeVersion = 0
  /** 根据当前 URL 恢复划线。quiet 控制是否提示，返回匹配条数，读取失败或路由已切换时返回零。 */
  async function restoreHighlights({ quiet = true } = {}) {
    const version = routeVersion
    const url = location.href
    let items
    try {
      items = (await api('/api/collect/lookup?url=' + encodeURIComponent(location.href))).items || []
    } catch (e) {
      if (!quiet) toast('读取划线失败：' + e.message, true)
      return 0
    }
    if (version !== routeVersion || location.href !== url) return 0
    const pending = items.filter((it) => it.kind === 'text' && it.meta && it.meta.highlight && it.meta.highlight.exact)
    for (const it of pending) highlights.set(it.id, it)
    const todo = pending.filter((it) => !document.querySelector(`mark[data-dashbord-hl="${CSS.escape(it.id)}"]`))
    const apply = () => {
      if (version !== routeVersion || location.href !== url || !todo.length) return
      const index = buildIndex(document.body)
      for (let i = todo.length - 1; i >= 0; i--) {
        const r = locate(index, todo[i].meta.highlight)
        if (!r) continue
        wrapRange(r, todo[i].id, todo[i].meta.highlight.color)
        todo.splice(i, 1)
        return apply() // the index is stale after wrapping
      }
    }
    apply()
    // Pages that render late (SPAs): retry while the DOM changes, for at most 8 seconds.
    if (todo.length && !restoreObserver) {
      let t = 0
      const observer = new MutationObserver(() => {
        clearTimeout(t)
        t = setTimeout(() => {
          apply()
          if (!todo.length) stop()
        }, 400)
      })
      const stop = () => {
        clearTimeout(t)
        observer.disconnect()
        if (restoreObserver === observer) restoreObserver = null
      }
      restoreObserver = observer
      observer.observe(document.body, { childList: true, subtree: true })
      setTimeout(stop, 8000)
    }
    if (!quiet) toast(pending.length ? `本页有 ${pending.length} 处划线${todo.length ? `，${todo.length} 处没能在页面中找到` : ''}` : '本页还没有划线')
    return pending.length
  }

  // ------------------------------------------------------------ highlight bubble

  function placeNear(box, rect) {
    const w = box.offsetWidth || 280
    let left = Math.min(Math.max(8, rect.left), window.innerWidth - w - 8)
    let top = rect.bottom + 8
    if (top + (box.offsetHeight || 160) > window.innerHeight - 8) top = Math.max(8, rect.top - (box.offsetHeight || 160) - 8)
    box.style.left = left + 'px'
    box.style.top = top + 'px'
  }

  function closeBubble() {
    ui().querySelector('.bubble')?.remove()
  }

  function openBubble(item, mark) {
    closeBubble()
    const h = item.meta.highlight || {}
    const note = el('textarea', { rows: 3, maxlength: 500, placeholder: '批注（可选，最多 500 字）' })
    note.value = item.note || ''
    const colors = el('div', { class: 'colors' })
    for (const c of Object.keys(COLORS)) {
      colors.append(
        el('button', {
          class: 'dot' + (c === (h.color || 'yellow') ? ' on' : ''),
          title: COLOR_NAMES[c],
          style: `background:${COLORS[c].replace(/[\d.]+\)$/, '0.9)')}`,
          onclick: async () => {
            try {
              const it = await api('/api/collect/items/' + item.id, { method: 'PATCH', body: { meta_merge: { highlight: { ...h, color: c } } } })
              highlights.set(it.id, it)
              for (const m of document.querySelectorAll(`mark[data-dashbord-hl="${CSS.escape(item.id)}"]`)) m.dataset.color = c
              for (const m of readerRoot ? readerRoot.querySelectorAll(`mark[data-dashbord-hl="${CSS.escape(item.id)}"]`) : []) m.dataset.color = c
              openBubble(it, mark)
            } catch (e) {
              toast('改颜色失败：' + e.message, true)
            }
          },
        }),
      )
    }
    const save = async () => {
      try {
        const it = await api('/api/collect/items/' + item.id, { method: 'PATCH', body: { note: note.value.trim() } })
        highlights.set(it.id, it)
        closeBubble()
        toast('批注已保存')
      } catch (e) {
        toast('保存失败：' + e.message, true)
      }
    }
    note.addEventListener('keydown', (e) => {
      if (e.key === 'Enter' && (e.ctrlKey || e.metaKey)) save()
      if (e.key === 'Escape') closeBubble()
      e.stopPropagation()
    })
    const box = el(
      'div',
      { class: 'card bubble' },
      el('div', { class: 'row' }, colors, el('span', { class: 'grow' }), el('button', { class: 'icon', title: '关闭', text: '×', onclick: closeBubble })),
      note,
      el(
        'div',
        { class: 'row' },
        el('button', {
          class: 'btn danger',
          text: '删除划线',
          onclick: async () => {
            try {
              await api('/api/collect/items/' + item.id, { method: 'DELETE' })
              unwrap(item.id)
              if (readerRoot) for (const m of readerRoot.querySelectorAll(`mark[data-dashbord-hl="${CSS.escape(item.id)}"]`)) m.replaceWith(...m.childNodes)
              highlights.delete(item.id)
              closeBubble()
              toast('已删除划线')
            } catch (e) {
              toast('删除失败：' + e.message, true)
            }
          },
        }),
        el('span', { class: 'grow' }),
        el('button', { class: 'btn primary', text: '保存批注', onclick: save }),
      ),
    )
    ui().append(box)
    placeNear(box, mark.getBoundingClientRect())
    note.focus()
  }

  document.addEventListener(
    'click',
    (e) => {
      const m = e.target && e.target.closest && e.target.closest('mark[data-dashbord-hl]')
      if (!m) return
      const it = highlights.get(m.dataset.dashbordHl)
      if (it) {
        e.preventDefault()
        e.stopPropagation()
        openBubble(it, m)
      }
    },
    true,
  )

  // ------------------------------------------------------------ flash note card

  function openFlashNote() {
    const r = ui()
    r.querySelector('.flash')?.remove()
    const sel = currentSelection()
    const quote = sel ? String(sel).trim().slice(0, 4000) : ''
    const note = el('textarea', { rows: 4, maxlength: 5000, placeholder: '写下你的理解… Ctrl+Enter 保存，Esc 关闭' })
    const draftKey = 'dashbord-flash:' + location.href
    try {
      note.value = sessionStorage.getItem(draftKey) || ''
    } catch {
      /* storage blocked */
    }
    note.addEventListener('input', () => {
      try {
        sessionStorage.setItem(draftKey, note.value)
      } catch {
        /* ignore */
      }
    })
    const status = el('span', { class: 'muted grow' })
    const close = () => box.remove()
    const save = async () => {
      if (!quote && !note.value.trim()) return (status.textContent = '没有要记下的内容')
      status.textContent = '保存中…'
      const d = new Date()
      const p = (n) => String(n).padStart(2, '0')
      try {
        const v = await api('/api/notes/daily/append', {
          method: 'POST',
          body: {
            date: `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}`,
            time: `${p(d.getHours())}:${p(d.getMinutes())}`,
            title: pageTitle(),
            url: location.href,
            site: pageSite(),
            quote,
            note: note.value.trim(),
          },
        })
        try {
          sessionStorage.removeItem(draftKey)
        } catch {
          /* ignore */
        }
        close()
        toast(`已追加到「${v.folder_title} › ${v.date}」`)
      } catch (e) {
        status.textContent = e.status === 403 ? '令牌没有「追加笔记」权限：请在面板重新生成扩展令牌' : '保存失败：' + e.message
      }
    }
    note.addEventListener('keydown', (e) => {
      if (e.key === 'Enter' && (e.ctrlKey || e.metaKey)) save()
      if (e.key === 'Escape') close()
      e.stopPropagation()
    })
    const box = el(
      'div',
      { class: 'card flash' },
      el('div', { class: 'row' }, el('strong', { text: '闪记到今日笔记' }), el('span', { class: 'grow' }), el('button', { class: 'icon', title: '关闭', text: '×', onclick: close })),
      el('div', { class: 'muted src', text: pageTitle() || location.hostname }),
      quote ? el('blockquote', { text: quote.length > 400 ? quote.slice(0, 400) + '…' : quote }) : null,
      note,
      el('div', { class: 'row' }, status, el('button', { class: 'btn', text: '取消', onclick: close }), el('button', { class: 'btn primary', text: '保存', onclick: save })),
    )
    r.append(box)
    note.focus()
  }

  // ------------------------------------------------------------ selection pill

  let pillTimer = 0
  function hidePill() {
    root?.querySelector('.pill')?.remove()
  }
  function showPill() {
    hidePill()
    const sel = currentSelection()
    if (!sel) return
    const rect = sel.getRangeAt(0).getBoundingClientRect()
    if (!rect.width && !rect.height) return
    const pill = el(
      'div',
      { class: 'pill' },
      el('button', { text: '划线', title: '划线并批注（保存到收藏）', onmousedown: (e) => e.preventDefault(), onclick: () => highlightSelection() }),
      el('button', { text: '闪记', title: '带上选中文字追加到今日笔记', onmousedown: (e) => e.preventDefault(), onclick: () => (hidePill(), openFlashNote()) }),
    )
    ui().append(pill)
    const w = pill.offsetWidth
    pill.style.left = Math.min(Math.max(8, rect.left + rect.width / 2 - w / 2), window.innerWidth - w - 8) + 'px'
    pill.style.top = (rect.top > 44 ? rect.top - 38 : rect.bottom + 8) + 'px'
  }
  document.addEventListener('mouseup', (e) => {
    if (!cfg.alwaysOn || !cfg.selectionBar || hostDisabled() || isOurs(e.target)) return
    clearTimeout(pillTimer)
    pillTimer = setTimeout(() => (currentSelection() && !isEditable(document.activeElement) ? showPill() : hidePill()), 10)
  })
  document.addEventListener('mousedown', (e) => {
    if (!isOurs(e.target)) hidePill()
  })
  window.addEventListener('scroll', hidePill, { passive: true })

  // ------------------------------------------------------------ triple-press shortcuts

  function isEditable(t) {
    if (!t || t.nodeType !== 1) return false
    if (t.isContentEditable) return true
    if (/^(INPUT|TEXTAREA|SELECT)$/.test(t.tagName)) return true
    return !!(t.closest && t.closest('.cm-editor, .monaco-editor, .ProseMirror, [role="textbox"], [contenteditable=""], [contenteditable="true"]'))
  }

  let lastKey = ''
  let count = 0
  let lastAt = 0
  document.addEventListener(
    'keydown',
    (e) => {
      if (!cfg.alwaysOn || !cfg.tripleKeyEnabled || hostDisabled()) return
      if (e.ctrlKey || e.metaKey || e.altKey || e.shiftKey || e.repeat || e.isComposing) return
      if (isEditable(e.target) || isEditable(document.activeElement) || isOurs(e.target)) return
      const k = (e.key || '').toLowerCase()
      if (k.length !== 1) return (count = 0)
      const now = performance.now()
      count = k === lastKey && now - lastAt <= 380 ? count + 1 : 1
      lastKey = k
      lastAt = now
      if (count < 3) return
      count = 0
      const keys = cfg.tripleKeys || {}
      if (k === keys.reader) toggleReader()
      else if (k === keys.clip) chrome.runtime.sendMessage({ type: 'dbd:quick-save' }).catch(() => {})
      else if (k === keys.highlight) highlightSelection()
      else if (k === keys.flashNote) openFlashNote()
    },
    true,
  )

  // ------------------------------------------------------------ immersive reader

  let readerRoot = null
  let readerHost = null

  /** The page's main content: a site extractor, else the element holding most paragraph text. */
  function readable() {
    const ext = D.runSiteExtractor ? D.runSiteExtractor(document, location.href) : null
    if (ext) return { title: ext.title || pageTitle(), author: ext.author || '', html: ext.extracted_html }
    let best = null
    let bestScore = 0
    for (const c of document.querySelectorAll('article, main, [role="main"], section, div')) {
      if (isOurs(c)) continue
      let score = 0
      for (const p of c.children) if (/^(P|PRE|BLOCKQUOTE|UL|OL|H2|H3|FIGURE)$/.test(p.tagName)) score += (p.textContent || '').length
      if (c.tagName === 'ARTICLE') score *= 1.3
      if (score > bestScore) {
        best = c
        bestScore = score
      }
    }
    if (!best || bestScore < 200) return null
    const box = D.cleanClone ? D.cleanClone(best) : best.cloneNode(true)
    for (const n of box.querySelectorAll('nav, aside, footer, header, [role="navigation"], .share, .comments, mark[data-dashbord-hl]')) {
      if (n.tagName === 'MARK') n.replaceWith(...n.childNodes)
      else n.remove()
    }
    const author = document.querySelector('meta[name="author"]')?.getAttribute('content') || ''
    return { title: pageTitle(), author, html: box.innerHTML }
  }

  function closeReader() {
    readerHost?.remove()
    readerHost = null
    readerRoot = null
    document.documentElement.style.overflow = ''
  }

  async function toggleReader() {
    if (readerHost) return closeReader()
    const r = readable()
    if (!r) return toast('没能识别出这个页面的正文', true)
    readerHost = document.createElement('dashbord-ext')
    readerHost.style.cssText = 'all: initial; position: fixed; inset: 0; z-index: 2147483646;'
    document.documentElement.append(readerHost)
    readerRoot = readerHost.attachShadow({ mode: 'open' })
    const prefs = (await chrome.storage.local.get('readerPrefs')).readerPrefs || { size: 'm', width: 'normal', theme: 'auto' }
    const style = document.createElement('style')
    style.textContent = UI_CSS + READER_CSS + Object.entries(COLORS).map(([k, v]) => `mark[data-dashbord-hl][data-color="${k}"]{background:${v};color:inherit;cursor:pointer;}`).join('')
    const article = el('article', { class: 'doc' }, el('h1', { text: r.title }), r.author ? el('div', { class: 'byline', text: r.author + ' · ' + pageSite() }) : el('div', { class: 'byline', text: pageSite() }))
    const body = el('div', { class: 'body' })
    body.innerHTML = r.html
    // The article's own heading repeats the title shown above it.
    const h1 = body.querySelector('h1')
    if (h1 && norm(h1.textContent) && norm(r.title).includes(norm(h1.textContent))) h1.remove()
    for (const a of body.querySelectorAll('a[href]')) a.target = '_blank'
    article.append(body)
    const wrap = el('div', { class: `reader size-${prefs.size} width-${prefs.width} theme-${prefs.theme}` })
    const setPref = (k, v) => {
      prefs[k] = v
      wrap.className = `reader size-${prefs.size} width-${prefs.width} theme-${prefs.theme}`
      chrome.storage.local.set({ readerPrefs: prefs })
    }
    const seg = (k, opts) =>
      el(
        'span',
        { class: 'seg' },
        ...opts.map(([v, label]) => el('button', { text: label, class: prefs[k] === v ? 'on' : '', onclick: (e) => (setPref(k, v), [...e.target.parentNode.children].forEach((b) => b.classList.toggle('on', b === e.target))) })),
      )
    const bar = el(
      'div',
      { class: 'bar' },
      seg('size', [
        ['s', '小'],
        ['m', '中'],
        ['l', '大'],
      ]),
      seg('width', [
        ['narrow', '窄'],
        ['normal', '标准'],
        ['wide', '宽'],
      ]),
      seg('theme', [
        ['auto', '跟随'],
        ['paper', '纸张'],
        ['dark', '暗夜'],
      ]),
      el('span', { class: 'grow' }),
      el('button', { class: 'btn', text: '收藏整页', onclick: () => chrome.runtime.sendMessage({ type: 'dbd:quick-save' }).catch(() => {}) }),
      el('button', { class: 'btn', text: '闪记', onclick: openFlashNote }),
      el('button', { class: 'btn primary', text: '退出 Esc', onclick: closeReader }),
    )
    wrap.append(bar, el('div', { class: 'scroll' }, article))
    readerRoot.append(style, wrap)
    document.documentElement.style.overflow = 'hidden'
    // Saved highlights show in the reader too.
    for (const it of highlights.values()) {
      const rr = locate(buildIndex(body), it.meta.highlight)
      if (rr) wrapRange(rr, it.id, it.meta.highlight.color)
    }
    readerRoot.addEventListener('mouseup', () => {
      clearTimeout(pillTimer)
      pillTimer = setTimeout(() => (currentSelection() ? showPill() : hidePill()), 10)
    })
    readerRoot.addEventListener('click', (e) => {
      const m = e.target.closest && e.target.closest('mark[data-dashbord-hl]')
      const it = m && highlights.get(m.dataset.dashbordHl)
      if (it) openBubble(it, m)
    })
  }

  document.addEventListener(
    'keydown',
    (e) => {
      if (e.key === 'Escape' && readerHost && !isEditable(e.target)) {
        if (root?.querySelector('.bubble, .flash')) return
        closeReader()
      }
    },
    true,
  )

  // ------------------------------------------------------------ wiring

  chrome.runtime.onMessage.addListener((msg, _sender, reply) => {
    if (!msg || typeof msg.type !== 'string' || !msg.type.startsWith('dbd:')) return
    switch (msg.type) {
      case 'dbd:reader':
        toggleReader()
        break
      case 'dbd:highlight':
        highlightSelection(msg.color)
        break
      case 'dbd:flash':
        openFlashNote()
        break
      case 'dbd:restore':
        restoreHighlights({ quiet: false }).then((n) => reply({ count: n }))
        return true
      case 'dbd:toast':
        toast(msg.text, msg.error)
        break
      case 'dbd:context':
        reply(pageContext())
        return
      case 'dbd:images':
        reply(pageImages())
        return
      case 'dbd:scroll-to':
        scrollToHighlight(msg.id).then(reply)
        return true
      case 'dbd:unwrap':
        unwrap(msg.id)
        highlights.delete(msg.id)
        break
    }
  })

  chrome.storage.local.get(Object.keys(cfg)).then((c) => {
    for (const k of Object.keys(cfg)) if (c[k] !== undefined) cfg[k] = c[k]
    cfg.tripleKeys = { reader: 'a', clip: 'q', highlight: 'h', flashNote: 'i', ...(c.tripleKeys || {}) }
    // Resident mode restores saved highlights on load; on-demand injection does it when asked.
    if (cfg.alwaysOn && cfg.restoreHighlights && !hostDisabled()) {
      let lastURL = location.href
      let timer
      /** 仅响应实际地址变化。无参数及返回值，取消旧页观察并等待新页渲染，恢复失败静默处理。 */
      function routeChanged() {
        if (lastURL === location.href) return
        lastURL = location.href
        routeVersion++
        clearTimeout(timer)
        restoreObserver?.disconnect()
        restoreObserver = null
        for (const id of highlights.keys()) unwrap(id)
        highlights.clear()
        timer = setTimeout(() => {
          if (cfg.alwaysOn && cfg.restoreHighlights && !hostDisabled()) restoreHighlights()
        }, 300)
      }
      // 扩展隔离环境无法覆盖网页自身的 history，旧版浏览器用轻量地址比较兜底。
      if (window.navigation) window.navigation.addEventListener('currententrychange', routeChanged)
      else setInterval(routeChanged, 1000)
      if (document.readyState === 'complete') restoreHighlights()
      else window.addEventListener('load', () => restoreHighlights(), { once: true })
    }
  })
  chrome.storage.onChanged.addListener((ch, area) => {
    if (area !== 'local') return
    for (const k of Object.keys(cfg)) if (ch[k]) cfg[k] = ch[k].newValue
  })

  // ------------------------------------------------------------ side panel (AI 伴读) support

  /** Readable HTML as plain text with paragraph breaks. */
  function htmlText(html) {
    const box = document.createElement('div')
    box.innerHTML = html
    for (const n of box.querySelectorAll('br')) n.replaceWith('\n')
    for (const n of box.querySelectorAll('p, li, h1, h2, h3, h4, h5, h6, pre, blockquote, tr, figcaption, div')) n.append('\n\n')
    for (const n of box.querySelectorAll('img[alt]')) if (n.alt.trim()) n.replaceWith('[图片：' + n.alt.trim() + ']')
    return (box.textContent || '').replace(/[ \t\u00a0]+\n/g, '\n').replace(/\n{3,}/g, '\n\n').trim()
  }

  /** What the AI reads: the article text (site extractor / reader heuristic), else the visible page. */
  function pageContext() {
    const r = readable()
    let text = r ? htmlText(r.html) : ''
    if (text.length < 200) text = (document.body?.innerText || '').trim()
    const sel = currentSelection()
    return {
      title: pageTitle(),
      url: location.href,
      site: pageSite(),
      content: text.slice(0, 200000),
      selection: sel ? String(sel).trim().slice(0, 8000) : '',
    }
  }

  /** Images on the page large enough to matter (≥ 200×200), in page order, de-duplicated. */
  function pageImages() {
    const seen = new Set()
    const out = []
    for (const img of document.images) {
      if (isOurs(img)) continue
      const src = img.currentSrc || img.src
      if (!src || seen.has(src) || !/^(https?:|data:image\/)/.test(src)) continue
      const w = img.naturalWidth
      const h = img.naturalHeight
      if (w < 200 || h < 200) continue
      seen.add(src)
      out.push({ src, w, h, alt: (img.alt || '').trim().slice(0, 200) })
      if (out.length >= 80) break
    }
    return out
  }

  /** Scrolls to a saved highlight (restoring marks first when needed) and pulses it. */
  async function scrollToHighlight(id) {
    let m = document.querySelector(`mark[data-dashbord-hl="${CSS.escape(id)}"]`)
    if (!m) {
      await restoreHighlights({ quiet: true })
      m = document.querySelector(`mark[data-dashbord-hl="${CSS.escape(id)}"]`)
    }
    if (!m) return { ok: false }
    m.scrollIntoView({ behavior: 'smooth', block: 'center' })
    m.animate([{ outline: '3px solid rgba(99,102,241,.9)' }, { outline: '3px solid rgba(99,102,241,0)' }], { duration: 1600 })
    return { ok: true }
  }

  D.highlightSelection = highlightSelection
  D.openFlashNote = openFlashNote
  D.toggleReader = toggleReader

  // ------------------------------------------------------------ styles

  const UI_CSS = `
    :host { all: initial; }
    * { box-sizing: border-box; font-family: system-ui, -apple-system, 'PingFang SC', 'Microsoft YaHei', sans-serif; }
    .card { position: fixed; width: 320px; padding: 10px 12px; border-radius: 10px; background: #fff; color: #1f2328; border: 1px solid #e5e7eb;
      box-shadow: 0 8px 28px rgb(0 0 0 / 0.18); font-size: 13px; line-height: 1.5; z-index: 2147483647; }
    .flash { right: 20px; bottom: 20px; width: 380px; }
    .row { display: flex; align-items: center; gap: 6px; margin: 4px 0; }
    .grow { flex: 1; min-width: 0; }
    .muted { color: #6b7280; font-size: 12px; }
    .src { white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
    blockquote { margin: 6px 0; padding: 4px 8px; border-left: 3px solid #4f46e5; background: #f4f5f7; border-radius: 4px; max-height: 120px; overflow: auto; white-space: pre-wrap; }
    textarea { width: 100%; margin: 6px 0 2px; padding: 6px 8px; border: 1px solid #e5e7eb; border-radius: 6px; font: inherit; color: inherit; background: #fff; resize: vertical; outline: none; }
    textarea:focus { border-color: #4f46e5; }
    .btn { padding: 4px 12px; border: 1px solid #e5e7eb; border-radius: 6px; background: #fff; color: #1f2328; font: inherit; font-size: 12.5px; cursor: pointer; }
    .btn.primary { background: #4f46e5; border-color: #4f46e5; color: #fff; }
    .btn.danger { color: #b91c1c; }
    .icon { border: 0; background: none; font-size: 18px; line-height: 1; color: #6b7280; cursor: pointer; padding: 0 2px; }
    .colors { display: flex; gap: 6px; }
    .dot { width: 18px; height: 18px; border-radius: 50%; border: 2px solid transparent; cursor: pointer; padding: 0; }
    .dot.on { border-color: #1f2328; }
    .pill { position: fixed; display: flex; gap: 1px; padding: 2px; border-radius: 8px; background: #1f2328; box-shadow: 0 4px 14px rgb(0 0 0 / 0.25); z-index: 2147483647; }
    .pill button { border: 0; background: none; color: #fff; font-size: 12.5px; padding: 4px 10px; border-radius: 6px; cursor: pointer; }
    .pill button:hover { background: rgb(255 255 255 / 0.15); }
    .toast { position: fixed; left: 50%; bottom: 28px; transform: translateX(-50%); padding: 8px 14px; border-radius: 8px; background: #1f2328; color: #fff;
      font-size: 13px; box-shadow: 0 6px 20px rgb(0 0 0 / 0.25); z-index: 2147483647; max-width: 80vw; }
    .toast.err { background: #b91c1c; }
    @media (prefers-color-scheme: dark) {
      .card { background: #18181b; color: #e4e4e7; border-color: #2e2e33; }
      textarea, .btn { background: #18181b; color: #e4e4e7; border-color: #2e2e33; }
      blockquote { background: #222226; }
      .dot.on { border-color: #e4e4e7; }
    }
  `

  const READER_CSS = `
    .reader { position: fixed; inset: 0; display: flex; flex-direction: column; background: #fff; color: #1f2328; }
    .reader.theme-paper { background: #f8f1e3; color: #3b3125; }
    .reader.theme-dark { background: #18181b; color: #d4d4d8; }
    @media (prefers-color-scheme: dark) { .reader.theme-auto { background: #18181b; color: #d4d4d8; } }
    .bar { display: flex; align-items: center; gap: 8px; padding: 8px 16px; border-bottom: 1px solid rgb(127 127 127 / 0.2); font-size: 12.5px; }
    .seg { display: inline-flex; gap: 1px; padding: 2px; border-radius: 7px; background: rgb(127 127 127 / 0.12); }
    .seg button { border: 0; background: none; color: inherit; padding: 2px 8px; border-radius: 5px; font: inherit; cursor: pointer; opacity: 0.7; }
    .seg button.on { background: rgb(127 127 127 / 0.22); opacity: 1; }
    .reader .btn { background: transparent; color: inherit; border-color: rgb(127 127 127 / 0.35); }
    .reader .btn.primary { background: #4f46e5; color: #fff; border-color: #4f46e5; }
    .scroll { flex: 1; overflow: auto; }
    .doc { margin: 0 auto; padding: 40px 24px 120px; max-width: 720px; font-family: 'Iowan Old Style', 'Songti SC', 'Noto Serif CJK SC', Georgia, serif; }
    .width-narrow .doc { max-width: 600px; } .width-wide .doc { max-width: 920px; }
    .size-s .doc { font-size: 16px; } .size-m .doc { font-size: 18px; } .size-l .doc { font-size: 21px; }
    .doc * { font-family: inherit; }
    .doc h1 { font-size: 1.6em; line-height: 1.3; margin: 0 0 8px; }
    .byline { font-size: 0.75em; opacity: 0.6; margin-bottom: 28px; font-family: system-ui, sans-serif; }
    .body { line-height: 1.85; }
    .body img, .body video { max-width: 100%; height: auto; border-radius: 6px; }
    .body pre { overflow: auto; padding: 12px; border-radius: 6px; background: rgb(127 127 127 / 0.12); font-size: 0.8em; line-height: 1.5; }
    .body code { font-family: ui-monospace, 'JetBrains Mono', Menlo, monospace; font-size: 0.88em; }
    .body blockquote { max-height: none; border-left-color: rgb(127 127 127 / 0.45); background: transparent; white-space: normal; }
    .body a { color: #4f46e5; }
    .body table { border-collapse: collapse; } .body td, .body th { border: 1px solid rgb(127 127 127 / 0.3); padding: 4px 8px; }
  `
})()
