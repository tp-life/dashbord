#!/usr/bin/env node
// 用一次性数据目录及浏览器验证资料绑定与卡片源码核对。仅操作临时实例，退出后清理本次测试的数据和进程。
import { execFileSync } from 'node:child_process'
import assert from 'node:assert/strict'
import { appendFileSync, globSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const root = mkdtempSync(join(tmpdir(), 'practice-citation-'))
const children = []

/** verify 无参数，返回异步验收任务。源码核对、保存、拒绝失效引用或页面超时都会抛出断言错误。 */
async function verify() {
  // 用本地临时仓库承载两次提交，仅子进程使用该地址映射。协议限定为本机文件，避免在验收时连接远程服务。
  const source = mkdtempSync(join(root, 'source-'))
  const remote = 'https://example.test/research/demo.git'
  const conf = join(root, 'gitconfig')
  writeFileSync(conf, '[url "' + source + '"]\n  insteadOf = ' + remote + '\n')
  /** git 接收字符串参数列表，返回临时仓库内的标准输出，命令失败抛错。显式隔离个人签名、钩子与其他配置。 */
  function git(...args) {
    return execFileSync('git', ['-c', 'user.name=Research', '-c', 'user.email=test@example.test', ...args], {
      cwd: source,
      encoding: 'utf8',
      env: { PATH: process.env.PATH, GIT_CONFIG_GLOBAL: '/dev/null', GIT_CONFIG_NOSYSTEM: '1' },
    }).trim()
  }
  git('init', '-q')
  for (const name of ['oldWrite', 'writeValue']) {
    writeFileSync(join(source, 'path.c'), 'void ' + name + '(void) {}\nvoid start(void) { ' + name + '(); hook->done(); }\n')
    git('add', 'path.c')
    git('commit', '-qm', name)
  }
  const app = await startDashbord(resolve(process.argv[2] || 'bin/dashbord'), join(root, 'data'), children, {
    GIT_CONFIG_GLOBAL: conf,
    GIT_CONFIG_NOSYSTEM: '1',
    GIT_ALLOW_PROTOCOL: 'file',
  })
  const browser = await startChrome(process.env.CHROME || 'google-chrome-stable', root, children)
  const feature = (await app.api('GET', '/api/features')).json.find((f) => f.id === 'practice')
  if (!feature.enabled) assert.equal((await app.api('PUT', '/api/features/practice', { enabled: true })).status, 200)

  /** check 接收浏览器表达式字符串，等待条件成立。超时显示末尾页面文本，便于复核异步加载问题。 */
  async function check(expr) {
    assert.equal(await tab.until(expr, 6500), true, expr + '\n' + (await tab.eval(`document.body.innerText.slice(-1000)`)))
  }
  /** click 接收按钮文字，返回点击完成的异步任务。仅使用可见且可用的按钮，缺失时超时失败。 */
  async function click(label) {
    await check(
      `[...document.querySelectorAll('button,a')].some(b=>{if(!b.getClientRects().length||b.disabled||b.innerText.trim()!==${JSON.stringify(label)})return false;b.click();return true})`,
    )
    await sleep(160)
  }
  const desktop = process.argv.includes('--desktop')
  const tab = await browser.tab(app.base + '/#practice/research', {
    width: desktop ? 1440 : 390,
    height: desktop ? 960 : 844,
    wait: 1300,
  })
  /** fill 接收字段标签与内容，返回模拟真实输入的任务。控件缺失或不接受键入时失败。 */
  async function fill(label, value) {
    await tab.eval(`(()=>{const el=document.querySelector('[aria-label="${label}"]');el.focus();el.select()})()`)
    await tab.type(value)
  }
  // 只通过宿主功能开关、导航和用户可见控件装配源码，避免直接依赖其他模块的存储和内部接口。
  assert.equal((await app.api('PUT', '/api/features/codelab', { enabled: true })).status, 200)
  await tab.eval("location.hash='#practice/repos';location.reload()")
  await click('添加源码仓库')
  await check(`!!document.querySelector('input[placeholder^="https://github.com/"]')`)
  await tab.eval(`document.querySelector('input[placeholder^="https://github.com/"]').focus()`)
  await tab.type(remote)
  await click('克隆并添加')
  await check("document.body.innerText.includes('已就绪')")
  /** pick 接收选择框标签和序号，返回选中后的异步任务。等待目录和版本加载，缺少指定项时由断言报告。 */
  async function pick(label, index) {
    await check(
      `(()=>{const el=document.querySelector('[aria-label="${label}"]');if(!el?.options[${index}]||el.matches(':disabled'))return false;el.selectedIndex=${index};el.dispatchEvent(new Event('change',{bubbles:true}));return true})()`,
    )
    await sleep(180)
  }
  await tab.eval("location.hash='#practice/materials'")
  await click('登记资料')
  await fill('资料名称', '写入路径')
  await tab.eval(
    `(()=>{const el=document.querySelector('[aria-label="资料类型"]');el.value='repository';el.dispatchEvent(new Event('change',{bubbles:true}))})()`,
  )
  await check("!!document.querySelector('[aria-label=仓库相对路径]')")
  await fill('仓库相对路径', 'path.c')
  await fill('源码符号', 'start')
  await click('选择本机仓库')
  await pick('资料源码仓库', 1)
  await click('核对并填入提交位置')
  await check("document.body.innerText.includes('已绑定仓库')")
  await click('保存资料')
  await check("document.body.innerText.includes('核对并打开源码')")
  const item = (await app.api('GET', '/api/practice/materials')).json.items[0]
  assert.equal(item.value.source.edition, git('rev-parse', 'HEAD'))
  assert.equal(item.value.source.line, 2)
  const card = await app.api('POST', '/api/practice/cards', { front: '入口是什么', back: '先读函数', kind: 'qa', status: 'active' })
  assert.ok(card.status < 300, card.text)
  await tab.eval("location.hash='#practice/cards'")
  await click('关联资料')
  await pick('选择卡片出处', 1)
  await click('引用此位置')
  await check("document.body.innerText.includes('已引用 · 1')")
  await click('核对并打开源码')
  await check("document.body.innerText.includes('writeValue')")
  await click('关闭引用源码')
  // 只改临时目录中的克隆文件，不碰工作仓库。相同提交下未保存到版本库的修改也应阻止回跳。
  const files = globSync('**/path.c', { cwd: join(root, 'data') })
  assert.equal(files.length, 1)
  appendFileSync(join(root, 'data', files[0]), '\n// 本机修改\n')
  await click('核对并打开源码')
  await check("document.body.innerText.includes('可保留卡片')&&!document.body.innerText.includes('关闭引用源码')")
  assert.equal((await app.api('PUT', '/api/features/codelab', { enabled: false })).status, 200)
  await tab.eval('location.reload()')
  await click('关联资料')
  await click('核对并打开源码')
  await check("document.body.innerText.includes('可保留卡片')&&document.body.innerText.includes('入口是什么')")
  console.log('通过源码登记、提交和行号核对、卡片回跳、未提交修改与停用保护')
  browser.close()
}
try {
  await verify()
} finally {
  for (const child of children) child.kill()
  await sleep(400)
  rmSync(root, { recursive: true, force: true, maxRetries: 3 })
}
