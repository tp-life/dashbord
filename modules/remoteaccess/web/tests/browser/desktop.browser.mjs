/** 浏览器组件验收入口。由 TestBrowserDesktop 提供临时目录、回环服务、RFB 地址与 Chrome 路径。 */
import { startChrome } from '../../../../../scripts/lib/e2e-harness.mjs'
import { build } from '../../../../../web/node_modules/vite/dist/node/index.js'
import tailwind from '../../../../../web/node_modules/@tailwindcss/vite/dist/index.mjs'
import { writeFileSync } from 'node:fs'
import { resolve } from 'node:path'
import assert from 'node:assert/strict'

const [dir, url, addr, chrome, sshAddr] = process.argv.slice(2)
const root = resolve('../../web')
const children = []
const entry = resolve('web/tests/desktop.fixture.jsx')
await build({
  root,
  configFile: false,
  logLevel: 'error',
  plugins: [tailwind()],
  esbuild: { jsx: 'automatic' },
  resolve: {
    dedupe: [
      'react',
      'react-dom',
      '@workbench/shell',
      '@workbench/ui',
      '@novnc/novnc',
      'lucide-react',
      '@xterm/xterm',
      '@xterm/addon-fit',
      'guacamole-common-js',
    ],
  },
  build: {
    target: 'es2022',
    outDir: dir,
    copyPublicDir: false,
    emptyOutDir: false,
    rollupOptions: { input: entry, output: { entryFileNames: 'test.js', assetFileNames: 'test.[ext]' } },
  },
})
writeFileSync(
  resolve(dir, 'index.html'),
  '<meta charset="utf-8"><link rel="stylesheet" href="/test.css"><main id="root" style="height:100dvh"></main><script type="module" src="/test.js"></script>',
)
const browser = await startChrome(chrome, dir, children)
try {
  const t = await browser.tab(url, {
    wait: 400,
    before: `
    // 仅记录测试页创建的真实 WebSocket 句柄，允许模拟断线，不改写协议消息。
    window.streams=[]
    window.WebSocket=new Proxy(WebSocket,{construct(target,args){
      const socket=Reflect.construct(target,args)
      window.streams.push(socket)
      return socket
    }})
 `,
  })
  const button = 'document.querySelector(\'button[title^="打开终端"]\')'
  assert.equal(await t.until('!!' + button), true, browser.errors.join('\n'))
  // 使用真实连接向导和端口输入，覆盖准备、建会话、附着及口令认证的完整路径。
  const desktopButton = `document.querySelector('button[title^="打开桌面"]')`
  await t.eval(desktopButton + '.click()')
  const byText = (label) =>
    `Array.from(document.querySelectorAll('button')).find(el=>el.textContent.trim()===${JSON.stringify(label)} && !el.disabled)`
  assert.equal(await t.until('!!' + byText('立即连接')), true)
  await t.eval(`${byText('VNC (5900)')}.click()`)
  assert.equal(await t.until("document.querySelector('input[type=number]')?.value==='5900'"), true)
  const fill = (selector, value) =>
    t.eval(
      `(()=>{const input=document.querySelector(${JSON.stringify(selector)}); input.focus(); Object.getOwnPropertyDescriptor(HTMLInputElement.prototype,'value').set.call(input,${JSON.stringify(value)});input.dispatchEvent(new Event('input',{bubbles:true}));input.blur();return true})()`,
    )
  await fill('input[type=number]', addr.split(':').at(-1))
  assert.equal(await t.until('!!' + byText('立即连接')), true)
  await fill('input[type=password]', 'test-only')
  await t.eval(byText('立即连接') + '.click()')
  const pixel = "document.querySelector('canvas')?.getContext('2d')?.getImageData(15,15,1,1).data[1]"
  const painted = await t.until(pixel + '===211')
  const size = await t.eval("document.querySelector('canvas')?.getBoundingClientRect().width")
  console.log({ painted, size, errors: browser.errors, body: await t.eval('document.body.innerText.slice(-260)') })
  assert.equal(painted, true, '浏览器未绘制真实 RFB 色块')
  assert.equal(await t.until("document.body.innerText.includes('已连接')"), true)
  assert.equal(await t.eval("(()=>{const c=document.querySelector('canvas'), r=c.getBoundingClientRect();return document.elementFromPoint(r.x+r.width/2,r.y+r.height/2)===c})()"), true, '工作区不能遮挡画布')
  await t.eval("window.firstCanvas=document.querySelector('canvas');true")
  await t.eval(button + '.click()')
  const terminal = await t.until('document.body.innerText.includes("快速终端 ·")', 2000)
  console.log({ terminal })
  assert.equal(terminal, true, '桌面侧栏的终端按钮必须打开快速终端')
  assert.equal(
    await t.eval("document.body.innerText.includes('普通 SSH') && !document.body.innerText.includes('VNC (5900)')"),
    true,
  )
  // Mac 默认直接进入密码登录，不需要先手动切换普通 SSH。
  assert.equal(await t.until("!!document.querySelector('input[type=password]') && !!" + byText('立即连接')), true)
  await fill('input[type=number]', sshAddr.split(':').at(-1))
  assert.equal(await t.until('!!' + byText('立即连接')), true)
  await fill('input[type=password]', 'test-only')
  await t.eval(byText('立即连接') + '.click()')
  const verify = await t.until("document.body.innerText.includes('SHA256:')")
  assert.equal(verify, true, await t.eval('document.body.innerText.slice(-450)'))
  await fill('input[type=password]', 'slow-invalid')
  await t.eval(
    "Array.from(document.querySelectorAll('label')).find(el=>el.innerText.includes('我已核实')).querySelector('input').click()",
  )
  await t.eval(byText('确认新指纹并连接') + '.click()')
  assert.equal(await t.until("document.body.innerText.includes('SSH 认证') && !!document.querySelector('input[type=password]')"), true, '慢认证失败后向导应保留错误和重试入口')
  await fill('input[type=password]', 'test-only')
  await t.eval(byText('确认新指纹并连接') + '.click()')
  const shell = "document.querySelector('.xterm-rows')?.textContent.includes('RA-SHELL-READY')"
  assert.equal(await t.until(shell), true, await t.eval('document.body.innerText.slice(-480)'))
  await t.eval("window.terminalNode=document.querySelector('.xterm');window.streams.at(-1).close()")
  assert.equal(await t.until('!!' + byText('续接')), true)
  await t.eval(byText('续接') + '.click()')
  assert.equal(
    await t.until(
      "window.streams.at(-1).readyState===1 && window.terminalNode===document.querySelector('.xterm') && " + shell,
    ),
    true,
  )
  await t.eval("document.querySelector('.xterm-helper-textarea').focus()")
  await t.type('RECONNECTED')
  assert.equal(await t.until("document.querySelector('.xterm-rows').textContent.includes('RECONNECTED')"), true)

  await t.type('!')
  assert.equal(await t.until("document.body.innerText.includes('远端 Shell 已退出')"), true, '远端退出后应保留标签及原因')
  await t.eval(byText('重新配置连接') + '.click()')
  assert.equal(await t.until("document.body.innerText.includes('快速终端 ·')"), true)
  await t.eval(byText('取消') + '.click()')
  await t.eval(`Array.from(document.querySelectorAll('button[title^="打开桌面"]')).find(el=>el.offsetWidth>0).click()`)
  assert.equal(await t.until("document.body.innerText.includes('远程桌面 ·')"), true)
  await t.eval(byText('取消') + '.click()')
  assert.equal(await t.until("window.firstCanvas===document.querySelector('canvas') && " + pixel + '===211'), true)
  await t.eval("document.getElementById('root').style.width='720px'")
  assert.equal(
    await t.until(
      'window.firstCanvas.getBoundingClientRect().width<=470 && window.firstCanvas.getBoundingClientRect().width>400',
    ),
    true,
  )
  await t.eval("document.querySelector('button[title=收起设备面板]')?.click()")
  assert.equal(await t.until('window.firstCanvas.getBoundingClientRect().width>640'), true)
  await t.reload(500)
  assert.equal(await t.until("document.body.innerText.includes('输入 VNC 认证凭据')"), true)
  await fill('input[type=password]', 'test-only')
  await t.eval(byText('提交认证') + '.click()')
  assert.equal(await t.until(pixel + '===211', 6000), true, '握手完成但首帧缺失时，应自动重新请求完整画面')
  await t.eval("document.querySelector('button[title=重新连接]').click()")
  assert.equal(await t.until(pixel + '===0'), true)
  assert.equal(await t.until(pixel + '===211', 9500), true, '画面持续全黑时，应改用兼容编码重新请求完整画面')
  assert.equal(await t.until("document.body.innerText.includes('已连接')"), true)
  // 手动补帧不得重建 WebSocket 或再次发送认证材料。
  const streamsBeforeRefresh = await t.eval('window.streams.length')
  await t.eval(byText('刷新画面') + '.click()')
  assert.equal(await t.until("document.body.innerText.includes('已连接') && " + pixel + '===211'), true)
  assert.equal(await t.eval('window.streams.length'), streamsBeforeRefresh)
  const sidebar = "document.querySelector('button[title=收起设备面板]').parentElement.parentElement.parentElement"
  assert.ok(await t.eval(sidebar + '.offsetWidth >= 310'), '默认设备面板需容纳常用操作和管理图标')
  assert.ok(await t.eval(`Array.from(document.querySelectorAll('button[title^="打开"]')).filter(b=>b.title.includes('按住')).every(b=>b.offsetHeight<28 && b.scrollWidth<=b.clientWidth)`), '常用操作不能折成两行或挤出容器')
  // 在同一页面另开 RDP，验证两个桌面的绘图和焦点彼此独立。
  await t.eval(desktopButton + '.click()')
  assert.equal(await t.until('!!' + byText('立即连接')), true)
  await t.eval(byText('RDP (3389)') + '.click()')
  assert.equal(
    await t.until("document.querySelector('input[type=number]')?.value==='3389' && !!" + byText('立即连接')),
    true,
  )
  await fill('input[placeholder*="administrator"]', 'fixture')
  await fill('input[type=password]', 'test-only')
  await t.eval(byText('立即连接') + '.click()')
  const guacPixel =
    "Array.from(document.querySelectorAll('canvas')).some(c => getComputedStyle(c).visibility === 'visible' && c.getBoundingClientRect().width > 900 && c.getContext('2d')?.getImageData(15,15,1,1).data[0] === 239)"
  assert.equal(await t.until(guacPixel), true, await t.eval('document.body.innerText.slice(-400)'))
  assert.deepEqual(browser.errors, [])
  assert.ok(size > 900, '画布未放大到可用宽度')
  await t.close()
} finally {
  browser.close()
  for (const child of children) child.kill()
}
