// 番茄专注 — the Dashbord demo plugin. Plain ES module, no build step.
//
// Shows every extension point of the plugin SDK (sdk/dashbord-plugin-sdk.d.ts):
//   page + setPageNav · home widget · right dock (+ badge) · note references (block + chip)
//   settings_schema · storage (synced log, local-only volume) · storage.onChange (other tabs /
//   devices) · runAsLeader (one tab fires the reminder) · notify · activity · schedule external item
//   · ⌘K commands · theme.
//
// State lives in KV "timer": { mode: 'focus' | 'break', running, endsAt (ms), left (ms, when paused),
// total (ms) }. Every view renders from it; only the leader tab reacts when a session ends.

/** @typedef {import('../../../sdk/dashbord-plugin-sdk').DashbordPluginContext} Ctx */

const SOUNDS = { rain: '🌧 雨声', brown: '🌊 棕噪音', white: '🌫 白噪音', off: '🔇 关闭' }
const DAY = 86400000

/** @param {Ctx} ctx */
export function activate(ctx) {
  let settings = { focus_minutes: 25, break_minutes: 5, sound: 'rain', calendar: true }
  let timer = { mode: 'focus', running: false, endsAt: 0, left: 25 * 60000, total: 25 * 60000 }
  /** @type {{ at: number, minutes: number }[]} */
  let log = []
  const views = new Set() // re-render callbacks of mounted views
  const render = () => views.forEach((fn) => fn())

  const load = async () => {
    settings = { ...settings, ...(await ctx.getSettings().catch(() => ({}))) }
    const t = await ctx.storage.get('timer')
    if (t) timer = t
    else timer = idle('focus')
    log = (await ctx.storage.get('log')) || []
    render()
  }
  const idle = (mode) => {
    const total = (mode === 'focus' ? settings.focus_minutes : settings.break_minutes) * 60000
    return { mode, running: false, endsAt: 0, left: total, total }
  }
  const remaining = () => (timer.running ? Math.max(0, timer.endsAt - Date.now()) : timer.left)

  const save = async (next) => {
    timer = next
    render()
    await ctx.storage.set('timer', timer)
    syncCalendar()
  }
  const start = () => save({ ...timer, running: true, endsAt: Date.now() + remaining() })
  const pause = () => save({ ...timer, running: false, left: remaining(), endsAt: 0 })
  const reset = (mode = timer.mode) => save(idle(mode))
  const toggle = () => (timer.running ? pause() : start())

  // The focus session appears on the calendar while it runs (schedule:write, plugin-owned items).
  const syncCalendar = () => {
    if (!settings.calendar) return
    if (timer.running && timer.mode === 'focus') {
      const end = new Date(timer.endsAt)
      ctx.schedule
        .upsertExternalItem('current', { title: '🍅 专注中', startAt: new Date(timer.endsAt - timer.total).toISOString(), endAt: end.toISOString(), tab: 'focus' })
        .catch(() => {})
    } else {
      ctx.schedule.deleteExternalItem('current').catch(() => {})
    }
  }

  // Only the leader tab finishes sessions, so several open tabs do not notify or log twice.
  const finish = async () => {
    if (!timer.running || remaining() > 0) return
    if (timer.mode === 'focus') {
      const minutes = Math.round(timer.total / 60000)
      log = [...log, { at: Date.now(), minutes }].slice(-500)
      await ctx.storage.set('log', log)
      ctx.notify({ severity: 'ok', title: `完成 ${minutes} 分钟专注，休息一下`, tab: 'stats' }).catch(() => {})
      ctx.activity.log({ summary: `完成一个番茄（${minutes} 分钟）`, tab: 'stats' }).catch(() => {})
      await save({ ...idle('break'), running: true, endsAt: Date.now() + settings.break_minutes * 60000 })
    } else {
      ctx.notify({ severity: 'info', title: '休息结束，开始下一个番茄吧', tab: 'focus' }).catch(() => {})
      await save(idle('focus'))
    }
  }
  const stopLeader = ctx.runAsLeader('ticker', (signal) => {
    const t = setInterval(finish, 1000)
    signal.addEventListener('abort', () => clearInterval(t))
  })

  // Repaint every second while running (all tabs) and the dock badge.
  const tick = setInterval(() => {
    if (timer.running) render()
    ctx.setRightDockBadge(timer.running ? { text: clock(remaining()).slice(0, 2), pulse: false, tone: timer.mode === 'focus' ? 'info' : 'ok' } : null)
  }, 1000)

  const offStorage = ctx.storage.onChange(() => void load().catch(() => {})) // another tab or device changed it
  const offTheme = ctx.onThemeChange(render)

  // ------------------------------------------------------------ white noise (WebAudio, no assets)
  let audio = null
  let sound = 'off'
  let volume = 0.4
  ctx.storage.get('volume').then((v) => typeof v === 'number' && (volume = v))
  const playSound = (kind) => {
    stopSound()
    sound = kind
    if (kind === 'off') return render()
    const ac = new AudioContext()
    const len = ac.sampleRate * 4
    const buf = ac.createBuffer(1, len, ac.sampleRate)
    const data = buf.getChannelData(0)
    let last = 0
    for (let i = 0; i < len; i++) {
      const w = Math.random() * 2 - 1
      if (kind === 'white') data[i] = w * 0.5
      else {
        last = (last + 0.02 * w) / 1.02 // brown: integrated white noise
        data[i] = last * 3.5
      }
    }
    const src = ac.createBufferSource()
    src.buffer = buf
    src.loop = true
    const gain = ac.createGain()
    gain.gain.value = volume
    let node = src
    if (kind === 'rain') {
      const f = ac.createBiquadFilter()
      f.type = 'highpass'
      f.frequency.value = 900
      src.connect(f)
      node = f
    }
    node.connect(gain).connect(ac.destination)
    src.start()
    audio = { ac, gain }
    render()
  }
  const stopSound = () => {
    if (audio) audio.ac.close()
    audio = null
    sound = 'off'
  }
  const setVolume = (v) => {
    volume = v
    if (audio) audio.gain.gain.value = v
    ctx.storage.set('volume', v, { localOnly: true }).catch(() => {}) // per device, never synced
  }

  // ------------------------------------------------------------ views
  /** Registers a view: render(el) draws into the container; returns the mount cleanup. */
  const view = (container, draw) => {
    const fn = () => draw(container)
    views.add(fn)
    fn()
    return () => views.delete(fn)
  }

  const timerBlock = (size) => {
    const left = remaining()
    const pct = timer.total ? 1 - left / timer.total : 0
    const r = size === 'big' ? 110 : size === 'mid' ? 64 : 46
    const c = 2 * Math.PI * r
    return `
      <div class="pp-ring ${timer.mode === 'break' ? 'break' : ''}">
        <svg width="${r * 2 + 16}" height="${r * 2 + 16}"><circle class="track" cx="${r + 8}" cy="${r + 8}" r="${r}" fill="none" stroke-width="7"/>
          <circle class="bar" cx="${r + 8}" cy="${r + 8}" r="${r}" fill="none" stroke-width="7" stroke-linecap="round" stroke-dasharray="${c}" stroke-dashoffset="${c * (1 - pct)}"/></svg>
        <div class="center"><span class="pp-clock">${clock(left)}</span><span class="pp-mode">${timer.mode === 'focus' ? '专注' : '休息'}${timer.running ? '' : ' · 已暂停'}</span></div>
      </div>`
  }
  const controls = () => `
    <div class="pp-actions">
      <button class="db-btn db-btn-primary" data-act="toggle">${timer.running ? '暂停' : remaining() < timer.total ? '继续' : '开始'}</button>
      <button class="db-btn" data-act="reset">重置</button>
      <button class="db-btn" data-act="skip">${timer.mode === 'focus' ? '去休息' : '跳过休息'}</button>
    </div>`
  const soundsHTML = () => `
    <div class="db-stack">
      <div class="db-eyebrow">白噪音</div>
      <div class="pp-sounds">${Object.entries(SOUNDS)
        .map(([k, label]) => `<button class="db-btn pp-sound" data-sound="${k}" aria-pressed="${sound === k}">${label}</button>`)
        .join('')}</div>
      <input class="pp-vol" type="range" min="0" max="1" step="0.05" value="${volume}" aria-label="音量">
    </div>`
  const wire = (el) => {
    el.onclick = (e) => {
      const b = e.target.closest('button')
      if (!b) return
      if (b.dataset.act === 'toggle') toggle()
      else if (b.dataset.act === 'reset') reset()
      else if (b.dataset.act === 'skip') reset(timer.mode === 'focus' ? 'break' : 'focus')
      else if (b.dataset.sound) playSound(b.dataset.sound)
      else if (b.dataset.nav) setTab(b.dataset.nav)
    }
    el.oninput = (e) => e.target.classList.contains('pp-vol') && setVolume(Number(e.target.value))
  }

  const today = () => log.filter((s) => s.at > startOfDay(Date.now()))
  const statsHTML = () => {
    const days = Array.from({ length: 7 }, (_, i) => {
      const from = startOfDay(Date.now()) - (6 - i) * DAY
      const mins = log.filter((s) => s.at >= from && s.at < from + DAY).reduce((n, s) => n + s.minutes, 0)
      return { label: new Date(from).toLocaleDateString('zh-CN', { weekday: 'narrow' }), mins }
    })
    const max = Math.max(30, ...days.map((d) => d.mins))
    const t = today()
    return `
      <div class="pp-stats">
        <div class="db-card pp-stat"><div class="v">${t.length}</div><div class="l">今日番茄</div></div>
        <div class="db-card pp-stat"><div class="v">${t.reduce((n, s) => n + s.minutes, 0)}</div><div class="l">今日专注分钟</div></div>
        <div class="db-card pp-stat"><div class="v">${log.length}</div><div class="l">累计番茄</div></div>
      </div>
      <div class="db-card"><div class="db-eyebrow" style="margin-bottom:10px">近 7 天（分钟）</div>
        <div class="pp-bars">${days.map((d) => `<div style="height:${(d.mins / max) * 100}%" title="${d.mins} 分钟"><span>${d.label}</span></div>`).join('')}</div>
        <div style="height:18px"></div></div>
      <div class="db-card"><div class="db-eyebrow">最近记录</div><div class="pp-list">${
        log
          .slice(-8)
          .reverse()
          .map((s) => `<div class="pp-item"><span>${new Date(s.at).toLocaleString('zh-CN', { hour12: false })}</span><span class="db-mono db-muted">${s.minutes} 分钟</span></div>`)
          .join('') || '<div class="pp-item db-muted">还没有完成的番茄</div>'
      }</div></div>`
  }

  // Page with its own views in the Dashbord secondary sidebar.
  let tab = 'focus'
  const setTab = (t) => {
    tab = t
    navUpdate()
    render()
  }
  const navUpdate = () =>
    ctx.setPageNav(
      [
        { id: 'focus', label: '专注', icon: 'timer' },
        { id: 'stats', label: '统计', icon: 'bar-chart', badge: today().length || undefined },
      ],
      tab,
      setTab,
    )
  ctx.registerPage(({ container, data }) => {
    if (data?.tab === 'stats' || data?.tab === 'focus') tab = data.tab
    navUpdate()
    wire(container)
    return view(container, (el) => {
      // Pages render full-bleed: the plugin owns the whole main area, padding included.
      el.innerHTML =
        tab === 'stats'
          ? `<div class="pp pp-page">${statsHTML()}</div>`
          : `<div class="pp-page"><div class="pp pp-big pp-center db-card">${timerBlock('big')}${controls()}</div>
             <div class="db-card" style="margin-top:14px">${soundsHTML()}</div></div>`
    })
  })

  ctx.registerWidget('mini-timer', ({ container, data }) => {
    wire(container)
    return view(container, (el) => {
      el.innerHTML = `<div class="pp pp-small pp-center">${timerBlock(data?.inSide ? 'small' : 'mid')}${controls()}<div class="db-muted" style="font-size:12px">今日 ${today().length} 个番茄</div></div>`
    })
  })

  ctx.registerRightDock(({ container, data }) => {
    wire(container)
    // data is live: width / collapsed change in place and "db-data-change" fires (no remount, so
    // the white noise keeps playing). Use a compact layout when the panel is narrow.
    const apply = () => {
      container.classList.toggle('pp-compact', data.width < 300)
      container.dataset.collapsed = String(data.collapsed)
    }
    apply()
    container.addEventListener('db-data-change', apply)
    return view(container, (el) => {
      el.innerHTML = `<div class="pp pp-mid" style="padding:16px"><div class="pp-center">${timerBlock('mid')}${controls()}</div>${soundsHTML()}</div>`
    })
  })

  // Notes: "专注记录" blocks (a day's summary, with a snapshot for publishing) and "白噪音" chips.
  ctx.registerNoteReference('session', {
    search: async (q) => {
      const items = Array.from({ length: 14 }, (_, i) => {
        const from = startOfDay(Date.now()) - i * DAY
        const day = log.filter((s) => s.at >= from && s.at < from + DAY)
        const id = localDate(from)
        return { id, title: i === 0 ? `今天（${id}）` : id, subtitle: `${day.length} 个番茄 · ${day.reduce((n, s) => n + s.minutes, 0)} 分钟` }
      })
      return items.filter((it) => !q || it.title.includes(q))
    },
    renderSnapshot: async (ref) => {
      const from = new Date(ref + 'T00:00:00').getTime()
      const day = log.filter((s) => s.at >= from && s.at < from + DAY)
      const hours = Array.from({ length: 24 }, (_, h) => day.filter((s) => new Date(s.at).getHours() === h).reduce((n, s) => n + s.minutes, 0))
      return {
        card: {
          title: `${ref} 专注记录`,
          subtitle: day.length ? `完成 ${day.length} 个番茄` : '这一天没有专注记录',
          metrics: [
            { label: '番茄', value: String(day.length) },
            { label: '专注', value: `${day.reduce((n, s) => n + s.minutes, 0)} 分钟`, tone: 'ok' },
          ],
          sparkline: { points: hours, tone: 'info' },
          updatedAt: new Date().toLocaleString('zh-CN', { hour12: false }),
        },
      }
    },
    // "插入为 Markdown 文本": a plain summary the note keeps even without this plugin.
    toMarkdown: (item) => {
      const from = new Date(item.id + 'T00:00:00').getTime()
      const day = log.filter((s) => s.at >= from && s.at < from + DAY)
      const total = day.reduce((n, s) => n + s.minutes, 0)
      return `**${item.id} 专注记录**：${day.length} 个番茄，共 ${total} 分钟`
    },
    onChipClick: () => ctx.navigate({ tab: 'stats' }),
  })
  ctx.registerNoteReference('track', {
    search: async (q) =>
      Object.entries(SOUNDS)
        .filter(([k]) => k !== 'off')
        .map(([id, title]) => ({ id, title }))
        .filter((it) => !q || it.title.includes(q)),
    onChipClick: (ref) => playSound(ref),
  })

  // Custom settings section (extension center · 设置), below the settings_schema form.
  ctx.registerSettings(({ container }) => {
    const paint = () => {
      container.innerHTML = `<div class="db-row" style="justify-content:space-between;gap:12px">
        <span class="db-muted">已记录 <b class="pp-count">${log.length}</b> 个番茄</span>
        <button type="button" class="db-btn" data-act="clear-log">清空专注记录</button></div>`
    }
    const onClick = async (e) => {
      if (!e.target.closest('[data-act=clear-log]')) return
      log = []
      await ctx.storage.set('log', log)
      render()
      paint()
    }
    paint()
    container.addEventListener('click', onClick)
    const off = ctx.storage.onChange(() => void load().then(paint).catch(() => {}))
    return () => (container.removeEventListener('click', onClick), off())
  })

  ctx.registerCommands([
    { id: 'toggle', title: '番茄钟：开始 / 暂停', run: toggle },
    { id: 'reset', title: '番茄钟：重置', run: () => reset('focus') },
    { id: 'rain', title: '白噪音：雨声', run: () => playSound('rain') },
    { id: 'mute', title: '白噪音：关闭', run: () => (stopSound(), render()) },
  ])

  load()
  return () => {
    clearInterval(tick)
    stopLeader()
    offStorage()
    offTheme()
    stopSound()
    views.clear()
  }
}

function clock(ms) {
  const s = Math.ceil(ms / 1000)
  return `${String(Math.floor(s / 60)).padStart(2, '0')}:${String(s % 60).padStart(2, '0')}`
}

/** "YYYY-MM-DD" in local time (toISOString would give the UTC date, a day off east of UTC). */
function localDate(t) {
  const d = new Date(t)
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`
}

function startOfDay(t) {
  const d = new Date(t)
  d.setHours(0, 0, 0, 0)
  return d.getTime()
}
