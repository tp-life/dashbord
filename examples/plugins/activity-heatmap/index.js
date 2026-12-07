// 活动轨迹 — GitHub「contributions in the last year」风格的每日活跃热力图。Plain ES module, no build step.
//
// What is counted: an "active minute" is a wall-clock minute in which a panel tab is visible and
// the user interacted (pointer / keyboard / wheel / touch) within the last `idle_minutes`. Each
// minute is attributed to the module in the URL hash (#notes/… → 笔记) and to its local hour.
//
// Where it lives:
//   - localStorage "<prefix>:minute"  last counted minute, shared by the browser's tabs so several
//                                     open tabs never count the same minute twice;
//   - localStorage "<prefix>:pending" minutes not yet written to the plugin KV (any tab appends);
//   - KV "device" (localOnly)         { id, name } of this Dashbord instance, never synced;
//   - KV "y:<deviceId>:<year>"        { v, device, days: { "YYYY-MM-DD": { m, mod, h } } } — one
//                                     key per device and year, so multi-device sync (前端插件
//                                     module) never has two devices writing the same key.
// Only the leader tab (ctx.runAsLeader) moves pending minutes into the KV, once a minute and when
// the tab goes away. Views render KV + pending, so the chart moves the moment a minute is counted.

/** @typedef {import('../../../sdk/dashbord-plugin-sdk').DashbordPluginContext} Ctx */

const MIN = 60000
const DAY = 86400000
const MODULE_LABELS = {
  home: '工作台', projects: '项目', deploy: '部署', local: '本机服务', schedule: '日程',
  notes: '笔记', rss: '阅读', market: '行情', 'activity-heatmap': '活动轨迹',
}
const WEEKDAYS = '日一二三四五六'
const MODULE_RE = /^[a-z0-9][a-z0-9-]{0,47}$/

/** @param {Ctx} ctx */
export function activate(ctx) {
  const LS_MINUTE = `dashbord-plugin:${ctx.pluginId}:minute`
  const LS_PENDING = `dashbord-plugin:${ctx.pluginId}:pending`

  let settings = { idle_minutes: 3, week_start: 'monday', palette: 'green', device_name: '' }
  /** @type {Map<string, any>} KV "y:*" values */
  const stored = new Map()
  let device = null
  let range = 'last' // 'last' | year number
  let selected = localDate(new Date())
  const views = new Set()
  const render = () => views.forEach((fn) => fn())

  // ------------------------------------------------------------ loading

  const loadSettings = async () => {
    settings = { ...settings, ...(await ctx.getSettings().catch(() => ({}))) }
  }
  let loadSeq = 0
  let flushSeq = 0
  const loadData = async () => {
    const seq = ++loadSeq
    const fseq = flushSeq
    let keys
    try {
      keys = (await ctx.storage.keys()).filter((k) => k.startsWith('y:'))
    } catch {
      return
    }
    const results = await Promise.all(
      keys.map((k) =>
        ctx.storage.get(k).then(
          (v) => ({ ok: true, v }),
          () => ({ ok: false, v: null }),
        ),
      ),
    )
    if (seq !== loadSeq) return
    if (fseq !== flushSeq) return loadData()
    const prev = new Map(stored)
    stored.clear()
    keys.forEach((k, i) => {
      const r = results[i]
      const v = r.ok ? r.v : prev.get(k)
      if (v) stored.set(k, v)
    })
    render()
  }
  loadSettings().then(loadData)
  const offStorage = ctx.storage.onChange(() => loadData())
  const offTheme = ctx.onThemeChange(render)

  // ------------------------------------------------------------ tracking

  let lastInput = 0
  let lastMinute = 0
  const tick = () => {
    if (document.visibilityState !== 'visible') return
    const now = Date.now()
    if (now - lastInput > Math.max(1, Number(settings.idle_minutes) || 3) * MIN) return
    const minute = Math.floor(now / MIN)
    if (minute === lastMinute) return
    lastMinute = minute
    try {
      if (Number(localStorage.getItem(LS_MINUTE) || 0) >= minute) return // another tab counted it
      localStorage.setItem(LS_MINUTE, String(minute))
    } catch {
      /* storage blocked: count per tab */
    }
    const d = new Date(now)
    const pend = readPending()
    addEntry(pend, localDate(d), { m: 1, mod: { [currentModule()]: 1 }, h: { [d.getHours()]: 1 } })
    writePending(pend)
    render()
  }
  const onInput = () => {
    lastInput = Date.now()
    tick()
  }
  const INPUTS = ['pointerdown', 'pointermove', 'keydown', 'wheel', 'touchstart']
  INPUTS.forEach((t) => window.addEventListener(t, onInput, { capture: true, passive: true }))
  const ticker = setInterval(tick, 15000)
  // Other tabs appending pending minutes: refresh the chart.
  const onLS = (e) => e.key === LS_PENDING && render()
  window.addEventListener('storage', onLS)

  function readPending() {
    try {
      return JSON.parse(localStorage.getItem(LS_PENDING) || '{}') || {}
    } catch {
      return {}
    }
  }
  function writePending(p) {
    try {
      if (Object.keys(p).length) localStorage.setItem(LS_PENDING, JSON.stringify(p))
      else localStorage.removeItem(LS_PENDING)
    } catch {
      /* ignore */
    }
  }

  // ------------------------------------------------------------ leader: pending → KV

  const ensureDevice = async () => {
    if (device) return device
    let d = await ctx.storage.get('device')
    if (!d || typeof d.id !== 'string' || !/^[a-z0-9]{6,16}$/.test(d.id)) {
      d = { id: Math.random().toString(36).slice(2, 10).padEnd(8, '0'), created: new Date().toISOString() }
      await ctx.storage.set('device', d, { localOnly: true })
    }
    return (device = d)
  }
  const deviceName = () => String(settings.device_name || '').trim() || location.hostname || '本机'

  let chain = Promise.resolve()
  const flush = () => (chain = chain.then(doFlush, doFlush))
  async function doFlush() {
    const pend = readPending()
    if (!Object.keys(pend).length) return
    const byYear = {}
    for (const [day, e] of Object.entries(pend)) (byYear[day.slice(0, 4)] ||= {})[day] = e
    try {
      await ensureDevice()
      await loadSettings()
      for (const [year, days] of Object.entries(byYear)) {
        const key = `y:${device.id}:${year}`
        const cur = (await ctx.storage.get(key)) || { v: 1, days: {} }
        cur.days ||= {}
        for (const [day, e] of Object.entries(days)) addEntry(cur.days, day, e)
        cur.device = deviceName()
        await ctx.storage.set(key, cur)
        flushSeq++
        stored.set(key, cur)
        // Only remove flushed minutes from localStorage after the host persisted them, so a tab
        // close or reload mid-request never drops unpersisted activity.
        const latest = readPending()
        for (const [day, e] of Object.entries(days)) subtractEntry(latest, day, e)
        writePending(latest)
      }
    } catch (e) {
      console.warn('[activity-heatmap] 写入失败，稍后重试', e)
    }
    render()
  }
  const stopLeader = ctx.runAsLeader('flush', (signal) => {
    flush()
    const t = setInterval(flush, MIN)
    const onHide = () => document.visibilityState === 'hidden' && flush()
    document.addEventListener('visibilitychange', onHide)
    signal.addEventListener('abort', () => {
      clearInterval(t)
      document.removeEventListener('visibilitychange', onHide)
    })
  })

  // ------------------------------------------------------------ data model

  /** Every device's days merged, plus this browser's pending minutes. */
  function allDays() {
    const out = {}
    for (const [key, val] of stored) {
      const devName = val.device || key.split(':')[1]
      for (const [day, e] of Object.entries(val.days || {})) {
        addEntry(out, day, e)
        const t = out[day]
        t.dev ||= {}
        t.dev[devName] = (t.dev[devName] || 0) + (e.m || 0)
      }
    }
    const local = deviceName()
    for (const [day, e] of Object.entries(readPending())) {
      addEntry(out, day, e)
      out[day].dev ||= {}
      out[day].dev[local] = (out[day].dev[local] || 0) + (e.m || 0)
    }
    return out
  }

  const weekStart = () => (settings.week_start === 'sunday' ? 0 : 1)
  const rowOf = (d) => (d.getDay() - weekStart() + 7) % 7

  /** Grid geometry for the last `cols` weeks or a calendar year. */
  function grid(mode, cols = 53) {
    const today = startOfDay(new Date())
    if (mode === 'last') {
      const gridStart = addDays(today, -rowOf(today) - (cols - 1) * 7)
      return { gridStart, start: gridStart, end: today, cols }
    }
    const start = new Date(mode, 0, 1)
    const end = new Date(mode, 11, 31)
    const gridStart = addDays(start, -rowOf(start))
    return { gridStart, start, end, cols: Math.ceil((diffDays(gridStart, end) + 1) / 7) }
  }

  function summarize(days, g) {
    const values = []
    let total = 0
    let active = 0
    let longest = 0
    let run = 0
    let best = null
    const mods = {}
    const hours = Array(24).fill(0)
    for (let d = g.start; d <= g.end; d = addDays(d, 1)) {
      const e = days[localDate(d)]
      const m = e?.m || 0
      if (m > 0) {
        values.push(m)
        total += m
        active++
        run++
        longest = Math.max(longest, run)
        if (!best || m > best.m) best = { day: localDate(d), m }
        for (const [k, v] of Object.entries(e.mod || {})) mods[k] = (mods[k] || 0) + v
        for (const [k, v] of Object.entries(e.h || {})) hours[+k] += v
      } else run = 0
    }
    values.sort((a, b) => a - b)
    const q = (p) => values[Math.min(values.length - 1, Math.floor(values.length * p))] || 0
    return { total, active, longest, best, mods, hours, thresholds: [q(0.25), q(0.5), q(0.75)] }
  }

  function currentStreak(days) {
    let d = startOfDay(new Date())
    if (!days[localDate(d)]?.m) d = addDays(d, -1)
    let n = 0
    while (days[localDate(d)]?.m) {
      n++
      d = addDays(d, -1)
    }
    return n
  }

  const level = (m, th) => (!m ? 0 : m <= th[0] ? 1 : m <= th[1] ? 2 : m <= th[2] ? 3 : 4)

  // ------------------------------------------------------------ rendering

  const P = 14 // cell pitch
  const C = 11 // cell size
  const GL = 26 // left gutter (weekday labels)
  const GT = 16 // top gutter (month labels)

  function heatmapSVG(days, g, sum, fill = false) {
    let rects = ''
    let months = ''
    let lastLabel = -9
    for (let col = 0; col < g.cols; col++) {
      for (let row = 0; row < 7; row++) {
        const d = addDays(g.gridStart, col * 7 + row)
        if (d < g.start || d > g.end) continue
        if (d.getDate() === 1 || (col === 0 && row === 0 && d.getDate() <= 21)) {
          if (col - lastLabel >= 3) {
            months += `<text x="${GL + col * P}" y="10" class="ah-axis">${d.getMonth() + 1}月</text>`
            lastLabel = col
          }
        }
        const key = localDate(d)
        const m = days[key]?.m || 0
        rects += `<rect x="${GL + col * P}" y="${GT + row * P}" width="${C}" height="${C}" rx="2" class="ah-c l${level(m, sum.thresholds)}${key === selected ? ' sel' : ''}" data-d="${key}" data-m="${m}"/>`
      }
    }
    let labels = ''
    for (let row = 0; row < 7; row++) {
      const wd = (row + weekStart()) % 7
      if (wd === 1 || wd === 3 || wd === 5) labels += `<text x="0" y="${GT + row * P + 9}" class="ah-axis">周${WEEKDAYS[wd]}</text>`
    }
    const w = GL + g.cols * P + 14 // room for the last month label
    const h = GT + 7 * P
    // fill: scale up to the available width (page); otherwise natural size (widget).
    const size = fill ? `style="width:100%;min-width:${w}px;height:auto"` : `width="${w}" height="${h}"`
    return `<svg class="ah-svg" viewBox="0 0 ${w} ${h}" ${size} role="img" aria-label="每日活跃热力图">${months}${labels}${rects}</svg>`
  }

  const legend = () =>
    `<div class="ah-legend"><span>少</span>${[0, 1, 2, 3, 4].map((l) => `<i class="ah-c l${l}"></i>`).join('')}<span>多</span></div>`

  const rootAttrs = (extra) => `class="ah ${extra}" data-theme="${ctx.getTheme()}" data-palette="${settings.palette === 'primary' ? 'primary' : 'green'}"`

  function barsHTML(entries, total) {
    if (!entries.length) return '<div class="db-muted ah-empty">暂无数据</div>'
    return `<div class="ah-bars">${entries
      .map(
        ([k, v]) => `<div class="ah-bar"><span class="ah-bar-l">${esc(moduleLabel(k))}</span>
          <span class="ah-bar-t"><i style="width:${Math.max(2, (v / total) * 100).toFixed(1)}%"></i></span>
          <span class="ah-bar-v">${fmtDur(v)}</span></div>`,
      )
      .join('')}</div>`
  }

  function hoursHTML(hours) {
    const max = Math.max(1, ...hours)
    return `<div class="ah-hours">${hours
      .map((v, h) => `<div class="ah-hour" title="${h}:00–${h + 1}:00 · ${fmtDur(v)}"><i style="height:${v ? Math.max(6, (v / max) * 100) : 0}%"></i>${h % 6 === 0 ? `<span>${h}</span>` : ''}</div>`)
      .join('')}</div>`
  }

  function dayHTML(days) {
    const e = days[selected]
    const d = parseDate(selected)
    const title = `${selected} 周${WEEKDAYS[d.getDay()]}`
    if (!e?.m) return `<div class="db-eyebrow">当日</div><div class="ah-title">${title}</div><div class="db-muted ah-empty">这一天没有活跃记录</div>`
    const hours = Array(24).fill(0)
    for (const [k, v] of Object.entries(e.h || {})) hours[+k] += v
    const active = hours.map((v, i) => (v ? i : -1)).filter((i) => i >= 0)
    const mods = Object.entries(e.mod || {}).sort((a, b) => b[1] - a[1])
    const devs = Object.entries(e.dev || {}).sort((a, b) => b[1] - a[1])
    return `<div class="db-eyebrow">当日</div><div class="ah-title">${title}</div>
      <div class="ah-kv"><span>活跃 <b>${fmtDur(e.m)}</b></span><span>时段 <b>${active[0]}:00 – ${active[active.length - 1] + 1}:00</b></span>${
        devs.length > 1 ? `<span>设备 <b>${devs.map(([n, v]) => `${esc(n)} ${fmtDur(v)}`).join(' · ')}</b></span>` : ''
      }</div>
      ${barsHTML(mods, e.m)}${hoursHTML(hours)}`
  }

  function years(days) {
    const ys = new Set([new Date().getFullYear()])
    for (const k of Object.keys(days)) ys.add(+k.slice(0, 4))
    return [...ys].sort((a, b) => b - a)
  }

  function pageHTML() {
    const days = allDays()
    const g = grid(range)
    const sum = summarize(days, g)
    const head = range === 'last' ? '最近一年' : `${range} 年`
    const topMod = Object.entries(sum.mods).sort((a, b) => b[1] - a[1])
    const stat = (l, v, sub = '') => `<div class="db-card ah-stat"><div class="l">${l}</div><div class="v">${v}</div>${sub ? `<div class="s db-muted">${sub}</div>` : ''}</div>`
    return `<div ${rootAttrs('ah-page')}>
      <div class="ah-head">
        <div><div class="db-eyebrow">活动轨迹</div>
          <h1 class="ah-h1">${head}活跃 <b>${sum.active}</b> 天，共 <b>${fmtDur(sum.total)}</b></h1></div>
        <div class="ah-years">${['last', ...years(days)]
          .map((y) => `<button class="db-btn ah-year" data-year="${y}" aria-pressed="${String(y === range)}">${y === 'last' ? '最近一年' : y}</button>`)
          .join('')}</div>
      </div>
      <div class="db-card ah-card">
        <div class="ah-scroll ah-hover">${heatmapSVG(days, g, sum, true)}<div class="ah-tip" hidden></div></div>
        <div class="ah-foot"><span class="db-muted">按活跃分钟计：页面可见且 ${settings.idle_minutes} 分钟内有操作；点格子查看当天</span>${legend()}</div>
      </div>
      <div class="ah-stats">
        ${stat('活跃天数', sum.active, `${head}共 ${diffDays(g.start, g.end) + 1} 天`)}
        ${stat('日均活跃', fmtDur(sum.active ? Math.round(sum.total / sum.active) : 0), '按有活跃的日子平均')}
        ${stat('当前连续', `${currentStreak(days)} 天`)}
        ${stat('最长连续', `${sum.longest} 天`)}
        ${stat('最活跃的一天', sum.best ? fmtDur(sum.best.m) : '—', sum.best?.day || '')}
        ${stat('最常用', topMod[0] ? esc(moduleLabel(topMod[0][0])) : '—', topMod[0] ? fmtDur(topMod[0][1]) : '')}
      </div>
      <div class="ah-two">
        <div class="db-card ah-panel">${dayHTML(days)}</div>
        <div class="db-card ah-panel"><div class="db-eyebrow">${head}</div><div class="ah-title">模块与时段分布</div>
          ${barsHTML(topMod.slice(0, 8), sum.total)}${hoursHTML(sum.hours)}</div>
      </div>
    </div>`
  }

  function widgetHTML(width) {
    const cols = Math.max(8, Math.min(53, Math.floor((width - GL - 18) / P)))
    const days = allDays()
    const g = grid('last', cols)
    const sum = summarize(days, g)
    const today = days[localDate(new Date())]?.m || 0
    return `<div ${rootAttrs('ah-widget')}>
      <div class="ah-whead"><span>最近 ${cols} 周活跃 <b>${sum.active}</b> 天</span><span class="db-muted">今天 ${fmtDur(today)} · 连续 ${currentStreak(days)} 天</span></div>
      <div class="ah-hover">${heatmapSVG(days, g, sum)}<div class="ah-tip" hidden></div></div>
      ${legend()}
    </div>`
  }

  // ------------------------------------------------------------ views

  /** Hover tooltip + click handling, delegated on the container. */
  function wire(container, onCell) {
    const move = (e) => {
      const host = e.target.closest?.('.ah-hover')
      const tip = host?.querySelector('.ah-tip')
      const cell = e.target.closest?.('rect[data-d]')
      container.querySelectorAll('.ah-tip').forEach((t) => t !== tip && (t.hidden = true))
      if (!tip) return
      if (!cell) return void (tip.hidden = true)
      const d = parseDate(cell.dataset.d)
      const m = +cell.dataset.m
      tip.textContent = `${cell.dataset.d} 周${WEEKDAYS[d.getDay()]} · ${m ? `活跃 ${fmtDur(m)}` : '无活跃'}`
      tip.hidden = false
      const hb = host.getBoundingClientRect()
      const cb = cell.getBoundingClientRect()
      const x = cb.left - hb.left + host.scrollLeft + cb.width / 2
      tip.style.left = `${Math.min(Math.max(x, tip.offsetWidth / 2), host.scrollWidth - tip.offsetWidth / 2)}px`
      tip.style.top = `${cb.top - hb.top - 6}px`
    }
    const leave = () => container.querySelectorAll('.ah-tip').forEach((t) => (t.hidden = true))
    const click = (e) => {
      const y = e.target.closest?.('[data-year]')
      if (y) {
        range = y.dataset.year === 'last' ? 'last' : +y.dataset.year
        return render()
      }
      const cell = e.target.closest?.('rect[data-d]')
      if (cell) onCell(cell.dataset.d)
    }
    container.addEventListener('mousemove', move)
    container.addEventListener('mouseleave', leave)
    container.addEventListener('click', click)
    return () => {
      container.removeEventListener('mousemove', move)
      container.removeEventListener('mouseleave', leave)
      container.removeEventListener('click', click)
    }
  }

  function view(container, draw, onCell) {
    const el = document.createElement('div')
    container.appendChild(el)
    const fn = () => draw(el)
    views.add(fn)
    fn()
    const unwire = wire(container, onCell)
    return () => {
      views.delete(fn)
      unwire()
      el.remove()
    }
  }

  ctx.registerPage(({ container, data }) => {
    if (data?.ref && /^\d{4}-\d{2}-\d{2}$/.test(data.ref)) selected = data.ref
    loadSettings().then(render)
    return view(
      container,
      (el) => (el.innerHTML = pageHTML()),
      (day) => {
        selected = day
        render()
      },
    )
  })

  ctx.registerWidget('heatmap', ({ container }) => {
    let width = container.clientWidth || 400
    const ro = new ResizeObserver(() => {
      const w = container.clientWidth
      if (w && Math.abs(w - width) > 4) {
        width = w
        render()
      }
    })
    ro.observe(container)
    const stop = view(
      container,
      (el) => (el.innerHTML = widgetHTML(width)),
      (day) => {
        selected = day
        range = 'last'
        ctx.navigate({ tab: 'overview', ref: day })
      },
    )
    return () => {
      ro.disconnect()
      stop()
    }
  })

  ctx.registerCommands([
    { id: 'open', title: '活动轨迹：打开热力图', sub: '每日活跃分钟、常用模块与时段', run: () => ctx.navigate({ tab: 'overview' }) },
    {
      id: 'today',
      title: '活动轨迹：查看今天',
      run: () => {
        selected = localDate(new Date())
        range = 'last'
        ctx.navigate({ tab: 'overview' })
        render()
      },
    },
  ])

  return () => {
    INPUTS.forEach((t) => window.removeEventListener(t, onInput, { capture: true }))
    window.removeEventListener('storage', onLS)
    clearInterval(ticker)
    stopLeader()
    offStorage()
    offTheme()
    views.clear()
  }
}

// ------------------------------------------------------------ helpers

function currentModule() {
  const first = location.hash.replace(/^#\/?/, '').split('/')[0]
  if (!first) return 'home'
  return MODULE_RE.test(first) ? first : 'other'
}

function moduleLabel(id) {
  return MODULE_LABELS[id] || (id === 'other' ? '其他' : id)
}

/** Adds entry e ({ m, mod, h }) into map[day]. */
function addEntry(map, day, e) {
  const t = (map[day] ||= { m: 0, mod: {}, h: {} })
  t.m += e.m || 0
  for (const [k, v] of Object.entries(e.mod || {})) t.mod[k] = (t.mod[k] || 0) + v
  for (const [k, v] of Object.entries(e.h || {})) t.h[k] = (t.h[k] || 0) + v
}

/** Subtracts flushed entry e ({ m, mod, h }) from map[day], removing zeroed entries. */
function subtractEntry(map, day, e) {
  const t = map[day]
  if (!t) return
  t.m = Math.max(0, (t.m || 0) - (e.m || 0))
  for (const [k, v] of Object.entries(e.mod || {})) {
    if (!t.mod || !(k in t.mod)) continue
    t.mod[k] -= v
    if (t.mod[k] <= 0) delete t.mod[k]
  }
  for (const [k, v] of Object.entries(e.h || {})) {
    if (!t.h || !(k in t.h)) continue
    t.h[k] -= v
    if (t.h[k] <= 0) delete t.h[k]
  }
  if (t.m <= 0) delete map[day]
}

function startOfDay(d) {
  return new Date(d.getFullYear(), d.getMonth(), d.getDate())
}
function addDays(d, n) {
  return new Date(d.getFullYear(), d.getMonth(), d.getDate() + n)
}
function diffDays(a, b) {
  return Math.round((startOfDay(b) - startOfDay(a)) / DAY)
}
function localDate(d) {
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`
}
function parseDate(s) {
  const [y, m, d] = s.split('-').map(Number)
  return new Date(y, m - 1, d)
}
function fmtDur(min) {
  if (min < 60) return `${min} 分钟`
  const h = Math.floor(min / 60)
  const m = min % 60
  return m ? `${h} 小时 ${m} 分` : `${h} 小时`
}
function esc(s) {
  return String(s).replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' })[c])
}
