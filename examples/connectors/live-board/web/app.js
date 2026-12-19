// Relative URLs only: resolved against the page's own address, so they follow Dashbord's embed
// prefix (or "/" when the page is opened directly). No cookies or localStorage: the page runs in
// an opaque-origin sandbox when embedded, and optionally syncs theme tokens & host Toasts through
// DashbordEmbed.connect() (Architecture Plan §6.5).
const list = document.getElementById('list')
const status = document.getElementById('status')
const form = document.getElementById('form')
const input = document.getElementById('text')
const bridgeBadge = document.getElementById('bridge-badge')
const pingHostBtn = document.getElementById('ping-host')
const seen = new Set()

let hostBridge = null

if (window.DashbordEmbed && typeof window.DashbordEmbed.connect === 'function') {
  window.DashbordEmbed.connect().then((bridge) => {
    hostBridge = bridge
    if (bridge.embedded) {
      bridgeBadge.hidden = false
      bridgeBadge.textContent = `沙箱已桥接 · ${bridge.getTheme() === 'dark' ? '深色' : '浅色'}`
      pingHostBtn.hidden = false
      bridge.onThemeChange((nextTheme) => {
        bridgeBadge.textContent = `沙箱已桥接 · ${nextTheme === 'dark' ? '深色' : '浅色'}`
      })
    }
  })
}

pingHostBtn?.addEventListener('click', async () => {
  if (!hostBridge || !hostBridge.embedded) return
  try {
    await hostBridge.ui.toast({ message: '来自严格沙箱 Iframe 的实时问候！', tone: 'ok' })
    await hostBridge.media.playSfx('chime')
  } catch (err) {
    console.warn('host bridge toast error:', err)
  }
})

function render(m) {
  const key = m.key || String(m.id)
  if (seen.has(key)) return
  seen.add(key)
  const li = document.createElement('li')
  const time = document.createElement('time')
  time.textContent = new Date(m.at).toLocaleTimeString()
  const text = document.createElement('span')
  text.textContent = m.text
  li.append(text, time)
  list.prepend(li)
}

async function load() {
  const r = await fetch('api/messages')
  if (!r.ok) throw new Error('HTTP ' + r.status)
  const { messages } = await r.json()
  messages.forEach(render)
}

let retry = 1000
function connect() {
  const u = new URL('api/ws', location.href)
  u.protocol = u.protocol === 'https:' ? 'wss:' : 'ws:'
  const ws = new WebSocket(u)
  ws.onopen = () => {
    retry = 1000
    status.textContent = '实时'
    status.dataset.state = 'ok'
    load().catch(() => {})
  }
  ws.onmessage = (ev) => {
    const msg = JSON.parse(ev.data)
    if (msg.type === 'message') render(msg.message)
  }
  ws.onclose = () => {
    status.textContent = '已断开，重连中…'
    status.dataset.state = 'off'
    setTimeout(connect, retry)
    retry = Math.min(retry * 2, 15000)
  }
}

form.addEventListener('submit', async (ev) => {
  ev.preventDefault()
  const text = input.value.trim()
  if (!text) return
  input.value = ''
  const r = await fetch('api/messages', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ text }),
  })
  if (r.ok) {
    render(await r.json())
    if (hostBridge && hostBridge.embedded) {
      hostBridge.ui.toast({ message: '留言已发布', tone: 'ok' }).catch(() => {})
    }
  }
})

load().catch((e) => (status.textContent = '加载失败：' + e.message))
connect()
