/** 十万任务前置选择器的浏览器计时。只在本机合成样本打开任务，不选择候选或提交编辑。
 * 页面内部的任务标识仅供当次核对，报告只保留场景、耗时和失败类别，不同步或备份。 */
import { openBoard } from './project-board-browser.mjs'
import { distribution } from './project-distribution.mjs'
import { request } from './project-sampling.mjs'

/** 在独立浏览器页面执行。接收 term（检索词字符串）和 ids（接口预先确认的候选标识数组），
 * 返回耗时或失败分类。等待两帧以排除旧结果和过渡内容。前台超时停止本轮，不重复输入。 */
async function measurePicker(term, ids) {
  const field = document.querySelector('[role=dialog] input[aria-label="搜索前置任务"]')
  const select = document.querySelector('[role=dialog] select[aria-label="添加前置任务"]')
  if (!field || !select || field.disabled || field.value === term) return { failure: 'control' }
  field.scrollIntoView({ block: 'center', behavior: 'instant' })
  field.focus()
  const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set
  const start = performance.now()
  setter.call(field, term)
  field.dispatchEvent(new Event('input', { bubbles: true }))
  let stable = 0
  while (performance.now() - start < 5000) {
    // 每次只等下一帧，不能用协议往返时间推算页面何时完成绘制。
    await new Promise(resolve => requestAnimationFrame(resolve))
    if (document.hidden || document.activeElement !== field || field.value !== term || !select.isConnected) {
      return { failure: 'focus' }
    }
    const rect = select.getBoundingClientRect()
    const hit = document.elementFromPoint(rect.left + rect.width / 2, rect.top + rect.height / 2)
    const matches = ids.length
      ? !select.disabled && select.options.length === ids.length + 1 &&
        ids.every((id, i) => select.options[i + 1].value === id && !select.options[i + 1].disabled)
      : select.disabled && select.options.length === 1 && select.options[0].text === '本页没有可添加的任务'
    stable = matches && (hit === select || select.contains(hit)) ? stable + 1 : 0
    if (stable === 2) return { ms: performance.now() - start }
  }
  return { failure: 'timeout' }
}

/** 接收 app（本机宿主）、browser（独立浏览器）、project（万卡项目标识字符串）及 count（每场景正式次数）。
 * 返回逐轮数据及 300 毫秒判定。导航、样本或控件错误中止，计时期间的异常计入失败，不能用后来轮次补位。 */
export async function collectTaskPicker(app, browser, project, count) {
  const path = '/api/projects-hub/' + encodeURIComponent(project) + '/plan'
  const plan = await request(app.api, 'GET', path)
  const self = plan.tasks.find(row => row.number === 1)?.id
  if (!self || plan.tasks.length !== 10000) throw new Error('无法核对万卡项目')
  const cases = [['number', '#10000', 1], ['sparse', 'q69-9990090', 1], ['empty', 'q69-none', 0], ['first', 'q69-', 50]]
  const expected = {}
  for (const [name, query, size] of cases) {
    const page = await request(app.api, 'POST', path + '/prerequisites', { self, mode: 'search', query })
    if (page.items.length !== size || page.items.some(row => row.unavailable)) throw new Error('候选基准不符')
    expected[name] = page.items.map(row => row.id)
  }
  const tab = await browser.tab(app.base + '/#projects/' + encodeURIComponent(project), { isolated: true, wait: 0 })
  const card = 'document.querySelector(\'[data-task-board] button[aria-label="打开任务 #1 任务 q69-1"]\')'
  if (await tab.until('(' + openBoard.toString() + ')(' + JSON.stringify(project) + ')', 30000) !== true ||
      await tab.until('!!' + card) !== true) throw new Error('无法打开首条任务')
  await tab.eval(card + '.click()')
  const button = '[...document.querySelectorAll("[role=dialog] button")].find(node => node.textContent.trim() === "选择前置任务 · 0")'
  if (await tab.until('!!' + button) !== true) throw new Error('未找到前置选择入口')
  await tab.eval(button + '.click()')
  if (await tab.until('document.querySelector(\'[role=dialog] select[aria-label="添加前置任务"]\')?.options.length === 51') !== true) {
    throw new Error('初始候选未完成加载')
  }
  const rounds = []
  // 不同场景相邻两轮的结果均不同，旧页不能满足下一轮判定。协议超时后无法证明页面仍可复用，停止采样。
  sampling: for (let i = 0; i < count + 3; i++) {
    for (const [name, term] of cases) {
      const phase = i < 3 ? 'preheat' : 'sample'
      try {
        const row = await tab.eval('(' + measurePicker.toString() + ')(...' + JSON.stringify([term, expected[name]]) + ')')
        if (!row || row.__error) throw new Error('页面计时失败')
        rounds.push({ phase, name, ...row })
        if (row.failure) break sampling
      } catch {
        rounds.push({ phase, name, failure: 'protocol' })
        break sampling
      }
    }
  }
  const summary = {}
  for (const [name] of cases) {
    summary[name] = distribution(rounds.filter(row => row.phase === 'sample' && row.name === name), 300)
  }
  const passed = rounds.length === (count + 3) * cases.length && !browser.errors.length &&
    Object.values(summary).every(group => group.verdict === 'passed')
  return { browser: await tab.eval('navigator.userAgent'), rounds, summary, browserErrors: browser.errors.length, passed }
}
