// Relative URLs only: resolved against the page's own address, so they follow Dashbord's embed
// prefix (or "/" when the page is opened directly). No cookies or localStorage: the page runs in
// an opaque-origin sandbox when embedded.
const list = document.getElementById('list')
const status = document.getElementById('status')
const form = document.getElementById('form')
const input = document.getElementById('text')
const seen = new Set()

function render(m) {
  if (seen.has(m.id)) return
  seen.add(m.id)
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
  const r = await fetch('api/messages', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ text }) })
  if (r.ok) render(await r.json())
})

load().catch((e) => (status.textContent = '加载失败：' + e.message))
connect()
