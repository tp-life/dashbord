import { pendingClips, discardClip, retryClips, FEATURE_SCOPES, api, downloadExtensionZip, getConfig, olderVersion, setConfig } from './lib.js'

const $ = (id) => document.getElementById(id)

function status(msg, ok) {
  $('status').textContent = msg
  $('status').className = ok === undefined ? 'muted' : ok ? 'ok-text' : 'err-text'
}

/** Lists which features the token allows. */
function showScopes(me, cfg) {
  const scopes = me.scopes || []
  const list = $('scopes')
  list.textContent = ''
  for (const f of FEATURE_SCOPES) {
    const li = document.createElement('li')
    const ok = scopes.includes(f.scope)
    li.className = ok ? 'ok' : 'no'
    li.textContent = f.label + (ok ? '' : '（令牌没有这项权限，需要在面板重新生成）')
    list.append(li)
  }
  list.hidden = false
  const mine = chrome.runtime.getManifest().version
  const up = $('update')
  up.hidden = !(me.extension_version && olderVersion(mine, me.extension_version))
  if (!up.hidden) {
    up.textContent = `当前扩展 ${mine}，Dashbord 自带 ${me.extension_version}：`
    const a = document.createElement('a')
    a.className = 'link'
    a.href = '#'
    a.textContent = '下载新版'
    a.onclick = async (ev) => {
      ev.preventDefault()
      try {
        await downloadExtensionZip(cfg)
      } catch (e) {
        status('下载新版扩展失败：' + e.message, false)
      }
    }
    up.append(a, '，解压覆盖原文件夹后在 chrome://extensions 点「重新加载」。')
  }
}

function renderResident(on) {
  for (const el of $('resident').querySelectorAll('input, textarea')) el.disabled = !on
  $('resident').style.opacity = on ? '' : '0.55'
}

/** 设置页展示当前连接对应的本机剪藏摘要。无参数和返回值，读写错误在队列旁提示。 */
function initPending() {
  const list = $('pending-clips')
  const message = $('pending-status')
  const retry = $('retry-clips')
  let revision = 0
  let busy = false

  /** 刷新待发条目。无参数，异步完成。连接切换或多次存储通知时只应用最后一次读取。 */
  async function render() {
    const current = ++revision
    try {
      const rows = await pendingClips()
      if (current !== revision) return
      list.replaceChildren()
      retry.disabled = busy || !rows.length
      message.textContent = busy ? '正在处理…' : rows.length ? '待发 ' + rows.length + ' 条' : '没有待发剪藏'
      for (const row of rows) {
        const item = document.createElement('li')
        const info = document.createElement('div')
        const meta = document.createElement('div')
        meta.className = 'muted'
        meta.textContent = new Date(row.createdAt).toLocaleString() + ' · ' + row.reason
        // 标题、摘抄和备注均来自不受信任的网页或用户输入，只当作文本展示。
        info.textContent = row.title + (row.note ? ' · ' + row.note : '')
        info.append(meta)
        const button = document.createElement('button')
        button.className = 'btn'
        button.textContent = '丢弃'
        button.disabled = busy
        button.onclick = () => {
          if (confirm('永久丢弃本机待发剪藏「' + row.title + '」？此操作无法撤销。')) void act(row.key)
        }
        item.append(info, button)
        list.append(item)
      }
    } catch (err) {
      if (current === revision) message.textContent = '无法读取待发剪藏：' + err.message
    }
  }

  /** key 为可选的待删除记录键，省略则重试当前连接。异步完成，失败保留其他条目并显示原因。 */
  async function act(key) {
    if (busy) return
    busy = true
    retry.disabled = true
    message.textContent = '正在处理…'
    let failure = ''
    try {
      if (key) await discardClip(key)
      else await retryClips()
    } catch (err) {
      failure = err.message
    } finally {
      busy = false
      await render()
      if (failure) message.textContent = failure
    }
  }

  retry.onclick = () => void act()
  chrome.storage.local.onChanged.addListener(changes => {
    if (changes.base || changes.token) list.replaceChildren()
    if (changes.base || changes.token || Object.keys(changes).some(key => key.startsWith('pending.clip.'))) void render()
  })
  void render()
}

/** 初始化扩展设置。无参数，异步完成，连接和权限问题在页面中反馈。 */
async function main() {
  initPending()
  const cfg = await getConfig()
  $('base').value = cfg.base
  $('token').value = cfg.token
  $('snapshot').checked = cfg.snapshot
  $('badge').checked = cfg.badge && (await chrome.permissions.contains({ permissions: ['tabs'] }))
  const granted = await chrome.permissions.contains({ origins: ['<all_urls>'] })
  $('alwaysOn').checked = cfg.alwaysOn && granted
  renderResident($('alwaysOn').checked)
  for (const k of ['selectionBar', 'restoreHighlights', 'tripleKeyEnabled']) {
    $(k).checked = cfg[k]
    $(k).onchange = () => setConfig({ [k]: $(k).checked })
  }
  for (const k of Object.keys(cfg.tripleKeys)) {
    const input = $('key-' + k)
    input.value = cfg.tripleKeys[k]
    input.onchange = async () => {
      const v = input.value.trim().toLowerCase()
      if (v && !/^[a-z0-9]$/.test(v)) {
        input.value = cfg.tripleKeys[k]
        return
      }
      cfg.tripleKeys[k] = v
      await setConfig({ tripleKeys: cfg.tripleKeys })
    }
  }
  $('disabledHosts').value = (cfg.disabledHosts || []).join('\n')
  $('disabledHosts').onchange = () =>
    setConfig({
      disabledHosts: [...new Set($('disabledHosts').value.split(/[\s,，]+/).map((h) => h.trim().toLowerCase().replace(/^https?:\/\//, '').replace(/\/.*$/, '')).filter(Boolean))],
    })

  if (cfg.base && cfg.token) api('/api/token/self', { cfg }).then((me) => showScopes(me, cfg), () => {})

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
      status(`已连接（令牌「${me.name}」）`, true)
      showScopes(me, { base, token })
    } catch (e) {
      status('连接失败：' + e.message, false)
    }
  }

  $('snapshot').onchange = () => setConfig({ snapshot: $('snapshot').checked })
  $('badge').onchange = async () => {
    const want = $('badge').checked
    if (want) {
      // Must be requested from the click itself (user gesture).
      const ok = await chrome.permissions.request({ permissions: ['tabs'] })
      $('badge').checked = ok
      await setConfig({ badge: ok })
    } else {
      await setConfig({ badge: false })
      await chrome.permissions.remove({ permissions: ['tabs'] }).catch(() => {})
    }
  }
  $('alwaysOn').onchange = async () => {
    const want = $('alwaysOn').checked
    if (want) {
      const ok = await chrome.permissions.request({ origins: ['<all_urls>'] })
      $('alwaysOn').checked = ok
      await setConfig({ alwaysOn: ok })
    } else {
      await setConfig({ alwaysOn: false })
      await chrome.permissions.remove({ origins: ['<all_urls>'] }).catch(() => {})
    }
    renderResident($('alwaysOn').checked)
  }
}

main()
