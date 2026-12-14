import { api, getConfig, setConfig } from './lib.js'

const $ = (id) => document.getElementById(id)

function status(msg, ok) {
  $('status').textContent = msg
  $('status').className = ok === undefined ? 'muted' : ok ? 'ok-text' : 'err-text'
}

async function main() {
  const cfg = await getConfig()
  $('base').value = cfg.base
  $('token').value = cfg.token
  $('snapshot').checked = cfg.snapshot
  $('badge').checked = cfg.badge && (await chrome.permissions.contains({ permissions: ['tabs'] }))

  $('save').onclick = async () => {
    let base = $('base').value.trim().replace(/\/+$/, '').replace(/\/#.*$/, '')
    const token = $('token').value.trim()
    if (!/^https?:\/\//i.test(base)) return status('地址需以 http:// 或 https:// 开头', false)
    if (!token.startsWith('dbt_')) return status('令牌应以 dbt_ 开头', false)
    $('base').value = base
    status('测试中…')
    try {
      const me = await api('/api/token/self', { cfg: { base, token } })
      await setConfig({ base, token })
      const scopes = me.scopes || []
      const missing = ['collect:write', 'rss:subscribe'].filter((s) => !scopes.includes(s))
      status(`已连接（令牌「${me.name}」）${missing.length ? '，缺少权限：' + missing.join('、') : ''}`, true)
    } catch (e) {
      status('连接失败：' + e.message, false)
    }
  }

  $('snapshot').onchange = () => setConfig({ snapshot: $('snapshot').checked })
  $('badge').onchange = async () => {
    const want = $('badge').checked
    if (want) {
      // Must be requested from the click itself (user gesture).
      const granted = await chrome.permissions.request({ permissions: ['tabs'] })
      $('badge').checked = granted
      await setConfig({ badge: granted })
    } else {
      await setConfig({ badge: false })
      await chrome.permissions.remove({ permissions: ['tabs'] }).catch(() => {})
    }
  }
}

main()
