#!/usr/bin/env node
// 用一次性数据目录及浏览器验证研究任务、闭卷核对与归档。仅操作临时实例，退出后清理本次测试的数据和进程。
import { execFileSync } from 'node:child_process'
import assert from 'node:assert/strict'
import { mkdtempSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const root = mkdtempSync(join(tmpdir(), 'practice-research-'))
const children = []

/** verify 无参数，返回异步验收任务。研究保存、复述、恢复或页面超时都会抛出断言错误。 */
async function verify() {
  // 用本地临时仓库承载两次提交，仅子进程使用该地址映射。协议限定为本机文件，避免在验收时连接远程服务。
  const source = mkdtempSync(join(root, 'source-'))
  const remote = 'https://example.test/research/demo.git'
  const conf = join(root, 'gitconfig')
  writeFileSync(conf, '[url "' + source + '"]\n  insteadOf = ' + remote + '\n')
  /** git 接收字符串参数列表，返回临时仓库内的标准输出，命令失败抛错。显式隔离个人签名、钩子与其他配置。 */
  function git(...args) {
    return execFileSync('git', ['-c','user.name=Research','-c','user.email=test@example.test', ...args], {
      cwd: source, encoding: 'utf8', env: { PATH: process.env.PATH, GIT_CONFIG_GLOBAL: '/dev/null', GIT_CONFIG_NOSYSTEM: '1' }
    }).trim()
  }
  git('init', '-q')
  for (const name of ['oldWrite','writeValue']) {
    writeFileSync(join(source, 'path.c'), 'void ' + name + '(void) {}\nvoid start(void) { ' + name + '(); hook->done(); }\n')
    git('add', 'path.c')
    git('commit', '-qm', name)
  }
  const app = await startDashbord(resolve(process.argv[2] || 'bin/dashbord'), join(root, 'data'), children, { GIT_CONFIG_GLOBAL: conf, GIT_CONFIG_NOSYSTEM: '1', GIT_ALLOW_PROTOCOL: 'file' })
  const browser = await startChrome(process.env.CHROME || 'google-chrome-stable', root, children)
  const feature = (await app.api('GET', '/api/features')).json.find(f => f.id === 'practice')
  if (!feature.enabled) assert.equal((await app.api('PUT', '/api/features/practice', { enabled: true })).status, 200)

  /** check 接收浏览器表达式字符串，等待条件成立。超时显示末尾页面文本，便于复核异步加载问题。 */
  async function check(expr) {
    assert.equal(await tab.until(expr, 6500), true, expr + '\n' + await tab.eval(`document.body.innerText.slice(-1000)`))
  }
  /** click 接收按钮文字，返回点击完成的异步任务。仅使用可见且可用的按钮，缺失时超时失败。 */
  async function click(label) {
    await check(`[...document.querySelectorAll('button,a')].some(b=>{if(!b.getClientRects().length||b.disabled||b.innerText.trim()!==${JSON.stringify(label)})return false;b.click();return true})`)
    await sleep(160)
  }
  const desktop = process.argv.includes('--desktop')
  const tab = await browser.tab(app.base + '/#practice/research', { width: desktop ? 1440 : 390, height: desktop ? 960 : 844, wait: 1300 })
  /** fill 接收字段标签与内容，返回模拟真实输入的任务。控件缺失或不接受键入时失败。 */
  async function fill(label, value) {
    await tab.eval(`(()=>{const el=document.querySelector('[aria-label="${label}"]');el.focus();el.select()})()`)
    await tab.type(value)
  }
  await click('新建研究任务')
  await click('填入 Redis SET 手写示例')
  await fill('路径笔记', '闭卷时隐藏的内容')
  await click('保存研究任务')
  await check("document.body.innerText.includes('setGenericCommand')")
  await click('关闭资料并复述')
  await check("!document.body.textContent.includes('setCommand') && !document.body.textContent.includes('闭卷时隐藏的内容')")
  await fill('独立还原路径', 'setCommand -> setKey')
  await fill('独立复述说明', '从解析命令跳到更新键空间')
  await click('提交并核对')
  await check("document.body.innerText.includes('路径仍有差异') && document.body.innerText.includes('遗漏')")
  await fill('研究笔记', '漏掉条件判断')
  await fill('实测依据', '仅记录观察')
  await click('追加笔记')
  await check("document.body.textContent.includes('本人实测记录') && document.body.textContent.includes('漏掉条件判断')")
  await click('返回研究列表')
  await click('直接闭卷复述')
  await check("!document.body.textContent.includes('setCommand') && !document.body.textContent.includes('漏掉条件判断')")
  await fill('独立还原路径', 'setCommand setGenericCommand setKey')
  await fill('独立复述说明', '先解析选项，检查条件后更新键空间')
  await click('提交并核对')
  await check("document.body.innerText.includes('路径顺序一致') && document.body.innerText.includes('3 / 3')")
  await check("document.documentElement.scrollWidth<=window.innerWidth")
  await click('归档任务')
  await click('查看路径与笔记')
  await click('恢复任务')
  await tab.eval('location.reload()')
  await check("document.body.innerText.includes('2 次复述')")
  await click('查看路径与笔记')
  await check("document.body.textContent.includes('漏掉条件判断') && document.body.textContent.includes('仅记录观察')")
  console.log('通过' + (desktop ? '桌面' : '手机') + '手填路径、参考内容隐藏、逐项核对、实测笔记、归档及刷新恢复')
  // 只通过宿主功能开关、导航和用户可见控件装配源码，避免直接依赖其他模块的存储和内部接口。
  assert.equal((await app.api('PUT', '/api/features/codelab', { enabled: true })).status, 200)
  await tab.eval("location.hash='#practice/repos';location.reload()")
  await click('添加源码仓库')
  await check(`!!document.querySelector('input[placeholder^="https://github.com/"]')`)
  await tab.eval(`document.querySelector('input[placeholder^="https://github.com/"]').focus()`)
  await tab.type(remote)
  await click('克隆并添加')
  await check("document.body.innerText.includes('已就绪')")
  await tab.eval("location.hash='#practice/research'")
  await click('新建研究任务')
  await fill('研究问题', '一次写入如何完成？')
  /** pick 接收选择框标签和序号，返回选中后的异步任务。等待目录和版本加载，缺少指定项时由断言报告。 */
  async function pick(label, index) {
    await check(`(()=>{const el=document.querySelector('[aria-label="${label}"]');if(!el?.options[${index}]||el.matches(':disabled'))return false;el.selectedIndex=${index};el.dispatchEvent(new Event('change',{bubbles:true}));return true})()`)
    await sleep(180)
  }
  await pick('路径来源', 1)
  await click('读取本机版本')
  await pick('比较基线', 1)
  await fill('相对文件 1','path.c')
  await fill('函数名 1','start')
  await click('核对调用与版本')
  await check(`[...document.querySelectorAll('summary')].some(s=>{if(!s.innerText.includes('静态调用候选'))return false;s.click();return true})`)
  await click('writeValue')
  await click('核对调用与版本')
  await check("['函数内容变化','oldWrite','done','新增候选'].every(v=>document.body.innerText.includes(v))")
  await click('保存研究任务')
  await check("document.body.innerText.includes('静态同名候选')")
  await click('阅读此处')
  await check("document.body.innerText.includes('hook') && document.body.innerText.includes('关闭源码，回到研究')")
  await click('关闭源码，回到研究')
  assert.equal((await app.api('PUT', '/api/features/codelab', { enabled: false })).status, 200)
  await tab.eval("location.reload()")
  await click('查看路径与笔记')
  await check("document.body.innerText.includes('已停用') && document.body.innerText.includes('writeValue')")
  await click('关闭资料并复述')
  await fill('独立还原路径', 'start writeValue')
  await fill('独立复述说明', '写入后还有动态回调')
  await click('提交并核对')
  await check("document.body.innerText.includes('路径顺序一致')")
  console.log('通过本机双提交、静态与动态候选、回到源码、来源停用后独立复述')
  browser.close()
}

try { await verify() }
finally {
  for (const child of children) child.kill()
  await sleep(400)
  rmSync(root, { recursive: true, force: true, maxRetries: 3 })
}
