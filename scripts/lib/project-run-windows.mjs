/** Phase 9 运行输入与批准的窗口生命周期演练。浏览器仅连接本轮临时工作台，模拟值不会进入报告、同步或备份。 */
import assert from 'node:assert/strict'
import { randomUUID } from 'node:crypto'
import { startChrome } from './e2e-harness.mjs'
import { prepareRunWindows } from './project-workflow-sync.mjs'

/** 无参数，在临时浏览器内安装控件定位器，无返回值。只读取可见控件，不读取宿主内部状态或输出密码框内容。 */
function install() {
  const ui = window.runProbe = {}
  /** 接收 text（按钮文本）和 parent（可选父容器），返回唯一可见、可用的目标。重复按钮拒绝盲选。 */
  ui.button = (text, parent = document) => {
    const found = Array.from(parent.querySelectorAll('button')).filter(button =>
      button.getClientRects().length && !button.disabled && button.textContent.trim() === text)
    return found.length === 1 ? found[0] : null
  }
  /** 无参数，仅在单个可用的临时变量框存在时返回元素。多项或未挂载时返回空值。 */
  ui.input = () => {
    const fields = document.querySelectorAll('input[type=password][autocomplete=new-password]:not(:disabled)')
    return fields.length === 1 ? fields[0] : null
  }
  /** 接收 name（当前配置名称），按同行定位预览，避免新增无关配置后选错按钮。无匹配时返回空值。 */
  ui.profile = name => {
    const row = ui.button(name)?.parentElement
    return row && ui.button('预览运行', row)
  }
  /** 无参数，按任务工作流名称定位预览。另一个流程包含未登记的服务，不允许混用。 */
  ui.flow = () => {
    const title = Array.from(document.querySelectorAll('strong')).find(item => item.textContent === '核对本机值')
    return title && ui.button('预览执行', title.parentElement)
  }
}

/** 接收 tab（浏览器标签）、browser（本轮浏览器）、sample（项目和远端改版方法），返回按场景核实的检查数。
 * 只轮询观察条件，各按钮只提交一次。读不到目标、出现旧输入或旧批准时中止，绝不点击最终运行按钮。 */
async function exercise(tab, browser, sample) {
  let current = '校验设备输入'
  const panel = 'document.querySelector("section[aria-label=项目控制台]")'
  const clear = '!document.querySelector("input[type=password]") && !p.button("撤销本次输入") && !p.button("核对执行范围") && !p.button("确认运行一次")'
  /** 接收 expr（固定页面条件）和 label（脱敏场景），返回等待完成信号。异常和超时均失败，不转存页面内容。 */
  async function check(expr, label) {
    assert.ok(await tab.until('((p) => !!p && !!(' + expr + '))(window.runProbe)', 7500) === true, label)
  }
  /** 接收 expr（单次页面动作），无返回值。操作异常时终止，不自动补发。 */
  async function act(expr) {
    assert.ok(await tab.eval('((p) => { ' + expr + '; return true })(window.runProbe)') === true, '浏览器操作未成功')
  }
  /** 接收 text（可见按钮名称）和 expr（可选限定范围的元素表达式），返回点击完成信号，不重试点击。 */
  async function click(text, expr = 'p.button(' + JSON.stringify(text) + ')') {
    await check(expr, '未找到按钮 ' + text)
    await act(expr + '.click()')
  }
  /** 接收 kind（窗口种类）和 review（是否进入最终审核），返回临时值的长度供保留断言，输入或预览失败抛错。 */
  async function open(kind, review) {
    if (kind === 'flow') {
      await click('工作流与执行记录')
      await click('预览执行', 'p.flow()')
      await click('工作树与输入')
    } else if (kind === 'replay') {
      await click('日志', 'p.button("日志",' + panel + ')')
      await click('重新运行', 'p.button("重新运行",' + panel + ')')
    } else {
      await click('预览运行', 'p.profile(' + JSON.stringify(current) + ')')
    }
    await click('本次输入')
    await check('p.input()?.value === ""', kind + ' 继承了旧的临时值')
    await act('p.input().focus()')
    const value = randomUUID()
    const length = value.length
    await tab.type(value)
    await check('p.input()?.value.length === ' + length, kind + ' 临时值未输入')
    if (review) {
      await click('核对执行范围')
      if (kind === 'flow') await click('核对全部步骤')
      await check('p.button("确认运行一次") && !p.input()', kind + ' 缺少批准窗口')
    }
    return length
  }
  /** 接收 kind（窗口种类）、stage（脱敏检查名）和 updated（是否改版），无返回值。
   * 工作流允许保留列表，重跑可以显示失效说明。保留临时输入、可用批准或重复面板时抛错。 */
  async function discarded(kind, stage, updated = false) {
    if (kind === 'replay' && updated) {
      // 版本核实期间按钮会短暂禁用。必须等到失效提示，确认输入已卸载且不能再提交，然后关闭。
      await check('document.body.innerText.includes("已清除本次输入与批准") && ' + clear, '重跑仍保留旧输入或批准')
      await click('取消')
    }
    await check(clear + ' && !p.button("核对全部步骤") && !p.button("重新选择")', kind + ' 未撤销' + stage)
    if (kind === 'flow') {
      await check('p.flow()', '工作流未返回列表')
      await click('关闭')
    }
    await check('p.button("新建配置") && p.profile(' + JSON.stringify(current) + ')', kind + ' 未回到唯一的当前配置')
  }
  await check(panel, '未进入项目详情')
  await act('window.dispatchEvent(new CustomEvent("dashbord:open-ref",{detail:{module:"projects",tab:' +
    JSON.stringify(sample.id) + ',ref:"tab:scripts"}}))')
  await check('p.button("工作流与执行记录")', '未进入命令页')
  await check('p.button("新建配置")', '缺少唯一的运行配置面板')
  const kinds = ['flow', 'profile', 'replay']
  for (const kind of kinds) {
    await open(kind, false)
    // 独立浏览器进程的同一窗口中切到空白标签。必须真的观察到隐藏和恢复，不能用派发事件代替。
    const other = await browser.tab('about:blank', { wait: 0 })
    try {
      await check('document.hidden', '未进入后台，请使用支持多标签的完整 Chrome')
    } finally {
      await other.close()
    }
    await check('!document.hidden', '标签未恢复')
    await discarded(kind, '切换标签前的输入')
    await open(kind, true)
    await tab.offline(true)
    try {
      await check('!navigator.onLine && !p.button("确认运行一次")', kind + ' 离线时仍可确认')
    } finally {
      await tab.offline(false)
    }
    await check('navigator.onLine', '标签未上线')
    await discarded(kind, '切网前的批准')
  }
  for (const kind of kinds) {
    for (const review of [false, true]) {
      const length = await open(kind, review)
      const unrelated = await sample.revise(false)
      await check('p.profile(' + JSON.stringify(unrelated) + ')', '未收到无关配置刷新')
      await check(review ? 'p.button("确认运行一次")' : 'p.input()?.value.length === ' + length, kind + ' 无关刷新误清除输入或批准')
      current = await sample.revise(true)
      await check('p.profile(' + JSON.stringify(current) + ')', '未收到目标配置刷新')
      await discarded(kind, review ? '改版前的批准' : '改版前的输入', true)
    }
  }
  return { tabChanges: kinds.length, reconnects: kinds.length, changed: kinds.length * 2, unrelated: kinds.length * 2 }
}

/** 接收 a、b（临时工作台请求函数）、run（同步函数）和带工作目录、宿主地址、进程列表的对象。
 * 返回脱敏检查数。页面异常、版本错误、未授权启动或空轮写入均失败，浏览器和宿主由外层回收。 */
export async function exerciseRunWindows(a, b, run, { root, base, children }) {
  const sample = await prepareRunWindows(a, b, root, run)
  const browser = await startChrome(process.env.CHROME || 'google-chrome-stable', root, children)
  try {
    const tab = await browser.tab(base + '/#projects/' + sample.id, { wait: 0, before: '(' + install.toString() + ')()' })
    try {
      const report = await exercise(tab, browser, sample)
      await sample.verify()
      assert.equal(browser.errors.length, 0, '运行窗口有浏览器错误')
      return report
    } finally {
      await tab.close()
    }
  } finally {
    browser.close()
  }
}
