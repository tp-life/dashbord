// Task Shelf — UI of a Dashbord dynamic external connector. Plain ES module, no build step.
//
// Everything goes to the external program through ctx.connector.fetch('<path>'), which Dashbord
// proxies to http://<program><api_prefix>/<path> with the configured credentials injected (the
// browser never sees the token). Data lives in the program; nothing is stored in Dashbord.

/** @typedef {import('../../../../sdk/dashbord-connector-sdk').DashbordConnectorContext} Ctx */

/** @param {Ctx} ctx */
export function activate(ctx) {
  /** @type {{ id: string, title: string, url?: string, note?: string, starred: boolean, created_at: string }[]} */
  let items = []
  let error = ''
  let view = 'all' // 'all' | 'starred'
  let query = ''
  const views = new Set()
  const render = () => views.forEach((fn) => fn())

  const api = async (path, init) => {
    const res = await ctx.connector.fetch(path, {
      ...init,
      headers: { 'Content-Type': 'application/json', ...(init?.headers || {}) },
    })
    const body = await res.json().catch(() => ({}))
    if (!res.ok) throw new Error(body.error || `HTTP ${res.status}`)
    return body
  }

  const load = async () => {
    try {
      items = (await api('items')).items || []
      error = ''
    } catch (e) {
      error = e.message
    }
    render()
  }

  // Live updates: the program's SSE stream, proxied and flushed per event. Reconnects with backoff.
  const ctl = new AbortController()
  const listen = async () => {
    let delay = 1000
    while (!ctl.signal.aborted) {
      try {
        const res = await ctx.connector.fetch('events', { signal: ctl.signal, headers: { Accept: 'text/event-stream' } })
        if (!res.ok || !res.body) throw new Error(`HTTP ${res.status}`)
        delay = 1000
        const reader = res.body.pipeThrough(new TextDecoderStream()).getReader()
        let buf = ''
        for (;;) {
          const { value, done } = await reader.read()
          if (done) break
          buf += value
          let i
          while ((i = buf.indexOf('\n\n')) >= 0) {
            const block = buf.slice(0, i)
            buf = buf.slice(i + 2)
            if (/^event: items$/m.test(block)) void load()
          }
        }
      } catch {
        if (ctl.signal.aborted) return
      }
      await new Promise((r) => setTimeout(r, delay))
      delay = Math.min(delay * 2, 30000)
    }
  }

  const add = async (title, url, note) => {
    await api('items', { method: 'POST', body: JSON.stringify({ title, url, note }) })
    await ctx.notify({ severity: 'ok', title: `已收藏「${title}」` }).catch(() => {})
  }
  const star = (it) => api(`items/${it.id}`, { method: 'PATCH', body: JSON.stringify({ starred: !it.starred }) }).catch((e) => alert(e.message))
  const remove = (it) => api(`items/${it.id}`, { method: 'DELETE' }).catch((e) => alert(e.message))

  const host = (u) => {
    try {
      return new URL(u).host
    } catch {
      return ''
    }
  }
  const el = (tag, props = {}, ...children) => {
    const n = document.createElement(tag)
    Object.assign(n, props)
    for (const c of children.flat()) if (c != null && c !== false) n.append(c)
    return n
  }

  const setNav = () =>
    ctx.setPageNav(
      [
        { id: 'all', label: '全部', icon: 'list', badge: items.length },
        { id: 'starred', label: '收藏', icon: 'star', badge: items.filter((i) => i.starred).length },
      ],
      view,
      (id) => {
        view = id
        setNav()
        render()
      },
    )

  ctx.registerPage(({ container, data }) => {
    if (data?.tab === 'starred') view = 'starred'
    setNav()
    const root = el('div', { className: 'ts-page' })
    container.append(root)

    const title = el('input', { className: 'db-input', placeholder: '标题（必填）' })
    const url = el('input', { className: 'db-input', placeholder: 'https://…', type: 'url' })
    const note = el('input', { className: 'db-input', placeholder: '备注' })
    const submit = el('button', { className: 'db-btn db-btn-primary', type: 'submit', textContent: '收藏' })
    const form = el('form', { className: 'ts-form db-card' }, title, url, note, submit)
    form.onsubmit = async (e) => {
      e.preventDefault()
      if (!title.value.trim()) return title.focus()
      submit.disabled = true
      try {
        await add(title.value.trim(), url.value.trim(), note.value.trim())
        title.value = url.value = note.value = ''
      } catch (err) {
        alert(err.message)
      } finally {
        submit.disabled = false
      }
    }
    const search = el('input', { className: 'db-input ts-search', placeholder: '搜索标题、链接、备注', type: 'search', value: query })
    search.oninput = () => {
      query = search.value.toLowerCase()
      draw()
    }
    const list = el('div', { className: 'ts-list' })
    const status = el('div', { className: 'ts-status db-muted' })
    root.append(el('div', { className: 'ts-head' }, el('h2', { className: 'db-title ts-h', textContent: '书签架' }), search), form, status, list)

    const draw = () => {
      setNav()
      const shown = items.filter((i) => (view === 'all' || i.starred) && (!query || `${i.title} ${i.url || ''} ${i.note || ''}`.toLowerCase().includes(query)))
      status.textContent = error ? `加载失败：${error}` : shown.length ? '' : view === 'starred' ? '还没有收藏的条目' : '还没有条目，先收藏一个吧'
      status.className = `ts-status ${error ? 'db-error' : 'db-muted'}`
      list.replaceChildren(
        ...shown.map((it) =>
          el(
            'div',
            { className: 'db-card ts-item' },
            el(
              'div',
              { className: 'ts-main' },
              it.url ? el('a', { className: 'ts-title', href: it.url, target: '_blank', rel: 'noreferrer', textContent: it.title }) : el('span', { className: 'ts-title', textContent: it.title }),
              it.url && el('span', { className: 'db-muted db-mono ts-host', textContent: host(it.url) }),
              it.note && el('div', { className: 'db-muted ts-note', textContent: it.note }),
            ),
            el(
              'div',
              { className: 'ts-actions' },
              el('button', { className: `db-btn ts-icon ${it.starred ? 'ts-on' : ''}`, title: it.starred ? '取消收藏' : '收藏', textContent: it.starred ? '★' : '☆', onclick: () => star(it) }),
              el('button', { className: 'db-btn ts-icon', title: '删除', textContent: '✕', onclick: () => confirm(`删除「${it.title}」？`) && remove(it) }),
            ),
          ),
        ),
      )
    }
    views.add(draw)
    draw()
    return () => views.delete(draw)
  })

  ctx.registerWidget('recent', ({ container }) => {
    const box = el('div', { className: 'ts-widget' })
    container.append(box)
    const draw = () => {
      const top = items.slice(0, 5)
      box.replaceChildren(
        ...(top.length
          ? top.map((it) =>
              el(
                'a',
                { className: 'ts-wrow', href: it.url || '#', target: it.url ? '_blank' : '', rel: 'noreferrer', onclick: (e) => !it.url && (e.preventDefault(), ctx.navigate({})) },
                el('span', { className: 'ts-wtitle', textContent: (it.starred ? '★ ' : '') + it.title }),
                el('span', { className: 'db-muted db-mono ts-host', textContent: host(it.url || '') }),
              ),
            )
          : [el('div', { className: 'db-muted ts-empty', textContent: error ? `加载失败：${error}` : '还没有条目' })]),
      )
    }
    views.add(draw)
    draw()
    return () => views.delete(draw)
  })

  ctx.registerCommands([
    { id: 'open', title: '打开书签架', sub: 'Task Shelf', run: () => ctx.navigate({}) },
    { id: 'starred', title: '查看收藏的书签', sub: 'Task Shelf', run: () => ctx.navigate({ tab: 'starred' }) },
  ])

  void load()
  void listen()
  return () => ctl.abort()
}
