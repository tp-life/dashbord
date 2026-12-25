#!/usr/bin/env node
// Browser end-to-end check of managed external connectors (workbench-managed-v1,
// docs/plans/service-registry-architecture.md §9 / Phase 4) on a real Dashbord binary:
//
//  - examples/connectors/task-shelf is packaged with its pack.sh and imported in 扩展中心 ›
//    添加外部连接器 › 导入本地压缩包: preview (offline manifest, permissions) → confirm;
//  - the panel starts the program itself (Unix socket, per-launch token, own data directory), its
//    ESM UI mounts on the connector page and its API answers through the same-origin proxy;
//  - killing the program is answered with backoff restarts until the circuit opens (crash alert
//    in the activity feed, 「已熔断」 in the UI), 「启动」 recovers it;
//  - disabling it on this device, stopping the panel (SIGTERM) and crashing the panel (SIGKILL,
//    Linux) leave no process behind; a restarted panel starts it again.
//
//   node scripts/e2e-managed.mjs [--bin bin/dashbord] [--chrome google-chrome-stable]

import { execFileSync } from 'node:child_process'
import { existsSync, mkdtempSync, readdirSync, readFileSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const arg = (name, def) => {
  const i = process.argv.indexOf(`--${name}`)
  return i > 0 ? process.argv[i + 1] : def
}
const BIN = resolve(arg('bin', 'bin/dashbord'))
const CHROME = arg('chrome', process.env.CHROME || 'google-chrome-stable')
// Short paths: the connector's Unix socket lives under <data>/run (sun_path is ~104 bytes).
const work = mkdtempSync(join(existsSync('/tmp') ? '/tmp' : tmpdir(), 'wb-e2e-'))
const children = []
let failures = 0
let total = 0

function check(name, ok, got) {
  total++
  if (ok) console.log(`ok    ${name}`)
  else {
    failures++
    console.log(`FAIL  ${name}`, got === undefined ? '' : JSON.stringify(got))
  }
}

const alive = (pid) => {
  if (!pid) return false
  try {
    process.kill(pid, 0)
    return true
  } catch {
    return false
  }
}

async function waitFor(fn, ms = 10000, step = 200) {
  let v
  for (let waited = 0; waited <= ms; waited += step) {
    v = await fn()
    if (v) return v
    await sleep(step)
  }
  return v
}

const clickTestId = (id) => `(()=>{const b=document.querySelector('[data-testid=${JSON.stringify(id)}]'); if(!b || b.disabled) return false; b.click(); return true})()`

async function main() {
  // ---------------------------------------------------------------- package
  execFileSync('bash', ['examples/connectors/task-shelf/pack.sh'], { stdio: 'ignore' })
  const dist = 'examples/connectors/task-shelf/dist'
  const pkgName = readdirSync(dist).find((f) => /^task-shelf_.*_(linux|darwin)_[a-z0-9]+\.tar\.gz$/.test(f))
  check('pack.sh builds a platform package', !!pkgName, readdirSync(dist))
  const pkg = readFileSync(join(dist, pkgName))
  const dataDir = join(work, 'A')

  const A = await startDashbord(BIN, dataDir, children)
  const chrome = await startChrome(CHROME, work, children)
  const proc = async () => (await A.api('GET', '/api/connectors/dynamic/task-shelf/managed')).json?.managed?.process || {}
  try {
    // ---------------------------------------------------------------- import → preview → confirm (UI)
    const t = await chrome.tab(`${A.base}/#home`, { wait: 4000 })
    await t.eval(`window.dispatchEvent(new CustomEvent('dashbord:open-connectors', { detail: 'connector:new' }))`)
    check('添加外部连接器 offers GitHub / 压缩包 / 远程地址', (await t.until(`['github','archive','remote'].every(k=>!!document.querySelector('[data-testid=connector-source-'+k+']'))`, 8000)) === true)
    await t.eval(clickTestId('connector-source-archive'))
    await t.until(`!!document.querySelector('input[type=file][accept*=".tar.gz"]')`, 4000)
    const b64 = pkg.toString('base64')
    await t.eval(`(()=>{const bin=atob(${JSON.stringify(b64)}); const u=new Uint8Array(bin.length); for(let i=0;i<bin.length;i++) u[i]=bin.charCodeAt(i);
      const f=new File([u], ${JSON.stringify(pkgName)}, {type:'application/gzip'}); const dt=new DataTransfer(); dt.items.add(f);
      const i=document.querySelector('input[type=file][accept*=".tar.gz"]'); i.files=dt.files; i.dispatchEvent(new Event('change',{bubbles:true})); return true})()`)
    const preview = await t.until(`(()=>{const p=document.querySelector('[data-testid=managed-preview]'); return p ? p.innerText : ''})()`, 15000)
    check('preview shows the offline manifest, runtime and permissions', /Task Shelf/.test(preview) && /v1\.1\.0/.test(preview) && /Unix Socket/.test(preview) && /notify/.test(preview), preview)
    check('nothing is installed before the confirmation', !existsSync(join(dataDir, 'tools', 'task-shelf')))
    check('confirm installs and starts it', (await t.until(clickTestId('managed-confirm'), 4000)) === true)
    const running = await waitFor(async () => ((await proc()).state === 'running' ? await proc() : null), 20000)
    check('the panel runs the program (Unix socket)', running?.state === 'running' && running?.transport === 'unix' && alive(running?.pid), running)
    const list = (await A.api('GET', '/api/connectors/dynamic')).json?.connectors || []
    const v = list.find((c) => c.id === 'task-shelf')
    check('registration is managed, enabled and per-device', v?.runtime_mode === 'managed' && v?.local_state === 'enabled' && v?.scope === 'per_device' && v?.managed?.source === 'local_archive', v)
    check('notify was granted from the preview', (v?.granted_perms || []).includes('notify'), v?.granted_perms)

    // ---------------------------------------------------------------- proxy, data dir, UI
    const created = await A.api('POST', '/api/x/task-shelf/items', { title: 'e2e 托管条目', url: 'https://example.com/m' }, { Authorization: 'Bearer browser-token' })
    check('API proxy reaches the program (token injected server-side)', created.status === 200 && created.json?.title === 'e2e 托管条目', created.text)
    check('the program keeps its data in its own data directory', existsSync(join(dataDir, 'connectors-data', 'task-shelf', 'items.json')))
    await t.key('Escape', 600) // close the extension center
    await t.navigate(`${A.base}/#task-shelf`, 4500)
    const mounted = await t.until(
      `(()=>{const q=(r)=>r.querySelector('input[placeholder="搜索标题、链接、备注"]'); if(q(document)) return document.body.innerText.includes('e2e 托管条目') || 'mounted';
        for (const h of document.querySelectorAll('*')) if (h.shadowRoot && q(h.shadowRoot)) return h.shadowRoot.textContent.includes('e2e 托管条目') || 'mounted'; return false})()`,
      12000,
    )
    check('its ESM UI mounts on the connector page and lists the item', mounted === true, { mounted, hash: await t.eval('location.hash'), text: await t.eval('document.body.innerText.slice(0,300)') })

    // ---------------------------------------------------------------- crash → backoff → circuit
    let pid = running.pid
    let state = ''
    for (let i = 0; i < 6 && state !== 'crashed'; i++) {
      try {
        process.kill(pid, 'SIGKILL')
      } catch {}
      const next = await waitFor(async () => {
        const p = await proc()
        return (p.state === 'running' && p.pid && p.pid !== pid) || p.state === 'crashed' ? p : null
      }, 30000)
      state = next?.state || ''
      pid = next?.pid || 0
    }
    const crashed = await proc()
    check('repeated crashes open the circuit (no more restarts)', crashed.state === 'crashed' && /连续崩溃/.test(crashed.last_error || ''), crashed)
    const feed = (await A.api('GET', '/api/activity?limit=50')).json
    const items = Array.isArray(feed) ? feed : feed?.items || feed?.activities || []
    check('the activity feed records the crash alert', JSON.stringify(items).includes('连续崩溃'), JSON.stringify(items).slice(0, 400))
    await t.eval(`window.dispatchEvent(new CustomEvent('dashbord:open-connectors', { detail: 'connector:task-shelf' }))`)
    check('the extension center shows 已熔断', (await t.until(`document.body.innerText.includes('已熔断')`, 8000)) === true)
    const started = await A.api('POST', '/api/connectors/dynamic/task-shelf/managed', { action: 'start' })
    const back = await proc()
    check('「启动」 recovers it', started.status === 200 && back.state === 'running' && alive(back.pid), back)
    const kept = await A.api('GET', '/api/x/task-shelf/items')
    check('its data survived the crashes', (kept.json?.items || []).some((it) => it.title === 'e2e 托管条目'), kept.text)

    // ---------------------------------------------------------------- disable / stop / crash the panel
    await A.api('PUT', '/api/connectors/dynamic/task-shelf/local', { enabled: false })
    check('disabling on this device stops the process', !!(await waitFor(async () => !alive(back.pid), 8000)), back.pid)
    await A.api('PUT', '/api/connectors/dynamic/task-shelf/local', { enabled: true })
    const again = await waitFor(async () => ((await proc()).state === 'running' ? await proc() : null), 15000)
    check('enabling starts it again', alive(again?.pid), again)

    check('no console errors or uncaught exceptions', chrome.errors.length === 0, chrome.errors)
    await t.close()

    const panel = children[0]
    panel.kill('SIGTERM')
    await waitFor(async () => panel.exitCode !== null || panel.signalCode !== null, 15000)
    check('stopping the panel (SIGTERM) stops the program', !!(await waitFor(async () => !alive(again?.pid), 8000)), again?.pid)
    check('the socket is removed', !existsSync(join(dataDir, 'run', 'task-shelf.sock')))

    // A new panel on the same data directory starts it; crashing that panel leaves no orphan.
    const B = await startDashbord(BIN, dataDir, children)
    const reproc = async () => (await B.api('GET', '/api/connectors/dynamic/task-shelf/managed')).json?.managed?.process || {}
    const restarted = await waitFor(async () => ((await reproc()).state === 'running' ? await reproc() : null), 20000)
    check('a restarted panel starts the enabled managed connector', alive(restarted?.pid), restarted)
    if (process.platform === 'linux') {
      const panelB = children[children.length - 1]
      panelB.kill('SIGKILL')
      check('crashing the panel (SIGKILL) leaves no orphan (Pdeathsig)', !!(await waitFor(async () => !alive(restarted?.pid), 8000)), restarted?.pid)
    }
  } finally {
    chrome.close()
  }
}

main()
  .catch((e) => {
    failures++
    console.error('FAIL  run aborted:', e)
  })
  .finally(() => {
    for (const c of children) c.kill('SIGKILL')
    setTimeout(() => {
      rmSync(work, { recursive: true, force: true })
      console.log(`\n${total - failures}/${total} checks passed`)
      process.exit(failures ? 1 : 0)
    }, 800)
  })
