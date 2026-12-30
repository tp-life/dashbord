#!/usr/bin/env node
/** 项目源码与差异联验。在空白临时工作台关闭可选阅读扩展，使用本机 Git 和真实浏览器操作页面。
 * 只检查宿主公开功能开关和项目界面。临时路径、文件、正文、定位和浏览状态均不进入同步、备份或测试报告。 */
import { execFile } from 'node:child_process'
import { createHash } from 'node:crypto'
import { mkdtemp, readFile, rm, writeFile } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { promisify } from 'node:util'
import { crc32, deflateSync } from 'node:zlib'
import { startChrome, startDashbord } from './lib/e2e-harness.mjs'
import { createDeliveryRepository } from './lib/project-delivery.mjs'
import { emptyWorkspace, fingerprint, request, stop } from './lib/project-sampling.mjs'

const execute = promisify(execFile)

/** 接收 width、height、value（正整数宽高和灰度值），返回合成的灰度 PNG 字节。固定小尺寸避免依赖本机图片或字体。 */
function picture(width, height, value) {
  /** 接收 name（区块类型字符串）与 data（区块数据），返回含长度和校验值的完整区块，非法长度抛错。 */
  function chunk(name, data) {
    const block = Buffer.alloc(12 + data.length)
    block.writeUInt32BE(data.length, 0)
    block.write(name, 4, 'ascii')
    data.copy(block, 8)
    block.writeUInt32BE(crc32(block.subarray(4, -4)), 8 + data.length)
    return block
  }
  const header = Buffer.alloc(13)
  header.writeUInt32BE(width, 0)
  header.writeUInt32BE(height, 4)
  header[8] = 8
  const pixels = Buffer.alloc((width + 1) * height, value)
  for (let y = 0; y < height; y++) pixels[y * (width + 1)] = 0
  return Buffer.concat([Buffer.from('89504e470d0a1a0a', 'hex'), chunk('IHDR', header),
    chunk('IDAT', deflateSync(pixels)), chunk('IEND', Buffer.alloc(0))])
}

/** 接收 sample（独立临时仓库及环境），返回复查分支、索引和工作文件的异步函数。只使用本地 Git，样本准备失败即中止。 */
async function prepare(sample) {
  const { repo, env } = sample
  /** 接收 args（固定参数字符串列表），返回标准输出。拒绝外部协议，异常仅报告操作名。 */
  async function git(...args) {
    try {
      return (await execute('git', args, { cwd: repo, env: { ...process.env, ...env, GIT_ALLOW_PROTOCOL: '' }, timeout: 12000 })).stdout
    } catch {
      throw new Error('临时 Git 操作失败 ' + args[0])
    }
  }
  const files = ['guide [1].txt', 'preview.png', 'large.txt']
  await git('mv', '--', 'delivery.txt', files[0])
  await writeFile(join(repo, files[1]), picture(48, 36, 40))
  // 每行有明确边界，超过自动预览阈值但低于按需上限，末行标志可以验证显式加载后才生成补丁。
  const prefix = 'sample-content-'.repeat(10) + '\n'
  const large = prefix.repeat(3600)
  await writeFile(join(repo, files[2]), large + 'large-before\n')
  await git('add', '--', files[1], files[2])
  await git('commit', '-m', 'rename-guide')
  await writeFile(join(repo, files[0]), 'first-line\ncommitted-line\n')
  await git('--literal-pathspecs', 'add', '--', files[0])
  await git('commit', '-m', 'committed-guide')
  await writeFile(join(repo, files[0]), 'first-line\nindex-line\n')
  await git('--literal-pathspecs', 'add', '--', files[0])
  await writeFile(join(repo, files[0]), 'first-line\nworking-line\nadded-tail')
  await writeFile(join(repo, files[1]), picture(72, 24, 215))
  await writeFile(join(repo, files[2]), large + 'large-after\n')
  /** 无参数，返回仓库可见状态的本机摘要。比较逻辑无权改动工作文件、分支、索引或新增未跟踪文件，读取失败即中止。 */
  async function snapshot() {
    const hash = createHash('sha256')
    hash.update(await git('rev-parse', 'HEAD')).update(await git('branch', '--show-current'))
    hash.update(await git('ls-files', '--stage', '-z')).update(await git('ls-files', '--others', '-z'))
    for (const file of [...files, 'Makefile']) hash.update(await readFile(join(repo, file)))
    return hash.digest('hex')
  }
  const original = await snapshot()
  // 无参数，返回当前可见状态是否仍与导入前一致。仅在内存比较，不输出文件摘要。
  return async () => original === await snapshot()
}

/** 接收 id（合成项目标识），在临时标签安装界面查询助手，无返回值。只观察真实请求，绝不模拟接口返回或发送定位命令。 */
function observe(id) {
  const p = window.sourceProbe = { id, launches: 0, large: 0 }
  const send = window.fetch.bind(window)
  /** 接收 input 和 init（浏览器原始请求参数），返回真实响应。只按本样本的公开路径计数，不保存请求或响应正文。 */
  window.fetch = async (input, init) => {
    const url = new URL(input instanceof Request ? input.url : input, location.href)
    const path = '/api/projects-hub/' + id
    if (url.origin === location.origin && url.pathname === path + '/open') p.launches++
    if (url.origin === location.origin && url.pathname === path + '/git/compare/view') {
      const body = typeof init?.body === 'string' ? init.body : input instanceof Request ? await input.clone().text() : ''
      if (body && JSON.parse(body).large === true) p.large++
    }
    return send(input, init)
  }
  /** 无参数，返回当前项目标题和路由是否一致。导航尚未完成时不投递页签事件。 */
  p.here = () => document.querySelector('[data-project-detail]')?.dataset.projectDetail === id && location.hash === '#projects/' + id
  /** 无参数，返回当前项目的历史面板。标题和页面有独立挂载周期，不能将标题本身当作正文容器。 */
  p.root = () => p.here() && document.querySelector('[data-project-history]')?.dataset.projectHistory === id
    ? document.querySelector('[data-project-history]') : null
  /** 接收 label（区域名称），返回当前项目对应的可访问区域，缺失时返回空。 */
  p.region = label => p.root()?.querySelector('[aria-label="' + label + '"]')
  /** 接收 name（完整名称或文件名）和 scope（可选的区域），返回可见按钮，未匹配时返回空。 */
  p.button = (name, scope = p.root()) => [...(scope?.querySelectorAll('button') ?? [])].find(node =>
    node.getClientRects().length && (node.textContent.trim() === name || [...node.children].some(child => child.textContent === name)))
  /** 接收 name（按钮名）和可选区域，点击一次，无返回值。按钮缺失或禁用即失败，避免自动重试造成二次操作。 */
  p.click = (name, scope) => {
    const button = p.button(name, scope)
    if (!button || button.disabled) throw new Error('操作不可用')
    button.click()
  }
  /** 接收 paired（是否双栏）及 reverse（是否交换方向），返回真实改动行的位置、行号与方向是否匹配。无内容时返回假。 */
  p.text = (paired, reverse = false) => {
    const panel = p.region('文本差异')
    if (!panel || p.button(paired ? '双栏' : '统一', panel)?.getAttribute('aria-pressed') !== 'true') return false
    const a = panel.querySelector('[aria-label="基准第 2 行"]')
    const b = panel.querySelector('[aria-label="目标第 2 行"]')
    if (!a || !b) return false
    const lines = [...panel.querySelectorAll('code')].map(node => node.textContent)
    const left = reverse ? 'working-line' : 'committed-line'
    const right = reverse ? 'committed-line' : 'working-line'
    return lines.includes('−' + left) && lines.includes('+' + right) && !lines.some(value => value.includes('index-line')) &&
      (paired ? a.parentElement.parentElement === b.parentElement.parentElement : a.parentElement !== b.parentElement) &&
      panel.textContent.includes('文件末尾无换行')
  }
  /** 接收 overlay（是否叠加），返回浏览器是否已成功解码两张不同尺寸图片且布局符合预期，不读取像素。 */
  p.images = overlay => {
    const panel = p.region('图片差异')
    const a = panel?.querySelector('img[alt="基准"]')
    const b = panel?.querySelector('img[alt="目标"]')
    if (!a || !b || a.naturalWidth !== 48 || a.naturalHeight !== 36 || b.naturalWidth !== 72 || b.naturalHeight !== 24) return false
    const left = a.getBoundingClientRect()
    const right = b.getBoundingClientRect()
    if (!left.width || !right.width) return false
    return overlay ? left.x === right.x && left.y === right.y && Math.abs(left.width / right.width - 2 / 3) < 0.01 &&
      Math.abs(left.height / right.height - 1.5) < 0.01 : left.right <= right.left
  }
}

/** 接收 tab（临时浏览器标签）、checks（脱敏结果）和 narrow（窄视口标识）。返回各步骤完成通知，任一步超时即停止。 */
async function exercise(tab, checks, narrow) {
  /** 接收 name（结果键）、action（单次界面操作）与 condition（只读条件），返回就绪信号。超时仅记录步骤，不输出正文。 */
  async function step(name, action, condition) {
    const key = (narrow ? 'narrow' : 'wide') + name
    checks[key] = false
    if (action && await tab.eval('((p) => { ' + action + '; return true })(window.sourceProbe)') !== true) throw new Error(key)
    checks[key] = await tab.until('((p) => !!p && !!(' + condition + '))(window.sourceProbe)', 12000) === true
    if (!checks[key]) throw new Error(key)
  }
  await step('Project', '', 'p.here()')
  await step('History', 'window.dispatchEvent(new CustomEvent("dashbord:open-ref", {detail:{module:"projects",tab:p.id,ref:"tab:commits"}}))',
    'p.button("浏览源码") && p.button("比较")')
  if (!narrow) {
    await step('Directory', 'p.click("浏览源码")', 'p.button("guide [1].txt", p.region("提交源码"))')
    await step('File', 'p.click("guide [1].txt", p.region("提交源码"))',
      'p.region("提交源码")?.textContent.includes("committed-line") && !p.region("提交源码").textContent.includes("working-line") && !p.button("在源码阅读中打开") && p.button("文件历史")')
    await step('Rename', 'p.click("文件历史")', '["initial","rename-guide","committed-guide"].every(text => p.region("提交源码")?.textContent.includes(text))')
    await step('Blame', 'p.click("逐行来源")', 'p.region("提交源码")?.querySelectorAll("button[title]").length === 2 && p.button("2",p.region("提交源码"))')
    await step('Select', 'p.click("2",p.region("提交源码"))', 'p.region("提交源码")?.textContent.includes("已选第 2 行")')
  }
  await step('Compare', 'p.click("比较")', 'p.region("多来源比较") && p.button("比较变化")')
  await step('Inventory', 'p.click("比较变化")', 'p.button("guide [1].txt",p.region("多来源比较"))')
  await step('Text', 'p.click("guide [1].txt",p.region("多来源比较"))', narrow ? 'p.text(false) && p.button("双栏").disabled' : 'p.text(true)')
  if (!narrow) {
    await step('Unified', 'p.click("统一")', 'p.text(false)')
    await step('Split', 'p.click("双栏")', 'p.text(true)')
    await step('Images', 'p.click("preview.png",p.region("多来源比较"))', 'p.images(false)')
    await step('Overlay', 'p.click("透明叠加")', 'p.images(true)')
    await step('Opacity', 'const input=p.region("图片差异").querySelector("input"); Object.getOwnPropertyDescriptor(HTMLInputElement.prototype,"value").set.call(input,"25"); input.dispatchEvent(new Event("input",{bubbles:true}))',
      'p.images(true) && getComputedStyle(p.region("图片差异").querySelector(\'img[alt="目标"]\')).opacity === "0.25"')
    await step('Separate', 'p.click("图片并排")', 'p.images(false)')
    await step('Deferred', 'p.click("large.txt",p.region("多来源比较"))',
      'p.large === 0 && p.button("按需加载 · 单侧上限 4 MiB") && !p.region("文本差异") && !p.region("图片差异")')
    await step('Large', 'p.click("按需加载 · 单侧上限 4 MiB")',
      'p.large === 1 && p.region("文本差异")?.textContent.includes("large-after")')
    await step('Swap', 'p.click("交换方向")', '!p.region("文本差异") && p.button("比较变化")')
    await step('ReverseInventory', 'p.click("比较变化")', 'p.button("guide [1].txt",p.region("多来源比较"))')
    await step('Reverse', 'p.click("guide [1].txt",p.region("多来源比较"))', 'p.text(true,true)')
  }
  await step('NoLaunch', '', 'p.launches === 0')
}

const binary = resolve(process.argv[2] || 'bin/dashbord')
const report = { version: 1, build: await fingerprint(binary), checks: {} }
const dir = await mkdtemp(join(tmpdir(), 'projects-source-'))
const children = []
let browser
try {
  const sample = await createDeliveryRepository(dir)
  const unchanged = await prepare(sample)
  const app = await startDashbord(binary, join(dir, 'data'), children, {
    ...sample.env, GIT_ALLOW_PROTOCOL: '', DASHBORD_PROFILE: 'desktop', DASHBORD_TOKEN: '',
  })
  const hub = await emptyWorkspace(app.api)
  // 只更改本轮空工作台的公开开关。若发行版未包含可选扩展，则直接验证缺席情形。
  const features = await request(app.api, 'GET', '/api/features')
  const reader = features.find(feature => feature.id === 'codelab')
  if (reader?.enabled) await request(app.api, 'PUT', '/api/features/codelab', { enabled: false })
  report.reader = reader ? 'disabled' : 'absent'
  report.checks.unavailable = !(await request(app.api, 'GET', '/api/features')).some(feature => feature.id === 'codelab' && feature.enabled)
  if (!report.checks.unavailable) throw new Error('临时工作台未停用阅读扩展')
  const [item] = await request(app.api, 'POST', hub + 'import', { dirs: [sample.repo] })
  if (!item?.project?.id || item.project.local_dir !== sample.repo) throw new Error('未导入临时仓库')
  browser = await startChrome(process.env.CHROME || 'google-chrome-stable', dir, children)
  for (const width of [1680, 420]) {
    const tab = await browser.tab(app.base + '/#projects/' + item.project.id, {
      width, height: 960, wait: 0, isolated: true, before: '(' + observe.toString() + ')(' + JSON.stringify(item.project.id) + ')',
    })
    try {
      await exercise(tab, report.checks, width < 660)
    } catch (error) {
      report.failure = Object.hasOwn(report.checks, error.message) ? error.message : 'unexpected'
      break
    } finally {
      await tab.close()
    }
  }
  report.checks.unchanged = await unchanged()
  report.browserErrors = browser.errors.length
  report.passed = !report.failure && !report.browserErrors && Object.values(report.checks).every(Boolean)
  console.log(JSON.stringify(report))
  if (!report.passed) process.exitCode = 1
} finally {
  browser?.close()
  await Promise.all(children.reverse().map(stop))
  await rm(dir, { recursive: true, force: true, maxRetries: 3 })
}
